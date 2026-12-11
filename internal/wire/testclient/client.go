// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package testclient is a small async client over the binary hived
// wire protocol, intended for end-to-end tests that spawn the real
// hived binary as a subprocess.
//
// It is NOT a production client — it skips the niceties (build_id
// negotiation, reconnect, flow control) and is designed to make tests
// read like the GUI does: "open control conn, create session, attach,
// wait for marker in scrollback".
//
// Isolation contract: callers MUST set HIVE_SOCKET and HIVE_STATE_DIR
// to temp paths before dialing. RequireIsolation asserts both are
// present and point under a recognised temp prefix; production state
// is never touched.
package testclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lucascaro/hive/internal/wire"
)

// Client is a single connection to hived in one of the wire modes
// (control / attach / create). The reader goroutine demultiplexes
// frames into channels grouped by who consumes them:
//
//   - stream:   DATA + EVENT in one ordered channel. Splitting these
//     across two channels loses select-ordering, which matters for
//     the Begin → DATA → Done replay envelope.
//   - sessions / projects: control-mode broadcast channels.
//   - snaps:    one-shot frames (WELCOME, ERROR, SESSIONS, PROJECTS).
//
// Write and Await methods require a successful Handshake first; they
// panic on a client that has only been dialed.
type Client struct {
	conn net.Conn     // raw conn; owned by cli after Handshake
	cli  *wire.Client // shared protocol client; nil until Handshake

	stream     chan frameMsg
	sessions   chan wire.SessionEvent
	projects   chan wire.ProjectEvent
	ideas      chan wire.IdeaEvent
	plugins    chan wire.PluginEvent
	pluginMsgs chan wire.PluginMessage
	snaps      chan frameMsg
	errs       chan error

	closeOnce sync.Once
	closed    chan struct{}

	mu      sync.Mutex // guards nextReq and waiters
	nextReq int
	// waiters are the Requests in flight, by req_id. The read loop hands a
	// matching reply straight to its waiter, so concurrent Requests never
	// consume each other's replies and the shared snaps channel never
	// sees them.
	waiters map[int]chan frameMsg
}

// routeReply delivers a reply frame to the Request waiting on its req_id.
// It reports false for anything else, which then goes to snaps.
func (c *Client) routeReply(m frameMsg) bool {
	switch m.t {
	case wire.FrameAck, wire.FrameAcpAgents, wire.FrameTranscriptMatches, wire.FrameTranscriptLines,
		wire.FramePreparedWorktree, wire.FrameError:
	default:
		return false
	}
	var echo struct {
		ReqID int `json:"req_id"`
	}
	if json.Unmarshal(m.payload, &echo) != nil || echo.ReqID == 0 {
		return false
	}
	c.mu.Lock()
	ch, ok := c.waiters[echo.ReqID]
	c.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- m:
	default: // a second reply for the same id: keep the first
	}
	return true
}

type frameMsg struct {
	t       wire.FrameType
	payload []byte
}

// Dial opens a connection to the daemon's unix socket. Handshake is a
// separate call so the caller can fail fast on missing isolation env
// vars before opening sockets.
func Dial(ctx context.Context, sockPath string) (*Client, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("testclient: dial %s: %w", sockPath, err)
	}
	return &Client{
		conn:       conn,
		stream:     make(chan frameMsg, 256),
		sessions:   make(chan wire.SessionEvent, 32),
		projects:   make(chan wire.ProjectEvent, 32),
		ideas:      make(chan wire.IdeaEvent, 32),
		plugins:    make(chan wire.PluginEvent, 32),
		pluginMsgs: make(chan wire.PluginMessage, 64),
		snaps:      make(chan frameMsg, 256),
		errs:       make(chan error, 1),
		closed:     make(chan struct{}),
	}, nil
}

// Handshake sends HELLO and reads the WELCOME (or ERROR) reply via the
// shared wire.Client, then starts the demux reader goroutine.
func (c *Client) Handshake(hello wire.Hello) (wire.Welcome, error) {
	if hello.Client == "" {
		hello.Client = "testclient/0"
	}
	// wire.Handshake bounds the WELCOME wait itself, so a mute daemon
	// fails the test instead of hanging it.
	cli, err := wire.Handshake(c.conn, hello)
	if err != nil {
		return wire.Welcome{}, fmt.Errorf("testclient: %w", err)
	}
	c.cli = cli
	go c.readLoop()
	return cli.Welcome(), nil
}

// WriteStdin sends raw PTY bytes (an attach-mode DATA frame).
func (c *Client) WriteStdin(b []byte) error {
	return c.cli.WriteFrame(wire.FrameData, b)
}

// CreateSession sends a CREATE_SESSION control frame. Caller must be
// in control mode.
func (c *Client) CreateSession(spec wire.CreateSpec) error {
	return c.cli.WriteJSON(wire.FrameCreateSession, spec)
}

// ListSessions sends LIST_SESSIONS. Use AwaitSessionsSnapshot to
// consume the response.
func (c *Client) ListSessions() error {
	return c.cli.WriteJSON(wire.FrameListSessions, wire.ListSessionsReq{})
}

// KillSession sends KILL_SESSION.
func (c *Client) KillSession(req wire.KillSessionReq) error {
	return c.cli.WriteJSON(wire.FrameKillSession, req)
}

// UpdateSession sends UPDATE_SESSION.
func (c *Client) UpdateSession(req wire.UpdateSessionReq) error {
	return c.cli.WriteJSON(wire.FrameUpdateSession, req)
}

// RestoreSession sends RESTORE_SESSION. An empty id asks the daemon
// for the most recently closed session. Use AwaitSessionRestored to
// consume the degradation report, or AwaitControlError for a refusal.
func (c *Client) RestoreSession(req wire.RestoreSessionReq) error {
	return c.cli.WriteJSON(wire.FrameRestoreSession, req)
}

// ListClosedSessions sends LIST_CLOSED. Use AwaitClosed to consume
// the response.
func (c *Client) ListClosedSessions() error {
	return c.cli.WriteJSON(wire.FrameListClosed, wire.ListClosedReq{})
}

// AwaitClosed consumes the next CLOSED snapshot.
func (c *Client) AwaitClosed(timeout time.Duration) (wire.ClosedResp, error) {
	var resp wire.ClosedResp
	err := c.awaitSnapshot(wire.FrameClosed, "CLOSED", timeout, &resp)
	return resp, err
}

// AwaitSessionRestored consumes the next SESSION_RESTORED frame — the
// report of what a restore could not bring back.
func (c *Client) AwaitSessionRestored(timeout time.Duration) (wire.RestoredResp, error) {
	var resp wire.RestoredResp
	err := c.awaitSnapshot(wire.FrameSessionRestored, "SESSION_RESTORED", timeout, &resp)
	return resp, err
}

// ArchiveSession sends ARCHIVE_SESSION. Use AwaitArchived to consume
// the refreshed list, or AwaitControlError for a refusal.
func (c *Client) ArchiveSession(id string) error {
	return c.cli.WriteJSON(wire.FrameArchiveSession, wire.ArchiveSessionReq{SessionID: id})
}

// ArchiveSessionAck sends ARCHIVE_SESSION as a Request and returns its
// ACK{req_id, session_id}, which the daemon sends after the ARCHIVED
// refresh; a refusal is a *RequestError.
func (c *Client) ArchiveSessionAck(id string, timeout time.Duration) (wire.AckMsg, error) {
	return c.ArchiveSessionExpecting(id, "", nil, timeout)
}

// ArchiveSessionExpecting is ArchiveSessionAck with an expected kind and,
// when gen is not nil, kind generation: the daemon refuses with a
// kind_mismatch *RequestError when either differs.
func (c *Client) ArchiveSessionExpecting(id, kind string, gen *int, timeout time.Duration) (wire.AckMsg, error) {
	var out wire.AckMsg
	_, payload, err := c.Request(wire.FrameArchiveSession, wire.ArchiveSessionReq{SessionID: id, ExpectedKind: kind, ExpectedKindGen: gen}, timeout)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(payload, &out)
	return out, err
}

// ListArchivedSessions sends LIST_ARCHIVED. Use AwaitArchived to
// consume the response.
func (c *Client) ListArchivedSessions() error {
	return c.cli.WriteJSON(wire.FrameListArchived, wire.ListArchivedReq{})
}

// UnarchiveSession sends UNARCHIVE_SESSION. The id is required; use
// AwaitSessionRestored for the degradation report.
func (c *Client) UnarchiveSession(id string) error {
	return c.cli.WriteJSON(wire.FrameUnarchiveSession, wire.UnarchiveSessionReq{SessionID: id})
}

// DeleteArchivedSession sends DELETE_ARCHIVED.
func (c *Client) DeleteArchivedSession(req wire.DeleteArchivedReq) error {
	return c.cli.WriteJSON(wire.FrameDeleteArchived, req)
}

// AwaitArchived consumes the next ARCHIVED snapshot.
func (c *Client) AwaitArchived(timeout time.Duration) (wire.ArchivedResp, error) {
	var resp wire.ArchivedResp
	err := c.awaitSnapshot(wire.FrameArchived, "ARCHIVED", timeout, &resp)
	return resp, err
}

// awaitSnapshot drains the snapshot channel until the wanted frame
// type arrives and unmarshals it into out. Control mode interleaves
// several unsolicited snapshots (PROJECTS, SESSIONS, CLOSED), so
// every await has to skip past the ones it did not ask for.
func (c *Client) awaitSnapshot(want wire.FrameType, name string, timeout time.Duration, out any) error {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("testclient: timeout waiting for %s", name)
		}
		select {
		case msg := <-c.snaps:
			if msg.t != want {
				continue
			}
			return json.Unmarshal(msg.payload, out)
		case err := <-c.errs:
			return err
		case <-time.After(remaining):
			return fmt.Errorf("testclient: timeout waiting for %s", name)
		}
	}
}

// requestIDBase keeps Request's ids disjoint from the small req_ids a test
// picks itself on the typed senders (GetTranscriptLines and friends).
const requestIDBase = 1 << 30

// RequestError is the ERROR that answered a Request.
type RequestError struct{ Err wire.Error }

func (e *RequestError) Error() string { return e.Err.Code + ": " + e.Err.Message }

// Request sends a control frame with a fresh req_id and waits for its
// reply: an ACK, ACP_AGENTS, TRANSCRIPT_MATCHES, TRANSCRIPT_LINES or
// PREPARED_WORKTREE carrying that id (returned as its type and raw payload), or an ERROR
// carrying it (returned as a *RequestError). Broadcasts and other
// requests' replies are skipped, as the plugin SDK's request() does.
//
// Request is safe to call concurrently: the read loop hands each reply
// to the Request waiting on its req_id. Frames that are not replies to an
// outstanding Request still go to the snapshot channel the Await*
// helpers read, so they are not lost.
// payload must marshal to a JSON object.
func (c *Client) Request(ft wire.FrameType, payload any, timeout time.Duration) (wire.FrameType, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return 0, nil, fmt.Errorf("testclient: request payload must be an object: %w", err)
	}
	ch := make(chan frameMsg, 1)
	c.mu.Lock()
	if c.nextReq == 0 {
		c.nextReq = requestIDBase
	}
	c.nextReq++
	id := c.nextReq
	if c.waiters == nil {
		c.waiters = map[int]chan frameMsg{}
	}
	c.waiters[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiters, id)
		c.mu.Unlock()
	}()
	obj["req_id"] = id
	if err := c.cli.WriteJSON(ft, obj); err != nil {
		return 0, nil, err
	}
	select {
	case msg := <-ch:
		if msg.t == wire.FrameError {
			var e wire.Error
			_ = json.Unmarshal(msg.payload, &e)
			return msg.t, msg.payload, &RequestError{e}
		}
		return msg.t, msg.payload, nil
	case err := <-c.errs:
		return 0, nil, err
	case <-time.After(timeout):
		return 0, nil, fmt.Errorf("testclient: timeout waiting for the reply to %s (req_id %d)", ft, id)
	}
}

// --- Ideas ---

// AddIdea sends ADD_IDEA. An empty ProjectID asks the daemon to
// resolve one from SessionID's live entry.
func (c *Client) AddIdea(req wire.AddIdeaReq) error {
	return c.cli.WriteJSON(wire.FrameAddIdea, req)
}

// UpdateIdea sends UPDATE_IDEA.
func (c *Client) UpdateIdea(req wire.UpdateIdeaReq) error {
	return c.cli.WriteJSON(wire.FrameUpdateIdea, req)
}

// RemoveIdea sends REMOVE_IDEA.
func (c *Client) RemoveIdea(req wire.RemoveIdeaReq) error {
	return c.cli.WriteJSON(wire.FrameRemoveIdea, req)
}

// ResolvePrompt sends RESOLVE_PROMPT, settling a session's pending
// opening prompt: paste=true places it in the agent's input box
// unsubmitted, paste=false discards it. Either way the offer is gone.
func (c *Client) ResolvePrompt(req wire.ResolvePromptReq) error {
	return c.cli.WriteJSON(wire.FrameResolvePrompt, req)
}

// ResolveWorktreeChoice sends RESOLVE_WORKTREE_CHOICE, answering a
// session parked on a worktree-setup failure. Resolving a session that
// is not parked is a no-op, so a test may send this freely.
func (c *Client) ResolveWorktreeChoice(req wire.ResolveWorktreeChoiceReq) error {
	return c.cli.WriteJSON(wire.FrameResolveWorktreeChoice, req)
}

// GetPlanReview asks for the plan text of a session's pending review.
// The answer is PLAN_REVIEW, or an ERROR with ErrCodePlanReviewStale.
func (c *Client) GetPlanReview(sessionID, reviewID string) error {
	return c.cli.WriteJSON(wire.FrameGetPlanReview, wire.GetPlanReviewReq{SessionID: sessionID, ReviewID: reviewID})
}

// ResolvePlanReview sends RESOLVE_PLAN_REVIEW: the user's approve or
// deny. A stale review id is a silent no-op.
func (c *Client) ResolvePlanReview(req wire.ResolvePlanReviewReq) error {
	return c.cli.WriteJSON(wire.FrameResolvePlanReview, req)
}

// ListIdeas sends LIST_IDEAS. Use AwaitIdeas to consume the response.
func (c *Client) ListIdeas(projectID string) error {
	return c.cli.WriteJSON(wire.FrameListIdeas, wire.ListIdeasReq{ProjectID: projectID})
}

// GetAcpTranscript asks for an ACP session's whole transcript.
func (c *Client) GetAcpTranscript(sessionID string) error {
	return c.cli.WriteJSON(wire.FrameGetAcpTranscript, wire.GetAcpTranscriptReq{SessionID: sessionID})
}

// PromptAcp sends one user turn to an ACP session.
func (c *Client) PromptAcp(sessionID, text string) error {
	return c.cli.WriteJSON(wire.FramePromptAcp, wire.PromptAcpReq{SessionID: sessionID, Text: text})
}

// AnswerPermission answers an ACP session's pending permission request.
func (c *Client) AnswerPermission(req wire.AnswerPermissionReq) error {
	return c.cli.WriteJSON(wire.FrameAnswerPermission, req)
}

// SetSessionKind takes an ACP session over in a terminal or hands it back.
func (c *Client) SetSessionKind(sessionID, kind string) error {
	return c.cli.WriteJSON(wire.FrameSetSessionKind, wire.SetSessionKindReq{SessionID: sessionID, Kind: kind})
}

// SendToSession hands a session a note (spec 338). Use AwaitSent to
// consume the answer.
func (c *Client) SendToSession(sessionID, text string, queue bool) error {
	return c.cli.WriteJSON(wire.FrameSendToSession, wire.SendToSessionReq{SessionID: sessionID, Text: text, Queue: queue})
}

// AwaitSent consumes frames until the SENT reply to a SEND_TO_SESSION
// arrives, or an ERROR does (returned as the error).
func (c *Client) AwaitSent(timeout time.Duration) (wire.SentResp, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.SentResp{}, errors.New("testclient: timeout waiting for SENT")
		}
		select {
		case msg := <-c.snaps:
			switch msg.t {
			case wire.FrameSent:
				var resp wire.SentResp
				if err := json.Unmarshal(msg.payload, &resp); err != nil {
					return wire.SentResp{}, err
				}
				return resp, nil
			case wire.FrameError:
				var e wire.Error
				_ = json.Unmarshal(msg.payload, &e)
				return wire.SentResp{}, fmt.Errorf("testclient: daemon refused: %s: %s", e.Code, e.Message)
			}
		case err := <-c.errs:
			return wire.SentResp{}, err
		case <-time.After(remaining):
			return wire.SentResp{}, errors.New("testclient: timeout waiting for SENT")
		}
	}
}

// SetFocusedSession reports a session as the one the user is looking
// at (spec 553).
func (c *Client) SetFocusedSession(sessionID string) error {
	return c.cli.WriteJSON(wire.FrameSetFocusedSession, wire.SetFocusedSessionReq{SessionID: sessionID})
}

// SetDictation changes the capture-HUD settings req names (spec 573).
// Every control client then receives DICTATION; use AwaitDictation.
func (c *Client) SetDictation(req wire.SetDictationReq) error {
	return c.cli.WriteJSON(wire.FrameSetDictation, req)
}

// AwaitDictation consumes frames until a DICTATION arrives.
func (c *Client) AwaitDictation(timeout time.Duration) (wire.Dictation, error) {
	var d wire.Dictation
	err := c.awaitSnapshot(wire.FrameDictation, "DICTATION", timeout, &d)
	return d, err
}

// GetPins asks for one session's pin headers (spec 566), answered as
// one or more PINS pages.
func (c *Client) GetPins(sessionID string) error {
	return c.cli.WriteJSON(wire.FrameGetPins, wire.GetPinsReq{SessionID: sessionID})
}

// GetPinBody asks for one pin's body.
func (c *Client) GetPinBody(sessionID, pinID string) error {
	return c.cli.WriteJSON(wire.FrameGetPinBody, wire.GetPinBodyReq{SessionID: sessionID, ID: pinID})
}

// Unpin removes one pin.
func (c *Client) Unpin(sessionID, pinID string) error {
	return c.cli.WriteJSON(wire.FrameUnpin, wire.UnpinReq{SessionID: sessionID, ID: pinID})
}

// UnpinAll removes every pin in a session.
func (c *Client) UnpinAll(sessionID string) error {
	return c.cli.WriteJSON(wire.FrameUnpinAll, wire.UnpinAllReq{SessionID: sessionID})
}

// GetActivity asks for one session's stored tool ring and plan.
func (c *Client) GetActivity(sessionID string) error {
	return c.cli.WriteJSON(wire.FrameGetActivity, wire.GetActivityReq{SessionID: sessionID})
}

// SearchTranscript asks the daemon to search a session's agent
// transcript. Use AwaitTranscriptMatches to consume the response.
func (c *Client) SearchTranscript(sessionID, query string, maxMatches int) error {
	return c.cli.WriteJSON(wire.FrameSearchTranscript, wire.SearchTranscriptReq{
		SessionID: sessionID, Query: query, MaxMatches: maxMatches,
	})
}

// GetTranscriptLines asks for a window of transcript lines centered on
// center. Use AwaitTranscriptLines to consume the response.
func (c *Client) GetTranscriptLines(sessionID string, reqID, center, count int) error {
	return c.cli.WriteJSON(wire.FrameGetTranscriptLines, wire.GetTranscriptLinesReq{
		SessionID: sessionID, ReqID: reqID, Center: center, Count: count,
	})
}

// AwaitTranscriptMatches consumes the next TRANSCRIPT_MATCHES response.
func (c *Client) AwaitTranscriptMatches(timeout time.Duration) (wire.TranscriptMatchesMsg, error) {
	var resp wire.TranscriptMatchesMsg
	err := c.awaitSnapshot(wire.FrameTranscriptMatches, "TRANSCRIPT_MATCHES", timeout, &resp)
	return resp, err
}

// AwaitTranscriptLines consumes the next TRANSCRIPT_LINES response.
func (c *Client) AwaitTranscriptLines(timeout time.Duration) (wire.TranscriptLinesMsg, error) {
	var resp wire.TranscriptLinesMsg
	err := c.awaitSnapshot(wire.FrameTranscriptLines, "TRANSCRIPT_LINES", timeout, &resp)
	return resp, err
}

// AwaitIdeas consumes the next IDEAS snapshot.
func (c *Client) AwaitIdeas(timeout time.Duration) (wire.IdeasResp, error) {
	var resp wire.IdeasResp
	err := c.awaitSnapshot(wire.FrameIdeas, "IDEAS", timeout, &resp)
	return resp, err
}

// AwaitIdeaEvent consumes the next IDEA_EVENT of the wanted kind. An
// empty kind matches the first event of any kind.
func (c *Client) AwaitIdeaEvent(kind string, timeout time.Duration) (wire.IdeaEvent, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.IdeaEvent{}, errors.New("testclient: timeout waiting for IDEA_EVENT")
		}
		select {
		case ev := <-c.ideas:
			if kind != "" && ev.Kind != kind {
				continue
			}
			return ev, nil
		case err := <-c.errs:
			return wire.IdeaEvent{}, err
		case <-time.After(remaining):
			return wire.IdeaEvent{}, errors.New("testclient: timeout waiting for IDEA_EVENT")
		}
	}
}

// --- Plugins ---

// ListPlugins sends LIST_PLUGINS. Use AwaitPlugins to consume the reply.
func (c *Client) ListPlugins() error {
	return c.cli.WriteJSON(wire.FrameListPlugins, struct{}{})
}

// InstallPlugin sends INSTALL_PLUGIN. The result arrives as a
// PLUGIN_EVENT (added) carrying nonce, or an ERROR carrying it.
func (c *Client) InstallPlugin(source, nonce string) error {
	return c.cli.WriteJSON(wire.FrameInstallPlugin, wire.InstallPluginReq{Source: source, Nonce: nonce})
}

// SetPluginEnabled sends SET_PLUGIN_ENABLED.
func (c *Client) SetPluginEnabled(id string, enabled bool) error {
	return c.cli.WriteJSON(wire.FrameSetPluginEnabled, wire.SetPluginEnabledReq{ID: id, Enabled: enabled})
}

// SetPluginConfig sends SET_PLUGIN_CONFIG.
func (c *Client) SetPluginConfig(id string, config json.RawMessage) error {
	return c.cli.WriteJSON(wire.FrameSetPluginConfig, wire.SetPluginConfigReq{ID: id, Config: config})
}

// SetClientUI sends SET_CLIENT_UI: the plugin UIs this client runs.
func (c *Client) SetClientUI(ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	return c.cli.WriteJSON(wire.FrameSetClientUI, wire.SetClientUIReq{PluginUIs: ids})
}

// RemovePlugin sends REMOVE_PLUGIN.
func (c *Client) RemovePlugin(id string) error {
	return c.cli.WriteJSON(wire.FrameRemovePlugin, wire.RemovePluginReq{ID: id})
}

// AwaitPlugins consumes the next PLUGINS snapshot.
func (c *Client) AwaitPlugins(timeout time.Duration) (wire.PluginsResp, error) {
	var resp wire.PluginsResp
	err := c.awaitSnapshot(wire.FramePlugins, "PLUGINS", timeout, &resp)
	return resp, err
}

// AwaitPluginEvent consumes PLUGIN_EVENTs until pred matches.
func (c *Client) AwaitPluginEvent(pred func(wire.PluginEvent) bool, timeout time.Duration) (wire.PluginEvent, error) {
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-c.plugins:
			if pred(ev) {
				return ev, nil
			}
		case err := <-c.errs:
			return wire.PluginEvent{}, err
		case <-deadline:
			return wire.PluginEvent{}, errors.New("testclient: timeout waiting for PLUGIN_EVENT")
		}
	}
}

// SendPluginMessage sends PLUGIN_MESSAGE. From a UI client pluginID
// names the target plugin; a plugin's is overwritten by the daemon.
// data must be valid JSON (or empty).
func (c *Client) SendPluginMessage(pluginID, topic string, data json.RawMessage) error {
	return c.cli.WriteJSON(wire.FramePluginMessage, wire.PluginMessage{PluginID: pluginID, Topic: topic, Data: data})
}

// AwaitPluginMessage returns the next PLUGIN_MESSAGE the daemon relayed.
func (c *Client) AwaitPluginMessage(timeout time.Duration) (wire.PluginMessage, error) {
	select {
	case m := <-c.pluginMsgs:
		return m, nil
	case err := <-c.errs:
		return wire.PluginMessage{}, err
	case <-time.After(timeout):
		return wire.PluginMessage{}, errors.New("testclient: timeout waiting for PLUGIN_MESSAGE")
	}
}

// PrepareWorktree sends PREPARE_WORKTREE as a Request and returns the
// PREPARED_WORKTREE; a refusal is a *RequestError.
func (c *Client) PrepareWorktree(req wire.PrepareWorktreeReq, timeout time.Duration) (wire.PreparedWorktreeMsg, error) {
	var out wire.PreparedWorktreeMsg
	_, payload, err := c.Request(wire.FramePrepareWorktree, req, timeout)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(payload, &out)
	return out, err
}

// CommitWorktree sends COMMIT_WORKTREE as a Request and returns its ACK.
func (c *Client) CommitWorktree(req wire.CommitWorktreeReq, timeout time.Duration) (wire.AckMsg, error) {
	var out wire.AckMsg
	_, payload, err := c.Request(wire.FrameCommitWorktree, req, timeout)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(payload, &out)
	return out, err
}

// ListWorktrees sends LIST_WORKTREES. Use AwaitWorktrees to consume
// the response.
func (c *Client) ListWorktrees(projectID string) error {
	return c.cli.WriteJSON(wire.FrameListWorktrees, wire.ListWorktreesReq{ProjectID: projectID})
}

// RemoveWorktree sends REMOVE_WORKTREE. On success the daemon replies
// with a fresh WORKTREES frame; on refusal, with an ERROR carrying
// one of the worktree_* codes.
func (c *Client) RemoveWorktree(req wire.RemoveWorktreeReq) error {
	return c.cli.WriteJSON(wire.FrameRemoveWorktree, req)
}

// RemoveWorktreeAck sends REMOVE_WORKTREE as a Request (req.ReqID is
// overwritten) and returns its ACK, which follows the WORKTREES
// inventory; a refusal is a *RequestError carrying the worktree_* code.
func (c *Client) RemoveWorktreeAck(req wire.RemoveWorktreeReq, timeout time.Duration) (wire.AckMsg, error) {
	var out wire.AckMsg
	_, payload, err := c.Request(wire.FrameRemoveWorktree, req, timeout)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(payload, &out)
	return out, err
}

// CreateWorktree sends CREATE_WORKTREE.
func (c *Client) CreateWorktree(req wire.CreateWorktreeReq) error {
	return c.cli.WriteJSON(wire.FrameCreateWorktree, req)
}

// DeleteBranch sends DELETE_BRANCH.
func (c *Client) DeleteBranch(req wire.DeleteBranchReq) error {
	return c.cli.WriteJSON(wire.FrameDeleteBranch, req)
}

// RenameWorktree sends RENAME_WORKTREE.
func (c *Client) RenameWorktree(req wire.RenameWorktreeReq) error {
	return c.cli.WriteJSON(wire.FrameRenameWorktree, req)
}

// SetWorktreeLabel sends SET_WORKTREE_LABEL. There is no reply frame:
// the label lands as a PROJECT_EVENT on every control connection.
func (c *Client) SetWorktreeLabel(req wire.SetWorktreeLabelReq) error {
	return c.cli.WriteJSON(wire.FrameSetWorktreeLabel, req)
}

// TrustWorktree sends TRUST_WORKTREE. There is no reply frame: the
// result is the PROJECT_EVENT(updated) that follows.
func (c *Client) TrustWorktree(req wire.TrustWorktreeReq) error {
	return c.cli.WriteJSON(wire.FrameTrustWorktree, req)
}

// AwaitWorktrees consumes frames until a WORKTREES snapshot arrives.
// An ERROR frame is returned as an error carrying its code, so a
// refusal surfaces as a failed assertion rather than a timeout.
func (c *Client) AwaitWorktrees(timeout time.Duration) (wire.WorktreesResp, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.WorktreesResp{}, errors.New("testclient: timeout waiting for WORKTREES")
		}
		select {
		case msg := <-c.snaps:
			switch msg.t {
			case wire.FrameWorktrees:
				var resp wire.WorktreesResp
				if err := json.Unmarshal(msg.payload, &resp); err != nil {
					return wire.WorktreesResp{}, err
				}
				return resp, nil
			case wire.FrameError:
				var e wire.Error
				_ = json.Unmarshal(msg.payload, &e)
				return wire.WorktreesResp{}, fmt.Errorf("testclient: daemon refused: %s: %s", e.Code, e.Message)
			}
			// Anything else (PROJECTS / SESSIONS snapshots) is drained.
		case err := <-c.errs:
			return wire.WorktreesResp{}, err
		case <-time.After(remaining):
			return wire.WorktreesResp{}, errors.New("testclient: timeout waiting for WORKTREES")
		}
	}
}

// AwaitControlError consumes frames until an ERROR arrives, returning
// it. Used to assert the worktree refusal codes.
func (c *Client) AwaitControlError(timeout time.Duration) (wire.Error, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.Error{}, errors.New("testclient: timeout waiting for ERROR")
		}
		select {
		case msg := <-c.snaps:
			if msg.t != wire.FrameError {
				continue
			}
			var e wire.Error
			if err := json.Unmarshal(msg.payload, &e); err != nil {
				return wire.Error{}, err
			}
			return e, nil
		case err := <-c.errs:
			return wire.Error{}, err
		case <-time.After(remaining):
			return wire.Error{}, errors.New("testclient: timeout waiting for ERROR")
		}
	}
}

// WaitForData reads from the stream until the accumulated DATA bytes
// contain needle, or timeout. Returns the full accumulator on hit so
// callers can assert on more than just the needle.
//
// Replay envelope events (Begin/Done) are silently absorbed so callers
// don't need to interleave reads. session_exit and other unexpected
// events are surfaced as errors to prevent hangs.
func (c *Client) WaitForData(needle []byte, timeout time.Duration) ([]byte, error) {
	var buf bytes.Buffer
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return buf.Bytes(), fmt.Errorf("testclient: timeout waiting for %q (got %d bytes)", needle, buf.Len())
		}
		select {
		case msg := <-c.stream:
			switch msg.t {
			case wire.FrameData:
				buf.Write(msg.payload)
				if bytes.Contains(buf.Bytes(), needle) {
					return buf.Bytes(), nil
				}
			case wire.FrameEvent:
				var ev wire.Event
				_ = json.Unmarshal(msg.payload, &ev)
				if ev.Kind == wire.EventScrollbackReplayBegin || ev.Kind == wire.EventScrollbackReplayDone {
					continue
				}
				return buf.Bytes(), fmt.Errorf("testclient: unexpected event %q while waiting for %q", ev.Kind, needle)
			}
		case err := <-c.errs:
			return buf.Bytes(), err
		case <-time.After(remaining):
			return buf.Bytes(), fmt.Errorf("testclient: timeout waiting for %q (got %d bytes)", needle, buf.Len())
		}
	}
}

// AwaitReplayBoundary consumes stream frames until the next
// EventScrollbackReplayDone, returning the bytes received between
// the most recent Begin and the Done. DATA + EVENT share one channel
// to preserve wire order — the Done event would otherwise be picked
// before pending DATA via select, returning empty replays.
func (c *Client) AwaitReplayBoundary(timeout time.Duration) ([]byte, error) {
	var buf bytes.Buffer
	deadline := time.Now().Add(timeout)
	sawBegin := false
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return buf.Bytes(), errors.New("testclient: timeout waiting for replay done")
		}
		select {
		case msg := <-c.stream:
			switch msg.t {
			case wire.FrameData:
				if sawBegin {
					buf.Write(msg.payload)
				}
			case wire.FrameEvent:
				var ev wire.Event
				_ = json.Unmarshal(msg.payload, &ev)
				switch ev.Kind {
				case wire.EventScrollbackReplayBegin:
					sawBegin = true
					buf.Reset()
				case wire.EventScrollbackReplayDone:
					if !sawBegin {
						return buf.Bytes(), errors.New("testclient: Done without Begin")
					}
					return buf.Bytes(), nil
				default:
					// Surface unexpected events (e.g. session_exit) so
					// the caller sees the real failure cause instead
					// of waiting until timeout.
					return buf.Bytes(), fmt.Errorf("testclient: unexpected event %q while waiting for replay done", ev.Kind)
				}
			}
		case err := <-c.errs:
			return buf.Bytes(), err
		case <-time.After(remaining):
			return buf.Bytes(), errors.New("testclient: timeout waiting for replay done")
		}
	}
}

// AwaitSessionEvent reads SESSION_EVENTs until one matches kind (or
// kind == "" matches any), or timeout. The matched event is returned.
//
// Note that SESSION_EVENT(added) fires before the session's PTY
// exists — it means "the entry is registered", not "you may attach".
// Callers that go on to attach want AwaitSessionReady instead.
func (c *Client) AwaitSessionEvent(kind string, timeout time.Duration) (wire.SessionEvent, error) {
	return c.AwaitSessionEventFunc(func(ev wire.SessionEvent) bool {
		return kind == "" || ev.Kind == kind
	}, timeout, fmt.Sprintf("SESSION_EVENT(%s)", kind))
}

// AwaitSessionEventFunc reads SESSION_EVENTs until pred matches, or
// timeout. want names what is being waited for, for the timeout error.
func (c *Client) AwaitSessionEventFunc(pred func(wire.SessionEvent) bool, timeout time.Duration, want string) (wire.SessionEvent, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.SessionEvent{}, fmt.Errorf("testclient: timeout waiting for %s", want)
		}
		select {
		case ev := <-c.sessions:
			if pred(ev) {
				return ev, nil
			}
		case err := <-c.errs:
			return wire.SessionEvent{}, err
		case <-time.After(remaining):
			return wire.SessionEvent{}, fmt.Errorf("testclient: timeout waiting for %s", want)
		}
	}
}

// AwaitSessionReady waits for a session to become attachable: alive
// with a live PTY and back in wire.PhaseReady. This is the event to
// wait on before dialing an attach connection — `added` arrives while
// the worktree and shell are still being created, and attaching then
// is answered with wire.ErrCodeSessionStarting.
func (c *Client) AwaitSessionReady(timeout time.Duration) (wire.SessionEvent, error) {
	return c.AwaitSessionEventFunc(func(ev wire.SessionEvent) bool {
		return ev.Kind != wire.SessionEventRemoved &&
			ev.Session.Alive && ev.Session.Phase == wire.PhaseReady
	}, timeout, "SESSION_EVENT(ready)")
}

// AwaitSessionsSnapshot consumes the next SESSIONS frame.
func (c *Client) AwaitSessionsSnapshot(timeout time.Duration) (wire.SessionsResp, error) {
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return wire.SessionsResp{}, errors.New("testclient: timeout waiting for SESSIONS")
		}
		select {
		case msg := <-c.snaps:
			if msg.t != wire.FrameSessions {
				// Drain — control-mode also emits the initial PROJECTS
				// snapshot. Keep going until we see SESSIONS.
				continue
			}
			var resp wire.SessionsResp
			if err := json.Unmarshal(msg.payload, &resp); err != nil {
				return wire.SessionsResp{}, err
			}
			return resp, nil
		case err := <-c.errs:
			return wire.SessionsResp{}, err
		case <-time.After(remaining):
			return wire.SessionsResp{}, errors.New("testclient: timeout waiting for SESSIONS")
		}
	}
}

// DrainInitialSnapshots consumes the unsolicited PROJECTS + SESSIONS
// pair the daemon emits to every control connection after Handshake.
func (c *Client) DrainInitialSnapshots(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	got := 0
	for got < 2 {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("testclient: timeout draining initial snapshots")
		}
		select {
		case msg := <-c.snaps:
			if msg.t == wire.FrameProjects || msg.t == wire.FrameSessions {
				got++
			}
		case err := <-c.errs:
			return err
		case <-time.After(remaining):
			return errors.New("testclient: timeout draining initial snapshots")
		}
	}
	return nil
}

// Close shuts down the reader goroutine and closes the connection.
// Safe to call multiple times.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.closed)
		err = c.conn.Close()
	})
	return err
}

func (c *Client) readLoop() {
	for {
		select {
		case <-c.closed:
			return
		default:
		}
		ft, payload, err := c.cli.ReadFrame()
		if err != nil {
			// When Close was called explicitly, drop the error — it
			// is just the read-side seeing our own conn.Close. In any
			// other case surface the error (including io.EOF /
			// net.ErrClosed) so callers in Handshake / WaitForData
			// fail fast with the real cause (daemon crashed, refused,
			// etc.) instead of waiting until timeout.
			select {
			case <-c.closed:
				return
			default:
			}
			select {
			case c.errs <- err:
			default:
			}
			return
		}
		switch ft {
		case wire.FrameData, wire.FrameEvent:
			c.sendStream(frameMsg{t: ft, payload: payload})
		case wire.FrameSessionEvent:
			var ev wire.SessionEvent
			if err := json.Unmarshal(payload, &ev); err == nil {
				c.sendSessionEvent(ev)
			}
		case wire.FrameProjectEvent:
			var ev wire.ProjectEvent
			if err := json.Unmarshal(payload, &ev); err == nil {
				c.sendProjectEvent(ev)
			}
		case wire.FrameIdeaEvent:
			var ev wire.IdeaEvent
			if err := json.Unmarshal(payload, &ev); err == nil {
				c.sendIdeaEvent(ev)
			}
		case wire.FramePluginEvent:
			var ev wire.PluginEvent
			if err := json.Unmarshal(payload, &ev); err == nil {
				select {
				case c.plugins <- ev:
				case <-c.closed:
				}
			}
		case wire.FramePluginMessage:
			var m wire.PluginMessage
			if err := json.Unmarshal(payload, &m); err == nil {
				// Never block the read loop: a test that ignores plugin
				// messages must not stall the replies behind them. Drops
				// the oldest when full.
				for sent := false; !sent; {
					select {
					case c.pluginMsgs <- m:
						sent = true
					case <-c.closed:
						sent = true
					default:
						select {
						case <-c.pluginMsgs:
						default:
						}
					}
				}
			}
		default:
			m := frameMsg{t: ft, payload: payload}
			if c.routeReply(m) {
				continue
			}
			c.sendSnapshot(m)
		}
	}
}

// Buffered-channel sends with closed-check; never block forever.
func (c *Client) sendStream(m frameMsg) {
	select {
	case c.stream <- m:
	case <-c.closed:
	}
}
func (c *Client) sendSessionEvent(v wire.SessionEvent) {
	select {
	case c.sessions <- v:
	case <-c.closed:
	}
}
func (c *Client) sendProjectEvent(v wire.ProjectEvent) {
	select {
	case c.projects <- v:
	case <-c.closed:
	}
}
func (c *Client) sendIdeaEvent(v wire.IdeaEvent) {
	select {
	case c.ideas <- v:
	case <-c.closed:
	}
}

// sendSnapshot never blocks the read loop: a Request does not drain snaps, so
// blocking here would keep a reply queued behind unrelated frames from ever
// being read. When full, the oldest frame is dropped.
func (c *Client) sendSnapshot(m frameMsg) {
	for {
		select {
		case c.snaps <- m:
			return
		case <-c.closed:
			return
		default:
		}
		select {
		case <-c.snaps:
		default:
		}
	}
}

// --- Isolation guard ---

// RequireIsolation asserts the caller's environment is safe for
// running an e2e test against a fresh daemon. Specifically: HIVE_SOCKET
// and HIVE_STATE_DIR must both be set and point under a known-temp
// prefix (os.TempDir or /tmp). Tests must call this before spawning a
// daemon — it is the last line of defence against an e2e run touching
// the user's real hive state.
func RequireIsolation() error {
	sock := os.Getenv("HIVE_SOCKET")
	state := os.Getenv("HIVE_STATE_DIR")
	if sock == "" {
		return errors.New("testclient: HIVE_SOCKET is unset; refusing to run (isolation contract)")
	}
	if state == "" {
		return errors.New("testclient: HIVE_STATE_DIR is unset; refusing to run (isolation contract)")
	}
	tmpPrefixes := []string{os.TempDir(), "/tmp", "/private/tmp", "/var/folders"}
	if !hasAnyPrefix(sock, tmpPrefixes) {
		return fmt.Errorf("testclient: HIVE_SOCKET=%q is outside temp; refusing to run", sock)
	}
	if !hasAnyPrefix(state, tmpPrefixes) {
		return fmt.Errorf("testclient: HIVE_STATE_DIR=%q is outside temp; refusing to run", state)
	}
	return nil
}

// hasAnyPrefix returns true when `s` lives at or under any of the
// given path prefixes. Paths are normalised via resolvePath on both
// sides — that means lexical `..` segments are collapsed, the path is
// made absolute, and symlinks are followed where possible. Without
// the symlink hop, `HIVE_STATE_DIR=/tmp/escape` pointing at a symlink
// to /Users/... would slip through the prefix gate.
func hasAnyPrefix(s string, prefixes []string) bool {
	s = resolvePath(s)
	for _, p := range prefixes {
		if p == "" {
			continue
		}
		p = resolvePath(p)
		if s == p {
			return true
		}
		if strings.HasPrefix(s, p+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

// resolvePath returns an absolute, lexically-cleaned path with
// symlinks resolved where the filesystem allows. EvalSymlinks needs
// the path to exist; isolation paths (sockets, not-yet-created state
// dirs) often have a non-existent leaf or even non-existent ancestors,
// so we walk up to the longest existing prefix, EvalSymlinks that, and
// re-join the remainder. Without this, on macOS /tmp and /var both
// resolve through /private, so a sock built from os.TempDir() would
// stay /var/folders/... while the prefix entry resolves to
// /private/var/folders/... — and the HasPrefix gate would falsely
// reject the input.
func resolvePath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	parts := strings.Split(p, string(os.PathSeparator))
	for i := len(parts); i > 0; i-- {
		prefix := strings.Join(parts[:i], string(os.PathSeparator))
		if prefix == "" {
			prefix = string(os.PathSeparator)
		}
		resolved, err := filepath.EvalSymlinks(prefix)
		if err != nil {
			continue
		}
		if i == len(parts) {
			return resolved
		}
		return filepath.Join(append([]string{resolved}, parts[i:]...)...)
	}
	return p
}
