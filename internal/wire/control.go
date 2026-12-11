// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Mode is the connection mode chosen by the client in HELLO. It
// determines the server-side dispatch and which frame types are
// allowed on the connection for the rest of its lifetime.
type Mode string

const (
	ModeControl Mode = "control" // session management; never streams DATA
	ModeAttach  Mode = "attach"  // attach to an existing session by ID
	ModeCreate  Mode = "create"  // create a new session, then behave as attach
	// ModeEvent is a short-lived connection used by an agent's hook or
	// extension tier to report observations (`hived hook`, or the Pi
	// extension). The daemon reads FrameAgentEvent frames until the
	// reporter closes, at most eventMaxFrames of them — one hook payload
	// can be two observations, such as a tool ending and the plan it
	// updated. An invalid frame closes the connection. There is no
	// Welcome and the connection never streams DATA.
	ModeEvent Mode = "event"
	// ModeSession is a narrowed control connection for a program
	// running INSIDE a Hive session — `hive idea`, and an ACP session's
	// `hived mcp-submit`. It reaches the daemon over the events socket
	// (HIVE_SOCKET), and the daemon serves only the idea verbs on it:
	// ADD_IDEA and LIST_IDEAS, SUBMIT_RESULT for its own session, and
	// SEND_TO_SESSION when the user granted that session the right to
	// direct its siblings (spec 389), plus
	// the IDEA_EVENT stream and a SESSIONS snapshot narrowed to the
	// one session named in Hello.SessionID. Everything else — creating,
	// attaching to or killing sessions, worktree mutations, shutdown,
	// and the other sessions' existence — is refused with
	// mode_not_allowed, because everything downstream of a session
	// inherits this environment.
	ModeSession Mode = "session"
	// ModePlanReview is a long-held connection from an agent's hook or
	// extension tier asking the user to review a plan. It reaches the
	// daemon over the events socket only. The requester sends one
	// PLAN_REVIEW_REQUEST and the daemon answers with exactly one
	// PLAN_REVIEW_DECISION, then closes. There is no Welcome. Closing
	// the connection early withdraws the request: that is how Claude
	// killing its hook (the user answered in the terminal) or Pi's Esc
	// closes the review in every GUI.
	ModePlanReview Mode = "plan_review"
)

// CreateSpec is the payload for ModeCreate's create field, and also
// the standalone CREATE_SESSION control frame.
type CreateSpec struct {
	Name      string `json:"name,omitempty"`
	Color     string `json:"color,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
	Shell     string `json:"shell,omitempty"`
	Cwd       string `json:"cwd,omitempty"`        // working directory; falls back to project cwd
	Agent     string `json:"agent,omitempty"`      // canonical agent ID, e.g. "claude"; empty = generic shell
	ProjectID string `json:"project_id,omitempty"` // owning project; empty = default project
	// Cmd, when set, runs in place of the shell. Phase 3 uses this
	// for agent launchers when Agent is set, but the daemon also
	// accepts a raw Cmd from clients that don't speak agent IDs.
	Cmd []string `json:"cmd,omitempty"`

	// UseWorktree, when true and the resolved cwd is a git repo,
	// makes the daemon create a fresh git worktree under
	// <gitRoot>/.worktrees/ and run the session inside it.
	UseWorktree bool `json:"use_worktree,omitempty"`
	// Orchestrator grants the new session leave to message its siblings
	// in the same project (spec 389). Honoured only from the user's own
	// control connection: a plugin's create has it cleared.
	Orchestrator bool `json:"orchestrator,omitempty"`
	// AllowUntrustedConfig is the user's confirmation that a Codex or Pi
	// ACP session may start in a folder they have not trusted. Their
	// adapters run the folder's own config whatever Hive decides, so
	// without it the daemon refuses with ErrCodeUntrustedFolder. A
	// plugin may not send it (mode_not_allowed).
	AllowUntrustedConfig bool `json:"allow_untrusted_config,omitempty"`
	// Branch is an optional branch name for the worktree. When empty,
	// a random adjective-noun is generated.
	Branch string `json:"branch,omitempty"`

	// ContinueConversation asks the agent to pick up its most recent
	// conversation in the resolved cwd instead of starting a fresh one
	// (claude --continue, codex resume --last). Path-scoped by nature,
	// so it is only meaningful together with WorktreePath — "open a
	// session in this worktree and carry on where I left off".
	ContinueConversation bool `json:"continue_conversation,omitempty"`

	// WorktreePath, when set, names an EXISTING worktree the session
	// should run in — the "resume this work" path from the worktree
	// browser. The daemon adopts that worktree's branch onto the new
	// entry, which is what keeps it claimed (an unclaimed worktree is
	// eligible for the startup reclaim). Mutually exclusive with
	// UseWorktree: this path never runs `git worktree add`.
	WorktreePath string `json:"worktree_path,omitempty"`

	// InsertAfterSessionID, when it names an existing session in the
	// same project as the new one, places the new session immediately
	// after it in the display order instead of appending it last.
	// Ignored (append) when empty, unknown, or owned by a different
	// project.
	InsertAfterSessionID string `json:"insert_after_session_id,omitempty"`

	// InitialPrompt is the opening turn for the agent. Agents whose
	// Def.PositionalPrompt is set (Claude, Pi) receive it as a bare
	// argv positional at spawn; an agent whose Def.TypedPrompt is set
	// has it surfaced on SessionInfo.PendingPrompt instead, and it
	// reaches the PTY — unsubmitted, for the user to send — only when
	// a client answers with RESOLVE_PROMPT and paste=true. Hive never
	// places it on its own: no signal here distinguishes an agent's
	// prompt box from its startup gate. Everything else —
	// the plain shell, a custom agent, an explicit Cmd — is handed
	// nothing at all, and the idea it came from is not claimed. See
	// registry.deliveryFor, which is the one decision.
	InitialPrompt string `json:"initial_prompt,omitempty"`

	// IdeaID names the idea this session is being started from. The
	// daemon flips that idea to status=started with session_id set
	// once the prompt has actually been delivered — the GUI cannot do
	// it itself, because CREATE_SESSION is fire-and-forget and nothing
	// correlates the SESSION_EVENT(added) that follows with the
	// request that caused it. Empty for every ordinary create.
	IdeaID string `json:"idea_id,omitempty"`

	// Kind is KindPTY (the default, also when empty) or KindACP.
	Kind string `json:"kind,omitempty"`
	// ACPMode, for an ACP session, asks for one of the agent's ACP
	// modes (agent.ACPSpec.Modes) instead of the user's ceiling for it.
	// One above the ceiling is refused (ErrCodeACPModeAboveCeiling),
	// never lowered. Empty means the ceiling. Persisted, so revive and
	// restart re-apply it, clamped to the ceiling as it is then.
	ACPMode string `json:"acp_mode,omitempty"`

	// SpawnedBy is the principal that created the session, stamped by
	// the daemon from the connection the create arrived on. json:"-"
	// is the point: a client can never claim it, because it is never
	// decoded. See docs/design-docs/acp-workflows.md (trust model).
	SpawnedBy string `json:"-"`

	// ReqID, when non-zero, asks for an ACK{req_id, session_id} as soon
	// as the session entry exists (before the worktree and adapter
	// start), and has any later failure answered by an ERROR carrying it.
	ReqID int `json:"req_id,omitempty"`
	// WorkflowRunID is the workflow run this session belongs to. Plugin
	// connections only: the daemon labels the session's principal
	// "plugin:<id>/workflow:<run>". An integrity label, not a boundary
	// (docs/design-docs/acp-workflows.md).
	WorkflowRunID string `json:"workflow_run_id,omitempty"`
	// ResultSchema, ACP sessions only, is the JSON schema the data of
	// the session's submit_result must satisfy (the workflow IR subset;
	// see internal/acp.CheckSchema). Refused with
	// ErrCodeInvalidResultSchema before any entry exists.
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
}

// Hello is the first frame the client sends after connecting.
type Hello struct {
	Version int    `json:"version"`
	Client  string `json:"client"` // free-form, e.g. "hive/0.2.0"
	// BuildID is the client's link-time build identity (see
	// internal/buildinfo). Omitempty so an older client talking to a
	// newer daemon still parses cleanly; "" means "unknown".
	BuildID string `json:"build_id,omitempty"`

	// v1 fields:
	Mode      Mode        `json:"mode,omitempty"`
	SessionID string      `json:"session_id,omitempty"` // ModeAttach, ModeSession, ModeEvent
	Create    *CreateSpec `json:"create,omitempty"`     // ModeCreate
	// SessionToken proves a ModeSession, ModeEvent or ModePlanReview
	// client is part of SessionID's own process tree: it is the
	// HIVE_SESSION_TOKEN that session was spawned with. The daemon
	// refuses those modes without it (ErrCodeSessionAuthFailed). Never
	// echoed back or logged.
	SessionToken string `json:"session_token,omitempty"`
}

// Welcome is the server's response to Hello. For attach/create modes
// it announces the active session and PTY dimensions so the client
// can size its terminal widget before live data flows. For control
// mode SessionID is empty.
type Welcome struct {
	Version int `json:"version"`
	// BuildID is the daemon's link-time build identity. Same shape
	// and semantics as Hello.BuildID — clients compare to detect a
	// stale daemon that survived a GUI rebuild.
	BuildID string `json:"build_id,omitempty"`
	// Release is the daemon's human-readable release version (see
	// internal/buildinfo.Version) — e.g. "v0.4.2", or "dev" for an
	// unstamped build. Distinct from Version above, which is the
	// integer protocol version. Omitempty so a daemon predating this
	// field still parses; "" means "unknown".
	Release string `json:"release,omitempty"`
	// DaemonContract is the daemon's compatibility generation (see
	// internal/buildinfo.DaemonContract). A client compares it to its
	// own to decide whether a cheap GUI-only reload is enough or a
	// full daemon restart is required. Omitempty so a daemon
	// predating this field still parses; 0 means "unknown", which
	// clients must treat as "restart required" — never as a match.
	DaemonContract int `json:"daemon_contract,omitempty"`
	// BootID is random, chosen once per hived process. A client that
	// remembers (epoch, prompt_id) pairs compares it to tell "the
	// daemon restarted" (ids restart from zero) from anything else.
	BootID    string `json:"boot_id,omitempty"`
	Mode      Mode   `json:"mode,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Cols      int    `json:"cols,omitempty"`
	Rows      int    `json:"rows,omitempty"`
}

// SessionInfo is the public-facing description of one daemon session.
// It is what the client sees in SESSIONS and SESSION_EVENT payloads.
type SessionInfo struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Color          string `json:"color"`
	Order          int    `json:"order"`
	Created        string `json:"created"` // RFC 3339
	Alive          bool   `json:"alive"`
	Agent          string `json:"agent,omitempty"`           // canonical agent ID, "" = generic shell
	ProjectID      string `json:"project_id,omitempty"`      // owning project; "" = unassigned/legacy
	WorktreePath   string `json:"worktree_path,omitempty"`   // absolute path; "" = no worktree
	WorktreeBranch string `json:"worktree_branch,omitempty"` // branch backing the worktree
	LastError      string `json:"last_error,omitempty"`      // human-readable error from last failed Start/Revive
	// PendingPrompt is an opening prompt waiting for the user to place
	// it. Non-empty only for a session started from an idea whose agent
	// takes its prompt by typing rather than as argv. The client shows
	// a paste/dismiss affordance for it; Hive never types it in by
	// itself, because only the user can see whether the agent is at a
	// prompt box or still on a startup gate that would swallow it.
	PendingPrompt string `json:"pending_prompt,omitempty"`
	// PendingWorktreeChoice is a worktree-setup failure waiting for the
	// user to decide what to do about it. Non-nil only between the
	// failure and the answering RESOLVE_WORKTREE_CHOICE. The session
	// exists but has not spawned: it is parked, deliberately visible,
	// and waits indefinitely.
	//
	// Parked as state rather than as a blocked call because the wait is
	// unbounded — see docs/exec-plans/completed/451-*.md. Cleared on
	// resolve and on kill, so a reconnecting client never re-raises a
	// decision the user already made.
	PendingWorktreeChoice *PendingWorktreeChoice `json:"pending_worktree_choice,omitempty"`
	// PendingPlanReview is an agent plan waiting for the user to
	// approve or deny it. Non-nil only while a requester is connected
	// and waiting. Deliberately small: the plan text is fetched with
	// GET_PLAN_REVIEW, because SessionInfo rides every broadcast and a
	// plan can be 128 KiB.
	//
	// Unlike PendingWorktreeChoice this is not a phase: the session is
	// alive and its PTY is live, and the agent's own terminal dialog
	// is on screen at the same time.
	PendingPlanReview *PendingPlanReview `json:"pending_plan_review,omitempty"`
	// Phase is the session's lifecycle phase. Empty means ready (the
	// steady state), which keeps the field omitempty on the wire and
	// makes every entry loaded from disk ready by default. See the
	// Phase* constants below.
	Phase string `json:"phase,omitempty"`
	// Title is the window title the running program most recently set
	// via OSC 0 / OSC 2 — what a shell or agent TUI publishes to say
	// what it is doing right now. Daemon-owned and in-memory only, like
	// Phase: it is read back off the session's VT mirror, never
	// persisted, so a daemon restart simply starts it empty again and a
	// session with no live process reports "". Capped at
	// MaxTitleLen bytes, since the content comes from the child process.
	Title string `json:"title,omitempty"`
	// NeedsAttention is true when the program on this session rang the
	// terminal bell and nobody has looked since. Daemon-owned and
	// in-memory like Phase and Title, so a daemon restart starts every
	// session quiet.
	//
	// It lives on the wire, rather than in each client's head, because
	// more than one client needs it and only one of them holds an
	// attach connection. A GUI window learns about a bell from the PTY
	// stream it is already reading; hivebar has no such stream, and a
	// second GUI window has its own. Deriving it per client meant three
	// answers to one question and no way for the menu bar to have any
	// answer at all.
	NeedsAttention bool `json:"needs_attention,omitempty"`
	// FocusedAt is when a GUI last reported this session as the one the
	// user is looking at (SET_FOCUSED_SESSION), in Unix milliseconds;
	// zero when none has since the daemon started. In-memory only. The
	// newest stamp across sessions is the menu-bar capture HUD's default
	// target (spec 553); a stamp rather than a single focused id means
	// several GUI windows need no arbitration: the latest report wins.
	FocusedAt int64 `json:"focused_at,omitempty"`
	// NotifyWhenIdle is true while the session is armed to ping the
	// user when it next stops working (spec 338). Daemon-owned and
	// in-memory: a daemon restart disarms every session.
	NotifyWhenIdle bool `json:"notify_when_idle,omitempty"`
	// Orchestrator is true when the user granted this session leave to
	// message its siblings (spec 389). Persisted.
	Orchestrator bool `json:"orchestrator,omitempty"`

	// State is what the session is doing right now — see the State*
	// constants. Daemon-owned and in-memory like Phase, Title and
	// NeedsAttention, so a daemon restart starts every session idle.
	//
	// Empty means StateIdle. That is deliberate: it keeps the field
	// omitempty, and it means a client built against this generation
	// reads a daemon built before it as "everything idle" rather than
	// as "everything in an unknown state it must render specially".
	State string `json:"state,omitempty"`
	// StateSource names the tier that produced State — see the
	// StateSource* constants. Clients render the difference, because
	// "the agent told us it is waiting for permission" and "no bytes
	// arrived for two seconds" are not the same claim and should not
	// look the same. Empty means StateSourceHeuristic.
	StateSource string `json:"state_source,omitempty"`
	// LastPrompt is the first thing the user asked this session to do,
	// as reported by the agent. It answers "what is this one for" in a
	// list of ten. Empty when the agent reports nothing (every session
	// on the heuristic tier).
	//
	// Capped at MaxSummaryLen bytes at the boundary, like Title: the
	// content is whatever was typed at a prompt.
	LastPrompt string `json:"last_prompt,omitempty"`
	// LastSummary is what the agent said as it finished its most
	// recent turn, or the error it reported. Same capping rules and
	// same in-memory lifetime as LastPrompt.
	LastSummary string `json:"last_summary,omitempty"`

	// PlanDone / PlanTotal / CurrentTool are the compact activity
	// summary the sidebar row and hivebar render. They ride this
	// existing snapshot rather than the activity ring, so a late
	// joiner is correct with no extra round trip and no client has to
	// read 200 events per session to draw one row.
	//
	// PlanTotal 0 means "no plan" and the row renders exactly as it
	// did before this field existed.
	PlanDone  int `json:"plan_done,omitempty"`
	PlanTotal int `json:"plan_total,omitempty"`
	// CurrentTool is the tool running right now, or empty. Just the
	// name — the derived label lives in the ring.
	CurrentTool string `json:"current_tool,omitempty"`
	// SubagentsRunning counts the agent's subagents that have started
	// and not yet ended. Subagent tool calls never drive CurrentTool,
	// State or the plan; this is the only place they show on the row.
	SubagentsRunning int `json:"subagents_running,omitempty"`
	// PinCount is how many responses the agent has pinned (spec 566).
	// The sidebar badge renders from it; the pins themselves are
	// fetched with GET_PINS.
	PinCount int `json:"pin_count,omitempty"`

	// Kind is KindPTY or KindACP; empty means KindPTY.
	Kind string `json:"kind,omitempty"`
	// KindGen counts the kind switches this session has had since the
	// daemon started (0 for one never switched). A kind alone cannot tell
	// "never touched" from "taken over and handed back"; the pair can.
	KindGen int `json:"kind_gen,omitempty"`
	// SpawnedBy is the principal that created the session ("" = the
	// user): "plugin:<id>", "session:<id>" or "workflow:<run-id>".
	SpawnedBy string `json:"spawned_by,omitempty"`
}

// MaxTitleLen bounds SessionInfo.Title. The title is attacker-influenced
// in the ordinary sense — any program on the PTY can set it to anything —
// and it is rebroadcast to every connected client on change, so it is
// truncated at the boundary rather than trusted. 256 bytes is far more
// than any sane title and far less than a problem.
const MaxTitleLen = 256

// MaxSummaryLen bounds SessionInfo.LastPrompt and LastSummary. Same
// reasoning as MaxTitleLen — the content is supplied by the child
// process or typed by the user and is rebroadcast to every connected
// client — with a larger budget, because a one-line summary of a turn
// is genuinely longer than a window title and is rendered in a
// tooltip rather than a row.
const MaxSummaryLen = 512

// Session states, carried by SessionInfo.State. The daemon owns them;
// clients render them.
//
// The set is deliberately small and answers exactly one question: does
// this session need me, and if not, is it still going? Anything finer
// belongs in LastSummary, which is text, not a state a client has to
// have an icon for.
const (
	// StateIdle is the steady state: alive, nothing running, nobody
	// waiting. It is the empty string so it is also what a client
	// reads from a daemon that predates the field.
	StateIdle = ""
	// StateWorking means the session is producing output or the agent
	// reported it is mid-turn.
	StateWorking = "working"
	// StateWaitingInput means the program wants something typed. On
	// the heuristic tier this is what a terminal bell means.
	StateWaitingInput = "waiting_input"
	// StateWaitingPermission means the agent is blocked on an explicit
	// yes/no. Only the hook and extension tiers can tell this apart
	// from StateWaitingInput; the distinction is the whole reason the
	// tiers exist.
	StateWaitingPermission = "waiting_permission"
	// StateExited means the child process is gone, whatever its exit
	// code. A shell that exits 1 is exited, not StateError.
	StateExited = "exited"
	// StateError is reserved for failures the agent itself reported.
	// Keeping it apart from StateExited is what stops a red dot from
	// meaning "a command returned non-zero once".
	StateError = "error"
)

// State tiers, carried by SessionInfo.StateSource, in increasing order
// of trust.
const (
	// StateSourceHeuristic is derived from the PTY alone: bytes
	// arrived, bytes stopped, a bell rang. Available for every
	// session including plain shells, and never more than a guess —
	// clients say so in the state icon's tooltip ("guessed from
	// terminal output"), which is the only place the tiers look
	// different. The empty string, so it is also what a pre-field
	// daemon reads as.
	StateSourceHeuristic = ""
	// StateSourceHook is reported by the agent's own hook mechanism
	// (Claude Code hooks calling `hived hook`).
	StateSourceHook = "hook"
	// StateSourceExtension is reported by an in-process agent
	// extension (the Hive-shipped Pi extension).
	StateSourceExtension = "extension"
	// StateSourceLaya is the daemon's own classification of the visible
	// screen by a user-run Laya decision model (spec 458). It sits
	// outside the trust order: it only ever fills in for a tier that is
	// absent or has reported nothing new for HookStaleAfter, and any
	// real agent event takes the session straight back. Daemon-only —
	// the event socket rejects it from reporters.
	StateSourceLaya = "laya"
	// StateSourceACP is reported by the agent over the Agent Client
	// Protocol, for KindACP sessions (spec 496). It ranks with
	// StateSourceHook, and unlike it never goes stale: the daemon owns
	// the ACP stream, so a silent stream is a silent agent, not a lost
	// reporter. Daemon-only — the event socket rejects it.
	StateSourceACP = "acp"
	// StateSourceOSC is read from the program's own OSC 7501 status
	// reports in the PTY stream (spec 517). It is the lowest-trust
	// reported tier: PTY bytes can be forged by anything that writes to
	// the terminal, so it fills gaps and never overrides a fresh hook,
	// extension or ACP report (the one exception is Esc, which hooks
	// cannot report). Daemon-only — the event socket rejects it.
	StateSourceOSC = "osc"
)

// Session lifecycle phases, carried by SessionInfo.Phase. The daemon
// owns them; clients render them. They are in-memory only — nothing
// persists a phase, so a daemon restart can never strand a session in
// a transient one.
//
//	create:  starting → fetching → worktree → spawning → ready
//	kill:    ready → checking → closing → (removed)
//	restart: ready → restarting → ready
//	boot:    reviving → spawning → ready (sessions restored from disk)
//
// A session is attachable only when Alive is true AND Phase is ready.
// SESSION_EVENT(added) means "the entry exists", not "you may attach".
const (
	PhaseReady      = ""           // steady state; attachable when Alive
	PhaseStarting   = "starting"   // entry registered, nothing spawned yet
	PhaseFetching   = "fetching"   // git fetch origin, ahead of the worktree add
	PhaseWorktree   = "worktree"   // git worktree add + agent-config linking
	PhaseSpawning   = "spawning"   // forking the PTY / shell
	PhaseChecking   = "checking"   // kill: checking the worktree for uncommitted changes
	PhaseClosing    = "closing"    // kill: PTY teardown + worktree removal
	PhaseRestarting = "restarting" // restart: PTY recycled in place
	PhaseReviving   = "reviving"   // daemon boot: restored session waiting its turn to respawn
	// PhaseBlocked: worktree setup failed and the session is parked on
	// a user decision (see PendingWorktreeChoice). Distinct from the
	// other create phases because it is not progress — nothing advances
	// until the user answers, and the UI must say so rather than show a
	// spinner forever.
	PhaseBlocked = "blocked"
)

// ListSessionsReq is the LIST_SESSIONS payload (currently empty).
type ListSessionsReq struct{}

// SessionsResp is the SESSIONS payload returned in response to LIST_SESSIONS.
type SessionsResp struct {
	Sessions []SessionInfo `json:"sessions"`
}

// KillSessionReq is the KILL_SESSION payload. Force=true tells the
// daemon to skip the dirty-worktree pre-flight only. It discards
// nothing: a worktree holding work is still kept on disk. Only
// RemoveWorktree deletes the worktree, whatever it holds.
type KillSessionReq struct {
	SessionID string `json:"session_id"`
	Force     bool   `json:"force,omitempty"`
	// RemoveWorktree deletes the session's worktree as part of the
	// close, instead of leaving it behind for the worktree browser.
	// Done daemon-side rather than as a follow-up REMOVE_WORKTREE from
	// the client: the worktree is occupied until this very session is
	// gone, so a second round trip would race its own teardown and be
	// refused as in-use.
	RemoveWorktree bool `json:"remove_worktree,omitempty"`
	// ReqID asks for an ACK once the session is gone.
	ReqID int `json:"req_id,omitempty"`
}

// RestoreSessionReq is the RESTORE_SESSION payload. SessionID is the
// id of a session closed earlier; empty means "the most recently
// closed one", which is what the reopen-last affordance sends so the
// client does not have to LIST_CLOSED first and then race a prune.
type RestoreSessionReq struct {
	SessionID string `json:"session_id,omitempty"`
}

// ListClosedReq is the LIST_CLOSED payload.
type ListClosedReq struct{}

// ClosedResp is the CLOSED payload: the sessions that can still be
// reopened, most recently closed first.
type ClosedResp struct {
	Closed []ClosedSessionInfo `json:"closed"`
}

// ClosedSessionInfo describes one restorable session. Deliberately
// thinner than SessionInfo — nothing here is live, so there is no
// phase, no alive flag and no title to report.
type ClosedSessionInfo struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name"`
	Color          string `json:"color,omitempty"`
	Agent          string `json:"agent,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
	ClosedAt       string `json:"closed_at"`
	// HasPatch reports that a recovery patch of the worktree's
	// uncommitted state was saved when this session was closed.
	HasPatch bool `json:"has_patch,omitempty"`
}

// ArchiveSessionReq is the ARCHIVE_SESSION payload: stop the session
// and keep a durable record of it. Unlike KILL_SESSION it never touches
// the worktree and never asks about uncommitted work.
type ArchiveSessionReq struct {
	SessionID string `json:"session_id"`
	// ReqID asks for an ACK{req_id, session_id} after the ARCHIVED
	// refresh. A request without one is answered exactly as before.
	ReqID int `json:"req_id,omitempty"`
	// ExpectedKind, when set (KindACP or KindPTY), makes the daemon refuse
	// with kind_mismatch if the session's kind differs at archive time: a
	// plugin that listed it as acp must not archive a terminal the user
	// has since taken over.
	ExpectedKind string `json:"expected_kind,omitempty"`
	// ExpectedKindGen, when set with ExpectedKind, must equal the session's
	// SessionInfo.KindGen too: a session taken over and handed back is
	// acp again but is no longer the one the caller listed. Absent means
	// the generation is not checked.
	ExpectedKindGen *int `json:"expected_kind_gen,omitempty"`
}

// ListArchivedReq is the LIST_ARCHIVED payload.
type ListArchivedReq struct{}

// ArchivedResp is the ARCHIVED payload: every archived session, most
// recently archived first.
type ArchivedResp struct {
	Archived []ArchivedSessionInfo `json:"archived"`
}

// ArchivedSessionInfo describes one archived session. ProjectName is a
// snapshot taken at archive time, so a list can still group sessions
// whose project has since been deleted.
type ArchivedSessionInfo struct {
	SessionID      string `json:"session_id"`
	Name           string `json:"name"`
	Color          string `json:"color,omitempty"`
	Agent          string `json:"agent,omitempty"`
	ProjectID      string `json:"project_id,omitempty"`
	ProjectName    string `json:"project_name,omitempty"`
	WorktreeBranch string `json:"worktree_branch,omitempty"`
	ArchivedAt     string `json:"archived_at"`
}

// UnarchiveSessionReq is the UNARCHIVE_SESSION payload. SessionID is
// required: unlike RESTORE_SESSION there is no "latest" shorthand.
type UnarchiveSessionReq struct {
	SessionID string `json:"session_id"`
}

// DeleteArchivedReq is the DELETE_ARCHIVED payload: discard an
// archived record for good. RemoveWorktree also deletes the session's
// worktree (only a hive-managed one no other session or record holds);
// Force allows that when the worktree has uncommitted changes.
type DeleteArchivedReq struct {
	SessionID      string `json:"session_id"`
	RemoveWorktree bool   `json:"remove_worktree,omitempty"`
	Force          bool   `json:"force,omitempty"`
}

// RestoredResp is the SESSION_RESTORED payload: what the restore could
// NOT bring back. Sent after the session's "added" event so a client
// can render the tile first and then explain the gaps.
//
// Every field is a degradation, so an all-false payload means a clean
// undo. Scrollback is absent from this list because it is never
// restorable — the UI says so unconditionally rather than per-restore.
type RestoredResp struct {
	SessionID string `json:"session_id"`
	// ProjectReassigned: the original project was deleted, so the
	// session came back in the default project.
	ProjectReassigned bool `json:"project_reassigned,omitempty"`
	// WorktreeRecreated: the directory was gone and was rebuilt from
	// the surviving branch. Committed work is back; uncommitted is not.
	WorktreeRecreated bool `json:"worktree_recreated,omitempty"`
	// WorktreeLost: no worktree could be restored; the session runs in
	// the project directory instead.
	WorktreeLost bool `json:"worktree_lost,omitempty"`
	// ConversationLost: the agent had no pinned conversation id, so it
	// came back as a fresh conversation.
	ConversationLost bool `json:"conversation_lost,omitempty"`
	// AgentFellBack: the session's agent is no longer in the catalog
	// (a custom agent deleted since), so it came back as a shell.
	AgentFellBack bool `json:"agent_fell_back,omitempty"`
	// PatchPath is where the recovery patch for a deleted worktree was
	// saved, "" when there is none.
	PatchPath string `json:"patch_path,omitempty"`
	// PatchSkipped: there WAS uncommitted work at close time but it
	// exceeded the patch cap and was not saved. Distinct from an empty
	// PatchPath, which means nothing was at stake.
	PatchSkipped bool `json:"patch_skipped,omitempty"`
}

// RestartSessionReq is the RESTART_SESSION payload. The daemon
// terminates the agent process in place (preserving the session
// entry, its name/color/order/worktree) and respawns it using the
// agent's ResumeCmd if defined, otherwise its Cmd.
type RestartSessionReq struct {
	SessionID string `json:"session_id"`
	// ReqID asks for an ACK{req_id, session_id} once the restart
	// succeeded; a failure is restart_failed carrying it.
	ReqID int `json:"req_id,omitempty"`
}

// UpdateSessionReq mutates session metadata. Pointer fields are
// "omit if not setting". Order is *int because 0 is a valid value
// and we need to distinguish "no change" from "set to zero".
type UpdateSessionReq struct {
	SessionID string  `json:"session_id"`
	Name      *string `json:"name,omitempty"`
	Color     *string `json:"color,omitempty"`
	Order     *int    `json:"order,omitempty"`
	ProjectID *string `json:"project_id,omitempty"` // reassign session
	// NeedsAttention clears (or, in principle, sets) the bell flag.
	// The client that focuses a session is the only thing that knows
	// the user has now looked at it, so clearing is a client-driven
	// update rather than something the daemon can infer.
	NeedsAttention *bool `json:"needs_attention,omitempty"`
	// NotifyWhenIdle arms (true) or disarms (false) the one-shot "tell
	// me when this session stops working" bell (spec 338).
	NotifyWhenIdle *bool `json:"notify_when_idle,omitempty"`
	// Orchestrator grants (true) or revokes (false) the session's leave
	// to message its siblings (spec 389). Control connections only; a
	// plugin is refused.
	Orchestrator *bool `json:"orchestrator,omitempty"`
}

// SessionEventKind enumerates the kinds carried by SESSION_EVENT.
const (
	SessionEventAdded   = "added"
	SessionEventRemoved = "removed"
	SessionEventUpdated = "updated"
	// SessionEventTitle reports that the program running on the session
	// changed its window title (SessionInfo.Title). Deliberately NOT an
	// "updated": that kind means the daemon's own view of the session
	// changed — a rename, a reorder, a phase transition, a death — and
	// clients treat it as authoritative state worth a full re-render. A
	// title change is neither authoritative nor rare: it is the child
	// process redrawing, at whatever rate it likes. Sharing a kind would
	// make every existing consumer tolerate that churn, and make the
	// event stream nondeterministic for anything asserting on it.
	//
	// Clients that do not know this kind ignore it and simply show no
	// titles, so the field and the kind are both additive.
	SessionEventTitle = "title"
	// SessionEventAttention reports that SessionInfo.NeedsAttention
	// changed. Kept apart from "updated" for the same reason "title"
	// is: it is driven by the child process, not by the daemon's own
	// view of the session, and consumers that re-render everything on
	// "updated" should not be made to do so on every bell.
	SessionEventAttention = "attention"
	// SessionEventState reports that SessionInfo.State (or any of the
	// text that travels with it) changed. Kept apart from "updated"
	// for the same reason "title" and "attention" are: it is driven by
	// the child process rather than by the daemon's own view of the
	// session, and it fires as often as an agent changes what it is
	// doing. Consumers that re-render the world on "updated" must not
	// be made to do so on every turn.
	SessionEventState = "state"
	// SessionEventFocus reports that a GUI focused the session, so
	// SessionInfo.FocusedAt moved (spec 553). Kept apart from "updated"
	// for the same reason "title" is: it follows the user's clicks, and
	// consumers that re-render the world on "updated" must not.
	SessionEventFocus = "focus"
	// SessionEventIdlePing reports that a session armed with
	// NotifyWhenIdle just stopped working (spec 338). The payload is the
	// session's SessionInfo with NotifyWhenIdle already cleared. Clients
	// that do not know the kind ignore it. Every attached client
	// receives it; a client fires its desktop notification with the
	// session id as the tag so the OS collapses duplicates.
	SessionEventIdlePing = "idle_ping"
)

// AgentEvent is the payload of FrameAgentEvent — the only frame type a
// ModeEvent connection carries. It carries one observation from an agent's
// hook or extension tier (`hived hook`, or the Pi extension) about
// what the session it is running is doing right now.
type AgentEvent struct {
	SessionID string `json:"session_id"`
	// Kind is one of AgentEventKinds; see agentstate.Machine.Apply for
	// what each does to the session's state.
	Kind string `json:"kind"`
	// Source names the reporting tier: StateSourceHook or
	// StateSourceExtension. Anything else is refused.
	Source string `json:"source"`
	// Text is prompt/summary/error text, capped at MaxSummaryLen by the
	// daemon (truncated, not rejected — same reasoning as Title).
	Text string `json:"text,omitempty"`
	// At is when the reporter observed this, RFC3339Nano. Empty or
	// unparseable falls back to the daemon's own time.Now() rather than
	// being refused — a clock the daemon does not control should not be
	// able to drop an otherwise-valid event.
	At string `json:"at,omitempty"`

	// Tool, Target, CallID and OK carry AgentEventToolStart /
	// AgentEventToolEnd. Every one is optional, so an AgentEvent from a
	// reporter that predates them round-trips unchanged.
	//
	// Tool is the agent's own spelling of the tool name ("Bash",
	// "Edit"; Pi's are lowercase). Not normalised: the vocabularies
	// genuinely differ and flattening them would lose which agent ran
	// what.
	Tool string `json:"tool,omitempty"`
	// Target is the DERIVED label — a basename, a command head, a URL
	// host — never a raw argument. The reporter derives it and sends
	// only this; see the privacy rule in
	// docs/design-docs/agent-activity.md. Capped at MaxTargetLen.
	Target string `json:"target,omitempty"`
	// CallID pairs a tool_start with its tool_end. On the Claude side
	// this is the hook payload's tool_use_id; on the Pi side it is
	// toolCallId. Empty when the reporter did not supply one — the
	// event is still recorded, it simply never pairs and carries no
	// duration. Pairing by Tool is NOT a fallback: agents run tools in
	// parallel and two concurrent Bash calls are indistinguishable by
	// name.
	CallID string `json:"call_id,omitempty"`
	// OK reports whether a finished tool succeeded. A pointer because
	// "absent" and "false" are different answers and omitempty on a
	// bool cannot tell them apart.
	OK *bool `json:"ok,omitempty"`

	// AgentID / AgentType tag an event that happened inside one of the
	// agent's subagents (Claude's agent_id / agent_type hook fields).
	// Empty on the main thread. Only tool, plan and subagent kinds carry
	// them: a tagged event is recorded but never moves the session's
	// state, current tool, plan or plan-step tally, because a subagent's
	// work runs beside the parent's turn and can outlive it.
	AgentID   string `json:"agent_id,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	// RunningAgents rides AgentEventTurnEnd: the ids of the subagents
	// still running when the turn ended, from Claude's Stop
	// background_tasks. nil means the reporter did not say, and changes
	// nothing; an empty list means none are running. It heals a
	// subagent_end the daemon never received.
	RunningAgents *[]string `json:"running_agents,omitempty"`

	// Items carries AgentEventPlan — the agent's whole plan, replacing
	// any previous one wholesale — or AgentEventPlanItem, where each
	// item is merged into the existing plan by ID.
	Items []PlanItem `json:"items,omitempty"`

	// Instance and Seq order the Pi extension's state-bearing reports
	// exactly (spec 423). Instance is minted each time the extension
	// loads; Seq counts that instance's state-bearing events from 1.
	// The extension re-sends its latest one every few seconds, so a
	// lost report heals: the daemon applies a key it has not seen and
	// treats a seen one as proof of life only — which is also why a
	// wait the user cleared stays cleared.
	//
	// Both or neither, and only on StateSourceExtension. plan, ping and
	// session_end are never keyed; they keep the timestamp ordering.
	Instance string `json:"instance,omitempty"`
	Seq      uint64 `json:"seq,omitempty"`
}

// PlanItem is one step of an agent's plan, as reported by its tier —
// a Claude TodoWrite call, or Pi's Hive-registered todo tool.
type PlanItem struct {
	// ID is the agent's own identifier for the step, when it has one.
	// Claude's task tools do (TaskCreate assigns it); TodoWrite does
	// not. An item with an ID can be updated in place by a later
	// AgentEventPlanItem; an item without one can only be replaced as
	// part of a whole plan.
	ID string `json:"id,omitempty"`
	// Text is the step as the agent worded it, capped at MaxPlanTextLen.
	// On an AgentEventPlanItem an empty Text means "unchanged", because
	// a status-only TaskUpdate carries no text.
	Text string `json:"text"`
	// Status is one of PlanStatus*. An unrecognised status from the
	// reporter is coerced to PlanStatusPending rather than dropped:
	// losing a step entirely is worse than mislabelling one.
	Status string `json:"status"`
	// Tools counts the tool calls made while this step was active. It
	// lives on the item, NOT derived from the event ring, because the
	// ring evicts and a count derived from it would silently shrink.
	Tools int `json:"tools,omitempty"`
}

// Plan item statuses.
const (
	PlanStatusPending = "pending"
	PlanStatusActive  = "active"
	PlanStatusDone    = "done"
	// PlanStatusDeleted is valid ONLY on an AgentEventPlanItem, where it
	// removes the step with that ID. It is never stored, so it is not in
	// PlanStatuses.
	PlanStatusDeleted = "deleted"
)

// PlanStatuses is the validation allowlist for PlanItem.Status.
var PlanStatuses = map[string]bool{
	PlanStatusPending: true,
	PlanStatusActive:  true,
	PlanStatusDone:    true,
}

// Activity caps. MaxTargetLen is far below MaxSummaryLen because a
// derived label is a basename or a command head, and a long one is a
// sign the derivation over-captured rather than a label worth keeping.
const (
	MaxTargetLen   = 120
	MaxPlanTextLen = 200
	MaxPlanItems   = 100
	// MaxToolNameLen bounds AgentEvent.Tool. Real names are short — the
	// longest in practice are MCP tools like
	// mcp__claude-in-chrome__read_console_messages, about 45 bytes.
	MaxToolNameLen = 128
	// MaxActivityIDLen bounds AgentEvent.CallID and PlanItem.ID. Claude's
	// tool_use_id is about 30 bytes (toolu_…), and task IDs are small
	// integers.
	MaxActivityIDLen = 128
	// MaxRunningAgents bounds AgentEvent.RunningAgents and the number of
	// subagents the daemon tracks per session.
	MaxRunningAgents = 32
)

// ToolEvent is one tool call as the daemon recorded it. Durations are
// computed from the daemon's own clock across the CallID pair, never
// from the two reporter timestamps, which can straddle a clock
// adjustment.
type ToolEvent struct {
	Tool   string `json:"tool"`
	Target string `json:"target,omitempty"`
	CallID string `json:"call_id,omitempty"`
	// AgentID / AgentType are set when the call ran inside a subagent,
	// so a timeline can nest it under the parent's Agent call.
	AgentID   string `json:"agent_id,omitempty"`
	AgentType string `json:"agent_type,omitempty"`
	// StartedAt / EndedAt are RFC3339Nano, daemon clock. StartedAt is
	// empty for an end that never paired with a start.
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
	// DurationMS is set only when both ends are known.
	DurationMS int64 `json:"duration_ms,omitempty"`
	// OK is nil while the tool is still running.
	OK *bool `json:"ok,omitempty"`
	// PlanIdx is the plan item that was active when this started, or
	// -1 when there was no plan.
	PlanIdx int `json:"plan_idx"`
}

// ActivityMsg is the ACTIVITY payload. One struct serves both
// directions: the answer to GET_ACTIVITY (Full=true, the whole stored
// ring plus the current plan) and each delta that follows. Two payload
// shapes on one subject would make every reader branch for no gain.
type ActivityMsg struct {
	SessionID string `json:"session_id"`
	// Events is the whole ring when Full, or the single changed event
	// on a delta.
	Events []ToolEvent `json:"events,omitempty"`
	// Plan is the current plan snapshot, sent whenever it changed (and
	// always when Full). Not omitempty, because an emptied plan must be
	// told apart from an unchanged one: null means unchanged, [] means
	// the plan is now empty.
	Plan []PlanItem `json:"plan"`
	// Full distinguishes a GET_ACTIVITY answer from a delta.
	Full bool `json:"full,omitempty"`
	// StaleAt is the daemon-clock instant (RFC3339Nano, UTC) past which
	// this session's tier counts as silent: its last accepted report
	// plus agentstate.HookStaleAfter. Set on every frame; empty on the
	// heuristic tier. It is monotonic per session, so clients also use
	// it to order a snapshot against deltas. It means stale only while
	// the session is working — a tier at rest is silent by design.
	StaleAt string `json:"stale_at,omitempty"`
}

// GetActivityReq is the GET_ACTIVITY payload — issued when a panel or
// activity tile first renders, so nobody pays for the whole ring of
// every session at connect. Clients track the deltas afterwards.
type GetActivityReq struct {
	SessionID string `json:"session_id"`
}

// AgentEvent kinds. These are the wire spelling of agentstate.Kind*;
// kept as separate string constants (rather than importing agentstate,
// which would make the domain package depend on the wire format it is
// deliberately ignorant of) but must stay byte-identical to it.
const (
	AgentEventPrompt             = "prompt"
	AgentEventTurnEnd            = "turn_end"
	AgentEventIdle               = "idle"
	AgentEventWaitingInput       = "waiting_input"
	AgentEventWaitingPermission  = "waiting_permission"
	AgentEventPing               = "ping"
	AgentEventPermissionResolved = "permission_resolved"
	AgentEventError              = "error"
	AgentEventSessionEnd         = "session_end"
	// Tool and plan reporting. AgentEventToolStart and
	// AgentEventToolEnd keep the working-state effect that the
	// collapsed AgentEventPermissionResolved used to carry: a tool
	// running means the agent is working.
	AgentEventToolStart = "tool_start"
	AgentEventToolEnd   = "tool_end"
	AgentEventPlan      = "plan"
	// AgentEventPlanItem updates individual plan steps by ID rather than
	// replacing the plan. Claude's task tools report one task per call —
	// TaskCreate adds one, TaskUpdate changes one field of one — and the
	// hook that observes them is a fresh process per event with no
	// memory of the list, so the daemon is the only place the plan can
	// be assembled.
	AgentEventPlanItem = "plan_item"
	// AgentEventSubagentStart / AgentEventSubagentEnd bracket one
	// subagent's run, keyed by AgentID. They change no state; the
	// daemon counts them into SessionInfo.SubagentsRunning.
	AgentEventSubagentStart = "subagent_start"
	AgentEventSubagentEnd   = "subagent_end"
)

// AgentEventKinds is the validation allowlist for AgentEvent.Kind, the
// same pattern as ClientCommands: an unrecognised kind is refused
// rather than applied, since Apply's tolerant-parsing fallback (ping)
// is for a hook the machine already trusts, not for anything on the
// wire.
var AgentEventKinds = map[string]bool{
	AgentEventPrompt:             true,
	AgentEventTurnEnd:            true,
	AgentEventIdle:               true,
	AgentEventWaitingInput:       true,
	AgentEventWaitingPermission:  true,
	AgentEventPing:               true,
	AgentEventPermissionResolved: true,
	AgentEventError:              true,
	AgentEventSessionEnd:         true,
	AgentEventToolStart:          true,
	AgentEventToolEnd:            true,
	AgentEventPlan:               true,
	AgentEventPlanItem:           true,
	AgentEventSubagentStart:      true,
	AgentEventSubagentEnd:        true,
}

// SessionEvent is the SESSION_EVENT payload, broadcast to every
// control connection on any registry change.
type SessionEvent struct {
	Kind    string      `json:"kind"`
	Session SessionInfo `json:"session"`
}

// --- Phase 4: projects ---

// ProjectInfo is the public-facing description of one project.
type ProjectInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Cwd     string `json:"cwd,omitempty"`
	Order   int    `json:"order"`
	Created string `json:"created"` // RFC 3339
	// WorktreeLabels are the user-authored names of this project's
	// worktree groups, keyed by the session worktree path they were set
	// against. The label rides the project rather than the session
	// because it is not per-session: a worktree has one name and any
	// number of sessions, and Entry.Info() has no route back to the
	// owning project anyway.
	WorktreeLabels map[string]string `json:"worktree_labels,omitempty"`
	// RunWorktreeHooks: the repo's own git hooks (post-checkout, e.g.
	// husky or npm install) run when the daemon creates a worktree for
	// this project. Off by default: they run as the daemon, outside any
	// agent sandbox.
	RunWorktreeHooks bool `json:"run_worktree_hooks,omitempty"`
	// FolderTrusted: the user trusts this folder's agent config (Claude
	// hooks, .mcp.json servers, apiKeyHelper; Codex, Pi and Gemini
	// folder config). Off by default for a new project. A worktree
	// inherits it only when its agent config, as it is on disk, equals
	// that of a trusted commit: its merge-base with the project's
	// default ref, or a commit the user granted (TRUST_WORKTREE) that
	// HEAD descends from.
	FolderTrusted bool `json:"folder_trusted,omitempty"`
	// RevokedWorktrees lists worktree paths that were trusted before
	// explicit folder trust and failed that rule when the project was
	// migrated. Each is shown once, on its row, until the user answers
	// TRUST_WORKTREE for it.
	RevokedWorktrees []string `json:"revoked_worktrees,omitempty"`
	// RevokedHeads maps a RevokedWorktrees path to the commit the daemon
	// last saw checked out there: what the question shows, and what a
	// TRUST_WORKTREE grant must name.
	RevokedHeads map[string]string `json:"revoked_heads,omitempty"`
}

// ListProjectsReq is the LIST_PROJECTS payload (currently empty).
type ListProjectsReq struct{}

// ProjectsResp is the PROJECTS payload returned in response to
// LIST_PROJECTS or pushed unsolicited as the initial control snapshot.
type ProjectsResp struct {
	Projects []ProjectInfo `json:"projects"`
}

// CreateProjectReq is the CREATE_PROJECT payload.
type CreateProjectReq struct {
	Name  string `json:"name,omitempty"`
	Color string `json:"color,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	// RunWorktreeHooks: see ProjectInfo.RunWorktreeHooks.
	RunWorktreeHooks bool `json:"run_worktree_hooks,omitempty"`
	// FolderTrusted: see ProjectInfo.FolderTrusted.
	FolderTrusted bool `json:"folder_trusted,omitempty"`
}

// KillProjectReq is the KILL_PROJECT payload. KillSessions=true kills
// all sessions in the project; otherwise they are reassigned to the
// default project (and thus survive the project removal).
type KillProjectReq struct {
	ProjectID    string `json:"project_id"`
	KillSessions bool   `json:"kill_sessions,omitempty"`
	// DeleteIdeas is the force flag for the project_has_ideas
	// refusal. Deleting a project always deletes its ideas — nothing
	// else can reach them once the project card is gone — so the
	// daemon refuses first when any are still open and the client
	// retries with this set after confirming.
	DeleteIdeas bool `json:"delete_ideas,omitempty"`
}

// UpdateProjectReq mutates project metadata. Pointer fields opt in.
type UpdateProjectReq struct {
	ProjectID string  `json:"project_id"`
	Name      *string `json:"name,omitempty"`
	Color     *string `json:"color,omitempty"`
	Cwd       *string `json:"cwd,omitempty"`
	Order     *int    `json:"order,omitempty"`
	// RunWorktreeHooks: see ProjectInfo.RunWorktreeHooks.
	RunWorktreeHooks *bool `json:"run_worktree_hooks,omitempty"`
	// FolderTrusted: see ProjectInfo.FolderTrusted. A Cwd change without
	// it resets the project to untrusted: trust was given to a folder,
	// not to the project's name.
	FolderTrusted *bool `json:"folder_trusted,omitempty"`
}

// ProjectEventKind enumerates the kinds carried by PROJECT_EVENT.
const (
	ProjectEventAdded   = "added"
	ProjectEventRemoved = "removed"
	ProjectEventUpdated = "updated"
)

// ProjectEvent is the PROJECT_EVENT payload, broadcast to every
// control connection on any project change.
type ProjectEvent struct {
	Kind    string      `json:"kind"`
	Project ProjectInfo `json:"project"`
}

// --- Ideas ---

// MaxIdeaText bounds one idea's text. Generous for a note typed into
// a one-line sheet, small enough that the flat ideas/ directory stays
// cheap to load at boot.
const MaxIdeaText = 4 << 10 // 4 KiB

// Idea kinds. Validated daemon-side; an unknown kind is refused.
const (
	IdeaKindIdea     = "idea"
	IdeaKindBug      = "bug"
	IdeaKindFeedback = "feedback"
)

// IdeaKinds is the closed set IdeaKind* enumerates.
var IdeaKinds = map[string]bool{
	IdeaKindIdea:     true,
	IdeaKindBug:      true,
	IdeaKindFeedback: true,
}

// Idea statuses. "started" means a session was started from the idea;
// "done" is the user marking it handled. An idea outlives the session
// started from it — closing that session does not move it to done.
const (
	IdeaStatusOpen    = "open"
	IdeaStatusStarted = "started"
	IdeaStatusDone    = "done"
)

// IdeaStatuses is the closed set IdeaStatus* enumerates.
var IdeaStatuses = map[string]bool{
	IdeaStatusOpen:    true,
	IdeaStatusStarted: true,
	IdeaStatusDone:    true,
}

// IdeaInfo is the public-facing description of one idea. It is
// deliberately not the whole persisted record: registry.IdeaFile also
// carries external_ref, which nothing renders yet.
type IdeaInfo struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	Status    string `json:"status"`
	Created   string `json:"created"` // RFC 3339
	Updated   string `json:"updated"` // RFC 3339
	// SourceSessionID is the session the idea was filed from, when it
	// was filed from one. Only a provenance breadcrumb — the idea is
	// owned by the project and outlives that session.
	SourceSessionID string `json:"source_session_id,omitempty"`
	// SessionID is the session started from this idea, set together
	// with Status=started.
	SessionID string `json:"session_id,omitempty"`
}

// ListIdeasReq is the LIST_IDEAS payload. An empty ProjectID asks for
// every project's ideas.
type ListIdeasReq struct {
	ProjectID string `json:"project_id,omitempty"`
}

// IdeasResp is the IDEAS payload, newest first.
type IdeasResp struct {
	Ideas []IdeaInfo `json:"ideas"`
}

// AddIdeaReq is the ADD_IDEA payload.
//
// ProjectID is optional: when empty the daemon resolves it from the
// live registry entry for SessionID, so an idea filed after a session
// was reassigned lands in the project the session is in NOW rather
// than the one it spawned in. Neither field set is an error.
type AddIdeaReq struct {
	SessionID string `json:"session_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Kind      string `json:"kind,omitempty"` // empty = IdeaKindIdea
	Text      string `json:"text"`
}

// UpdateIdeaReq mutates one idea. Pointer fields opt in, matching
// UpdateProjectReq. SessionID rides along with a Status change to
// "started".
//
// Kind and ProjectID are here because the capture sheet pre-fills the
// project from whatever session was focused, so filing into the wrong
// one is the default behaviour being wrong rather than user error —
// and an idea that can only be corrected by deleting and retyping it
// punishes the note-taking this feature exists to encourage. Both are
// validated by the registry against the same closed sets AddIdea uses.
type UpdateIdeaReq struct {
	ID        string  `json:"id"`
	Text      *string `json:"text,omitempty"`
	Status    *string `json:"status,omitempty"`
	SessionID *string `json:"session_id,omitempty"`
	Kind      *string `json:"kind,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
}

// ResolvePromptReq settles a session's pending opening prompt.
//
// Paste writes it into the PTY (unsubmitted — the user presses Enter);
// false discards it. Either way the pending prompt is cleared, so the
// affordance disappears and cannot fire twice.
//
// The daemon does the writing, not the client: the GUI never opens a
// PTY (DESIGN.md), and routing it here keeps one code path for "what
// text does this session's agent receive".
type ResolvePromptReq struct {
	SessionID string `json:"session_id"`
	Paste     bool   `json:"paste"`
}

// Kinds of worktree setup failure a session can be parked on.
const (
	// WorktreeChoiceFetchFailed: `git fetch origin` failed, so the
	// cached upstream ref may be behind the real remote.
	WorktreeChoiceFetchFailed = "fetch_failed"
	// WorktreeChoiceCreateFailed: `git worktree add` itself failed.
	WorktreeChoiceCreateFailed = "create_failed"
)

// Answers to a PendingWorktreeChoice.
const (
	// WorktreeChoiceCancel abandons the create: no session, no worktree.
	WorktreeChoiceCancel = "cancel"
	// WorktreeChoiceRetry re-runs the step that failed.
	WorktreeChoiceRetry = "retry"
	// WorktreeChoiceProceed accepts the degraded outcome the failure
	// implies — branching from the cached ref for fetch_failed, or a
	// plain session in the project directory for create_failed. It is
	// what used to happen silently, and now only happens when the user
	// says so.
	WorktreeChoiceProceed = "proceed"
)

// PendingWorktreeChoice describes a worktree setup failure the user
// must resolve before the session can start.
//
// It carries git's own words rather than a paraphrase: the user is
// being asked to judge whether a stale base is acceptable, and
// "could not resolve hostname" versus "connection timed out" changes
// that answer.
type PendingWorktreeChoice struct {
	// ParkID identifies THIS park. A session can park again (a retry
	// that fails differently), and an answer composed against the old
	// question must not be applied to the new one — "proceed" means
	// different things for a fetch failure and an add failure. The
	// daemon ignores a resolve whose ParkID does not match.
	ParkID string `json:"park_id,omitempty"`
	// Kind is WorktreeChoiceFetchFailed or WorktreeChoiceCreateFailed.
	Kind string `json:"kind"`
	// Message is git's stderr, trimmed, credential-scrubbed and capped
	// at MaxWorktreeChoiceMessage. It is remote-influenced text held
	// for an indefinite park and re-serialised into every SessionInfo
	// broadcast, so it is bounded at the source like Title and
	// LastSummary are.
	Message string `json:"message"`
	// Branch is the branch that was being created.
	Branch string `json:"branch,omitempty"`
	// CachedRef is the upstream ref that would be used if the user
	// proceeds (e.g. "origin/main"). Empty when none resolved.
	CachedRef string `json:"cached_ref,omitempty"`
	// CachedTip is the commit CachedRef points at. Empty when unknown.
	CachedTip string `json:"cached_tip,omitempty"`
	// CachedTipAgeSecs is how old that commit is, in seconds. Zero
	// means unknown, which clients render as "unknown age" rather than
	// "brand new".
	CachedTipAgeSecs int64 `json:"cached_tip_age_secs,omitempty"`
}

// MaxWorktreeChoiceMessage caps PendingWorktreeChoice.Message. Long
// enough for git's multi-line auth and DNS failures, which is what the
// user reads to judge whether a stale base is acceptable.
const MaxWorktreeChoiceMessage = 2000

// ResolveWorktreeChoiceReq answers a PendingWorktreeChoice.
//
// Resolving a session that is not parked is a no-op, not an error: two
// GUI windows can race to answer the same dialog, and the loser must
// not see a failure for a decision that was made correctly once.
type ResolveWorktreeChoiceReq struct {
	SessionID string `json:"session_id"`
	// Choice is WorktreeChoiceCancel, WorktreeChoiceRetry or
	// WorktreeChoiceProceed.
	Choice string `json:"choice"`
	// ParkID echoes PendingWorktreeChoice.ParkID. Empty means "answer
	// whatever is parked", which is what a client too old to send it
	// does; a non-empty value that does not match the current park is
	// ignored, so an answer to a superseded question cannot be applied
	// under its new meaning.
	ParkID string `json:"park_id,omitempty"`
}

// Plan review sources: which agent tier asked.
const (
	PlanReviewSourceClaude = "claude"
	PlanReviewSourcePi     = "pi"
)

// Plan review statuses, carried by PLAN_REVIEW_DECISION.
const (
	// PlanReviewApprove and PlanReviewDeny are the user's answers.
	// They are also the only values RESOLVE_PLAN_REVIEW accepts.
	PlanReviewApprove = "approve"
	PlanReviewDeny    = "deny"
	// PlanReviewDisabled: plan review is off in Hive's settings.
	PlanReviewDisabled = "disabled"
	// PlanReviewExternal: another reviewer (plannotator, …) owns
	// ExitPlanMode for this session, so Hive stays out of the way.
	PlanReviewExternal = "external"
	// PlanReviewNoClient: nothing that can answer is connected — no
	// GUI ever attached, or the last one left mid-review. The
	// requester falls back to its own terminal approval.
	PlanReviewNoClient = "no_client"
	// PlanReviewCancelled: the review was withdrawn — a newer request
	// for the same session replaced it, the session ended, or the
	// daemon is stopping.
	PlanReviewCancelled = "cancelled"
	// PlanReviewInvalid: the request itself was refused (empty or
	// oversize plan, unknown or dead session).
	PlanReviewInvalid = "invalid"
)

// Plan review caps. The plan and every comment are user- or
// agent-authored text held for a wait that can last days, so each is
// bounded at the boundary. MaxPlanReviewLen stays well under
// MaxPayload even after JSON escaping doubles it.
const (
	MaxPlanReviewLen         = 128 << 10
	MaxPlanReviewComments    = 200
	MaxPlanReviewQuoteLen    = 4 << 10
	MaxPlanReviewCommentLen  = 4 << 10
	MaxPlanReviewFeedbackLen = 16 << 10
)

// PendingPlanReview is SessionInfo's view of a waiting plan review.
type PendingPlanReview struct {
	// ReviewID identifies THIS review. A newer request replaces an
	// older one for the same session, and an answer composed against
	// the old plan must not approve the new one.
	ReviewID string `json:"review_id"`
	// Source is PlanReviewSourceClaude or PlanReviewSourcePi.
	Source string `json:"source"`
	// CreatedAt is RFC 3339.
	CreatedAt string `json:"created_at"`
}

// PlanReviewRequest is the PLAN_REVIEW_REQUEST payload.
type PlanReviewRequest struct {
	SessionID string `json:"session_id"`
	Source    string `json:"source"`
	// Plan is the markdown to review, at most MaxPlanReviewLen bytes.
	Plan string `json:"plan"`
	// Cwd is the agent's working directory. The daemon reads the
	// project's Claude settings from it to detect an external reviewer.
	Cwd string `json:"cwd,omitempty"`
	// Reviewer is the session's spawn-time reviewer choice (Claude only):
	// "hive" when Hive disabled plugin reviewers for this session, so the
	// daemon reviews even though a reviewer is installed. Anything else
	// defers to an installed reviewer. Fixed at spawn because that is the
	// only time a plugin can be disabled; a live setting change must not
	// make a running session prompt twice.
	Reviewer string `json:"reviewer,omitempty"`
}

// Validate reports whether r is well-formed. It does not check that
// the session exists; the daemon does.
func (r PlanReviewRequest) Validate() error {
	switch {
	case r.SessionID == "":
		return errors.New("plan review: session_id required")
	case r.Source != PlanReviewSourceClaude && r.Source != PlanReviewSourcePi:
		return fmt.Errorf("plan review: unknown source %q", r.Source)
	case r.Plan == "":
		return errors.New("plan review: empty plan")
	case len(r.Plan) > MaxPlanReviewLen:
		return fmt.Errorf("plan review: plan is %d bytes, max %d", len(r.Plan), MaxPlanReviewLen)
	}
	return nil
}

// PlanComment is one user comment anchored to a passage of the plan.
type PlanComment struct {
	// Quote is the passage the comment is about, verbatim.
	Quote string `json:"quote"`
	// Text is what the user said about it.
	Text string `json:"text"`
}

// PlanReviewDecision is the PLAN_REVIEW_DECISION payload.
type PlanReviewDecision struct {
	// Status is one of the PlanReview* status constants.
	Status string `json:"status"`
	// Message is the feedback to hand the agent verbatim on a deny,
	// built by the daemon so the wording has one owner.
	Message string `json:"message,omitempty"`
	// Comments and Feedback are the raw deny inputs, for requesters
	// that render them themselves.
	Comments []PlanComment `json:"comments,omitempty"`
	Feedback string        `json:"feedback,omitempty"`
}

// GetPlanReviewReq is the GET_PLAN_REVIEW payload.
type GetPlanReviewReq struct {
	SessionID string `json:"session_id"`
	ReviewID  string `json:"review_id"`
}

// PlanReviewMsg is the PLAN_REVIEW payload: the plan text of one
// pending review. A stale or unknown review is answered with an Error
// whose Code is ErrCodePlanReviewStale instead.
type PlanReviewMsg struct {
	SessionID string `json:"session_id"`
	ReviewID  string `json:"review_id"`
	Source    string `json:"source"`
	Plan      string `json:"plan"`
}

// ErrCodePlanReviewStale is the Error code for a GET_PLAN_REVIEW whose
// review is no longer pending.
const ErrCodePlanReviewStale = "plan_review_stale"

// ResolvePlanReviewReq answers a PendingPlanReview.
//
// Resolving a review that is no longer pending — or whose ReviewID
// does not match — is a silent no-op, like RESOLVE_WORKTREE_CHOICE:
// two windows racing to answer produce exactly one decision.
type ResolvePlanReviewReq struct {
	SessionID string `json:"session_id"`
	ReviewID  string `json:"review_id"`
	// Decision is PlanReviewApprove or PlanReviewDeny.
	Decision string        `json:"decision"`
	Comments []PlanComment `json:"comments,omitempty"`
	Feedback string        `json:"feedback,omitempty"`
}

// Validate reports whether r is well-formed and within the caps.
func (r ResolvePlanReviewReq) Validate() error {
	switch {
	case r.SessionID == "" || r.ReviewID == "":
		return errors.New("plan review: session_id and review_id required")
	case r.Decision != PlanReviewApprove && r.Decision != PlanReviewDeny:
		return fmt.Errorf("plan review: unknown decision %q", r.Decision)
	case len(r.Comments) > MaxPlanReviewComments:
		return fmt.Errorf("plan review: %d comments, max %d", len(r.Comments), MaxPlanReviewComments)
	case len(r.Feedback) > MaxPlanReviewFeedbackLen:
		return errors.New("plan review: feedback too long")
	}
	for _, c := range r.Comments {
		if len(c.Quote) > MaxPlanReviewQuoteLen || len(c.Text) > MaxPlanReviewCommentLen {
			return errors.New("plan review: comment too long")
		}
	}
	return nil
}

// RemoveIdeaReq is the REMOVE_IDEA payload.
type RemoveIdeaReq struct {
	ID string `json:"id"`
}

// IdeaEventKind enumerates the kinds carried by IDEA_EVENT.
const (
	IdeaEventAdded   = "added"
	IdeaEventRemoved = "removed"
	IdeaEventUpdated = "updated"
)

// IdeaEvent is the IDEA_EVENT payload, broadcast to every control
// connection on any idea change.
type IdeaEvent struct {
	Kind string   `json:"kind"`
	Idea IdeaInfo `json:"idea"`
}

// Resize is sent by the client whenever its terminal widget changes
// size. The server forwards the new dimensions to the PTY.
type Resize struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// Event covers asynchronous server-to-client notifications.
type Event struct {
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Well-known event kinds.
const (
	// EventScrollbackReplayBegin precedes a replay (initial attach or a
	// client-requested replay). The client should reset its terminal
	// buffer on receipt so the incoming bytes paint a clean slate
	// instead of overlaying whatever's already on screen.
	EventScrollbackReplayBegin = "scrollback_replay_begin"
	EventScrollbackReplayDone  = "scrollback_replay_done"
	EventSessionExit           = "session_exit"
)

// Error is sent by the server when something goes wrong.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// SessionID, when non-empty, links the error to a specific
	// session — used by clients (e.g. dirty-worktree confirm) to
	// know which session to retry.
	SessionID string `json:"session_id,omitempty"`
	// ProjectID is the same affordance one level up: it names the
	// project a refusal is about, so the single client-side
	// confirm-and-retry branch can serve both worktree_dirty (session
	// scoped) and project_has_ideas (project scoped).
	ProjectID string `json:"project_id,omitempty"`
	// Nonce echoes InstallPluginReq.Nonce on a failed install, so the
	// client that asked can tell its own failure apart from another
	// window's.
	Nonce string `json:"nonce,omitempty"`
	// ReqID echoes the req_id of the request this error answers, so a
	// client with several requests in flight can tell whose it is.
	// Zero when the request carried none.
	ReqID int `json:"req_id,omitempty"`
}

// Well-known error codes.
const (
	ErrCodeWorktreeDirty = "worktree_dirty"
	// ErrCodeWorktreeInUse is returned when a worktree operation is
	// refused because a live session is running inside it. Unlike the
	// other two worktree codes this one is NOT overridable by force —
	// the client must close those sessions first.
	ErrCodeWorktreeInUse = "worktree_in_use"
	// ErrCodeWorktreeUnpushed is returned when a worktree holds
	// committed work that is not reachable from its upstream (or when
	// no comparison base resolved at all, which is treated the same
	// way). Overridable by force after the user confirms.
	ErrCodeWorktreeUnpushed = "worktree_unpushed"
	// ErrCodeBranchUnmerged is returned when deleting a branch would
	// discard commits that are not merged into the default ref.
	// Overridable by force after the user confirms.
	ErrCodeBranchUnmerged = "branch_unmerged"
	// ErrCodeSessionStarting is returned by an attach that arrives
	// while the session is still being created. The entry exists but
	// has no PTY yet; the client should wait for the SESSION_EVENT
	// that moves it to PhaseReady rather than treating it as dead.
	ErrCodeSessionStarting = "session_starting"
	// ErrCodeProtocolVersionMismatch is returned INSTEAD of a WELCOME
	// when the client's HELLO names a different PROTOCOL_VERSION. The
	// daemon refuses the connection outright, so this is the client's
	// only signal — Handshake turns it into ErrProtocolMismatch.
	ErrCodeProtocolVersionMismatch = "protocol_version_mismatch"
	// ErrCodeModeNotAllowed is returned INSTEAD of serving the HELLO
	// when the mode is not offered on the socket it arrived at. The
	// events socket — the one spawned sessions inherit as HIVE_SOCKET
	// — serves ModeEvent and the narrowed ModeSession only, so a
	// process inside a session cannot use the environment it was
	// handed to create, attach to or kill sessions. It is also the
	// code a ModeSession connection gets for any verb outside
	// sessionModeFrames (ADD_IDEA, LIST_IDEAS, SUBMIT_RESULT, ADD_PIN,
	// …), and a control connection gets for SUBMIT_RESULT or ADD_PIN.
	ErrCodeModeNotAllowed = "mode_not_allowed"
	// ErrCodeSessionAuthFailed is returned INSTEAD of serving a
	// ModeSession, ModeEvent or ModePlanReview HELLO whose session_token
	// is not the one
	// the named session was spawned with (HIVE_SESSION_TOKEN). An
	// unknown id, a missing token and a wrong one all get this same
	// code and message, so the answer never says whether the id exists.
	ErrCodeSessionAuthFailed = "session_auth_failed"
	// ErrCodeSessionBusy is SEND_TO_SESSION's answer when the target is
	// not idle (or is an ACP session mid-turn) and the request did not
	// ask to queue. Queueing is unsupported for ACP sessions, so a busy
	// ACP session answers this regardless of Queue.
	ErrCodeSessionBusy = "session_busy"
	// ErrCodeNotOrchestrator is SEND_TO_SESSION's answer to a session
	// connection whose session has not been granted leave to message
	// its siblings (spec 389).
	ErrCodeNotOrchestrator = "not_orchestrator"
	// ErrCodeSessionDead is returned when the target has no live process.
	ErrCodeSessionDead = "session_dead"
	// ErrCodeDeliveryFailed is returned when the write to the target
	// failed, or the target's queue is full.
	ErrCodeDeliveryFailed = "delivery_failed"
	// ErrCodeWorktreeLabelTooLong is returned when a worktree group's
	// name exceeds MaxWorktreeLabel. Rejected, never truncated.
	ErrCodeWorktreeLabelTooLong = "worktree_label_too_long"
	// ErrCodeUntrustedFolder refuses a Codex or Pi ACP start in a folder
	// the user has not trusted, when the request did not carry
	// allow_untrusted_config: their adapters run the folder's own
	// config whatever Hive says, so the user confirms first.
	ErrCodeUntrustedFolder = "untrusted_folder"
	// ErrCodeTrustRefused refuses a folder-trust grant Hive will not
	// record: a project with no folder, or one rooted at $HOME or a
	// filesystem root, where trust would cover every repo beneath it.
	ErrCodeTrustRefused = "trust_refused"
	// ErrCodeIdeaTooLong is returned when an idea's text exceeds
	// MaxIdeaText. Rejected rather than truncated: a silently
	// half-saved note is worse than one the user is told to shorten.
	// ErrCodeNoLiveSession: RESOLVE_PROMPT(paste) reached a session with
	// no running process. Distinct from the generic failure because the
	// outcomes differ in the one way that matters to the user: here the
	// offer is still standing and the note is safe, so "try again" is
	// true advice. On the generic failure the prompt has already been
	// cleared and the note is gone, and telling them to try again would
	// point at an affordance that no longer exists.
	ErrCodeNoLiveSession = "resolve_prompt_no_live_session"
	ErrCodeIdeaTooLong   = "idea_too_long"
	// ErrCodeProjectHasIdeas is returned when deleting a project would
	// destroy ideas that are still open. Overridable by force
	// (KillProjectReq.DeleteIdeas) after the user confirms.
	ErrCodeProjectHasIdeas = "project_has_ideas"
	// ErrCodePluginInstallFailed: INSTALL_PLUGIN could not fetch,
	// validate or store the plugin. Carries the request's Nonce.
	ErrCodePluginInstallFailed = "plugin_install_failed"
	// ErrCodePluginNotFound: SET_PLUGIN_ENABLED / REMOVE_PLUGIN named an
	// id that is not installed.
	ErrCodePluginNotFound = "plugin_not_found"
)

// ErrProtocolMismatch wraps a handshake refused for speaking a
// different PROTOCOL_VERSION. Callers match it with errors.Is to tell
// "this daemon is too old/new to talk to" apart from an ordinary
// connection failure — the two need opposite remedies, and only the
// former is fixed by restarting the daemon.
var ErrProtocolMismatch = errors.New("wire: protocol version mismatch")

// ---------- client commands ----------

// ClientCommand is the payload of both CLIENT_COMMAND (one client
// asking) and CLIENT_BROADCAST (the daemon relaying to every control
// client, sender included).
//
// The daemon never acts on one of these. It validates Cmd against
// ClientCommands and forwards it verbatim — the semantics live
// entirely in the clients. That is deliberate: these verbs are about
// client-side UI state ("relaunch yourself", "bring this session
// forward"), which the daemon has no business knowing about.
type ClientCommand struct {
	Cmd string `json:"cmd"`
	// SessionID scopes a command to one session. Only meaningful for
	// CmdFocusSession; ignored otherwise.
	SessionID string `json:"session_id,omitempty"`
}

// Client command verbs.
const (
	// CmdReloadGUI asks every GUI window to relaunch its own process,
	// leaving the daemon and every running session untouched. This is
	// the cheap half of what used to be a single "Restart Hive" —
	// picking up new GUI code no longer has to kill the user's PTYs.
	CmdReloadGUI = "reload_gui"
	// CmdFocusSession asks the GUI to bring one session forward. Sent
	// by hivebar, which has no window of its own.
	CmdFocusSession = "focus_session"
	// CmdCheckUpdate asks the GUI to run an update check. Also
	// hivebar's: the GUI owns staging, verification and the bundle
	// swap, and is the thing being replaced, so the menu bar delegates
	// rather than duplicating any of it.
	CmdCheckUpdate = "check_update"
)

// ClientCommands is the allowlist the daemon validates against. An
// unrecognised verb is refused rather than relayed: the daemon is the
// only thing standing between one client and every other, so a typo
// must not become a frame that every window has to guess at.
var ClientCommands = map[string]bool{
	CmdReloadGUI:    true,
	CmdFocusSession: true,
	CmdCheckUpdate:  true,
}

// ---------- worktree management ----------

// ListWorktreesReq asks for the worktree inventory of one project.
type ListWorktreesReq struct {
	ProjectID string `json:"project_id"`
}

// WorktreeInfo is one row of the worktree browser. Uncommitted /
// Unpushed / Unknown are the safety verdict: a worktree is disposable
// only when all three are zero-valued.
type WorktreeInfo struct {
	Path     string `json:"path"`
	Branch   string `json:"branch,omitempty"` // "" = detached HEAD
	Detached bool   `json:"detached,omitempty"`
	// IsMain marks the project's own checkout, which is listed for
	// context but can never be removed.
	IsMain      bool `json:"is_main,omitempty"`
	Uncommitted bool `json:"uncommitted,omitempty"`
	Unpushed    int  `json:"unpushed,omitempty"`
	// Unknown means the unpushed count could not be determined (no
	// upstream and no default ref). Clients must render it as
	// "unsafe to delete", never as clean.
	Unknown bool `json:"unknown,omitempty"`
	// Upstream is the branch's tracking ref ("origin/foo"), empty when
	// it tracks nothing. Clients use it to know whether there is a
	// remote branch that could also be deleted.
	Upstream string `json:"upstream,omitempty"`
	// Merged means the branch's work is already in the default ref,
	// including via a squash merge. Unpushed commits on a merged
	// branch are not lost work, so clients may offer removal without
	// the destructive confirm.
	Merged bool `json:"merged,omitempty"`
	// SessionIDs are the live sessions whose cwd is this worktree.
	// Non-empty ⇒ removal and rename are refused.
	SessionIDs []string `json:"session_ids,omitempty"`
	// Subject is the first line of the branch tip's commit message —
	// what the branch name alone never says. Empty for a detached
	// worktree, and for anything the branch listing did not cover.
	Subject string `json:"subject,omitempty"`
	// CommitTime is the committer date of the worktree's HEAD, RFC 3339.
	// Empty when it could not be read (or from an older daemon) — clients
	// render no age then, never a guessed one.
	CommitTime string `json:"commit_time,omitempty"`
	// EditTime is the newest mtime among the worktree's uncommitted
	// paths, RFC 3339. Set only alongside Uncommitted; empty when clean,
	// unreadable, and always for the main checkout, which is not probed.
	EditTime string `json:"edit_time,omitempty"`
}

// BranchInfo describes a local branch with no worktree — the
// "orphaned branch" list, where a worktree can be re-created to pick
// the work back up.
type BranchInfo struct {
	Name     string `json:"name"`
	Upstream string `json:"upstream,omitempty"`
	Ahead    int    `json:"ahead,omitempty"`
	// Merged: reachable from the default ref, or merged into it by a
	// squash (detected by patch id, or by GitHub PR state).
	Merged bool `json:"merged,omitempty"`
	// Subject is the first line of the branch tip's commit message.
	Subject string `json:"subject,omitempty"`
	// CommitTime is the tip's committer date, RFC 3339; empty when
	// unreadable.
	CommitTime string `json:"commit_time,omitempty"`
}

// WorktreesResp is the daemon's answer to LIST_WORKTREES and to every
// successful worktree mutation.
type WorktreesResp struct {
	ProjectID string `json:"project_id"`
	// RepoRoot is the git root backing the project, "" when the
	// project cwd is not a git repository (in which case both lists
	// are empty and the client should say so rather than show an
	// empty browser).
	RepoRoot       string         `json:"repo_root,omitempty"`
	Worktrees      []WorktreeInfo `json:"worktrees,omitempty"`
	OrphanBranches []BranchInfo   `json:"orphan_branches,omitempty"`
}

// RemoveWorktreeReq deletes a worktree directory. Force overrides the
// dirty and unpushed refusals (never the in-use one). DeleteBranch
// additionally removes the branch the worktree was on — off by
// default, because `git worktree remove` leaves the ref behind and
// that ref is the user's last handle on the work.
type RemoveWorktreeReq struct {
	ProjectID    string `json:"project_id"`
	Path         string `json:"path"`
	Force        bool   `json:"force,omitempty"`
	DeleteBranch bool   `json:"delete_branch,omitempty"`
	// DeleteRemote also deletes the branch on its remote. Requires
	// DeleteBranch — the remote copy is the last handle on the work
	// once the local ref is gone, so the two go together or not at all.
	DeleteRemote bool `json:"delete_remote,omitempty"`
	// ReqID asks for an ACK{req_id} after the WORKTREES inventory when
	// the removal succeeded. Errors echo it either way.
	ReqID int `json:"req_id,omitempty"`
	// WorkflowRunID names the run whose branch a plugin is cleaning up.
	// With it, a plugin may remove a worktree whose own branch is under
	// hive/wf/<run>/ even with unpushed commits, provided DeleteBranch
	// is false (the branch keeps every commit). Ignored from any other
	// caller. Dirty and in-use refusals still apply.
	WorkflowRunID string `json:"workflow_run_id,omitempty"`
}

// CreateWorktreeReq materializes a worktree for a branch that already
// exists (the orphaned-branch case). A branch that does not exist yet
// is created from the upstream default ref, same as session creation.
type CreateWorktreeReq struct {
	ProjectID string `json:"project_id"`
	Branch    string `json:"branch"`
}

// RenameWorktreeReq renames both the branch and the directory, which
// stay coupled (the path is derived from the branch). Refused while a
// session lives in the worktree — moving the directory would leave
// that session's shell in a cwd that no longer exists.
type RenameWorktreeReq struct {
	ProjectID string `json:"project_id"`
	Path      string `json:"path"`
	NewBranch string `json:"new_branch"`
}

// MaxWorktreeLabel bounds one worktree group's name. Far smaller than
// MaxIdeaText: a label is a sidebar header that must stay legible in a
// 220px column, it is re-broadcast to every open window on each change,
// and it lives in project.json, which is read at boot. Rejected rather
// than truncated, for the same reason an over-long idea is — a name
// silently shortened is a name the user did not choose.
const MaxWorktreeLabel = 200

// MaxWorktreePath bounds the map key a label is filed under. The key is
// stored verbatim (see SetWorktreeLabelReq), so it is client-supplied
// text on the same persisted, re-broadcast path as the label — and a
// bound on one half of a pair without the other is not a bound. Roughly
// PATH_MAX: large enough that no real worktree path approaches it, small
// enough that project.json cannot be grown a megabyte at a time.
const MaxWorktreePath = 4096

// SetWorktreeLabelReq sets the user-authored name of one worktree
// group. An empty Label clears it — it never removes the worktree.
//
// Unlike every other worktree mutation this one is NOT refused while
// sessions live in the worktree: naming a group of running sessions is
// the entire point, and a label touches neither git nor the directory.
//
// Path is stored verbatim as the map key rather than resolved, because
// the only reader is the sidebar, which groups by the session's own
// WorktreePath string. Resolving here would produce a key the client
// cannot compute (macOS /var vs /private/var) and the lookup would miss.
type SetWorktreeLabelReq struct {
	ProjectID string `json:"project_id"`
	Path      string `json:"path"`
	Label     string `json:"label"`
}

// TrustWorktreeReq is the TRUST_WORKTREE payload: the user's answer to
// a worktree whose folder trust the provenance rule withheld. Trust
// true records Head, the commit the user was shown, as one the project
// trusts: it and its descendants are trusted while their agent config
// equals Head's. The daemon refuses the grant when Head is no longer
// what is checked out, and updates ProjectInfo.RevokedHeads so the
// question can be asked again. False keeps the worktree untrusted.
// Either accepted answer clears the path from
// ProjectInfo.RevokedWorktrees. There is no reply frame:
// PROJECT_EVENT(updated) carries the result.
type TrustWorktreeReq struct {
	ProjectID string `json:"project_id"`
	Path      string `json:"path"`
	Trust     bool   `json:"trust"`
	Head      string `json:"head,omitempty"`
}

// DeleteBranchReq removes a local branch that has no worktree. Force
// is required for a branch holding commits that are not merged into
// the default ref — git refuses those outright, and the client asks
// before overriding.
type DeleteBranchReq struct {
	ProjectID string `json:"project_id"`
	Branch    string `json:"branch"`
	Force     bool   `json:"force,omitempty"`
	// DeleteRemote also deletes the branch on its remote (a push, so
	// it needs the network). Ignored for a branch that tracks nothing.
	DeleteRemote bool `json:"delete_remote,omitempty"`
}

// WriteJSON marshals v and writes it as a frame of type t.
func WriteJSON(w io.Writer, t FrameType, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("wire: marshal %s: %w", t, err)
	}
	return WriteFrame(w, t, b)
}

// ReadJSON reads the next frame and unmarshals its payload into v.
// Returns the actual frame type so the caller can distinguish unexpected
// messages without re-reading.
func ReadJSON(r io.Reader, v any) (FrameType, error) {
	t, payload, err := ReadFrame(r)
	if err != nil {
		return 0, err
	}
	if v != nil && len(payload) > 0 {
		if err := json.Unmarshal(payload, v); err != nil {
			return t, fmt.Errorf("wire: unmarshal %s: %w", t, err)
		}
	}
	return t, nil
}

// ---------- plugins ----------

// Plugin status values carried by PluginInfo.Status.
const (
	// PluginStopped: installed and disabled, or enabled but not yet
	// started. Never running.
	PluginStopped = "stopped"
	// PluginRunning: the plugin's process is alive.
	PluginRunning = "running"
	// PluginCrashed: the process exited and a restart is scheduled.
	PluginCrashed = "crashed"
	// PluginFailed: the process crashed too often in a short window and
	// was left stopped. Re-enabling it starts it afresh.
	PluginFailed = "failed"
	// PluginRefused: the plugin cannot run as installed — an
	// incompatible api_version, or a command that is not on PATH.
	// StatusDetail says which.
	PluginRefused = "refused"
)

// PluginInfo is one installed plugin as the daemon reports it.
type PluginInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	APIVersion  string `json:"api_version"`
	Description string `json:"description,omitempty"`
	// Source is what the user installed from: a local directory or a
	// git URL. Commit is the pinned commit for a git install.
	Source string `json:"source"`
	Commit string `json:"commit,omitempty"`
	// Command is the manifest's main command, shown in the consent
	// prompt so the user sees what will run.
	Command      []string `json:"command"`
	Enabled      bool     `json:"enabled"`
	Status       string   `json:"status"`
	StatusDetail string   `json:"status_detail,omitempty"`
	// Restarts counts crash restarts since the plugin was last enabled.
	Restarts int `json:"restarts"`
	// UI is the manifest's app-side entry, when the plugin has one: the
	// Hive app imports Entry (and links Style) from /plugins/<id>/.
	UI *PluginUI `json:"ui,omitempty"`
	// Config is a UI plugin's settings, as last stored with
	// SET_PLUGIN_CONFIG. Only plugins with a UI have one; a headless
	// plugin's own config.json is never read or sent.
	Config json.RawMessage `json:"config,omitempty"`
	// Builtin marks a plugin that ships inside Hive. It can be enabled
	// and disabled but not removed.
	Builtin bool `json:"builtin,omitempty"`
}

// PluginUI is the app-side entry of a plugin's manifest.
type PluginUI struct {
	Entry string `json:"entry"`
	Style string `json:"style,omitempty"`
}

// PluginsResp is the PLUGINS payload, the answer to LIST_PLUGINS.
type PluginsResp struct {
	Plugins []PluginInfo `json:"plugins"`
}

// InstallPluginReq is the INSTALL_PLUGIN payload. Source is a local
// directory path or a git URL. A plugin always installs disabled —
// nothing runs until SET_PLUGIN_ENABLED — so a client shows the user
// what they are about to trust before enabling it. Nonce is echoed on
// the resulting PluginEvent or Error.
type InstallPluginReq struct {
	Source string `json:"source"`
	Nonce  string `json:"nonce,omitempty"`
}

// SetPluginEnabledReq is the SET_PLUGIN_ENABLED payload.
type SetPluginEnabledReq struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// SetPluginConfigReq is the SET_PLUGIN_CONFIG payload. Config must be a
// JSON object of at most MaxPluginConfig bytes.
type SetPluginConfigReq struct {
	ID     string          `json:"id"`
	Config json.RawMessage `json:"config"`
}

// MaxPluginConfig caps a UI plugin's stored settings.
const MaxPluginConfig = 64 << 10

// SetClientUIReq is the SET_CLIENT_UI payload: the ids of the plugins
// whose UI is running in this client. Each send replaces the last; an
// empty list means none.
type SetClientUIReq struct {
	PluginUIs []string `json:"plugin_uis"`
}

// RemovePluginReq is the REMOVE_PLUGIN payload.
type RemovePluginReq struct {
	ID string `json:"id"`
}

// PluginEventKind enumerates the kinds carried by PLUGIN_EVENT.
const (
	PluginEventAdded   = "added"
	PluginEventUpdated = "updated"
	PluginEventRemoved = "removed"
)

// PluginEvent is the PLUGIN_EVENT payload, broadcast to every control
// connection on any change to a plugin, including status changes.
type PluginEvent struct {
	Kind   string     `json:"kind"`
	Plugin PluginInfo `json:"plugin"`
	// Nonce is set only on the "added" event an INSTALL_PLUGIN produced.
	Nonce string `json:"nonce,omitempty"`
}

// DictationClientPrefix starts the HELLO client name of the Windows
// GUI's dictation connection (spec 575). It only feeds the dictation
// box, so the daemon treats it as headless, like hivebar: no plan
// review or worktree choice is ever parked on it.
const DictationClientPrefix = "hive-dictation/"

// MaxMessageLen caps SendToSessionReq.Text in bytes. A note, not a
// transcript: Claude's own inbox allows far more, and this is smaller
// on purpose.
const MaxMessageLen = 64 << 10

// Delivery values carried by SentResp.Delivery.
const (
	// DeliveryTyped means the text was written to the session's PTY now.
	DeliveryTyped = "typed"
	// DeliveryQueued means the session was busy and the text will be
	// typed when it next settles (idle, or an agent-reported turn end).
	DeliveryQueued = "queued"
	// DeliveryACP means the text was submitted as a user turn of an
	// ACP session (spec 496).
	DeliveryACP = "acp"
	// DeliverySocket means the text went to the agent's own inbox socket
	// (Claude Code, spec 338 phase 2). The agent takes it between tool
	// calls or as a new turn, so it is never queued or refused as busy.
	DeliverySocket = "socket"
	// DeliveryExtension means the text went to the agent's Hive extension
	// (Pi, spec 338 phase 3), which handed it to the agent: queued behind
	// the current turn while it streams, a new turn when idle.
	DeliveryExtension = "extension"
)

// SetFocusedSessionReq is the SET_FOCUSED_SESSION payload (spec 553).
type SetFocusedSessionReq struct {
	SessionID string `json:"session_id"`
}

// GlobalHotkey is the system-wide chord that opens the menu-bar capture
// HUD (spec 553), carried in Dictation. KeyCode is a macOS virtual key code (kVK_*) and
// Modifiers a Carbon modifier mask (cmdKey, shiftKey, optionKey,
// controlKey), so the menu bar can hand both to RegisterEventHotKey
// without parsing the GUI's chord grammar. Enabled false means "no
// global hotkey"; KeyCode and Modifiers are then ignored.
type GlobalHotkey struct {
	KeyCode   uint32 `json:"key_code"`
	Modifiers uint32 `json:"modifiers"`
	Enabled   bool   `json:"enabled"`
}

// Carbon modifier bits accepted in GlobalHotkey.Modifiers (Carbon's
// Events.h values). Mirrored here so the daemon can validate a chord
// without cgo.
const (
	HotkeyModCmd     uint32 = 0x0100
	HotkeyModShift   uint32 = 0x0200
	HotkeyModOption  uint32 = 0x0800
	HotkeyModControl uint32 = 0x1000
	hotkeyModAll            = HotkeyModCmd | HotkeyModShift | HotkeyModOption | HotkeyModControl
)

// kVKSpace is macOS's virtual key code for the space bar.
const kVKSpace = 49

// DefaultGlobalHotkey is ⌃⌥Space, the chord the HUD opens with until
// the user rebinds it.
var DefaultGlobalHotkey = GlobalHotkey{KeyCode: kVKSpace, Modifiers: HotkeyModControl | HotkeyModOption, Enabled: true}

// Valid reports whether h can be registered: a disabled hotkey always
// can; an enabled one needs a key code in the virtual-key range and at
// least one modifier from the known set, and no other bits. A chord
// with no modifier would swallow a plain key in every app.
func (h GlobalHotkey) Valid() bool {
	if !h.Enabled {
		return true
	}
	return h.KeyCode < 128 && h.Modifiers != 0 && h.Modifiers&^hotkeyModAll == 0
}

// Dictation is the DICTATION event (spec 573): every setting of the
// menu-bar capture HUD.
type Dictation struct {
	Hotkey GlobalHotkey `json:"hotkey"`
	// HandyAutoStart starts Handy recording when the HUD opens.
	HandyAutoStart bool `json:"handy_auto_start"`
}

// DefaultDictation is the HUD's settings until the user changes them.
var DefaultDictation = Dictation{Hotkey: DefaultGlobalHotkey}

// SetDictationReq is the SET_DICTATION payload. A nil field leaves that
// setting as it is, so the GUI's keymap sync and its Settings toggle
// each write only their own field.
type SetDictationReq struct {
	Hotkey         *GlobalHotkey `json:"hotkey,omitempty"`
	HandyAutoStart *bool         `json:"handy_auto_start,omitempty"`
}

// Valid reports whether r names at least one setting and its hotkey,
// if any, can be registered.
func (r SetDictationReq) Valid() bool {
	if r.Hotkey == nil && r.HandyAutoStart == nil {
		return false
	}
	return r.Hotkey == nil || r.Hotkey.Valid()
}

// Apply returns d with r's non-nil fields.
func (r SetDictationReq) Apply(d Dictation) Dictation {
	if r.Hotkey != nil {
		d.Hotkey = *r.Hotkey
	}
	if r.HandyAutoStart != nil {
		d.HandyAutoStart = *r.HandyAutoStart
	}
	return d
}

// SendToSessionReq is the SEND_TO_SESSION payload.
type SendToSessionReq struct {
	SessionID string `json:"session_id"`
	Text      string `json:"text"`
	// Queue asks to hold the text until the session is idle rather than
	// failing with session_busy. Unsupported for ACP sessions.
	Queue bool `json:"queue,omitempty"`
}

// Longest and default WAIT_SESSION timeouts. The cap bounds how long a
// daemon goroutine can stay parked on a client that hung up unnoticed.
const (
	WaitDefaultTimeout = 10 * time.Minute
	WaitMaxTimeout     = 30 * time.Minute
)

// WaitStateGone is WaitedResp.State when the target vanished mid-wait;
// WaitStateTimeout when the timeout elapsed first. Neither is a session
// state, so neither can be asked for in WaitSessionReq.States.
const (
	WaitStateGone    = "gone"
	WaitStateTimeout = "timeout"
)

// WaitSessionReq is the WAIT_SESSION payload (spec 390).
type WaitSessionReq struct {
	// SessionID is an id or an exact name, resolved within the caller's
	// project.
	SessionID string `json:"session_id"`
	// States are the states that end the wait, by wire name; "idle"
	// stands for StateIdle (""). Empty means idle, exited and error.
	States []string `json:"states,omitempty"`
	// TimeoutSeconds is 0 for WaitDefaultTimeout; above WaitMaxTimeout
	// it is clamped.
	TimeoutSeconds int `json:"timeout_s,omitempty"`
	// AfterWorking holds the wait until the target has been seen to
	// leave idle first, so a wait issued right after a note was sent
	// does not return on the idle that predates the agent picking it up.
	AfterWorking bool `json:"after_working,omitempty"`
}

// SessionBrief is one entry of the narrowed session list a ModeSession
// connection gets from LIST_SESSIONS (spec 390): exactly these four
// fields, none omitted, so a client can tell an idle session ("state": "")
// from a field the daemon withheld.
type SessionBrief struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Agent string `json:"agent"`
	State string `json:"state"`
}

// SessionBriefsResp is the SESSIONS payload for a ModeSession
// LIST_SESSIONS. It has SessionsResp's shape, so a client that decodes
// SessionsResp reads it unchanged.
type SessionBriefsResp struct {
	Sessions []SessionBrief `json:"sessions"`
}

// WaitStateNames are the states WaitSessionReq.States may name.
var WaitStateNames = []string{"idle", StateWorking, StateWaitingInput, StateWaitingPermission, StateExited, StateError}

// StateName is a state's name as the CLI and WaitSessionReq spell it:
// StateIdle is "idle" rather than the empty string.
func StateName(state string) string {
	if state == StateIdle {
		return "idle"
	}
	return state
}

// ParseStateName is the inverse of StateName; ok is false for a name
// that is not a session state (including "gone" and "timeout").
func ParseStateName(name string) (state string, ok bool) {
	for _, n := range WaitStateNames {
		if n == name {
			if n == "idle" {
				return StateIdle, true
			}
			return n, true
		}
	}
	return "", false
}

// WaitedResp is the WAITED payload. State is the state reached, or
// WaitStateTimeout / WaitStateGone; "idle" for StateIdle.
type WaitedResp struct {
	SessionID string `json:"session_id"`
	State     string `json:"state"`
}

// SentResp is the SENT payload: how the text was (or will be) delivered.
type SentResp struct {
	SessionID string `json:"session_id"`
	Delivery  string `json:"delivery"`
}
