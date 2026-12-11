// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/wire"
)

// #457: the daemon half of plan review — the gates, the park, and every
// way a held request ends.

// planReviewEnv points external-reviewer detection at an empty fake
// home, and agent settings at an empty dir (plan review no longer reads
// them; this proves a stray file changes nothing).
func planReviewEnv(t *testing.T) (home string) {
	t.Helper()
	agent.SetCustomDir(t.TempDir())
	t.Cleanup(func() { agent.SetCustomDir("") })
	home = t.TempDir()
	prevHome, prevManaged := planReviewHome, planReviewManaged
	planReviewHome = func() (string, error) { return home, nil }
	planReviewManaged = func() string { return "" }
	t.Cleanup(func() { planReviewHome, planReviewManaged = prevHome, prevManaged })
	return home
}

// enableReview turns plan review on the way a user does: by enabling
// the bundled plan-review plugin, optionally with a reviewer choice in
// its settings.
func enableReview(t *testing.T, d *Daemon, reviewer string) {
	t.Helper()
	if reviewer != "" {
		if _, err := d.plugins.SetConfig(planReviewPluginID, json.RawMessage(`{"reviewer":"`+reviewer+`"}`)); err != nil {
			t.Fatalf("set reviewer: %v", err)
		}
	}
	if _, err := d.plugins.SetEnabled(planReviewPluginID, true); err != nil {
		t.Fatalf("enable plan-review: %v", err)
	}
	waitFor(t, 2*time.Second, func() bool { on, _ := d.planReviewState(); return on })
}

// announce sends SET_CLIENT_UI on c.
func announce(t *testing.T, c net.Conn, ids ...string) {
	t.Helper()
	if ids == nil {
		ids = []string{}
	}
	if err := wire.WriteJSON(c, wire.FrameSetClientUI, wire.SetClientUIReq{PluginUIs: ids}); err != nil {
		t.Fatalf("SET_CLIENT_UI: %v", err)
	}
}

// reviewUI opens a GUI control connection that runs the plan-review
// plugin's UI, and waits until the daemon counts it.
func reviewUI(t *testing.T, d *Daemon) net.Conn {
	t.Helper()
	gui := answerer(t, d, "hivegui/0.2")
	announce(t, gui, planReviewPluginID)
	waitFor(t, 2*time.Second, func() bool { return reviewerCount(d) == 1 })
	return gui
}

// requestPlanReview dials the events socket and sends one request, as
// the requested session (its id and spawn token in the HELLO).
func requestPlanReview(t *testing.T, d *Daemon, req wire.PlanReviewRequest) net.Conn {
	t.Helper()
	return requestPlanReviewAs(t, d, req.SessionID, sessionToken(d, req.SessionID), req)
}

// requestPlanReviewAs is requestPlanReview with an arbitrary claimed
// identity in the HELLO.
func requestPlanReviewAs(t *testing.T, d *Daemon, id, tok string, req wire.PlanReviewRequest) net.Conn {
	t.Helper()
	c := dialEvents(t, d)
	if err := wire.WriteJSON(c, wire.FrameHello, wire.Hello{
		Version: wire.PROTOCOL_VERSION, Client: "hived-hook/0", Mode: wire.ModePlanReview,
		SessionID: id, SessionToken: tok,
	}); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	// A refused HELLO can close the connection before this write lands
	// (a slow runner, -race). That is the refusal arriving early, not a
	// failure here: callers that expect one assert on the ERROR frame.
	if err := wire.WriteJSON(c, wire.FramePlanReviewRequest, req); err != nil &&
		!errors.Is(err, syscall.EPIPE) && !errors.Is(err, syscall.ECONNRESET) {
		t.Fatalf("write request: %v", err)
	}
	return c
}

func readDecision(t *testing.T, c net.Conn, within time.Duration) wire.PlanReviewDecision {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(within))
	var dec wire.PlanReviewDecision
	ft, err := wire.ReadJSON(c, &dec)
	if err != nil || ft != wire.FramePlanReviewDecision {
		t.Fatalf("read decision: %s %v", ft, err)
	}
	return dec
}

// answerer opens a control connection that counts as a GUI.
func answerer(t *testing.T, d *Daemon, client string) net.Conn {
	t.Helper()
	c := dial(t, d)
	handshake(t, c, wire.Hello{Mode: wire.ModeControl, Client: client})
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
		}
	}()
	return c
}

func pendingReview(d *Daemon, id string) *wire.PendingPlanReview {
	for _, s := range d.Registry().List() {
		if s.ID == id {
			return s.PendingPlanReview
		}
	}
	return nil
}

func waitPending(t *testing.T, d *Daemon, id string) *wire.PendingPlanReview {
	t.Helper()
	var p *wire.PendingPlanReview
	waitFor(t, 2*time.Second, func() bool { p = pendingReview(d, id); return p != nil })
	return p
}

func answererCount(d *Daemon) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.controlClients
}

func reviewerCount(d *Daemon) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reviewClients
}

func claudeReq(id string) wire.PlanReviewRequest {
	return wire.PlanReviewRequest{SessionID: id, Source: wire.PlanReviewSourceClaude, Plan: "# Plan\n\n- step one\n"}
}

func TestPlanReviewDisabledByDefault(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	id := bootstrapSessionID(t, d)
	answerer(t, d, "hivegui/0.2")
	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewDisabled {
		t.Errorf("status = %q, want disabled", dec.Status)
	}
	if pendingReview(d, id) != nil {
		t.Error("a disabled review parked anyway")
	}
}

func TestPlanReviewFailsFastWithoutClient(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	start := time.Now()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewNoClient {
		t.Errorf("status = %q, want no_client", dec.Status)
	}
	if time.Since(start) > time.Second {
		t.Errorf("no_client took %v; it must fail fast", time.Since(start))
	}
}

func TestPlanReviewHeadlessClientsAreNotAnswerers(t *testing.T) {
	skipOnWindows(t)
	for _, client := range []string{"hivebar/0.1", wire.DictationClientPrefix + "0.1"} {
		t.Run(client, func(t *testing.T) {
			planReviewEnv(t)
			d := startTestDaemon(t)
			enableReview(t, d, "")
			id := bootstrapSessionID(t, d)
			bar := answerer(t, d, client)
			defer bar.Close()
			waitFor(t, 2*time.Second, func() bool {
				d.mu.Lock()
				defer d.mu.Unlock()
				return len(d.clients) > 0
			})
			if n := answererCount(d); n != 0 {
				t.Fatalf("%s counted as an answerer: %d", client, n)
			}
			c := requestPlanReview(t, d, claudeReq(id))
			defer c.Close()
			if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewNoClient {
				t.Errorf("with only %s attached: status %q, want no_client", client, dec.Status)
			}
		})
	}
}

func TestCanAnswerExcludesHeadless(t *testing.T) {
	for client, want := range map[string]bool{
		"hivebar/0.1":                      false,
		wire.DictationClientPrefix + "0.1": false,
		"hivegui/1.2":                      true,
		"hived-ws-bridge":                  true,
	} {
		if got := canAnswer(wire.Hello{Client: client}); got != want {
			t.Errorf("canAnswer(%q) = %v, want %v", client, got, want)
		}
	}
}

func TestPlanReviewRoundTripApproveDeny(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := reviewUI(t, d)
	defer gui.Close()

	// Deny with a comment: the requester gets the formatted message.
	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	p := waitPending(t, d, id)
	if src, plan, ok := d.Registry().PlanReviewText(id, p.ReviewID); !ok || src != wire.PlanReviewSourceClaude || !strings.Contains(plan, "step one") {
		t.Fatalf("PlanReviewText = %q %q %v", src, plan, ok)
	}
	if err := wire.WriteJSON(gui, wire.FrameResolvePlanReview, wire.ResolvePlanReviewReq{
		SessionID: id, ReviewID: p.ReviewID, Decision: wire.PlanReviewDeny,
		Comments: []wire.PlanComment{{Quote: "step one", Text: "split it in two"}}, Feedback: "and add tests",
	}); err != nil {
		t.Fatal(err)
	}
	dec := readDecision(t, c, 2*time.Second)
	if dec.Status != wire.PlanReviewDeny {
		t.Fatalf("status = %q, want deny", dec.Status)
	}
	for _, want := range []string{`On "step one"`, "split it in two", "and add tests", "The user reviewed your plan"} {
		if !strings.Contains(dec.Message, want) {
			t.Errorf("deny message lacks %q:\n%s", want, dec.Message)
		}
	}
	waitFor(t, 2*time.Second, func() bool { return pendingReview(d, id) == nil })

	// Approve.
	c2 := requestPlanReview(t, d, claudeReq(id))
	defer c2.Close()
	p2 := waitPending(t, d, id)
	if err := wire.WriteJSON(gui, wire.FrameResolvePlanReview, wire.ResolvePlanReviewReq{
		SessionID: id, ReviewID: p2.ReviewID, Decision: wire.PlanReviewApprove,
	}); err != nil {
		t.Fatal(err)
	}
	if dec := readDecision(t, c2, 2*time.Second); dec.Status != wire.PlanReviewApprove || dec.Message != "" {
		t.Errorf("approve decision = %+v", dec)
	}
}

func TestPlanReviewCancelsOnRequesterDisconnect(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := reviewUI(t, d)
	defer gui.Close()

	c := requestPlanReview(t, d, claudeReq(id))
	waitPending(t, d, id)
	_ = c.Close() // Claude killed the hook: the user answered in the terminal
	waitFor(t, 2*time.Second, func() bool { return pendingReview(d, id) == nil })
}

func TestPlanReviewCancelsWhenLastAnswererLeaves(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := reviewUI(t, d)

	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	waitPending(t, d, id)
	_ = gui.Close()
	if dec := readDecision(t, c, 3*time.Second); dec.Status != wire.PlanReviewNoClient {
		t.Errorf("GUI left mid-review: status %q, want no_client", dec.Status)
	}
	if pendingReview(d, id) != nil {
		t.Error("review still pending after the last answerer left")
	}
}

func TestPlanReviewCancelledOnDaemonStop(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	reviewUI(t, d)

	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	waitPending(t, d, id)
	_ = d.Close()
	// Either the cancelled decision or a closed connection is fine; what
	// must not happen is the requester hanging.
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var dec wire.PlanReviewDecision
	if ft, err := wire.ReadJSON(c, &dec); err == nil && (ft != wire.FramePlanReviewDecision || dec.Status != wire.PlanReviewCancelled) {
		t.Errorf("on daemon stop got %s %+v, want cancelled or EOF", ft, dec)
	} else if err != nil && isTimeout(err) {
		t.Error("requester still waiting after the daemon stopped")
	}
}

func TestPlanReviewCancelledOnTimeout(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	prev := planReviewMaxWait.Load()
	planReviewMaxWait.Store(100 * time.Millisecond)
	t.Cleanup(func() { planReviewMaxWait.Store(prev) })
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	reviewUI(t, d)

	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var dec wire.PlanReviewDecision
	ft, err := wire.ReadJSON(c, &dec)
	if err != nil {
		t.Fatalf("read decision: %v", err)
	}
	if ft != wire.FramePlanReviewDecision || dec.Status != wire.PlanReviewCancelled {
		t.Fatalf("on timeout got %s %+v, want cancelled", ft, dec)
	}
	waitFor(t, 2*time.Second, func() bool { return pendingReview(d, id) == nil })
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func writeReviewerHook(t *testing.T, home string) {
	t.Helper()
	p := filepath.Join(home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"hooks":{"PermissionRequest":[{"matcher":"ExitPlanMode","hooks":[]}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestPlanReviewExternalReviewerWins(t *testing.T) {
	skipOnWindows(t)
	home := planReviewEnv(t)
	writeReviewerHook(t, home)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	reviewUI(t, d)

	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewExternal {
		t.Errorf("status = %q, want external", dec.Status)
	}
	// Pi has no external reviewer concept: it is reviewed regardless.
	pi := requestPlanReview(t, d, wire.PlanReviewRequest{SessionID: id, Source: wire.PlanReviewSourcePi, Plan: "# p"})
	defer pi.Close()
	waitPending(t, d, id)
}

// The reviewer is the one the session was spawned with: a session whose
// plugin reviewer Hive disabled is reviewed by Hive; a session spawned
// under "external" keeps deferring even if the setting now says hive,
// because its plugin is still live and would prompt too.
func TestPlanReviewReviewerIsSpawnTime(t *testing.T) {
	skipOnWindows(t)
	home := planReviewEnv(t)
	writeReviewerHook(t, home)
	d := startTestDaemon(t)
	enableReview(t, d, agent.PlanReviewerHive)
	id := bootstrapSessionID(t, d)
	reviewUI(t, d)

	spawnedExternal := claudeReq(id)
	spawnedExternal.Reviewer = agent.PlanReviewerExternal
	c := requestPlanReview(t, d, spawnedExternal)
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewExternal {
		t.Errorf("session spawned under external: status %q, want external", dec.Status)
	}

	spawnedHive := claudeReq(id)
	spawnedHive.Reviewer = agent.PlanReviewerHive
	c2 := requestPlanReview(t, d, spawnedHive)
	defer c2.Close()
	waitPending(t, d, id)
}

func TestPlanReviewOversizeRefused(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	reviewUI(t, d)
	req := claudeReq(id)
	req.Plan = strings.Repeat("x", wire.MaxPlanReviewLen+1)
	c := requestPlanReview(t, d, req)
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewInvalid {
		t.Errorf("status = %q, want invalid", dec.Status)
	}
}

// The mode is an events-socket verb. The control socket must not grow
// a second way in.
func TestPlanReviewModeRefusedOnControlSocket(t *testing.T) {
	skipOnWindows(t)
	d := startTestDaemon(t)
	c := dial(t, d)
	defer c.Close()
	if err := wire.WriteJSON(c, wire.FrameHello, wire.Hello{
		Version: wire.PROTOCOL_VERSION, Client: "x/0", Mode: wire.ModePlanReview,
	}); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	var e wire.Error
	ft, err := wire.ReadJSON(c, &e)
	if err != nil || ft != wire.FrameError || e.Code != "unknown_mode" {
		t.Errorf("got %s %+v %v, want unknown_mode", ft, e, err)
	}
}

func TestGetPlanReviewStale(t *testing.T) {
	skipOnWindows(t)
	d := startTestDaemon(t)
	id := bootstrapSessionID(t, d)
	gui := dial(t, d)
	defer gui.Close()
	handshake(t, gui, wire.Hello{Mode: wire.ModeControl, Client: "hivegui/0.2"})
	if err := wire.WriteJSON(gui, wire.FrameGetPlanReview, wire.GetPlanReviewReq{SessionID: id, ReviewID: "gone"}); err != nil {
		t.Fatal(err)
	}
	var e wire.Error
	if err := jsonUnmarshal(readControlFrame(t, gui, wire.FrameError, 2*time.Second), &e); err != nil {
		t.Fatal(err)
	}
	if e.Code != wire.ErrCodePlanReviewStale || e.SessionID != id {
		t.Errorf("error = %+v, want %s for %s", e, wire.ErrCodePlanReviewStale, id)
	}
}

// A connected GUI is not enough (spec 471): only one running the
// plan-review plugin's UI can show a review. A GUI that never announces
// it — plugin UI failed, or an older GUI — gets the terminal fallback.
func TestPlanReviewNoClientWhenGUIHasNoPluginUI(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := answerer(t, d, "hivegui/0.2")
	defer gui.Close()
	waitFor(t, 2*time.Second, func() bool { return answererCount(d) == 1 })
	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewNoClient {
		t.Errorf("GUI without the review UI: status %q, want no_client", dec.Status)
	}
}

// Announcing parks; announcing something else withdraws what is pending,
// exactly like the GUI leaving.
func TestPlanReviewWithdrawnOnUnannounce(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := reviewUI(t, d)
	defer gui.Close()

	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	waitPending(t, d, id)
	announce(t, gui, "session-notes")
	if dec := readDecision(t, c, 3*time.Second); dec.Status != wire.PlanReviewNoClient {
		t.Errorf("review UI went away: status %q, want no_client", dec.Status)
	}
	waitFor(t, 2*time.Second, func() bool { return reviewerCount(d) == 0 })
	// Announcing twice counts once.
	announce(t, gui, planReviewPluginID)
	announce(t, gui, planReviewPluginID)
	waitFor(t, 2*time.Second, func() bool { return reviewerCount(d) == 1 })
	time.Sleep(50 * time.Millisecond)
	if n := reviewerCount(d); n != 1 {
		t.Errorf("a repeated announcement counted %d times", n)
	}
	_ = gui.Close()
	waitFor(t, 2*time.Second, func() bool { return reviewerCount(d) == 0 })
}

// hivebar and plugin sockets show no UI: their SET_CLIENT_UI is read and
// dropped, with no error and the connection left open.
func TestPlanReviewAnnounceIgnoredFromHivebarAndPlugins(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	bar := pluginTestControl(t, d, "hivebar/0.1")
	plug, _ := pluginConn(t, d, "py", "hivegui/pretending")
	for name, c := range map[string]net.Conn{"hivebar": bar, "plugin": plug} {
		announce(t, c, planReviewPluginID)
		// Still served, and no ERROR came back first.
		if err := wire.WriteJSON(c, wire.FrameListSessions, struct{}{}); err != nil {
			t.Fatal(err)
		}
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			ft, payload, err := wire.ReadFrame(c)
			if err != nil {
				t.Fatalf("%s: read: %v", name, err)
			}
			if ft == wire.FrameError {
				t.Fatalf("%s: SET_CLIENT_UI answered with an error: %s", name, payload)
			}
			if ft == wire.FrameSessions {
				break
			}
		}
		if n := reviewerCount(d); n != 0 {
			t.Errorf("%s counted as a review UI: %d", name, n)
		}
	}
}

// Disabling the plugin switches review off for the next plan, live.
func TestPlanReviewDisabledWhenPluginDisabledMidSession(t *testing.T) {
	skipOnWindows(t)
	planReviewEnv(t)
	d := startTestDaemon(t)
	enableReview(t, d, "")
	id := bootstrapSessionID(t, d)
	gui := reviewUI(t, d)
	defer gui.Close()
	if _, err := d.plugins.SetEnabled(planReviewPluginID, false); err != nil {
		t.Fatal(err)
	}
	c := requestPlanReview(t, d, claudeReq(id))
	defer c.Close()
	if dec := readDecision(t, c, 2*time.Second); dec.Status != wire.PlanReviewDisabled {
		t.Errorf("plugin disabled: status %q, want disabled", dec.Status)
	}
}
