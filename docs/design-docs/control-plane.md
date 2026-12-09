# The control plane

Why Hive's daemon becomes the source of truth for what every agent
session is *doing*, not only for its PTY; how it learns that from
agents that cooperate and from agents that don't; and why the answer
lives in `hived`, not in the GUI.

Implemented across three specs, in this order:

1. [336 — session state model](../product-specs/336-session-state-model.md)
   (the core; everything else depends on it)
2. [337 — idea inbox](../product-specs/337-idea-inbox.md)
3. [338 — session messaging](../product-specs/338-session-messaging.md)

## The question it answers

A multiplexer answers "which PTYs exist and what bytes did they emit."
With a dozen agent sessions across projects that is not the question
the user has. The question is: *who is working, who is waiting on me,
who finished, what was each one asked, and how do I hand one of them
something.* Today Hive answers a sliver of that with the terminal bell
(`NeedsAttention`) and nothing else.

The landscape (Conductor, Nimbalyst, Claude Squad, kandev, Cyclops, …)
has converged on "worktrees + parallel agents + diff review + kanban".
That is table stakes and someone else's fight. What none of them do is
answer the question above **across agent CLIs** from a single daemon
that outlives the UI. That is the gap Hive fills.

## Tiers of knowledge

Agents differ wildly in what they expose. Rather than pretend
otherwise, the control plane has explicit tiers, and every session
carries which tier it is on (`state_source` on the wire). Four are
ranked by trust; a fifth (`laya`) and a sixth (`osc`) only fill gaps:

| Tier | Source | Agents | What Hive learns |
|------|--------|--------|------------------|
| `hook` | Agent-native lifecycle hooks calling back into `hived` | Claude Code | exact turn boundaries, permission prompts, prompt/summary text |
| `extension` | A Hive-shipped extension loaded into the agent at spawn | Pi | exact turn boundaries (`agent_start` / `agent_settled`), prompt/summary text, a per-session inbox socket |
| `acp` | The Agent Client Protocol stream `hived` itself drives, for an `acp` session ([acp-session-kind.md](acp-session-kind.md)) | Claude, Codex; Pi when unattended tool use is allowed; not yet Gemini or Copilot (their modes cannot be capped) | exact turn boundaries, permission requests, tool calls and plan. Ranks with `hook`, and never goes stale: the daemon owns the stream |
| `heuristic` | PTY output cadence + bell + OSC title + process exit | shell, Codex, Gemini, Copilot, Aider, custom | working / idle / exited, "waiting" only via bell |
| `osc` | The program's own OSC 7501 status report (`state=working\|idle\|blocked\|done\|error`), read off the PTY stream (spec 517, [agent-osc-signals.md](../references/agent-osc-signals.md)). The daemon answers the capability query that makes Claude emit it | Claude Code (verified); Codex 0.163+ emits it unprompted | fills in only while no tier is speaking; never overrides a fresh hook, extension or ACP report. One exception: an `idle` ending an `osc` `working` ends a hook `working` — Esc, which fires no hook. Forgeable like the bell, so it uses `state` and `kind` only, never `msg`/`title` |
| `laya` | The daemon's classification of the visible screen by a user-run Laya model (spec 458, [laya-state-classifier.md](laya-state-classifier.md)) | any, when configured | fills in only while the trusted tier is absent or stale; any real agent event takes the session back |

**Implemented: the `acp` tier** (spec 496). An ACP session (see
[acp-workflows.md](acp-workflows.md)) reports exact turn boundaries and
permission requests over `session/update`, the same signal quality as
`hook`, and ranks with it. Unlike `hook` it has no staleness deadline:
a quiet ACP stream is a quiet agent, and liveness comes from the adapter
process exiting. Hook and extension reports for an ACP session are
ignored, so nothing can move it off the tier it is on.

The tiers are a **floor, not a fork**: every session gets the heuristic
state machine; hook/extension events override it while they flow and
the heuristic takes over again if they stop (agent upgraded, hook
broken, extension not loaded). A client never has to know which tier
produced a state — it only needs `state_source` to explain *why* one
session's data is richer than another's.

## Why the daemon, not the GUI

Same reason `NeedsAttention` moved onto the wire: more than one client
needs the answer (`hivegui` windows, `hivebar`, future CLIs) and only
one of them holds the attach stream. Deriving state per client means
several answers to one question. The daemon derives it once and
broadcasts.

Hooks and extensions reinforce this: a hook fires from inside the
agent's process tree and has to report *somewhere* that is always
running. The daemon is the only Hive process with that property.

## How events get in: the `event` hello mode

Hooks and the Pi extension report through a fourth wire mode next to
`control` / `attach` / `create`: **`event`**. An `event` connection
sends `HELLO{mode:"event"}`, then exactly one `AGENT_EVENT` frame, and
closes. No `WELCOME` listing, no subscriptions; it is a fire-and-forget
postcard, cheap enough to open per hook invocation.

Why a wire mode and not a file drop:

- **One channel.** `DESIGN.md` forbids side-channel files; the wire is
  the IPC. A mode keeps `internal/wire/` free of I/O and lets the
  daemon's existing dispatch own the connection lifecycle.
- **Same binary.** The hook command is `hived hook` — the daemon binary
  in client mode, already on disk next to the GUI, already knows the
  socket path resolution (`statedir.SocketPath`). No shell script to
  install, no Node dependency for Claude's side.
- **Authentication by inheritance.** The daemon injects
  `HIVE_SESSION_ID`, `HIVE_SOCKET` and a fresh per-spawn
  `HIVE_SESSION_TOKEN` into every session's environment
  (`session.Options.Env`). A hook inherits them from the agent process.
  An `event`, `session` or `plan_review` HELLO must carry the id and the
  token; the
  daemon checks the token against the one it spawned that session
  with, refuses the connection otherwise (`session_auth_failed`), and
  drops any `AGENT_EVENT` naming a different session. So a process can
  report only for the session it runs in. The socket is already
  user-only, and the full control socket is not covered by this check
  (see [agent-orchestration.md](agent-orchestration.md)).

**Since the 2026-09 hardening, `event` is served on its own listener.**
The daemon binds a second socket beside the control one —
`SocketPath()+".events"` — and that is what a session's environment
carries as `HIVE_SOCKET`. It serves `event` and the narrowed `session`
mode (`ADD_IDEA` / `LIST_IDEAS`, scoped to the caller's own project)
and refuses everything else with `mode_not_allowed`. The mode is still
the right shape for the reasons above; what changed is which file a
session's children can reach, so that inheriting the environment no
longer inherits session creation. It is defence in depth rather than a
boundary — the control socket is owned by the same user and a process
running as them can dial it directly. See `SECURITY.md`.

## Plan review: the `plan_review` hello mode (spec 457)

The one place the control plane waits on the user for an agent. When
plan review is on, Claude's `ExitPlanMode` and Pi's `hive_submit_plan`
tool hold the agent until the user approves or denies the plan in the
GUI. Since spec 471 the GUI side is the bundled plan-review plugin
(`plugins/plan-review`): plan review is on while that plugin is enabled,
and only a window running its UI can answer. The agent side below is
unchanged and stays in core.

- **Requester side.** On the events socket, a `plan_review` connection
  sends `HELLO{mode:"plan_review", session_id, session_token}`, then one
  `PLAN_REVIEW_REQUEST` (0x32), and the daemon later writes one
  `PLAN_REVIEW_DECISION` (0x33). The HELLO must prove its session with
  that session's `HIVE_SESSION_TOKEN` (else `session_auth_failed`), and
  the request's `session_id` must be that same session (else `invalid`):
  a process can only put its own session's plan in front of the user.
  The connection stays open for the whole wait, up to 4 days (Claude's
  hook timeout, `agent.PlanReviewHookTimeout`). Closing it early
  withdraws the review. That is how Claude killing its hook, because
  the user answered its own dialog, closes the review in every GUI.
- **Gates, in order, before anything parks:**
  1. The plan-review plugin must be enabled and running, read live
     from the plugin manager, so disabling it means `disabled`. Its
     `reviewer` setting (`plugin-data/plan-review/ui-config.json`) is
     what a Claude session is spawned with, like the Pi tool switch
     (`Registry.SetPlanReviewSource`).
  2. For Claude, another `ExitPlanMode` reviewer found in the user,
     project, local or managed settings, or in an enabled plugin, means
     `external`. The exception is a session spawned with Hive as the
     reviewer, which carries `HIVE_PLAN_REVIEWER=hive`.
  3. No client that can answer means `no_client`.
  In each of these cases the requester falls back to the agent's own
  approval: Claude's dialog, or Pi's `ctx.ui.confirm`. A Pi session
  whose review is `disabled`, or that has no UI to confirm with, is
  told to show the plan in the conversation and wait for the user's
  approval there. No outcome skips approval.
- **Park.** The review is session data like a parked worktree choice.
  `SessionInfo.pending_plan_review` carries only `{review_id, source,
  created_at}`. The GUI fetches the plan with `GET_PLAN_REVIEW` (0x34 →
  `PLAN_REVIEW` 0x35, or `plan_review_stale`) and answers with
  `RESOLVE_PLAN_REVIEW` (0x36). An answer whose `review_id` no longer
  matches is ignored silently.
- **Answerers.** A control client counts only while its latest
  `SET_CLIENT_UI` (0x3e) names `plan-review`: the app sends it whenever
  the set of plugin UIs running in the window changes, and re-sends it
  after every reconnect. A window whose plugin UI failed, or that never
  loaded it, answers nothing, so a review never parks for a dialog
  nobody can see. The announcement is ignored from hivebar and plugin
  sockets, and the plugin id is fixed, so no other plugin can take the
  role. The count lives in the registry under the lock a review parks
  with (`Registry.SetReviewAnswerers`), so "nobody can answer" and
  "park" cannot interleave. It dropping to zero decides every pending
  review `no_client`. A worktree question keeps the general count
  (`SetAnswerers`): any GUI can answer that.
- **One review per session.** A newer request replaces the older, which
  is decided `cancelled`, so an answer composed against the old plan can
  never approve the new one. Session exit, kill and daemon stop cancel
  too.
- **The deny wording has one owner:** `agent.FormatPlanFeedback`. On
  Claude Code 2.1.282 an unattributed "Reviewer comments: …" was read by
  the model as a prompt injection and ignored. Attributing it to the
  user, then quoting each passage with its comment, got it applied.

## Session messaging (spec 338)

`SEND_TO_SESSION{session_id, text, queue}` is answered with
`SENT{session_id, delivery}` (`typed`, `queued`, `acp`, `socket` or `extension`) or an `ERROR`
(`session_busy`, `session_dead`, `delivery_failed`, `no_such_session`,
`bad_payload`, and `not_orchestrator` on a session connection). It is
served on control connections; plugin sockets are refused, and the
narrowed `ModeSession` connection is served only for a session the user
granted (`orchestrator`), with the target resolved inside that session's
own project and the note stamped with its sender — see
[agent-orchestration.md](agent-orchestration.md). Every send logs one
`send_to_session caller=<control|session> from=… to=… delivery=…` line.
`LIST_SESSIONS` on a `ModeSession` connection answers the caller's own
project's sessions as `{id, name, agent, state}` only, and
`WAIT_SESSION{session_id, states, timeout_s, after_working}` — served to
a session connection and refused everywhere else — blocks until a sibling
in that project reaches one of the states and answers
`WAITED{session_id, state}` (`state` is `timeout` or `gone` when it ended
otherwise). Neither needs the orchestrator grant. Each wait logs one
`wait caller=session from=… to=… reached=…` line (spec 390).
`UPDATE_SESSION{notify_when_idle}` arms a one-shot bell; the daemon
answers when the session next stops working with `SESSION_EVENT(idle_ping)`
to every control connection, and each client fires its own notification
(the daemon imports no notification code).

"Stops working" means working → idle, `waiting_input`, `exited` or `error`. Hook-tier
and ACP agents end a turn in `waiting_input`, not idle. A queued note is typed once
the session is *settled*: idle, or `waiting_input` because the agent itself reported
`turn_end` (`Snapshot.TurnEnded`). A question on screen is also `waiting_input` but
never settled, so nothing is typed at it.

A Claude Code session is tried first through its own inbox (`socket`):
Hive looks up the registration file naming it (`sessionId` matches the
entry's agent session id, then its Hive id), checks the socket and its
directory belong to the current user, and writes one JSON line,
`{"type":"user","message":{"role":"user","content":"…"}}`. Claude reads it
between tool calls or starts a turn, so a working session is neither
refused nor queued. Hive sends no auth line (optional on macOS/Linux,
verified on claude 2.1.300) and never opens the credentials files beside
the registrations. Any failure — no registration, wrong owner, dial or
write error, claude older than 2.1.300, Windows — falls back to the typed
or queued path above. Notes already queued are never overtaken. A Claude in
bypass mode holds the message for approval in its own session.

A Pi session is tried the same way through the Hive extension
(`extension`, phase 3). The daemon tells the extension where to listen
with `HIVE_PI_INBOX`, a socket named `pi-<16 id chars>.sock` beside the
events socket (so it fits `sun_path`; no path, no inbox — Windows and an
over-long socket directory included). The extension creates it 0600,
reads one UTF-8 note per connection to EOF (64 KiB cap, 2 s idle drop)
and calls `pi.sendUserMessage(text, {deliverAs: "followUp"})`: `deliverAs`
is required while Pi is streaming (the call throws without it) and `followUp`
queues the note behind the turn in flight instead of interrupting it; when
Pi is idle the call starts a turn. The extension answers `ok\n` *before*
the agent acts — an idle Pi's call spans a whole turn — and Hive waits at
most 3 s for it, then types instead. It refuses (no ack, so Hive types)
when no model is selected. Known limits: a note acked and then rejected by
Pi (compaction in progress) is lost; and if Pi's event loop stalls for over
3 s *before* it accepts the connection, Hive types the note and the extension
later delivers it as well (a stall after accepting is caught: the extension
drops a note older than its 2 s budget). A refused dial never deletes the
socket file; the extension unlinks a stale one when it starts. A custom agent built on Pi gets the
extension but keeps typed delivery, as the inbox is keyed on the `pi` id.

## Plugins are control clients (spec 460)

The control plane's answer is not only for Hive's own windows. A
headless plugin ([docs/plugins.md](../plugins.md)) is a program `hived`
supervises that connects over the same wire protocol, in control mode,
and so receives the same SESSION_EVENT / state / activity stream and
may issue the verbs a GUI does, except the user's own decisions, which
its socket refuses with `mode_not_allowed` (terminal input, permission
answers, plan reviews, plugin management and the rest listed in
[What a plugin cannot do](../plugins.md#what-a-plugin-cannot-do)); it
may prompt only the ACP sessions it spawned. What distinguishes it is the
socket it dialed: each plugin run gets its own `<sock>.plugin-<hex>`
listener, and every connection on it is tagged by the daemon — never
by its HELLO — so a plugin is never counted as a client that can answer
a worktree question or a plan review (a plan review needs an app
window running the plan-review plugin's UI, see above), and it spends
from a per-plugin rate budget. That keeps "who can answer the user" (above) honest when
the only thing connected is automation.

## Correlation with the agent's own identity

Hive already pins Claude with `--session-id <hive-entry-id>`
(`agent.Def.SessionIDFlag`) and Pi with `--session-id`. So the agent's
own session id **is** the Hive session id. That makes two things free:

- A hook's `session_id` field matches `HIVE_SESSION_ID`; either one
  identifies the entry.
- Claude's local session registry (`~/.claude/sessions/<pid>.json`,
  fields `sessionId`, `status`, `messagingSocketPath`) can be looked up
  by Hive's own id to find the inbox socket for spec 338. Hive never
  reads the sibling `.key` files (messaging tokens); on macOS/Linux the
  auth line is optional and Hive does not send one.

## Surviving Claude Code's churn

Claude Code ships several times a week and renames things. The control
plane leans on it deliberately, so every Claude surface Hive touches is
classified once, here, and the code is shaped around that
classification.

| Surface | Used by | Stability | Isolation | Fallback |
|---------|---------|-----------|-----------|----------|
| `--session-id <uuid>` | today | public CLI flag, documented | `agent/claude.go` | none needed; already shipped |
| `--settings '<json>'` + `hooks` events (`Stop`, `UserPromptSubmit`, `Notification`, `PermissionRequest`, `PostToolUse`, `SessionStart/End`, `StopFailure`) | 336 | public, documented, versioned in the changelog; event *names* have been stable, payload fields grow additively | `agent/claude.go` (builder), `cmd/hived/hook.go` (parser) | session stays on the **heuristic** tier |
| `PermissionRequest` hook decision on stdout (`behavior: allow` + `updatedInput` echo, or `deny` + `message`) and the hook `timeout` field | 457 | public, documented; `updatedInput` became mandatory for an `ExitPlanMode` allow in 2.1.199 | `cmd/hived/hook.go` `planReviewOutput` | no stdout: Claude shows its own dialog |
| `--settings` `enabledPlugins: {id: false}` overriding a user-level `true` | 457 | public settings key; the override was verified by hand on 2.1.282 | `agent/claude.go` `pluginReviewersToDisable` | the plugin reviewer prompts too; Settings warns |
| positional initial prompt (`claude "…"`) | 337 | public, documented | `agent/claude.go` `PromptArgs` | typed-on-idle path |
| `~/.claude/sessions/<pid>.json` (`sessionId`, `messagingSocketPath`, `pid`) | 338 | **internal**; documented only as "registers itself in files on disk" | `agent/claude_inbox.go` | typed-on-idle path |
| inbox socket message line | 338 | **internal**; only the auth line and the 30 s timeout are documented; line shape verified on claude 2.1.300 (`minInboxVersion`) | `agent/claude_inbox.go` + `agent/testdata/claude_inbox_line.json` (captured from a real run) | typed-on-idle path |

Rules that follow:

1. **Public surfaces only for state; internal ones only where no
   public one exists, and never for anything load-bearing.** 336 uses
   nothing internal. 338 uses two internal surfaces for one
   nice-to-have (proper message provenance) and degrades to typing.
2. **Every adapter is optional at runtime.** An adapter that fails to
   attach, parse, or dial logs once and the session behaves as if the
   adapter did not exist. No error surfaces to the user for a Claude
   upgrade; the visible symptom is `state_source: heuristic` on a
   session that used to say `hook`, which is exactly the signal to go
   look.
3. **Tolerant parsing.** `hived hook` ignores unknown fields, maps
   unknown `hook_event_name` / `notification_type` values to `ping`
   (keeps the tier alive, changes no state), and never exits non-zero.
   A renamed event costs one state transition, not the feature.
4. **Version gate per surface.** At spawn the Claude adapter runs
   `claude --version` once per daemon lifetime (cached) and compares
   against a per-surface minimum in `agent/claude.go`
   (`minHooksVersion`, `minInboxVersion`). Below the minimum the
   surface is skipped, not attempted. Above an *observed-broken*
   maximum (a constant bumped by hand when drift is found) it is also
   skipped, so a known-bad release does not spam logs.
5. **Drift probe, not drift hope.** `cmd/hived/claude_probe_test.go`
   launches a real `claude` from the daemon with Hive's hook settings
   and asserts that the expected `AGENT_EVENT`s arrive with
   `src=hook`. It is opt-in rather than automatic — `HIVE_PROBE_CLAUDE=1`,
   with `HIVE_PROBE_AGENTS=1` for the equivalent TUI-tier probe in
   `internal/registry` — because it needs the real binary, which no CI
   leg has. What *does* run everywhere is the fixture table:
   recorded hook payloads live under `cmd/hived/testdata/hooks/`, and
   `TestHookMapsEveryEvent` replays every one of them, so a diff
   against a fresh capture is the review.
6. **One file per surface.** Each row above maps to one Go file; a
   Claude change is a one-file diff plus a fixture refresh. Nothing in
   `internal/registry/` or `internal/daemon/` knows a Claude field name.

Pi is the mirror image: its extension API is documented and versioned
with the package, and Hive controls both ends (the extension is
embedded in `hived`). The same rules apply — inert without env, silent
on failure, heuristic fallback — but the risk is lower. Pi has no
built-in permission prompt to hook: a permission gate there is an
extension calling `ctx.ui.confirm()`, so Hive reads the
`ui_prompt_start` / `ui_prompt_end` pair that fires around *every*
blocking extension prompt. `confirm`/`select` map to
`waiting_permission`, the rest to `waiting_input`.

Both reporting tiers are one-shot connections — `hived hook` is a whole
process per Claude hook event, the Pi extension opens one socket per
event — and the daemon serves each on its own goroutine, so a pair
reported milliseconds apart can reach the machine inverted. Ordering is
enforced once, in `agentstate.Machine.Apply`: an event stamped earlier
than the last one applied is dropped whole. The reporter always shares
the daemon's host (it reached us over a unix socket), so its clock is
comparable. Doing it in the machine rather than per tier is what makes
it true for every future feeder as well.

## What is deliberately *not* here

- **Task DAGs, fan-out/fan-in, cross-agent dependencies.** Orchestration
  is a later layer. It needs everything here first and it competes
  head-on with Claude agent teams, Cyclops, kandev. Build the control
  plane, watch how it gets used, then decide.
- **A custom harness.** Pi's SDK would let Hive own the agent loop
  entirely. Pi-only, small audience, and everything it would give us is
  reachable through the extension tier. Revisit if Pi becomes the
  primary agent.
- **Hook parity for Codex/Gemini/Copilot.** They have no comparable
  surface today. They stay on the heuristic tier; the tier model exists
  so promoting one later is an adapter, not a redesign.
- **Persisting state across daemon restart.** `state`, `last_prompt`,
  `last_summary` are in-memory like `Phase` and `Title`. A restart
  starts every session `idle`/`heuristic`; the first hook event
  re-promotes it. Ideas (spec 337) *are* persisted — they are user data,
  not derived state.

## Alternatives considered

- **Parse agent transcripts on disk** (`~/.claude/projects/**/*.jsonl`,
  Pi session files) instead of hooks. Rejected: format is unversioned
  and private, polling is racy, and it only works for agents whose
  transcript we reverse-engineer. Hooks are the supported surface.
- **Run Claude/Pi headless (`-p`, `--mode rpc`) so Hive owns the
  stream.** Rejected for the default path: the user wants the agent's
  own TUI in the tile. Headless workers are a fine *addition* for a
  future orchestration layer, not a replacement for the terminal. That
  layer is the ACP track in [acp-workflows.md](acp-workflows.md). Its
  opt-in `acp` session kind exists (spec 496) and keeps PTY as the
  default and the takeover path.
- **Heuristics only, no adapters.** Simplest, agnostic, and it cannot
  tell "waiting for permission" from "thinking hard" — the single most
  useful distinction. The floor stays; it is not enough on its own.
