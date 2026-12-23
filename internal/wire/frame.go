// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package wire is the hived ↔ hive client protocol (v0).
//
// Frame layout: 1-byte type, 4-byte big-endian length, payload.
//
//	+-------+-------------+--------------+
//	| type  | len (BE u32)| payload      |
//	| 1 B   | 4 B         | len B        |
//	+-------+-------------+--------------+
//
// DATA frames carry raw PTY bytes; control frames carry JSON. The type
// byte selects the decoder. See PROTOCOL_VERSION below for the version
// this package implements.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// PROTOCOL_VERSION is the version of the wire protocol this package
// implements. Bumped only when a breaking change is made; new frame
// types (added monotonically) and new JSON fields (ignored if unknown)
// do not require a version bump.
//
// v1 introduces connection modes (control vs attach vs create) and
// session-management frames (LIST_SESSIONS, CREATE_SESSION, etc.).
// v0 clients are rejected with FrameError.
const PROTOCOL_VERSION = 1

// MaxPayload caps a single frame at 1 MiB. Anything larger is treated
// as a fatal protocol error.
const MaxPayload = 1 << 20

// FrameType is the 1-byte frame discriminator.
type FrameType byte

const (
	FrameHello   FrameType = 0x01 // C → S, JSON
	FrameWelcome FrameType = 0x02 // S → C, JSON
	FrameData    FrameType = 0x03 // both, raw bytes
	FrameResize  FrameType = 0x04 // C → S, JSON
	FrameEvent   FrameType = 0x05 // S → C, JSON
	FrameError   FrameType = 0x06 // S → C, JSON

	// v1: control-mode frames.
	FrameListSessions  FrameType = 0x07 // C → S, JSON, control
	FrameSessions      FrameType = 0x08 // S → C, JSON, control
	FrameCreateSession FrameType = 0x09 // C → S, JSON, control
	FrameKillSession   FrameType = 0x0a // C → S, JSON, control
	FrameUpdateSession FrameType = 0x0b // C → S, JSON, control
	FrameSessionEvent  FrameType = 0x0c // S → C, JSON, control

	// v1 phase-4 extension: projects.
	FrameListProjects  FrameType = 0x0d // C → S, JSON, control
	FrameProjects      FrameType = 0x0e // S → C, JSON, control
	FrameCreateProject FrameType = 0x0f // C → S, JSON, control
	FrameKillProject   FrameType = 0x10 // C → S, JSON, control
	FrameUpdateProject FrameType = 0x11 // C → S, JSON, control
	FrameProjectEvent  FrameType = 0x12 // S → C, JSON, control

	FrameRestartSession FrameType = 0x13 // C → S, JSON, control

	// FrameRequestReplay asks the daemon to re-stream the session's
	// scrollback ring buffer into the attach connection. The daemon
	// responds with EventScrollbackReplayBegin, a sequence of FrameData
	// frames carrying the ring bytes, and EventScrollbackReplayDone —
	// all written atomically with respect to live PTY fanout, so the
	// client sees a clean buffer-reset boundary.
	FrameRequestReplay FrameType = 0x14 // C → S, empty payload, attach

	// FrameShutdown asks the daemon to stop accepting connections and
	// exit, the same way SIGTERM does. The GUI's Restart action uses
	// it as the primary kill channel: it already holds a control conn,
	// so shutting down in-band needs no pidfile, no pid lookup, and no
	// process-name heuristic — all of which can silently fail and
	// leave the "restarted" GUI attached to the daemon it meant to
	// replace.
	FrameShutdown FrameType = 0x15 // C → S, empty payload, control

	// Worktree management. The daemon answers FrameListWorktrees — and
	// every mutation below, whether it succeeded, was refused, or half
	// succeeded — with a fresh FrameWorktrees for the named project, so
	// the client never has to re-request after acting and never keeps
	// rendering rows the attempt already invalidated. A refusal sends
	// its FrameError first and the inventory follows it. There is
	// deliberately no WORKTREE_EVENT: the worktree browser is the only
	// consumer and it is open whenever it mutates.
	FrameListWorktrees  FrameType = 0x16 // C → S, JSON, control
	FrameWorktrees      FrameType = 0x17 // S → C, JSON, control
	FrameRemoveWorktree FrameType = 0x18 // C → S, JSON, control
	FrameCreateWorktree FrameType = 0x19 // C → S, JSON, control
	FrameRenameWorktree FrameType = 0x1a // C → S, JSON, control
	// FrameDeleteBranch removes a local branch that has no worktree —
	// the orphaned-branch half of the browser. Deleting a branch that
	// still has a worktree goes through REMOVE_WORKTREE instead, so the
	// directory and the ref never get out of step.
	FrameDeleteBranch FrameType = 0x1b // C → S, JSON, control

	// Undo-close. A kill leaves a tombstone in the daemon's state dir;
	// RESTORE_SESSION rebuilds the entry from it and revives the agent,
	// and LIST_CLOSED reports what is still restorable. The daemon
	// answers LIST_CLOSED with FrameClosed, and answers a restore with
	// the ordinary SESSION_EVENT stream (the restored entry arrives as
	// an "added" event like any other) plus FrameClosed so the client's
	// reopen list is current without a second request.
	FrameRestoreSession  FrameType = 0x1c // C → S, JSON, control
	FrameListClosed      FrameType = 0x1d // C → S, JSON, control
	FrameClosed          FrameType = 0x1e // S → C, JSON, control
	FrameSessionRestored FrameType = 0x1f // S → C, JSON, control

	// Client commands. One client asks the daemon to relay a command
	// to every other control client; the daemon fans it back out as
	// CLIENT_BROADCAST, including to the sender.
	//
	// This is a relay, not an operation: the daemon validates the verb
	// and forwards it, and never acts on one itself. It exists because
	// the clients cannot see each other — every GUI window is its own
	// process, and hivebar is a fourth process again, so the daemon is
	// the only thing they all hold a connection to. "Reload every
	// window" has no other route, and reloading only the window that
	// asked leaves its siblings running old code against a new daemon.
	//
	// One generic pair rather than a frame pair per verb: reload_gui
	// and focus_session both need this today. See wire.ClientCommand
	// for the verb set.
	FrameClientCommand   FrameType = 0x20 // C → S, JSON, control
	FrameClientBroadcast FrameType = 0x21 // S → C, JSON, control

	// FrameAgentEvent is the only frame type a ModeEvent connection
	// carries: one observation from an agent's hook or extension tier
	// (`hived hook`, or the Pi extension), reported as an AgentEvent. A
	// connection may carry several, read in order until the reporter
	// closes, up to eventMaxFrames — see internal/daemon's serveEvent.
	FrameAgentEvent FrameType = 0x22 // C → S, JSON, event

	// Ideas. A captured note owned by a project, filed from anywhere
	// (⌘I in the GUI, `hived idea add` inside a session) and acted on
	// later. Four C→S requests and two S→C frames, mirroring the
	// project set: LIST_IDEAS is answered with IDEAS, and every
	// mutation fans out as IDEA_EVENT on every control connection.
	FrameListIdeas  FrameType = 0x23 // C → S, JSON, control
	FrameIdeas      FrameType = 0x24 // S → C, JSON, control
	FrameAddIdea    FrameType = 0x25 // C → S, JSON, control
	FrameUpdateIdea FrameType = 0x26 // C → S, JSON, control
	FrameRemoveIdea FrameType = 0x27 // C → S, JSON, control
	FrameIdeaEvent  FrameType = 0x28 // S → C, JSON, control
	// FrameResolvePrompt settles a session's pending opening prompt:
	// paste it into the PTY, or discard it. The user decides WHEN,
	// because only they can see whether the agent is at a prompt box
	// or still on a startup gate — see SessionInfo.PendingPrompt.
	FrameResolvePrompt FrameType = 0x29 // C → S, JSON, control

	// FrameSetWorktreeLabel sets (or clears) the user-authored name of
	// one worktree group, carried on the owning project. There is no
	// reply frame and no worktree event: the label has to repaint every
	// open sidebar, not just the connection that set it, and PROJECT_EVENT
	// already fans out to all of them. See the WORKTREE_EVENT note above.
	FrameSetWorktreeLabel FrameType = 0x2a // C → S, JSON, control

	// Agent activity — what a session's agent is doing inside a turn:
	// the tool it is running and where it is in its own plan. ACTIVITY
	// carries both the answer to GET_ACTIVITY (Full=true, the whole
	// stored ring) and the per-event deltas that follow, because two
	// payload shapes on one subject would make every reader branch.
	// Deltas are NOT subscription-gated: they are ~100 bytes at a
	// handful per second on a connection that already streams raw PTY
	// bytes, and the activity grid wants every session anyway.
	FrameGetActivity FrameType = 0x2b // C → S, JSON, control
	FrameActivity    FrameType = 0x2c // S → C, JSON, control

	// Transcript search — find text in an agent's on-disk conversation
	// transcript. The daemon searches and answers with capped match
	// anchors plus, separately, a bounded window of lines around one
	// match. The file is never shipped whole: a frame is capped at
	// MaxPayload and real transcripts reach tens of MB.
	//
	// Control-mode only, like GET_ACTIVITY. Letting an agent running
	// inside a session read its own transcript is a separate decision
	// with its own privacy question.
	FrameSearchTranscript   FrameType = 0x2d // C → S, JSON, control
	FrameTranscriptMatches  FrameType = 0x2e // S → C, JSON, control
	FrameGetTranscriptLines FrameType = 0x2f // C → S, JSON, control
	FrameTranscriptLines    FrameType = 0x30 // S → C, JSON, control

	// FrameResolveWorktreeChoice answers the question a parked session
	// is asking: its worktree setup failed, and only the user can say
	// whether to retry, proceed from the cached upstream ref, or give
	// up. See SessionInfo.PendingWorktreeChoice.
	//
	// Like RESOLVE_PROMPT this is client-initiated: the daemon parks
	// the question as session state and holds nothing open while it
	// waits, so the wait can be indefinite without pinning a goroutine
	// or the registry's git lock.
	FrameResolveWorktreeChoice FrameType = 0x31 // C → S, JSON, control

	// Plan review — an agent's plan held for the user to approve or
	// deny before the agent implements it. PLAN_REVIEW_REQUEST and
	// PLAN_REVIEW_DECISION are the only frames on a ModePlanReview
	// connection: the requester (`hived hook` for Claude, the Pi
	// extension) sends one request and waits, possibly for days, for
	// the one decision. The GUI side is ordinary control mode: the
	// pending review rides SessionInfo.PendingPlanReview (small), the
	// plan text is fetched with GET_PLAN_REVIEW, and the user's answer
	// is RESOLVE_PLAN_REVIEW. See docs/design-docs/control-plane.md.
	FramePlanReviewRequest  FrameType = 0x32 // C → S, JSON, plan_review
	FramePlanReviewDecision FrameType = 0x33 // S → C, JSON, plan_review
	FrameGetPlanReview      FrameType = 0x34 // C → S, JSON, control
	FramePlanReview         FrameType = 0x35 // S → C, JSON, control
	FrameResolvePlanReview  FrameType = 0x36 // C → S, JSON, control

	// Plugins — user-installed programs hived supervises (see
	// internal/plugin and docs/plugins.md). LIST_PLUGINS is answered with
	// PLUGINS; every install, enable/disable, status change and removal
	// fans out as PLUGIN_EVENT on every control connection, so each GUI
	// window (each its own process) and every plugin see the same list.
	// INSTALL_PLUGIN carries a client nonce the daemon echoes on the
	// PLUGIN_EVENT (or ERROR) it produces, so only the window that asked
	// for an install prompts for consent.
	FrameListPlugins      FrameType = 0x37 // C → S, JSON, control
	FramePlugins          FrameType = 0x38 // S → C, JSON, control
	FrameInstallPlugin    FrameType = 0x39 // C → S, JSON, control
	FrameSetPluginEnabled FrameType = 0x3a // C → S, JSON, control
	FrameRemovePlugin     FrameType = 0x3b // C → S, JSON, control
	FramePluginEvent      FrameType = 0x3c // S → C, JSON, control
	// SET_PLUGIN_CONFIG stores a UI plugin's settings (its ui-config.json)
	// and fans out as PLUGIN_EVENT (updated) carrying the new config.
	FrameSetPluginConfig FrameType = 0x3d // C → S, JSON, control
	// SET_CLIENT_UI tells the daemon which plugin UIs this GUI has
	// running. The daemon parks a plan review only while some GUI runs
	// the plan-review plugin's UI. Read and dropped from plugin sockets
	// and hivebar, which show no UI.
	FrameSetClientUI FrameType = 0x3e // C → S, JSON, control

	// ACP sessions (spec 496) — a session the daemon drives over the
	// Agent Client Protocol instead of a PTY. GET_ACP_TRANSCRIPT is
	// answered with one ACP_TRANSCRIPT snapshot (reset=true); every
	// later change fans out as an ACP_TRANSCRIPT delta on every control
	// connection. PROMPT_ACP sends one user turn; ANSWER_PERMISSION
	// answers the agent's pending tool-permission request.
	FrameGetAcpTranscript FrameType = 0x3f // C → S, JSON, control
	FrameAcpTranscript    FrameType = 0x40 // S → C, JSON, control
	FramePromptAcp        FrameType = 0x41 // C → S, JSON, control
	FrameAnswerPermission FrameType = 0x42 // C → S, JSON, control
	// SUBMIT_RESULT carries an ACP session's typed result from its own
	// `hived mcp-submit` server (or Hive's Pi extension), on a
	// ModeSession connection bound to that session. It is checked
	// against the session's per-start nonce and then reported in
	// ACP_TRANSCRIPT's result fields. Answered with SUBMIT_RESULT_OK
	// once it is recorded, or ERROR: the submit tool returns to the
	// agent only after that, so the turn cannot end before the daemon
	// holds the result and be reported as having none.
	FrameSubmitResult   FrameType = 0x43 // C → S, JSON, control
	FrameSubmitResultOK FrameType = 0x44 // S → C, JSON, control
	// SET_SESSION_KIND moves an ACP-capable session between ACP and a
	// terminal in the same conversation: kind "pty" takes it over in a
	// PTY, "acp" hands it back. Answered by the SESSION_EVENT the
	// restart sends, or ERROR.
	FrameSetSessionKind FrameType = 0x45 // C → S, JSON, control
	// SEND_TO_SESSION hands a running session a one-line note (spec
	// 338). Answered with SENT on success or ERROR (session_busy,
	// session_dead, delivery_failed, bad_payload). A plugin gets
	// mode_not_allowed; a ModeSession connection is served only when its
	// session holds the orchestrator grant (spec 389), else
	// not_orchestrator, and its target is resolved within its own project.
	FrameSendToSession FrameType = 0x46 // C → S, JSON, control
	FrameSent          FrameType = 0x47 // S → C, JSON, control

	// Archive (spec 518). ARCHIVE_SESSION stops a session and keeps a
	// durable record (never pruned, worktree untouched); LIST_ARCHIVED
	// is answered with ARCHIVED; UNARCHIVE_SESSION rebuilds the entry
	// like RESTORE_SESSION (an "added" event, then SESSION_RESTORED);
	// DELETE_ARCHIVED discards a record, optionally with its worktree.
	// Every success is followed by ARCHIVED so the client's list is
	// current. These are new frames rather than a flag on KILL_SESSION
	// on purpose: an older daemon ignores an unknown flag and would
	// close the session instead.
	FrameArchiveSession   FrameType = 0x48 // C → S, JSON, control
	FrameListArchived     FrameType = 0x49 // C → S, JSON, control
	FrameArchived         FrameType = 0x4a // S → C, JSON, control
	FrameUnarchiveSession FrameType = 0x4b // C → S, JSON, control
	FrameDeleteArchived   FrameType = 0x4c // C → S, JSON, control

	// Observe (spec 390). WAIT_SESSION blocks the daemon-side until a
	// sibling session in the caller's project reaches one of the named
	// states, then answers WAITED. Served to a ModeSession connection
	// only: it is the in-session half of `hived wait`.
	FrameWaitSession FrameType = 0x4d // C → S, JSON, control
	FrameWaited      FrameType = 0x4e // S → C, JSON, control

	// Workflow-engine prerequisites (spec 528). ACK answers a control
	// request that carried a non-zero req_id and has no reply frame of
	// its own; CANCEL_ACP stops an ACP session's running turn;
	// LIST_ACP_AGENTS / ACP_AGENTS is the ACP catalog with the user's
	// ceilings, for a plugin that has no Wails binding to ask.
	FrameAck           FrameType = 0x4f // S → C, JSON, control
	FrameCancelAcp     FrameType = 0x50 // C → S, JSON, control
	FrameListAcpAgents FrameType = 0x51 // C → S, JSON, control
	FrameAcpAgents     FrameType = 0x52 // S → C, JSON, control

	// Workflow-engine prerequisites, part two (spec 528). PLUGIN_MESSAGE
	// is the plugin ⇄ GUI side channel and travels both ways. PREPARE_
	// WORKTREE builds (and optionally merges into) a worktree on a
	// run-owned branch; COMMIT_WORKTREE commits everything in one.
	FramePluginMessage    FrameType = 0x53 // C ⇄ S, JSON, control
	FramePrepareWorktree  FrameType = 0x54 // C → S, JSON, control
	FramePreparedWorktree FrameType = 0x55 // S → C, JSON, control
	FrameCommitWorktree   FrameType = 0x56 // C → S, JSON, control

	// Dictation capture HUD (spec 553). SET_FOCUSED_SESSION is a GUI's
	// "the user is looking at this session" report, which the menu-bar
	// HUD uses as its default target. The HUD's settings travel in
	// SET_DICTATION / DICTATION below. None of these carries text for a
	// session: the HUD delivers through SEND_TO_SESSION, and
	// TestHUDFramesCarryNoText pins that.
	FrameSetFocusedSession FrameType = 0x57 // C → S, JSON, control
	// 0x58 and 0x59 were SET_GLOBAL_HOTKEY / GLOBAL_HOTKEY (contract 36),
	// a hotkey-only payload. They are retired, not reused: a menu bar
	// built against them can outlive a daemon upgrade, and would read a
	// new payload shape on the old number as "hotkey disabled".

	// Pinned responses (spec 566; types in pins.go). ADD_PIN is sent
	// only on a session connection, for the session its HELLO named.
	// GET_PINS answers one or more PINS pages; GET_PIN_BODY answers
	// PIN_BODY. PINS_CHANGED is the delta broadcast to control clients.
	FrameAddPin      FrameType = 0x5a // C → S, JSON, session mode only
	FrameAddPinOK    FrameType = 0x5b // S → C, JSON
	FrameGetPins     FrameType = 0x5c // C → S, JSON, control
	FramePins        FrameType = 0x5d // S → C, JSON, control
	FrameGetPinBody  FrameType = 0x5e // C → S, JSON, control
	FramePinBody     FrameType = 0x5f // S → C, JSON, control
	FrameUnpin       FrameType = 0x60 // C → S, JSON, control
	FrameUnpinAll    FrameType = 0x61 // C → S, JSON, control
	FramePinsChanged FrameType = 0x62 // S → C, JSON, control

	// Dictation settings (spec 573). SET_DICTATION changes the fields it
	// names and leaves the rest; DICTATION carries all of them to every
	// control client after WELCOME and on change.
	FrameSetDictation FrameType = 0x63 // C → S, JSON, control
	FrameDictation    FrameType = 0x64 // S → C, JSON, control

	// TRUST_WORKTREE answers a worktree whose folder trust was withheld
	// by the provenance rule (explicit-folder-trust). No reply frame:
	// PROJECT_EVENT(updated) carries the result.
	FrameTrustWorktree FrameType = 0x65 // C → S, JSON, control
)

// ControlRequestFrames lists every frame a control-mode client may send.
// FramePluginMessage travels both ways but is classified here, once: the
// classification test wants each frame in exactly one list, and the
// client-to-daemon direction is the one that needs a gate.
// It is the parity contract for plugins: a plugin is a control client,
// so this is exactly what it can do (docs/plugins.md tabulates it and a
// test keeps the two in step). TestEveryFrameClassified fails when a new
// FrameType constant is in none of these lists.
var ControlRequestFrames = []FrameType{
	FrameListSessions, FrameCreateSession, FrameKillSession, FrameUpdateSession,
	FrameRestartSession, FrameRestoreSession, FrameListClosed,
	FrameListProjects, FrameCreateProject, FrameKillProject, FrameUpdateProject,
	FrameListWorktrees, FrameRemoveWorktree, FrameCreateWorktree,
	FrameRenameWorktree, FrameDeleteBranch, FrameSetWorktreeLabel,
	FrameListIdeas, FrameAddIdea, FrameUpdateIdea, FrameRemoveIdea,
	FrameResolvePrompt, FrameResolveWorktreeChoice,
	FrameGetActivity, FrameSearchTranscript, FrameGetTranscriptLines,
	FrameGetPlanReview, FrameResolvePlanReview,
	FrameClientCommand, FrameShutdown,
	FrameListPlugins, FrameInstallPlugin, FrameSetPluginEnabled, FrameRemovePlugin,
	FrameSetPluginConfig, FrameSetClientUI,
	FrameGetAcpTranscript, FramePromptAcp, FrameAnswerPermission,
	FrameSubmitResult, FrameSetSessionKind, FrameSendToSession,
	FrameArchiveSession, FrameListArchived, FrameUnarchiveSession, FrameDeleteArchived,
	FrameWaitSession, FrameCancelAcp, FrameListAcpAgents,
	FramePluginMessage, FramePrepareWorktree, FrameCommitWorktree,
	FrameSetFocusedSession, FrameSetDictation,
	FrameAddPin, FrameGetPins, FrameGetPinBody, FrameUnpin, FrameUnpinAll,
	FrameTrustWorktree,
}

// ControlEventFrames lists every frame the daemon sends on a control
// connection, as a reply or as a broadcast.
var ControlEventFrames = []FrameType{
	FrameWelcome, FrameError,
	FrameSessions, FrameSessionEvent, FrameProjects, FrameProjectEvent,
	FrameWorktrees, FrameClosed, FrameSessionRestored, FrameClientBroadcast,
	FrameIdeas, FrameIdeaEvent, FrameActivity,
	FrameTranscriptMatches, FrameTranscriptLines, FramePlanReview,
	FramePlugins, FramePluginEvent, FrameAcpTranscript,
	FrameSubmitResultOK, FrameSent, FrameArchived, FrameWaited,
	FrameAck, FrameAcpAgents, FramePreparedWorktree,
	FrameDictation,
	FrameAddPinOK, FramePins, FramePinBody, FramePinsChanged,
}

// NonControlFrames are the frames that never travel on a control
// connection: the handshake, attach-mode traffic, and the event /
// plan_review modes spoken by agents inside sessions.
var NonControlFrames = []FrameType{
	FrameHello, FrameData, FrameResize, FrameEvent, FrameRequestReplay,
	FrameAgentEvent, FramePlanReviewRequest, FramePlanReviewDecision,
}

func (t FrameType) String() string {
	switch t {
	case FrameHello:
		return "HELLO"
	case FrameWelcome:
		return "WELCOME"
	case FrameData:
		return "DATA"
	case FrameResize:
		return "RESIZE"
	case FrameEvent:
		return "EVENT"
	case FrameError:
		return "ERROR"
	case FrameListSessions:
		return "LIST_SESSIONS"
	case FrameSessions:
		return "SESSIONS"
	case FrameCreateSession:
		return "CREATE_SESSION"
	case FrameKillSession:
		return "KILL_SESSION"
	case FrameUpdateSession:
		return "UPDATE_SESSION"
	case FrameSessionEvent:
		return "SESSION_EVENT"
	case FrameListProjects:
		return "LIST_PROJECTS"
	case FrameProjects:
		return "PROJECTS"
	case FrameCreateProject:
		return "CREATE_PROJECT"
	case FrameKillProject:
		return "KILL_PROJECT"
	case FrameUpdateProject:
		return "UPDATE_PROJECT"
	case FrameProjectEvent:
		return "PROJECT_EVENT"
	case FrameRestartSession:
		return "RESTART_SESSION"
	case FrameRequestReplay:
		return "REQUEST_REPLAY"
	case FrameShutdown:
		return "SHUTDOWN"
	case FrameListWorktrees:
		return "LIST_WORKTREES"
	case FrameWorktrees:
		return "WORKTREES"
	case FrameRemoveWorktree:
		return "REMOVE_WORKTREE"
	case FrameCreateWorktree:
		return "CREATE_WORKTREE"
	case FrameRenameWorktree:
		return "RENAME_WORKTREE"
	case FrameDeleteBranch:
		return "DELETE_BRANCH"
	case FrameRestoreSession:
		return "RESTORE_SESSION"
	case FrameListClosed:
		return "LIST_CLOSED"
	case FrameClosed:
		return "CLOSED"
	case FrameSessionRestored:
		return "SESSION_RESTORED"
	case FrameClientCommand:
		return "CLIENT_COMMAND"
	case FrameClientBroadcast:
		return "CLIENT_BROADCAST"
	case FrameAgentEvent:
		return "AGENT_EVENT"
	case FrameListIdeas:
		return "LIST_IDEAS"
	case FrameIdeas:
		return "IDEAS"
	case FrameAddIdea:
		return "ADD_IDEA"
	case FrameUpdateIdea:
		return "UPDATE_IDEA"
	case FrameRemoveIdea:
		return "REMOVE_IDEA"
	case FrameResolvePrompt:
		return "RESOLVE_PROMPT"
	case FrameResolveWorktreeChoice:
		return "RESOLVE_WORKTREE_CHOICE"
	case FramePlanReviewRequest:
		return "PLAN_REVIEW_REQUEST"
	case FramePlanReviewDecision:
		return "PLAN_REVIEW_DECISION"
	case FrameGetPlanReview:
		return "GET_PLAN_REVIEW"
	case FramePlanReview:
		return "PLAN_REVIEW"
	case FrameResolvePlanReview:
		return "RESOLVE_PLAN_REVIEW"
	case FrameIdeaEvent:
		return "IDEA_EVENT"
	case FrameSetWorktreeLabel:
		return "SET_WORKTREE_LABEL"
	case FrameGetAcpTranscript:
		return "GET_ACP_TRANSCRIPT"
	case FrameAcpTranscript:
		return "ACP_TRANSCRIPT"
	case FramePromptAcp:
		return "PROMPT_ACP"
	case FrameAnswerPermission:
		return "ANSWER_PERMISSION"
	case FrameSubmitResult:
		return "SUBMIT_RESULT"
	case FrameSubmitResultOK:
		return "SUBMIT_RESULT_OK"
	case FrameSetSessionKind:
		return "SET_SESSION_KIND"
	case FrameSendToSession:
		return "SEND_TO_SESSION"
	case FrameSent:
		return "SENT"
	case FrameWaitSession:
		return "WAIT_SESSION"
	case FrameWaited:
		return "WAITED"
	case FrameAck:
		return "ACK"
	case FrameCancelAcp:
		return "CANCEL_ACP"
	case FrameListAcpAgents:
		return "LIST_ACP_AGENTS"
	case FrameAcpAgents:
		return "ACP_AGENTS"
	case FramePluginMessage:
		return "PLUGIN_MESSAGE"
	case FramePrepareWorktree:
		return "PREPARE_WORKTREE"
	case FramePreparedWorktree:
		return "PREPARED_WORKTREE"
	case FrameCommitWorktree:
		return "COMMIT_WORKTREE"
	case FrameSetFocusedSession:
		return "SET_FOCUSED_SESSION"
	case FrameSetDictation:
		return "SET_DICTATION"
	case FrameDictation:
		return "DICTATION"
	case FrameAddPin:
		return "ADD_PIN"
	case FrameAddPinOK:
		return "ADD_PIN_OK"
	case FrameGetPins:
		return "GET_PINS"
	case FramePins:
		return "PINS"
	case FrameGetPinBody:
		return "GET_PIN_BODY"
	case FramePinBody:
		return "PIN_BODY"
	case FrameUnpin:
		return "UNPIN"
	case FrameUnpinAll:
		return "UNPIN_ALL"
	case FrameTrustWorktree:
		return "TRUST_WORKTREE"
	case FramePinsChanged:
		return "PINS_CHANGED"
	case FrameArchiveSession:
		return "ARCHIVE_SESSION"
	case FrameListArchived:
		return "LIST_ARCHIVED"
	case FrameArchived:
		return "ARCHIVED"
	case FrameUnarchiveSession:
		return "UNARCHIVE_SESSION"
	case FrameDeleteArchived:
		return "DELETE_ARCHIVED"
	case FrameGetActivity:
		return "GET_ACTIVITY"
	case FrameActivity:
		return "ACTIVITY"
	case FrameSearchTranscript:
		return "SEARCH_TRANSCRIPT"
	case FrameTranscriptMatches:
		return "TRANSCRIPT_MATCHES"
	case FrameGetTranscriptLines:
		return "GET_TRANSCRIPT_LINES"
	case FrameTranscriptLines:
		return "TRANSCRIPT_LINES"
	case FrameListPlugins:
		return "LIST_PLUGINS"
	case FramePlugins:
		return "PLUGINS"
	case FrameInstallPlugin:
		return "INSTALL_PLUGIN"
	case FrameSetPluginEnabled:
		return "SET_PLUGIN_ENABLED"
	case FrameRemovePlugin:
		return "REMOVE_PLUGIN"
	case FramePluginEvent:
		return "PLUGIN_EVENT"
	case FrameSetPluginConfig:
		return "SET_PLUGIN_CONFIG"
	case FrameSetClientUI:
		return "SET_CLIENT_UI"
	default:
		return fmt.Sprintf("UNKNOWN(0x%02x)", byte(t))
	}
}

// ErrFrameTooLarge is returned when a frame's declared length exceeds
// MaxPayload. The connection should be dropped.
var ErrFrameTooLarge = errors.New("wire: frame exceeds max payload")

// WriteFrame writes a single framed message to w.
func WriteFrame(w io.Writer, t FrameType, payload []byte) error {
	if len(payload) > MaxPayload {
		return ErrFrameTooLarge
	}
	var hdr [5]byte
	hdr[0] = byte(t)
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads a single framed message from r. Returns ErrFrameTooLarge
// if the declared length is over the cap. A connection that ends between
// frames returns its own error (io.EOF for a clean close); one that ends
// inside a frame returns an error that is also io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (FrameType, []byte, error) {
	var hdr [5]byte
	if n, err := io.ReadFull(r, hdr[:]); err != nil {
		if n > 0 {
			err = cutOff(err)
		}
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > MaxPayload {
		return 0, nil, ErrFrameTooLarge
	}
	if n == 0 {
		return FrameType(hdr[0]), nil, nil
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return 0, nil, cutOff(err)
	}
	return FrameType(hdr[0]), payload, nil
}

// cutOff marks err as having ended a frame partway through.
func cutOff(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return io.ErrUnexpectedEOF
	}
	return fmt.Errorf("%w: %w", io.ErrUnexpectedEOF, err)
}
