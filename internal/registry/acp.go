// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lucascaro/hive/internal/acp"
	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/agentstate"
	"github.com/lucascaro/hive/internal/wire"
)

// ACP sessions (spec 496). An ACP entry runs its agent through an ACP
// adapter the daemon talks JSON-RPC to over stdio, instead of in a PTY.
// It shares everything else with a terminal session — the entry, its
// persistence, worktree, phase and state machine — and differs only in
// what is alive: e.acp, never e.sess.

var (
	// ErrNotACP is returned by an ACP operation on a terminal session.
	ErrNotACP = errors.New("registry: session is not an ACP session")
	// ErrACPBusy is returned by PromptACP while a turn is running. ACP
	// allows one prompt in flight per session; rejecting rather than
	// queueing keeps every result and origin on the turn that caused it.
	ErrACPBusy = errors.New("registry: the agent is still working on the last prompt")
	// ErrPermissionStale is returned by AnswerPermission for a request
	// that is no longer pending, or an option it did not offer.
	ErrPermissionStale = errors.New("registry: that permission request is no longer pending")
	// ErrBadKind is returned by Create for a kind it cannot honour.
	ErrBadKind = errors.New("registry: invalid session kind")
	// ErrACPRefused is returned when the user's settings forbid an ACP
	// session of the agent (agent.Def.ACPRefusal).
	ErrACPRefused = errors.New("registry: ACP is off for this agent")
	// ErrACPModeAboveCeiling is returned by Create for a CreateSpec.ACPMode
	// above the user's ceiling for the agent. Refused, never lowered.
	ErrACPModeAboveCeiling = errors.New("registry: ACP mode is above your ceiling for this agent")
	// ErrSubmitRejected is returned by SubmitResult for a wrong nonce, a
	// session with no running turn to attach to, or a malformed result.
	ErrSubmitRejected = errors.New("registry: result rejected")
	// ErrTakeoverRefused is returned by SetKind when the conversation
	// cannot be opened in the other kind without risking a fresh one.
	ErrTakeoverRefused = errors.New("registry: cannot switch this session")
	// ErrACPWriterLocked is returned by a hand-back that found the
	// conversation still held by another writer — Codex's detached
	// `codex app-server` (F2). The session is reverted to a terminal.
	ErrACPWriterLocked = errors.New("registry: the conversation is still open in another process")
)

// acpStartTimeout bounds initialize plus session/new or session/load.
// Generous because the first `npx -y <adapter>` downloads the package.
var acpStartTimeout = 2 * time.Minute

// beforePromptSendForTest runs on the turn goroutine just before
// session/prompt is written, so a test can make a cancel race it.
var beforePromptSendForTest func()

// acpCommand returns the adapter argv and its complete environment for
// def. The seam tests use to run the fake agent; the default reads the
// login-shell PATH, which must never run under r.mu.
var acpCommand = func(def agent.Def) (argv, env []string) {
	return def.ACP().Argv, acp.AdapterEnv(os.Environ(), agent.ACPEnvPATH())
}

// acpSession is the live half of an ACP entry. Guarded by r.mu.
type acpSession struct {
	agent *acp.Agent
	spec  *agent.ACPSpec
	// untrusted: the folder's agent config is held back for this start
	// (Claude's settingSources, Pi's --no-approve shim).
	untrusted bool
	// mode is the mode set after session/new and session/load, and the
	// one an unrequested escalation is reset to; ceiling is the rank of
	// the user's ceiling, which a mode switch may reach on its own.
	mode    string
	ceiling int
	// userMode is the mode the user just chose on a permission card:
	// the ModeOptions entry of the option they picked (Claude's exit-plan
	// card), cleared by the next switch, tool call, prompt or turn end.
	// A switch above the ceiling to exactly that mode is the user's own
	// choice and stands; any other is reset to mode.
	userMode string
	// resets counts the escalations this process was reset from. The
	// decision is made on the ACP reader goroutine, in update order, so
	// it is settled before the turn that caused it ends.
	resets int
	// nonce authenticates SUBMIT_RESULT from this process's submit
	// server; server is that server's name, which every structured
	// identity of its tool embeds (acp.SubmitIdentities). New per start.
	nonce, server string
	// tools is each live tool_call update by ToolCallID, for the
	// permission request that may follow it. Cleared every prompt.
	tools map[string]acp.Update
	// replaying is true while session/load replays history: those
	// updates rebuild the transcript but are past turns, not state.
	replaying bool
	// ready is set once the conversation is open (session/new or
	// session/load returned); no prompt is sent before it.
	ready bool
	// busy is true while a session/prompt is in flight.
	busy bool
	// perm is the permission request the agent is blocked on, or nil.
	perm   *acpPending
	nextRq int
	// promptSent is closed once the running turn's session/prompt has
	// been written (or could not be). A cancel waits on it, so the
	// session/cancel it sends can never overtake the prompt it is for.
	promptSent chan struct{}
	// turnMu is held by a cancel from "is this turn still the one" until
	// session/cancel is written, and by the turn goroutine before it frees
	// the session (busy = false): the next prompt cannot start until a
	// cancel aimed at this turn has been written. Lock order: turnMu, then
	// r.mu. Nothing holding r.mu may take it.
	turnMu sync.Mutex
}

// acpResult is the typed result of the latest prompt; see the result
// fields of wire.AcpTranscriptMsg.
type acpResult struct {
	// epoch is the transcript epoch promptID belongs to: item ids
	// restart with each adapter process.
	epoch    int
	promptID int
	status   string
	value    json.RawMessage
	// stopReason is how the prompt ended ("" while it runs); usage is
	// the latest usage_update seen during it.
	stopReason string
	usage      json.RawMessage
}

// maxACPToolRefs bounds acpSession.tools within one turn.
const maxACPToolRefs = 512

// acpSetModeTimeout bounds a set_mode that resets an escalation.
var acpSetModeTimeout = 30 * time.Second

type acpPending struct {
	info   wire.AcpPermission
	answer chan any // buffered 1; written once, under r.mu
	// answered is set by the one answer that counts; any later one (a
	// second window, a double click) is refused as stale. Under r.mu.
	answered bool
}

// acpKind normalises CreateSpec.Kind for storage: "" for a terminal
// session (so its session.json is unchanged), wire.KindACP otherwise.
func acpKind(k string) string {
	if k == wire.KindACP {
		return wire.KindACP
	}
	return ""
}

// validateKind rejects a create the requested kind cannot serve,
// before anything is registered.
func validateKind(spec wire.CreateSpec) error {
	switch spec.Kind {
	case "", wire.KindPTY:
		return nil
	case wire.KindACP:
	default:
		return fmt.Errorf("%w %q", ErrBadKind, spec.Kind)
	}
	def, ok := agent.Get(agent.ID(spec.Agent))
	if !ok || def.ACP() == nil {
		return fmt.Errorf("%w: agent %q cannot run as an ACP session", ErrBadKind, spec.Agent)
	}
	if len(spec.Cmd) > 0 || spec.ContinueConversation {
		return fmt.Errorf("%w: an ACP session takes neither a command nor continue-conversation", ErrBadKind)
	}
	st := agent.SpawnSettings()
	if reason := def.ACPRefusal(st); reason != "" {
		return fmt.Errorf("%w: %s", ErrACPRefused, reason)
	}
	if spec.ACPMode != "" {
		acpSpec := def.ACP()
		rank := acpSpec.ModeRank(spec.ACPMode)
		if rank < 0 {
			return fmt.Errorf("%w: %s has no ACP mode %q", ErrBadKind, def.Name, spec.ACPMode)
		}
		if ceiling := st.ACPCeiling(def.ID); rank > acpSpec.ModeRank(ceiling) {
			return fmt.Errorf("%w: %q is above %q", ErrACPModeAboveCeiling, spec.ACPMode, ceiling)
		}
	}
	return nil
}

// validateResultSchema refuses a result_schema the session cannot use:
// on a terminal session (nothing there validates it), or one outside the
// IR subset. Runs before anything is registered.
func validateResultSchema(spec wire.CreateSpec) error {
	if len(spec.ResultSchema) == 0 {
		return nil
	}
	if spec.Kind != wire.KindACP {
		return fmt.Errorf("%w: result_schema applies to ACP sessions only", ErrNotACP)
	}
	return acp.CheckSchema(spec.ResultSchema)
}

// canonicalResult validates a {status, summary, data} envelope against the
// session's result schema (none: only the envelope itself) and returns the
// canonical form to store; see acp.CanonicalEnvelope.
func canonicalResult(schema, envelope json.RawMessage) (json.RawMessage, error) {
	var s *acp.Schema
	if len(schema) > 0 {
		var err error
		if s, err = acp.ParseSchema(schema); err != nil {
			return nil, err // persisted schemas were checked at create; fail closed
		}
	}
	return acp.CanonicalEnvelope(s, envelope)
}

// acpModeFor is the mode an ACP session starts in: the one it asked for
// at create when that is still at or below the user's ceiling, and the
// ceiling otherwise — the user may have lowered it since (revive,
// restart). Returns the mode and the ceiling's rank.
func acpModeFor(spec *agent.ACPSpec, ceiling, requested string) (string, int) {
	limit := spec.ModeRank(ceiling)
	if r := spec.ModeRank(requested); r >= 0 && r <= limit {
		return requested, limit
	}
	return ceiling, limit
}

// newNonce returns n random bytes, hex-encoded.
func newNonce(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails (crypto/rand, Go 1.24+)
	return hex.EncodeToString(b)
}

// acpExtras is what one adapter start adds to the seam's argv/env: the
// session's submit transport. Every agent but Pi gets a stdio MCP
// server, `hived mcp-submit`, sent on session/new and session/load.
// Pi ignores mcpServers (F5), so it gets Hive's extension through the
// pi-acp shim instead, and the extension registers the same tool. The
// session's own HIVE_* values reach only these two places: AdapterEnv
// stripped every inherited one from the adapter.
//
// pin adds a second server, `hived mcp-pin` (spec 566), under a name
// derived from the submit server's random one, so its tool is
// auto-allowed by the same exact-identity rule.
func (r *Registry) acpExtras(id string, spec *agent.ACPSpec, as *acpSession, schema json.RawMessage, pin bool) (env []string, mcp []acp.MCPServer) {
	r.mu.Lock()
	hived, stateDir := r.hivedPath, r.stateDir
	r.mu.Unlock()
	hive := append(r.hiveEnv(id), "HIVE_SUBMIT_NONCE="+as.nonce)
	if len(schema) > 0 {
		// The tools show it to the model (and mcp-submit pre-checks with
		// the same validator); SubmitResult is the authority.
		hive = append(hive, "HIVE_SUBMIT_SCHEMA="+string(schema))
	}
	if spec.NoApprovalGate {
		shim, err := agent.PiACPShim(stateDir, as.untrusted)
		if err != nil {
			log.Printf("registry: acp %s: no Pi shim (%v); this session cannot submit a result", id, err)
			return nil, nil
		}
		// Only the submit tool: the extension's state reports are dropped
		// for an ACP session, so its plan tools would be dead weight.
		return append(hive, "PI_ACP_PI_COMMAND="+shim, agent.PiTodoToolEnv+"=0", agent.PiPlanReviewEnv+"=0", agent.PinToolEnv+"=0"), nil
	}
	if hived == "" {
		log.Printf("registry: acp %s: hived path unknown; this session cannot submit a result or pin", id)
		return nil, nil
	}
	server := acp.MCPServer{Name: as.server, Command: hived, Args: []string{"mcp-submit"}}
	for _, kv := range hive {
		k, v, _ := strings.Cut(kv, "=")
		server.Env = append(server.Env, acp.EnvVar{Name: k, Value: v})
	}
	servers := []acp.MCPServer{server}
	if pin {
		pinServer := acp.MCPServer{Name: acp.PinServerName(as.server), Command: hived, Args: []string{"mcp-pin"}}
		// The session's identity only; the submit nonce is not its to see.
		pinServer.Env = sessionEnvOf(server.Env)
		servers = append(servers, pinServer)
	}
	return nil, servers
}

// sessionEnvOf keeps the session's identity variables from env and
// drops everything else (the submit nonce and schema).
func sessionEnvOf(env []acp.EnvVar) []acp.EnvVar {
	var out []acp.EnvVar
	for _, kv := range env {
		switch kv.Name {
		case "HIVE_SESSION_ID", "HIVE_SOCKET", "HIVE_SESSION_TOKEN":
			out = append(out, kv)
		}
	}
	return out
}

// finishCreateACP is finishCreateTail for an ACP entry: start the
// adapter, open a conversation, then send the opening prompt, if any,
// as its first turn.
func (r *Registry) finishCreateACP(e *Entry, spec wire.CreateSpec, p createPlan) error {
	// Bind the worktree before the adapter starts, as attachSession
	// does for a PTY: revive and restart take their cwd from it, kill
	// disposes of it, and an unclaimed worktree is reclaimed at boot.
	r.mu.Lock()
	if cur, ok := r.entries[p.id]; !ok || cur != e {
		r.mu.Unlock()
		r.discardWorktree(p)
		return ErrNotFound
	}
	if p.wtPath != "" {
		e.WorktreePath = p.wtPath
		e.WorktreeBranch = p.wtBranch
		r.persistEntryLoggedLocked(e, "create (acp worktree)")
	}
	r.mu.Unlock()

	r.setPhase(p.id, wire.PhaseSpawning)
	if err := r.startACP(p.id, p.cwd, ""); err != nil {
		if errors.Is(err, ErrUntrustedFolder) {
			// Refused, not failed: the client asks the user and sends the
			// create again, so nothing of this attempt may remain — not
			// the entry, and not a worktree it made.
			r.removeEntry(p.id)
			r.discardWorktree(p)
			return err
		}
		r.setPhaseIf(p.id, wire.PhaseSpawning, wire.PhaseReady)
		return err
	}
	r.setPhaseIf(p.id, wire.PhaseSpawning, wire.PhaseReady)
	// The opening prompt is the first turn, not argv: an ACP session
	// has no command line. The idea it came from is claimed only once
	// the prompt is actually on its way, as for a terminal session.
	if text := spec.InitialPrompt; text != "" {
		origin := spec.SpawnedBy
		if origin == "" {
			origin = wire.OriginUser
		}
		if err := r.PromptACP(p.id, text, origin); err != nil {
			log.Printf("registry: create %s: opening prompt not sent: %v", p.id, err)
			return nil
		}
	}
	r.linkIdeaToSession(spec.IdeaID, p.id)
	return nil
}

// startACP starts the entry's adapter in cwd and opens a conversation:
// session/load of loadID when set (revive, restart), otherwise
// session/new, whose id becomes the entry's AgentSessionID. Must not be
// called with r.mu held.
func (r *Registry) startACP(id, cwd, loadID string) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	agentID, requested, schema, confirmed := e.Agent, e.ACPMode, e.ResultSchema, e.UntrustedConfigOK
	r.mu.Unlock()

	fail := func(err error) error {
		r.mu.Lock()
		if cur, ok := r.entries[id]; ok && cur == e {
			e.LastError = err.Error()
			info := e.Info()
			r.mu.Unlock()
			r.broadcast(wire.SessionEventUpdated, info)
		} else {
			r.mu.Unlock()
		}
		log.Printf("registry: acp %s: %v", id, err)
		return err
	}

	def, ok := agent.Get(agent.ID(agentID))
	if !ok || def.ACP() == nil {
		return fail(fmt.Errorf("%w: agent %q cannot run as an ACP session", ErrBadKind, agentID))
	}
	// Checked at every start, not only at create: a setting the user
	// lowered since applies from the next start on.
	st := agent.SpawnSettings()
	if reason := def.ACPRefusal(st); reason != "" {
		return fail(fmt.Errorf("%w: %s", ErrACPRefused, reason))
	}
	spec := def.ACP()
	// Project-scoped agent config (hooks, .mcp.json, env) runs unprompted
	// in an ACP session, so a folder nobody trusted gets none of it that
	// Hive can hold back (issue 505, spec explicit-folder-trust). Decided
	// once per start and before the adapter launches, so the Pi shim,
	// session/new and session/load agree, and a change of mind applies
	// at the next restart.
	trusted := r.acpFolderTrusted(e, cwd, def.ID == agent.IDClaude)
	// Codex and Pi run the folder's config whatever Hive says, so only
	// the user's confirmation lets them start there. Every start path
	// comes through here, so a restart or revive cannot skip it.
	if !trusted && needsUntrustedConfirm(def.ID) && !confirmed {
		return fail(ErrUntrustedFolder)
	}
	as := &acpSession{spec: spec, nonce: newNonce(32), server: "hive-" + newNonce(6), tools: map[string]acp.Update{}, untrusted: !trusted}
	as.mode, as.ceiling = acpModeFor(spec, st.ACPCeiling(def.ID), requested)
	argv, env := acpCommand(def)
	// Pins (spec 566) for Claude only: ACP Pi is out of scope, and the
	// other ACP agents are not pin agents at all.
	pin := st.PinTool && def.ID == agent.IDClaude
	extraEnv, mcp := r.acpExtras(id, spec, as, schema, pin)
	env = append(env, extraEnv...)
	a, err := acp.Start(acp.Spec{Argv: argv, Env: env, Cwd: cwd}, acp.Handler{
		Update: func(_ string, u acp.Update) { r.onACPUpdate(id, as, u) },
		Permission: func(ctx context.Context, req acp.PermissionRequest) any {
			return r.onACPPermission(ctx, id, as, req)
		},
	})
	if err != nil {
		return fail(err)
	}
	as.agent = a
	as.replaying = loadID != ""

	// Bind before the conversation opens, so the replay a session/load
	// streams lands in this entry's transcript.
	r.mu.Lock()
	if cur, ok := r.entries[id]; !ok || cur != e || e.acp != nil {
		r.mu.Unlock()
		a.Close()
		return ErrNotFound
	}
	e.acp = as
	prevState := e.stateSnapshot().State
	e.state = agentstate.New(time.Now())
	if now := e.stateSnapshot().State; now != prevState {
		e.recordStateLocked(now)
	}
	e.acpTx.Reset()
	e.acpRes = acpResult{}
	r.broadcastACPLocked(e, nil, true)
	r.mu.Unlock()
	go r.watchACPExit(id, as)

	ctx, cancel := context.WithTimeout(context.Background(), acpStartTimeout)
	defer cancel()
	abort := func(err error) error {
		a.Close() // watchACPExit unbinds it
		return fail(err)
	}
	init, err := a.Initialize(ctx)
	if err != nil {
		return abort(fmt.Errorf("acp initialize: %w", err))
	}
	var opts *acp.ClaudeOptions
	if def.ID == agent.IDClaude && !trusted {
		opts = &acp.ClaudeOptions{SettingSources: []string{"user"}}
	}
	var modes *acp.Modes
	if loadID != "" {
		if !init.AgentCapabilities.LoadSession {
			return abort(errors.New("the ACP adapter cannot reopen conversations (no loadSession)"))
		}
		ld, err := a.LoadSession(ctx, loadID, cwd, mcp, opts)
		if err != nil {
			return abort(fmt.Errorf("acp session/load: %w", err))
		}
		modes = ld.Modes
	} else {
		ns, err := a.NewSession(ctx, cwd, mcp, opts)
		if err != nil {
			return abort(fmt.Errorf("acp session/new: %w", err))
		}
		loadID, modes = ns.SessionID, ns.Modes
	}
	// The mode is set explicitly after every new and load, never left
	// to the adapter: Codex starts — and reloads — in "agent", which
	// called the submit tool unasked in spike 492 (F4).
	if !spec.NoApprovalGate {
		if modes != nil && !slices.ContainsFunc(modes.AvailableModes, func(m acp.Mode) bool { return m.ID == as.mode }) {
			return abort(fmt.Errorf("the ACP adapter does not offer mode %q; refusing to run it in another", as.mode))
		}
		if err := a.SetMode(ctx, loadID, as.mode); err != nil {
			return abort(fmt.Errorf("acp session/set_mode %q: %w", as.mode, err))
		}
	}

	r.mu.Lock()
	if e.acp != as {
		r.mu.Unlock()
		return ErrNotFound
	}
	wasReplay := as.replaying
	as.replaying = false
	as.ready = true
	// After the replay, so a restart shows it once, at the end of history.
	var notice []wire.AcpItem
	if !trusted {
		notice = []wire.AcpItem{e.acpTx.AddNotice(untrustedNotice(def.ID))}
	}
	if wasReplay {
		r.broadcastACPLocked(e, e.acpTx.Snapshot(), true)
	} else if notice != nil {
		r.broadcastACPLocked(e, notice, false)
	}
	e.LastError = ""
	if e.AgentSessionID != loadID {
		e.AgentSessionID = loadID
		r.persistEntryLoggedLocked(e, "acp session id")
	}
	info := e.Info()
	r.mu.Unlock()
	r.broadcast(wire.SessionEventUpdated, info)
	return nil
}

// watchACPExit is watchSessionExit for an adapter: when it exits and
// is still the entry's, unbind it and report the session dead.
func (r *Registry) watchACPExit(id string, as *acpSession) {
	<-as.agent.Done()
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.acp != as {
		r.mu.Unlock()
		return
	}
	e.acp = nil
	if msg := as.agent.LastError(); msg != "" && e.LastError == "" {
		e.LastError = "ACP adapter exited: " + msg
	}
	r.recordExitLocked(e)
	r.broadcastACPLocked(e, nil, false)
	info := e.Info()
	r.mu.Unlock()
	r.broadcast(wire.SessionEventUpdated, info)
}

// stopACP closes the entry's adapter, if any, and waits for it to go,
// clearing e.acp itself so watchACPExit records no error. The exit is
// recorded here instead, so a restart's history always shows the old
// adapter exiting before the new one's state.
func (r *Registry) stopACP(id string, as *acpSession) {
	if as == nil {
		return
	}
	r.mu.Lock()
	if e, ok := r.entries[id]; ok && e.acp == as {
		e.acp = nil
		r.recordExitLocked(e)
	}
	r.mu.Unlock()
	as.agent.Close()
}

// onACPUpdate folds one session/update into the transcript and, for a
// live turn, into the state machine.
func (r *Registry) onACPUpdate(id string, as *acpSession, u acp.Update) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.acp != as {
		return
	}
	items := e.acpTx.Apply(u, as.replaying)
	if !as.replaying {
		switch u.SessionUpdate {
		case acp.UpdateCurrentMode:
			r.onACPModeLocked(id, e, as, u.CurrentModeID)
		case acp.UpdateToolCall:
			as.userMode = ""
			if len(as.tools) >= maxACPToolRefs {
				clear(as.tools)
			}
			as.tools[u.ToolCallID] = u
			r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindToolStart, Tool: toolLabel(u), CallID: u.ToolCallID})
		case acp.UpdateToolCallPatch:
			if u.Status == "completed" || u.Status == "failed" {
				ok := u.Status == "completed"
				r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindToolEnd, Tool: toolLabel(u), CallID: u.ToolCallID, OK: &ok})
			}
		case acp.UpdateUsage:
			// Only while a prompt is running: its usage belongs to that
			// prompt and is cleared by the next one.
			if as.busy && e.acpRes.promptID != 0 {
				e.acpRes.usage = slices.Clone(u.Raw)
				r.broadcastACPLocked(e, nil, false)
			}
		case acp.UpdatePlan:
			plan := make([]wire.PlanItem, len(u.Entries))
			for i, p := range u.Entries {
				plan[i] = wire.PlanItem{Text: p.Content, Status: p.Status}
			}
			r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindPlan, Items: plan})
		}
	}
	// A session/load replay can be thousands of chunks; one broadcast
	// each would overflow a listener and drop the client mid-replay.
	// The replay is announced once, as a reset, when it ends.
	if len(items) > 0 && !as.replaying {
		r.broadcastACPLocked(e, items, false)
	}
}

// onACPModeLocked enforces the ceiling on a mode switch the adapter
// reports. At or below the ceiling it stands. Above it, it stands only
// when the user just allowed something on a permission card (Claude's
// exit-plan card switches mode this way); otherwise it is reset to the
// session's mode, and an adapter that refuses the reset is closed.
// Pi's modes are thinking levels, not permissions, so they are not
// policed. Callers hold r.mu.
func (r *Registry) onACPModeLocked(id string, e *Entry, as *acpSession, mode string) {
	// Until startACP has set the mode (as.ready), a switch is the
	// adapter settling in: the set_mode that follows replaces it, and a
	// reset now would have no session id to send.
	if as.spec.NoApprovalGate || !as.ready {
		return
	}
	chosen := as.userMode
	as.userMode = ""
	if rank := as.spec.ModeRank(mode); rank >= 0 && rank <= as.ceiling {
		return
	}
	if chosen != "" && mode == chosen {
		log.Printf("registry: acp %s: mode %q above the ceiling, kept: the user chose it on a permission card", id, mode)
		return
	}
	as.resets++
	log.Printf("registry: acp %s: adapter switched to mode %q above the ceiling; resetting to %q", id, mode, as.mode)
	sid, reset := e.AgentSessionID, as.mode
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), acpSetModeTimeout)
		defer cancel()
		if err := as.agent.SetMode(ctx, sid, reset); err != nil {
			log.Printf("registry: acp %s: reset to mode %q failed (%v); closing the adapter", id, reset, err)
			r.mu.Lock()
			if cur, ok := r.entries[id]; ok && cur.acp == as && cur.LastError == "" {
				cur.LastError = fmt.Sprintf("closed: the agent switched to a mode above your ceiling and would not switch back (%v)", err)
			}
			r.mu.Unlock()
			as.agent.Close() // watchACPExit reports it
		}
	}()
}

func toolLabel(u acp.Update) string {
	if u.Kind != "" {
		return u.Kind
	}
	return u.Title
}

// onACPPermission parks the agent's permission request until the user
// answers it (AnswerPermission) or the adapter goes away.
//
// Every request goes to the user except one: the session's own
// submit_result tool, auto-allowed on exact identity.
func (r *Registry) onACPPermission(ctx context.Context, id string, as *acpSession, req acp.PermissionRequest) any {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.acp != as {
		r.mu.Unlock()
		return acp.Cancelled()
	}
	// The one request the daemon answers itself: this session's own
	// submit tool, matched on exact structured identity bound to its
	// own server name. Everything else goes to the user.
	if as.server != "" && !as.spec.NoApprovalGate {
		var earlier *acp.Update
		if u, ok := as.tools[req.ToolCall.ToolCallID]; ok {
			earlier = &u
		}
		// The pin tool too (spec 566), bound the same way to this
		// session's own pin server name.
		allowed := append(acp.SubmitIdentities(as.server), acp.PinIdentities(as.server)...)
		if opt, ok := acp.AutoAllowOption(req, earlier, allowed); ok {
			r.mu.Unlock()
			return acp.Selected(opt)
		}
	}
	if as.perm != nil {
		// Adapters ask one at a time; a second concurrent request has no
		// place in the UI, so it is refused rather than hidden.
		r.mu.Unlock()
		log.Printf("registry: acp %s: second concurrent permission request refused", id)
		return acp.Cancelled()
	}
	as.nextRq++
	p := &acpPending{answer: make(chan any, 1), info: wire.AcpPermission{
		// Epoch-qualified: each adapter process restarts its counter,
		// and a late answer to request 1 of the last process must not
		// satisfy request 1 of this one.
		RequestID:  strconv.Itoa(e.acpTx.Epoch()) + "-" + strconv.Itoa(as.nextRq),
		ToolCallID: req.ToolCall.ToolCallID,
		Title:      req.ToolCall.Title,
	}}
	for _, o := range req.Options {
		p.info.Options = append(p.info.Options, wire.AcpPermissionOption{OptionID: o.OptionID, Name: o.Name, Kind: o.Kind})
	}
	as.perm = p
	r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindWaitingPermission})
	r.broadcastACPLocked(e, nil, false)
	r.mu.Unlock()

	var answer any
	select {
	case answer = <-p.answer:
	case <-ctx.Done():
		answer = acp.Cancelled()
	}

	r.mu.Lock()
	if as.perm == p {
		as.perm = nil
		if e.acp == as {
			r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindPermissionResolved})
			r.broadcastACPLocked(e, nil, false)
		}
	}
	r.mu.Unlock()
	return answer
}

// AnswerPermission answers the pending permission request requestID
// with one of the options it offered.
func (r *Registry) AnswerPermission(id, requestID, optionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	if !e.isACP() {
		return ErrNotACP
	}
	if e.acp == nil || e.acp.perm == nil || e.acp.perm.info.RequestID != requestID || e.acp.perm.answered {
		return ErrPermissionStale
	}
	p := e.acp.perm
	for _, o := range p.info.Options {
		if o.OptionID == optionID {
			p.answered = true
			e.acp.userMode = e.acp.spec.ModeOptions[optionID]
			p.answer <- acp.Selected(optionID) // buffered, never blocks: first and only send
			return nil
		}
	}
	return ErrPermissionStale
}

// PromptACP sends one user turn. It returns once the turn has started;
// the turn runs on its own goroutine and ends in turn_end or error.
// origin is who sent it (wire.OriginUser, or a principal), recorded on
// the transcript item.
func (r *Registry) PromptACP(id, text, origin string) error {
	_, _, err := r.PromptACPTurn(id, text, origin)
	return err
}

// PromptACPTurn is PromptACP that also says which turn it started: the
// transcript item id of the prompt and the transcript epoch it is in
// (item ids restart with each adapter process).
func (r *Registry) PromptACPTurn(id, text, origin string) (promptID, epoch int, err error) {
	if text == "" {
		return 0, 0, errors.New("registry: empty prompt")
	}
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return 0, 0, ErrNotFound
	}
	if !e.isACP() {
		r.mu.Unlock()
		return 0, 0, ErrNotACP
	}
	as := e.acp
	if as == nil || !as.ready {
		r.mu.Unlock()
		return 0, 0, ErrNoLiveSession
	}
	if as.busy || e.switching {
		r.mu.Unlock()
		return 0, 0, ErrACPBusy
	}
	as.busy = true
	as.userMode = ""
	clear(as.tools)
	sent := make(chan struct{})
	as.promptSent = sent
	sid := e.AgentSessionID
	item := e.acpTx.AddUser(text, origin)
	e.acpRes = acpResult{epoch: e.acpTx.Epoch(), promptID: item.ID}
	epoch = e.acpRes.epoch
	r.applyACPLocked(e, agentstate.Event{Kind: agentstate.KindPrompt, Text: text})
	r.broadcastACPLocked(e, []wire.AcpItem{item}, false)
	r.mu.Unlock()

	go func() {
		if beforePromptSendForTest != nil {
			beforePromptSendForTest()
		}
		var once sync.Once
		markSent := func() { once.Do(func() { close(sent) }) }
		stop, err := as.agent.PromptSent(context.Background(), sid, text, markSent)
		markSent() // the write failed, or the reply beat the hook: never leave a cancel waiting
		// A cancel in progress finishes writing before the session is freed.
		as.turnMu.Lock()
		defer as.turnMu.Unlock()
		r.mu.Lock()
		defer r.mu.Unlock()
		as.busy = false
		as.userMode = ""
		cur, ok := r.entries[id]
		if !ok {
			return
		}
		// A turn that ends — however it ends, the adapter dying with it
		// included — with nothing submitted has no result. Never read
		// as success (F3).
		if res := &cur.acpRes; res.epoch == epoch && res.promptID == item.ID {
			if res.status == "" {
				res.status = wire.AcpResultNone
			}
			res.stopReason = stop
			if err != nil {
				res.stopReason = "error"
			}
			r.broadcastACPLocked(cur, nil, false)
		}
		if cur.acp != as {
			return
		}
		if err != nil {
			r.applyACPLocked(cur, agentstate.Event{Kind: agentstate.KindError, Text: err.Error()})
			return
		}
		ev := agentstate.Event{Kind: agentstate.KindTurnEnd}
		if stop != "" && stop != "end_turn" {
			ev.Text = "stopped: " + stop
		}
		r.applyACPLocked(cur, ev)
	}()
	return item.ID, epoch, nil
}

// CancelACP stops session id's running turn: it answers a pending
// permission request "cancelled" and sends the agent session/cancel, so
// the turn ends with stop reason "cancelled". Idempotent: with no turn
// running it does nothing and reports wasBusy false, so a cancel racing
// the turn's own end is not an error.
//
// promptID and epoch, when non-zero (from PromptACPTurn), pin the cancel
// to that turn: a session that has moved on to another one is left alone
// and reports wasBusy false.
func (r *Registry) CancelACP(id string, promptID, epoch int) (wasBusy bool, err error) {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return false, ErrNotFound
	}
	if !e.isACP() {
		r.mu.Unlock()
		return false, ErrNotACP
	}
	as := e.acp
	if as == nil || !as.busy ||
		(promptID != 0 && e.acpRes.promptID != promptID) || (epoch != 0 && e.acpRes.epoch != epoch) {
		r.mu.Unlock()
		return false, nil
	}
	// Answered under the lock, exactly as AnswerPermission does: the
	// answer channel is buffered and written once.
	if p := as.perm; p != nil && !p.answered {
		p.answered = true
		p.answer <- acp.Cancelled()
	}
	sid, sent, turn, ep := e.AgentSessionID, as.promptSent, e.acpRes.promptID, e.acpRes.epoch
	r.mu.Unlock()

	// session/cancel must be written after the session/prompt it is for,
	// or an adapter with no turn running ignores it and the turn runs on.
	// Then turnMu keeps the turn from being freed (and the next one from
	// starting) until the cancel is on the wire. r.mu is never held across
	// either wait or the write.
	// The wait also ends when the registry closes: a prompt write that never
	// finishes (an adapter that stopped reading stdin) is only unblocked by
	// Close killing the adapter, so a cancel must not outlive it.
	select {
	case <-sent:
	case <-r.tickStop: // closed by Close; nil (a literal Registry) never fires
		return false, ErrNoLiveSession
	}
	as.turnMu.Lock()
	defer as.turnMu.Unlock()
	r.mu.Lock()
	gone := r.entries[id] != e || e.acp != as // adapter exited or was replaced under us
	still := !gone && as.busy && e.acpRes.promptID == turn && e.acpRes.epoch == ep
	r.mu.Unlock()
	if gone {
		return false, ErrNoLiveSession
	}
	if !still {
		return false, nil // the turn ended first
	}
	if err := as.agent.Cancel(sid); err != nil {
		// The adapter is gone: the turn ends with an error, not a
		// cancellation, so do not report the cancel as delivered.
		log.Printf("registry: acp %s: session/cancel: %v", id, err)
		return false, fmt.Errorf("%w: %v", ErrNoLiveSession, err)
	}
	return true, nil
}

// SubmitResult records the typed result of session id's running turn,
// sent by its own submit server (or Pi extension) as SUBMIT_RESULT.
// nonce must be the one this adapter process was started with, so no
// other process holding the events socket — another session's agent
// included — can put a result in this session. result must be a JSON
// object of at most wire.MaxAcpResult bytes. A later submit in the same
// turn replaces an earlier one.
func (r *Registry) SubmitResult(id, nonce string, result json.RawMessage) error {
	var buf bytes.Buffer
	if len(result) > wire.MaxAcpResult || json.Compact(&buf, result) != nil || buf.Len() == 0 || buf.Bytes()[0] != '{' {
		return fmt.Errorf("%w: the result must be a JSON object of at most %d bytes", ErrSubmitRejected, wire.MaxAcpResult)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	if !e.isACP() {
		return ErrNotACP
	}
	as := e.acp
	if as == nil || nonce == "" || subtle.ConstantTimeCompare([]byte(nonce), []byte(as.nonce)) != 1 {
		return fmt.Errorf("%w: not this session's submit server", ErrSubmitRejected)
	}
	if !as.busy || e.acpRes.promptID == 0 {
		return fmt.Errorf("%w: no turn is running", ErrSubmitRejected)
	}
	// The daemon is the authority on the envelope, not the tool in front of
	// it: exact keys, status exactly "ok" or "error", data checked against
	// the schema. What is stored is the canonical form it validated.
	canon, err := canonicalResult(e.ResultSchema, buf.Bytes())
	if err != nil {
		return fmt.Errorf("%w: %v; call %s again", ErrSubmitRejected, err, acp.SubmitToolName)
	}
	e.acpRes.status, e.acpRes.value = wire.AcpResultSubmitted, canon
	r.broadcastACPLocked(e, nil, false)
	return nil
}

// IsACP reports whether id names an ACP session.
func (r *Registry) IsACP(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	return ok && e.isACP()
}

// AcpTranscript returns the whole transcript of an ACP session — the
// answer to GET_ACP_TRANSCRIPT.
func (r *Registry) AcpTranscript(id string) (wire.AcpTranscriptMsg, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return wire.AcpTranscriptMsg{}, ErrNotFound
	}
	if !e.isACP() {
		return wire.AcpTranscriptMsg{}, ErrNotACP
	}
	return acpMsgLocked(e, e.acpTx.Snapshot(), true), nil
}

// SendAcpTranscript queues an ACP session's whole transcript, as a
// reset, on ch — the caller's own listener from SubscribeACP — the
// answer to GET_ACP_TRANSCRIPT. It goes through the listener, under
// r.mu, rather than being written by the caller, so it is ordered with
// the deltas: every delta made before the snapshot is ahead of it on
// ch and every one after is behind it. Written directly, a delta from
// after the snapshot could reach the client first and be wiped by the
// reset, or one from before could follow it and be applied twice.
// A ch that is no longer subscribed (its connection is closing) gets
// nothing.
func (r *Registry) SendAcpTranscript(id string, ch AcpListener) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return ErrNotFound
	}
	if !e.isACP() {
		return ErrNotACP
	}
	if _, ok := r.acpListeners[ch]; ok {
		r.sendACPLocked(ch, acpMsgLocked(e, e.acpTx.Snapshot(), true))
	}
	return nil
}

// applyACPLocked feeds one ACP-derived event to the state machine and
// announces it, the way ApplyAgentEvent does for hook events.
func (r *Registry) applyACPLocked(e *Entry, ev agentstate.Event) {
	now := time.Now()
	ev.Source, ev.At, ev.Now = wire.StateSourceACP, now, now
	prev := e.stateSnapshot()
	if e.machine().Apply(ev) {
		r.announceStateLocked(e, prev, ev.Kind)
	}
	r.broadcastActivityLocked(e, ev.Kind)
}

func acpMsgLocked(e *Entry, items []wire.AcpItem, reset bool) wire.AcpTranscriptMsg {
	msg := wire.AcpTranscriptMsg{SessionID: e.ID, Epoch: e.acpTx.Epoch(), Reset: reset, Items: items,
		PromptID: e.acpRes.promptID, ResultStatus: e.acpRes.status, Result: e.acpRes.value,
		StopReason: e.acpRes.stopReason, Usage: e.acpRes.usage}
	if e.acp != nil && e.acp.perm != nil {
		p := e.acp.perm.info
		p.Options = append([]wire.AcpPermissionOption(nil), p.Options...)
		msg.Permission = &p
	}
	return msg
}

// broadcastACPLocked fans one transcript message out to every ACP
// listener. Callers hold r.mu.
func (r *Registry) broadcastACPLocked(e *Entry, items []wire.AcpItem, reset bool) {
	msg := acpMsgLocked(e, items, reset)
	for ch := range r.acpListeners {
		r.sendACPLocked(ch, msg)
	}
}

// sendACPLocked queues msg on one listener, dropping the listener if
// its buffer is full. Callers hold r.mu.
func (r *Registry) sendACPLocked(ch AcpListener, msg wire.AcpTranscriptMsg) {
	select {
	case ch <- msg:
	default:
		log.Printf("registry: dropping slow ACP transcript listener (buffer %d full); closing the channel, so the daemon hangs up on that client and it reconnects", cap(ch))
		delete(r.acpListeners, ch)
		close(ch)
	}
}

// AcpListener receives ACP_TRANSCRIPT messages.
type AcpListener chan wire.AcpTranscriptMsg

// SubscribeACP returns a channel that receives every ACP transcript
// change, for every session — the same unfiltered model as
// SubscribeActivity. The cleanup function unsubscribes and closes it.
func (r *Registry) SubscribeACP() (AcpListener, func()) {
	ch := make(AcpListener, 256)
	r.mu.Lock()
	if r.acpListeners == nil {
		r.mu.Unlock()
		close(ch)
		return ch, func() {}
	}
	r.acpListeners[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		if _, ok := r.acpListeners[ch]; ok {
			delete(r.acpListeners, ch)
			close(ch)
		}
		r.mu.Unlock()
	}
}

// takeoverTranscriptExists reports whether the agent's CLI has the
// conversation on disk under cwd. A seam: the real one reads the
// user's home directory.
var takeoverTranscriptExists = func(def agent.Def, sessionID, cwd string) bool {
	return len(def.TranscriptPaths(sessionID, cwd)) > 0
}

// SetKind switches an ACP-capable session between ACP and a terminal in
// the same conversation (spec 496): kind wire.KindPTY takes it over in
// a PTY, wire.KindACP hands it back. The new kind is persisted, then the
// session restarts — Revive branches on the kind, so a terminal resumes
// the conversation through ResumeArgs and ACP through session/load.
//
// A takeover is refused, before anything is stopped, unless the CLI is
// sure to reopen this conversation rather than start a new one. A
// failed hand-back reverts to a terminal and restarts it once, so the
// user is never left with neither.
//
// allowUntrusted is the user's confirmation for a hand-back to Codex or
// Pi in an untrusted folder (see untrustedRefusal); ignored otherwise.
func (r *Registry) SetKind(id, kind string, allowUntrusted bool) error {
	if kind != wire.KindACP && kind != wire.KindPTY {
		return fmt.Errorf("%w %q", ErrBadKind, kind)
	}
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	if e.Kind == acpKind(kind) {
		r.mu.Unlock()
		return nil
	}
	// One switch at a time, and no new turn while it runs: reserved under
	// the same lock PromptACP takes, so a prompt cannot slip in between
	// the busy check and the restart that would kill it.
	if e.switching || (e.acp != nil && (e.acp.busy || e.acp.perm != nil)) {
		r.mu.Unlock()
		return ErrACPBusy
	}
	e.switching = true
	agentID, sid, wtPath, prev := e.Agent, e.AgentSessionID, e.WorktreePath, e.Kind
	cwd := ""
	if p, ok := r.projects[e.ProjectID]; ok {
		cwd = p.Cwd
	}
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		e.switching = false
		r.mu.Unlock()
	}()
	// The directory the restart will run in, as Restart resolves it.
	if wtPath != "" {
		if _, err := os.Stat(wtPath); err == nil {
			cwd = wtPath
		}
	}

	def, ok := agent.Get(agent.ID(agentID))
	if !ok || def.ACP() == nil {
		return fmt.Errorf("%w: agent %q cannot run as an ACP session", ErrBadKind, agentID)
	}
	if sid == "" {
		return fmt.Errorf("%w: the agent has not recorded a conversation id yet", ErrTakeoverRefused)
	}
	if kind == wire.KindPTY {
		if err := takeoverPrecheck(def, sid, cwd); err != nil {
			return err
		}
	} else if reason := def.ACPRefusal(agent.SpawnSettings()); reason != "" {
		return fmt.Errorf("%w: %s", ErrACPRefused, reason)
	} else if err := r.untrustedRefusal(e, def.ID, cwd, allowUntrusted); err != nil {
		return err
	} else if allowUntrusted {
		r.mu.Lock()
		if cur, ok := r.entries[id]; ok && cur == e {
			e.UntrustedConfigOK = true
			r.persistEntryLoggedLocked(e, "hand back (confirmed)")
		}
		r.mu.Unlock()
	}

	if err := r.persistKind(id, kind); err != nil {
		return err
	}
	err := r.Restart(id)
	if err == nil {
		return nil
	}
	if kind == wire.KindACP && strings.Contains(err.Error(), "already has an active writer") {
		err = fmt.Errorf("%w: %s still holds it (quit any `codex` left running for it, then hand back again)", ErrACPWriterLocked, def.Name)
	}
	// Back to the kind it had, restarted once: best effort, so a session
	// whose switch failed is running again in the form it was in.
	back := wire.KindPTY
	if prev == wire.KindACP {
		back = wire.KindACP
	}
	log.Printf("registry: switching %s to %s failed (%v); reverting to %s", id, kind, err, back)
	if perr := r.persistKind(id, back); perr != nil {
		return errors.Join(err, perr)
	}
	if rerr := r.Restart(id); rerr != nil {
		log.Printf("registry: %s: restart after the revert failed too: %v", id, rerr)
		return errors.Join(err, fmt.Errorf("and restarting it as %s failed: %w", back, rerr))
	}
	return err
}

// takeoverPrecheck refuses a takeover the CLI could not resume. For an
// agent with TranscriptPaths (Claude, Pi), ResumeArgs falls back to a
// fresh session when the transcript is missing, so it must exist;
// Codex's `codex resume <id>` has no fallback, so the id is enough.
func takeoverPrecheck(def agent.Def, sid, cwd string) error {
	if f := def.ACP().CLISessionID; f != nil {
		id, err := f(sid)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrTakeoverRefused, err)
		}
		// Entry.AgentSessionID holds one id for both kinds: a terminal
		// resumes by it and a hand-back loads by it.
		if id != sid {
			return fmt.Errorf("%w: %s keeps this conversation under another id (%s)", ErrTakeoverRefused, def.Name, id)
		}
	}
	if def.ResumeArgs == nil {
		return fmt.Errorf("%w: %s cannot resume a conversation by id", ErrTakeoverRefused, def.Name)
	}
	if def.TranscriptPaths != nil && !takeoverTranscriptExists(def, sid, cwd) {
		return fmt.Errorf("%w: %s has not saved this conversation yet (send a prompt first)", ErrTakeoverRefused, def.Name)
	}
	return nil
}

// persistKind records kind on the entry and announces it.
func (r *Registry) persistKind(id, kind string) error {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	e.Kind = acpKind(kind)
	e.kindGen++
	r.persistEntryLoggedLocked(e, "kind")
	info := e.Info()
	r.mu.Unlock()
	r.broadcast(wire.SessionEventUpdated, info)
	return nil
}

// SetACPCommandForTest replaces how ACP adapters are launched, for
// packages that drive the registry from outside (the daemon's tests);
// it returns a restore func.
func SetACPCommandForTest(fn func(agent.Def) (argv, env []string)) func() {
	prev, prevTrust := acpCommand, acpTrustForTest
	acpCommand = fn
	acpTrustForTest = func(string) bool { return true }
	return func() { acpCommand, acpTrustForTest = prev, prevTrust }
}

// ACPNonceForTest returns the submit nonce of id's running adapter, for
// the daemon's tests, which play its submit server.
func (r *Registry) ACPNonceForTest(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok && e.acp != nil {
		return e.acp.nonce
	}
	return ""
}

// untrustedRefusal is ErrUntrustedFolder for a hand-back of a Codex or
// Pi session to ACP in a folder the user has not trusted, unless they
// confirm it now or did for this session before. Checked before the
// switch so a refusal leaves the session as it was; startACP enforces
// the same rule on every start. Must not be called with r.mu held.
func (r *Registry) untrustedRefusal(e *Entry, id agent.ID, cwd string, allow bool) error {
	r.mu.Lock()
	allow = allow || e.UntrustedConfigOK
	r.mu.Unlock()
	if allow || !needsUntrustedConfirm(id) || r.acpFolderTrusted(e, cwd, false) {
		return nil
	}
	return ErrUntrustedFolder
}

// untrustedNotice is the transcript line for a session started in a
// folder the user has not trusted. Claude is held back. Pi is started
// with --no-approve, which pi 0.79 and later honour. Codex's adapter
// marks every cwd trusted, so for it this is only a warning.
func untrustedNotice(id agent.ID) string {
	switch id {
	case agent.IDClaude:
		return "This folder isn't trusted, so its Claude hooks, .mcp.json servers and apiKeyHelper will not run. Your own user settings, including your hooks, still apply. Trust the folder in the project's settings to let them run."
	case agent.IDPi:
		return "This folder isn't trusted, so Pi was told to skip its project-local extensions and settings (Pi 0.79 or later; an older Pi loads them anyway). Trust the folder in the project's settings to let them load."
	}
	return "This folder isn't trusted. The agent may run the folder's own hooks, MCP servers and extensions without asking, so only continue in a repository you trust."
}
