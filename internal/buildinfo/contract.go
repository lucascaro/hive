// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package buildinfo

// DaemonContract is the compatibility generation of everything the
// daemon exposes to a client: the wire frames it understands, the
// session semantics behind them, and the registry state it persists.
//
// Bump it whenever a GUI built against the new tree cannot correctly
// drive a daemon built against the old one. Do NOT bump it for
// GUI-only changes, or for daemon-side changes a client cannot
// observe (a refactor, a log line, a comment): a needless bump costs
// the user every running session, because the GUI answers a bump by
// demanding a full restart instead of a cheap reload.
//
// This is deliberately NOT BuildID. BuildID is a git revision, so it
// changes for a CSS tweak — comparing it treated every rebuild as a
// stale daemon, which is the bug this constant exists to fix. It is
// also not wire.PROTOCOL_VERSION: that one is a hard gate (the daemon
// refuses a mismatched HELLO outright, see internal/daemon), so it
// cannot express "these two can still talk, but the GUI should
// restart the daemon to pick up new behavior".
//
// scripts/check-daemon-contract.sh fails CI on a PR that touches
// daemon-side code without changing this value.
// History (newest first), so a bump is a decision with a record and
// not just a number going up:
//
//	46 — Workflow engine embed (spec 529, P4). ARCHIVE_SESSION gains
//	    expected_kind: the daemon refuses with kind_mismatch when the
//	    session's kind differs (it was taken over in a terminal since the
//	    caller listed it) or its kind generation (SessionInfo.kind_gen,
//	    expected_kind_gen: taken over and handed back) differs, and refuses a
//	    session that is mid kind switch as archive_busy. The workflows plugin now ships inside hived and sends
//	    it on every run-end archive; an older daemon would drop the field
//	    and archive a taken-over terminal. Plugins also no longer inherit
//	    HIVE_WF_* from the daemon's environment.
//	45 — Explicit per-project folder trust (spec explicit-folder-trust).
//	    ProjectInfo gains folder_trusted / revoked_worktrees /
//	    revoked_heads, project requests a folder_trusted grant,
//	    CreateSpec and SetSessionKindReq allow_untrusted_config, and a
//	    new TRUST_WORKTREE frame whose grant must name the commit
//	    checked out (head). An ACP
//	    Codex or Pi start in an untrusted folder is refused with
//	    untrusted_folder until confirmed, on every start (restart and
//	    revive included), and a refused create is removed; legacy
//	    projects and ACP sessions are migrated once at boot. An older daemon ignores every one of these, so a
//	    GUI built against this tree would show trust it cannot enforce.
//	44 — A restart always records the old process's exit in the state
//	    history before the respawn's reset to idle (it was recorded only
//	    when the exit watcher beat Restart's teardown to the registry
//	    lock, and never for an ACP adapter). `hived wait --state exited`
//	    spanning a restart answers exited instead of hanging, so a client
//	    driving an older daemon cannot rely on seeing that exit. A
//	    restart also keeps an unplaced opening prompt (pending_prompt)
//	    for the respawned process, and a revived Codex/Copilot session
//	    with no agent session id captures one from the new process.
//	43 — Per-project opt-in to the repo's git hooks on worktree
//	    creation. ProjectInfo, CreateProjectReq and UpdateProjectReq
//	    gained run_worktree_hooks. An older daemon drops the unknown
//	    field, so a newer GUI would show the box ticked, report success
//	    and still skip post-checkout on every new worktree.
//	42 — Workflow-engine prerequisites, part 3 (spec 529, B3-R7).
//	    ARCHIVE_SESSION and REMOVE_WORKTREE now ACK their req_id on
//	    success, and REMOVE_WORKTREE takes workflow_run_id: a plugin may
//	    then remove a kept (delete_branch false) hive/wf/<run>/ branch's
//	    worktree despite unpushed commits. A plugin built against this
//	    tree would wait forever on an ack an older daemon never sends,
//	    and would be refused the removal.
//	41 — Dictation box on Windows (spec 575). A control client whose
//	    HELLO names wire.DictationClientPrefix is headless, like
//	    hivebar: it is not counted as a client that can answer a plan
//	    review or worktree choice, gets no PLUGIN_MESSAGEs and cannot
//	    announce plugin UIs. A Windows GUI built against this tree opens
//	    one such connection per window; an older daemon would count it
//	    as an answerer and park questions on it, so the GUI restarts it.
//	40 — Dictation settings (spec 573). SET_DICTATION (0x63) and
//	    DICTATION (0x64) replace SET_GLOBAL_HOTKEY / GLOBAL_HOTKEY,
//	    whose numbers (0x58/0x59) are retired, not reused: the payload
//	    now carries the chord and handy_auto_start, persisted in
//	    dictation.json (migrated once from global-hotkey.json). A GUI
//	    built against this tree cannot set the chord on an older daemon,
//	    so it restarts it. A menu bar still running from before the
//	    upgrade never receives DICTATION and keeps its last chord until
//	    it restarts; a new menu bar paired with an older daemon registers
//	    no chord until the GUI restarts that daemon.
//	39 — Pinned responses (spec 566). ADD_PIN on a session
//	    connection; GET_PINS / PINS pages, GET_PIN_BODY / PIN_BODY,
//	    UNPIN, UNPIN_ALL and the PINS_CHANGED broadcast on a control
//	    connection; SessionInfo.pin_count. A GUI built against this
//	    asks an older daemon for pins it cannot answer.
//	38 — Plugin limits. A plugin socket now refuses, with
//	    mode_not_allowed, DATA and RESIZE on an attach or create
//	    connection, ANSWER_PERMISSION, RESOLVE_PLAN_REVIEW,
//	    RESOLVE_WORKTREE_CHOICE, SHUTDOWN, INSTALL_PLUGIN,
//	    SET_PLUGIN_ENABLED, REMOVE_PLUGIN, RESOLVE_PROMPT with paste,
//	    SET_PLUGIN_CONFIG for another plugin, and PROMPT_ACP into a
//	    session the plugin did not spawn. A GUI built
//	    against this tree documents and relies on those refusals (the
//	    trust prompt cannot be skipped through a plugin's socket); an older
//	    daemon still serves them, so the GUI must restart it.
//	37 — Verified session identity. Every spawn gets a fresh
//	    HIVE_SESSION_TOKEN, and a ModeSession, ModeEvent or
//	    ModePlanReview HELLO must carry it as session_token (event and
//	    plan_review HELLOs now name their session_id) or the daemon
//	    refuses it with the new ERROR code session_auth_failed; an event
//	    or plan-review connection may only act on its own session. The hived subcommands, the Claude hook and the Pi
//	    extension that ship beside this daemon send the token; an older
//	    daemon ignores it. That daemon still takes any claimed session
//	    id on trust, so the GUI restarts it to get the check rather than
//	    reloading into it.
//	36 — Dictation capture HUD (spec 553). New SET_FOCUSED_SESSION
//	    (0x57), which stamps SessionInfo.focused_at and broadcasts a
//	    SESSION_EVENT of the new kind "focus"; SET_GLOBAL_HOTKEY (0x58);
//	    and GLOBAL_HOTKEY (0x59), sent after WELCOME and on change. A GUI
//	    built against this tree reports focus and syncs the chord into
//	    nothing on an older daemon, and the menu bar there never learns a
//	    chord, so its HUD stays off.
//	35 — Workflow-engine prerequisites, part 2 (spec 528). New
//	    PLUGIN_MESSAGE (0x53, both ways: a plugin to every UI client, a
//	    UI client to a named plugin), PREPARE_WORKTREE (0x54) answered by
//	    PREPARED_WORKTREE (0x55), and COMMIT_WORKTREE (0x56) answered by an
//	    ACK that gains committed and head. A workflow plugin or GUI built
//	    against this tree and run on an older daemon gets an unknown-frame
//	    refusal, or no answer, for all four.
//	34 — Workflow-engine prerequisites, part 1 (spec 528). Any control
//	    request may carry req_id, echoed on ERROR, with a new ACK frame
//	    (0x4f) for requests with no reply of their own; CREATE_SESSION is
//	    ACKed as soon as its entry exists. CreateSpec gains
//	    workflow_run_id (a composed plugin:<id>/workflow:<run> principal)
//	    and result_schema, which Registry.SubmitResult enforces and which
//	    is persisted. New CANCEL_ACP (0x50), LIST_ACP_AGENTS (0x51) and
//	    ACP_AGENTS (0x52); ACP_TRANSCRIPT gains stop_reason and usage;
//	    WELCOME gains boot_id. A plugin built against this tree and run
//	    on an older daemon times out waiting for an ACK that never comes.
//	33 — Session observation (spec 390). A ModeSession connection may now
//	    send LIST_SESSIONS (narrowed to its own project) and the new
//	    WAIT_SESSION, answered with WAITED. The GUI never sends either, but
//	    the `hived session list` / `hived wait` that ships beside it does:
//	    reloaded against an older daemon they are refused with
//	    mode_not_allowed, so an agent's wait silently never works until the
//	    daemon restarts.
//	32 — Orchestrator grant (spec 389). CreateSpec, UpdateSessionReq and
//	    SessionInfo gain "orchestrator", persisted per session, and a
//	    ModeSession connection may now send SEND_TO_SESSION when its
//	    session holds the grant (new ERROR code not_orchestrator). A GUI
//	    built after this against an older daemon would show a toggle the
//	    daemon silently ignores; an older GUI cannot grant at all.
//	31 — Session messaging via Pi's Hive extension (spec 338, phase 3). A
//	    new SENT delivery value, "extension", and a HIVE_PI_INBOX variable
//	    in a Pi session's environment. An older daemon never sets it, so a
//	    new GUI against it just sees typed delivery; an older GUI reports
//	    an extension delivery as typed.
//	30 — OSC 7501 status tier (spec 517). A new state_source, "osc",
//	    for states the daemon read off a program's own terminal status
//	    reports, and the daemon now answers an agent's OSC 7501
//	    capability query at spawn. A GUI built before this renders
//	    "osc" as "reported by the agent" and treats it as a live agent
//	    tier (plan staleness, activity); a GUI built after it against an
//	    older daemon never sees the tier, so Esc keeps a hook-driven
//	    session "working" until the staleness timeout.
//	29 — Archive (spec 518). New frames ARCHIVE_SESSION (0x48),
//	    LIST_ARCHIVED (0x49), ARCHIVED (0x4a), UNARCHIVE_SESSION (0x4b) and
//	    DELETE_ARCHIVED (0x4c), and the <stateDir>/archived/ store the
//	    orphan-worktree reclaim now honours. A GUI built after this against
//	    an older daemon gets an Archive action whose frames are rejected as
//	    unknown; a GUI built before it never offers one.
//	28 — Session messaging via Claude's inbox (spec 338, phase 2). A new
//	    SENT delivery value, "socket". A GUI built after this against an
//	    older daemon never sees it (the daemon types instead); a GUI built
//	    before it against this daemon reports a socket delivery as typed.
//	27 — Session messaging (spec 338, phase 1). New frames SEND_TO_SESSION
//	    (0x46) / SENT (0x47), the notify_when_idle flag on SessionInfo and
//	    UPDATE_SESSION, and the SESSION_EVENT(idle_ping) kind. A GUI built
//	    after this against an older daemon gets a message sheet whose sends
//	    are rejected as unknown frames and a bell that never rings.
//	26 — ACP folder trust (issue 505). A Claude ACP session in a folder
//	    that is neither a Hive project nor trusted in Claude's own state
//	    starts with settingSources ["user"], so the folder's hooks,
//	    .mcp.json servers, env and apiKeyHelper do not run, and the
//	    transcript gets a "notice" item. A security fix that lives in the
//	    daemon: a GUI reloaded into a daemon built before it would keep
//	    starting such sessions with the folder's project config loaded.
//	25 — ACP takeover and hand-back (spec 496, phase 4). New frame
//	    SET_SESSION_KIND (0x45) moves an ACP session into a terminal in
//	    the same conversation and back, persisting the new kind; refusals
//	    takeover_refused and acp_writer_locked. A GUI built with this
//	    sends a frame a daemon built before it does not know.
//	24 — ACP typed results and trust (spec 496, phase 3). New frames
//	    SUBMIT_RESULT (0x43, on a session connection) and
//	    SUBMIT_RESULT_OK (0x44); ACP_TRANSCRIPT gains prompt_id,
//	    result_status and result; CREATE_SESSION gains acp_mode. Every
//	    ACP session is now set to a mode at or below the user's ceiling
//	    (agent-settings.json acp_mode_ceiling), Pi runs only unattended,
//	    and the session's own submit_result is the one permission the
//	    daemon answers. A GUI built with this reads the result fields and
//	    the Settings ceiling, which a daemon built before it neither sends
//	    nor enforces.
//	23 — GET_ACP_TRANSCRIPT's snapshot is queued on the connection's own
//	    ACP_TRANSCRIPT fan-out instead of being written directly, so it
//	    is ordered with the deltas around it (spec 496, phase 2). The
//	    GUI's transcript view relies on that order: against a daemon
//	    built before it, a reply can wipe a streamed chunk or be
//	    followed by one it already holds, and the view shows a
//	    truncated or doubled message.
//	    ACP refusals (no_such_session, acp_busy, session_dead, …) now
//	    carry the session_id they were for, which is how the GUI gives
//	    a refused prompt back to its box.
//	22 — ACP sessions (spec 496, phase 1): SessionInfo gained kind and
//	    spawned_by, CreateSpec gained kind, and the GET_ACP_TRANSCRIPT /
//	    ACP_TRANSCRIPT / PROMPT_ACP / ANSWER_PERMISSION frames drive a
//	    session the daemon runs over the Agent Client Protocol instead
//	    of a PTY, on the new acp state tier. A daemon built before this
//	    silently creates a terminal session for a kind=acp request; a GUI
//	    built before it would try to attach a terminal to an ACP session.
//	21 — Plan review moves into the bundled plan-review plugin (spec
//	    471, phase 2). The daemon parks a review only for a client whose
//	    SET_CLIENT_UI names that plugin, and reads "is review on" from
//	    the plugin, not agent-settings.json. A GUI built before this never
//	    announces, so every review would fall back to the terminal; one
//	    built after it would get reviews parked with no UI from an older
//	    daemon.
//	20 — GUI plugin surfaces (spec 471, phase 1). Plugin API 0.2:
//	    manifests may declare a "ui" entry, PluginInfo gains ui and
//	    config, and SET_PLUGIN_CONFIG stores a UI plugin's settings. A
//	    GUI built before this cannot load UI plugins or save their
//	    settings; one built after it cannot tell an older daemon's
//	    refused 0.1 plugins from UI-less ones.
//	19 — Laya state classification (spec 458). A new state_source,
//	    "laya", for states the daemon inferred by asking a user-run Laya
//	    model about a session's screen. A GUI built before this renders
//	    it "reported by the agent" and treats it as a live agent tier
//	    (plan staleness, activity), so the pair must move together.
//	18 — Headless plugins (spec 460). LIST_PLUGINS / PLUGINS /
//	    INSTALL_PLUGIN / SET_PLUGIN_ENABLED / REMOVE_PLUGIN /
//	    PLUGIN_EVENT (0x37-0x3c), the nonce on wire.Error, and the
//	    daemon-supervised plugin processes behind them, each served on
//	    its own per-run socket. A GUI built after this against an older
//	    daemon gets a plugin list that never resolves and installs that
//	    are silently ignored.
//	17 — Plan review (spec 457). A new events-socket mode, plan_review,
//	    where an agent's hook or extension holds a request open for the
//	    user's approve or deny; SessionInfo.pending_plan_review; and
//	    GET_PLAN_REVIEW / PLAN_REVIEW / RESOLVE_PLAN_REVIEW (0x34-0x36)
//	    for the GUI. The pair is inseparable: an older GUI connected to
//	    this daemon counts as a client that can answer, so an agent
//	    would park a review nobody can see, and an older daemon answers
//	    a new hook's plan_review HELLO with mode_not_allowed.
//	    hivebar no longer counts as a client that can answer at all.
//	16 — Worktree setup failures are put to the user (spec 451).
//	    SessionInfo gained pending_worktree_choice (carrying a park_id)
//	    and the `blocked` phase; RESOLVE_WORKTREE_CHOICE (0x31), which
//	    echoes that park_id, answers it. The daemon
//	    no longer branches from a stale cached ref, or drops the
//	    worktree and starts in the project directory, on its own — it
//	    parks the create and waits. That makes the pair inseparable in
//	    both directions: an older GUI talking to this daemon shows a
//	    session stuck in an unknown phase with no dialog and no way to
//	    answer it (the create never completes), and a newer GUI talking
//	    to an older daemon waits for a question that daemon will never
//	    ask while it quietly does the thing the user was supposed to
//	    approve. Neither is an empty answer; both are wrong ones.
//	15 — Transcript search (spec 431). SEARCH_TRANSCRIPT /
//	    TRANSCRIPT_MATCHES and GET_TRANSCRIPT_LINES / TRANSCRIPT_LINES:
//	    the daemon reads an agent's on-disk JSONL transcript and answers
//	    capped match anchors plus a bounded window of lines. A GUI built
//	    with this cannot find text on an alt-screen session against an
//	    older daemon — the frames are simply unanswered, so ⌘F would
//	    hang on a pending state rather than degrade.
//	14 — Self-healing Pi state (spec 423). AgentEvent gains instance /
//	    seq, an ordering key on the Pi extension's state-bearing
//	    reports; the daemon applies an unseen key without the timestamp
//	    guard and treats a seen one as proof of life only. Pi sessions
//	    are spawned with HIVE_PI_HEARTBEAT=1, and the extension re-sends
//	    its latest state every 5 s. An old daemon ignores the key, so the
//	    heartbeat is gated on that variable: re-applying beats through
//	    the timestamp guard would re-raise waits the user had cleared.
//	13 — Activity staleness. ACTIVITY is sent for every accepted
//	    agent event (a bare liveness frame for kinds that carry no
//	    activity), every frame and the GET_ACTIVITY answer carry
//	    stale_at on the daemon clock, and ActivityMsg.plan is no longer
//	    omitempty: null means unchanged, [] means emptied. A GUI built
//	    after this, against an older daemon, never learns a plan was
//	    emptied and renders no staleness in the inspector panel or
//	    activity grid.
//	12 — Subagent attribution. Two new AgentEvent kinds,
//	    subagent_start / subagent_end, from Claude's SubagentStart /
//	    SubagentStop hooks; AgentEvent and ToolEvent gain agent_id /
//	    agent_type, AgentEvent gains running_agents, and SessionInfo
//	    gains subagents_running. Tool events tagged with agent_id no
//	    longer move state, current_tool, the plan or its tally.
//	    Same hazard as 11: an old daemon drops the new kinds at its
//	    allowlist and closes the reporter's connection, so a new hook
//	    against an old daemon loses every event after them on that
//	    connection, and an old daemon still lets a subagent's tool
//	    event flip a finished parent turn back to working.
//	11 — Agent activity. The three hooks that used to collapse into one
//	    permission_resolved now report tool_start / tool_end / plan,
//	    AgentEvent carries tool/target/call_id/ok/items, SessionInfo
//	    carries plan_done/plan_total/current_tool, and two frames are
//	    new: GET_ACTIVITY (0x2b) and ACTIVITY (0x2c).
//	    The bump is NOT merely "the new GUI shows no activity against
//	    an old daemon". An old daemon drops any AGENT_EVENT whose kind
//	    is outside its allowlist (internal/daemon: "unknown kind"), so
//	    a new `hived hook` reporting tool_start/tool_end to one loses
//	    the working-state effect permission_resolved used to deliver —
//	    a session mid-tool reads as idle or stays stuck on its last
//	    wait. That is a STATE regression, the same class as 2, not just
//	    a missing feature. The hook binary and the daemon ship in one
//	    bundle, so they only disagree across an in-place upgrade, which
//	    is exactly what this constant is read to prevent.
//	10 — Finished and failed agent turns want the user. turn_end now
//	    lands in waiting_input, an agent-reported error stands until the
//	    user looks and counts toward needs_attention, and the new `idle`
//	    event kind is a plain stop. No frame or field changed; like 8 the
//	    change lives entirely in the daemon (and the Pi extension it
//	    writes at start), so without a bump the GUI offers its cheap
//	    reload and the user keeps a hived that still drops finished turns
//	    to idle and lets errors fade.
//	9 — Worktree group names. SET_WORKTREE_LABEL (0x2a) sets or clears
//	    the user-authored name of a worktree group, persisted on the
//	    owning project (ProjectMetaFile.worktree_labels) and delivered
//	    on ProjectInfo.worktree_labels, broadcast as PROJECT_EVENT so
//	    every open sidebar repaints rather than only the connection
//	    that set it. An old daemon does not know the frame and would
//	    drop it on the floor, so a new GUI would show the name it just
//	    typed, report success, and persist nothing — the silent
//	    wrong-answer mode this constant exists to prevent. Renames no
//	    session, branch or directory, and is the one worktree mutation
//	    allowed while sessions live in the worktree.
//	8 — DEC private modes survive a reattach. The snapshot and the
//	    resize replay now end by re-asserting whatever the program had
//	    set — bracketed paste (2004), mouse tracking (9/1000/1002/1003),
//	    mouse encoding (1005/1006/1015), app-cursor keys (1) and focus
//	    reporting (1004). The snapshot's DECSTR had been clearing all of
//	    them while only alt-screen and cursor visibility were restored,
//	    so a reattached tile lost them for the life of the session. No
//	    frame or field changed, and that is exactly why it needs the
//	    bump: the fix lives entirely in the daemon, so without one the
//	    GUI offers its cheap reload, the user keeps the hived they
//	    already had, and a >1 KiB paste still arrives split in three
//	    while they believe they have the fix. The bump forces the
//	    daemon restart that actually delivers it.
//	7 — Starting a session from an idea. CreateSpec gained
//	    initial_prompt (delivered as an argv positional to Claude and
//	    Pi, typed into the PTY on the first idle edge for the agents
//	    that present a prompt box, and refused outright for the shell
//	    and custom agents) and idea_id (the daemon flips that idea to `started`
//	    once the prompt lands). UPDATE_IDEA gained kind and project_id,
//	    so the inbox can correct a mis-filed note. Both directions are
//	    silent-wrong without the bump, which is why it is one: an older
//	    daemon drops the unknown JSON fields, so a newer GUI would show
//	    a session that never got its prompt and a re-kind that never
//	    happened — a wrong answer, not an empty one.
//	6 — Narrowed socket for agent children. The daemon binds a second
//	    listener next to the control socket (<sock>.events) serving only
//	    HELLO{mode:event} (one state report) and the new
//	    HELLO{mode:session} (ADD_IDEA / LIST_IDEAS, and a SESSIONS
//	    snapshot narrowed to the caller's own session); every other mode
//	    and verb is answered with mode_not_allowed. HIVE_SOCKET in a
//	    spawned session's environment now names THAT socket, and
//	    `hive idea` speaks mode:session rather than mode:control. A
//	    session revived by an older daemon hands its agent the control
//	    socket, and an older `hive idea` dialling the events socket in
//	    mode:control is refused, so the pair has to move together —
//	    which is exactly what a bump forces.
//	5 — Ideas: the LIST_IDEAS / IDEAS / ADD_IDEA / UPDATE_IDEA /
//	    REMOVE_IDEA / IDEA_EVENT frame set, the registry-owned ideas/
//	    directory behind it, and the project_has_ideas refusal that
//	    KILL_PROJECT now answers with when a delete would destroy open
//	    ideas. A GUI built after this against an older daemon gets an
//	    inbox that never resolves; a daemon built after it refuses a
//	    project delete an older GUI cannot confirm.
//	4 — ModeEvent + FrameAgentEvent: a new connection mode an agent's
//	    hook (`hived hook`) or extension dials to report a state
//	    observation. A GUI never opens this mode itself, but a daemon
//	    that predates it answers HELLO{mode:event} with unknown_mode,
//	    which is why the bump: an old daemon paired with a new hook is
//	    silently missing the hook tier rather than erroring loudly.
//	3 — SessionInfo gained state, state_source, last_prompt and
//	    last_summary, plus the SESSION_EVENT(state) kind that reports
//	    them. A GUI built before this shows no state glyphs at all; a
//	    GUI built after it, talking to an older daemon, would show
//	    every session as permanently idle.
//	2 — SessionInfo gained needs_attention, driven by a daemon-side
//	    bell scanner and cleared through UPDATE_SESSION. A GUI built
//	    before this cannot see or clear the flag.
//	1 — first contract; everything up to and including the
//	    CLIENT_COMMAND relay.
const DaemonContract = 46

// Identity is this binary's full build identity. `hived --version
// --json` prints it, and Welcome carries the same three values, so a
// GUI can interrogate BOTH the daemon it is talking to and a staged
// update bundle it has not installed yet — and decide between a
// GUI-only reload and a full restart before the user commits to
// either.
type Identity struct {
	Release        string `json:"release"`
	BuildID        string `json:"build_id"`
	DaemonContract int    `json:"daemon_contract"`
}

// CurrentIdentity returns this binary's Identity.
func CurrentIdentity() Identity {
	return Identity{
		Release:        Version(),
		BuildID:        BuildID(),
		DaemonContract: DaemonContract,
	}
}
