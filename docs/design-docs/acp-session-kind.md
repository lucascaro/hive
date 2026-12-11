# ACP session kind: research notes (spec 496)

This note is the research for [spec 496](../product-specs/496-add-an-acp-session-kind-transcript-view-exact-stat.md). It covers the code an `acp` session kind touches and the findings from spike 492 that shape it. The design rationale is in [acp-workflows.md](acp-workflows.md). Line numbers were taken on 2026-10-03 against main `e68e1c88`.

## Daemon

### Spawn path and persistence

- `Registry.Create` is at `internal/registry/create.go:96`. It runs `beginCreate` (:112), then `finishCreate` (:148), then `finishCreateTail` (:168). The PTY spawn itself happens at create.go:177, through the `startSession` seam in `registry.go:41-72`.
- `attachSession` (create.go:1327) binds `e.sess` and pins `AgentSessionID`.
- `insertEntry` (create.go:600-653) persists the entry *before* the spawn.
- Metadata lives in `Entry` (`registry.go:91-187`). Its on-disk mirror is `MetaFile` (`persist.go:12-41`, every field `omitempty`). Writes are atomic (`writeAtomic`, persist.go:92).
- A new `Kind` field has to be threaded through all of these:
  - `Entry` and `MetaFile`;
  - `persistEntryLocked` (registry.go:1953);
  - both `load()` literals (registry.go:1193 and :1216);
  - `insertEntry` (create.go:611);
  - `Tombstone.Meta` and `Restore` (closed.go:111-118, :361);
  - `Entry.Info()` (registry.go:271);
  - `wire.SessionInfo` (control.go:163) and `wire.CreateSpec` (control.go:51).

  An empty `Kind` decodes as `pty`, so state written before this change still loads.

### Revive and Restart

- `reviveAll` (daemon.go:488) runs `revivePass`, then `ReviveWithPhase` (registry.go:1265), then `Revive` (registry.go:1315). `Revive` uses `ResumeArgs(AgentSessionID, cwd)` when it has an id. ACP entries must branch here into a `session/load` path, and so must `Restart` (registry.go:1422-1509) and `Restore`. Otherwise boot would fork a PTY for them.
- `Restart` is the template for takeover:
  1. set the phase to restarting;
  2. close the old child and wait on `Done()`;
  3. clear `e.sess` only if it still holds the same child, so `watchSessionExit` does nothing;
  4. start the resume command;
  5. set the phase to ready.

### Coupling to `internal/session`

- `session.Session` (session.go:35) is a concrete type and PTY-only. The registry calls it at about 50 sites (`e.sess`). The daemon uses it only in `serveAttach` (daemon.go:1891-1990).
- `Alive()` is defined as `e.sess != nil` (registry.go:265).
- Recommendation from research: don't extract an interface. Add a separate `e.acp` child, and widen `Alive()`, `Kill` (:1731), `Close` (:1901), `Restart`, `watchSessionExit` (:1516), `ResolvePrompt` (:712) and `title()` to cover it. An interface would be mostly stubs, because ACP has no screen, resize or replay.
- `serveAttach` must refuse an ACP session with a distinct error. Today it would report `session_dead`.

### State tiers

- The source constants are in `wire/control.go:327-347`: heuristic is `""`, plus `hook`, `extension` and `laya`.
- The state machine is `internal/agentstate/machine.go`:
  - `trusted()` (:274) means a non-heuristic source seen within `HookStaleAfter`, which is 30s (:58);
  - `Tick` (:452) demotes a stale tier;
  - `Apply` (:477) promotes.
- The daemon accepts external events only from `hook` and `extension` (daemon.go:962).
- ACP events should be fed to `Apply` in-process, with `Source: "acp"`.
- The `acp` tier must not go stale: a turn can be silent for more than 30s, and the ACP stream is authoritative until it closes.

### Wire

- The last frame is `FrameSetClientUI = 0x3e` (frame.go). Each new frame has to be:
  - classified in `ControlRequestFrames`, `ControlEventFrames` or `NonControlFrames` (checked by `TestEveryFrameClassified`);
  - mapped in `controlEvents` (client.go:119-139), for server-push frames;
  - given a row in `docs/plugins.md`, which a parity test checks.
- Dispatch happens in `handleControlFrame` (daemon.go:1446). The template is `FrameGetActivity` (:1499), and long-running work goes through `runOp`.
- `sessionModeFrames` (:1315) denies new verbs to session-mode callers by default.
- Clients that must change in lock-step:
  - `cmd/hivegui/app_calls.go`
  - `cmd/hived-ws-bridge/main.go`
  - `internal/wire/testclient`
- `buildinfo.DaemonContract` is 21. This change needs a bump.

### Child processes

- `proc.CommandContext` is the only way to spawn a child (`TestNoDirectExecOnWindows`).
- The plugin manager (`internal/plugin/manager.go:640-695`) is the template for a supervised long-lived stdio child:
  - `resolveCommand`;
  - a scrubbed env;
  - `WaitDelay`;
  - own process group plus `proc.KillTree` (`internal/proc/tree_unix.go`, moved from the plugin package by 496).
- ACP is the first bidirectional JSON-RPC child in the codebase.

### Agent catalog and settings

- `agent.Def` (agent.go:29-113) has `ResumeArgs`, `SessionIDFlag`, `CaptureSessionIDFn`, `SpawnArgs` and `SpawnEnv`.
- The Pi extension is `EnsurePiExtension` (pi.go:38).
- **Hive has no per-agent permission or unattended setting.** `agent.Settings` (settings.go:40-81) holds only task-tool toggles, Laya options and plan-review options. Spec criterion 5 needs one designed from scratch.
- **Hive has no Node detection.** PTY agents run under `$SHELL -l -i -c`, so nvm/fnm PATHs apply to them. The daemon's own PATH, and the PATH of a GUI launched from Finder, usually lacks `npx`. Running an adapter under an interactive shell over pipes is unsafe: rc output corrupts the JSON-RPC stream. So resolve the login-shell PATH once, and exec `npx` directly with it.

### Provenance

- `SpawnedBy` exists only in docs: acp-workflows.md:227 and plan 391. Plan 391 is not started; it waits on 389 and 390. It says the daemon stamps `SpawnedBy` and the client never sends it.
- 496 is the first change to need the field.

## GUI

### Tiles

- Each tile is a `SessionTerm` (`session-term.ts:184`), built by `ensureTerm(info)` (:1872). That factory is injected into `view.ts`/`grid-layout.ts`.
- `TermTile` (`app/state.ts:254-334`) is the tile contract, with about 25 members. About 37 call sites reach tiles through `termsMap()`/`getTerm()`.
- An `AcpTile` implementing `TermTile` without `term` keeps the grid, minimize and `TileChrome` working.
- `focus.ts:157,229-241,314` hard-codes `.xterm-helper-textarea` as the focus target, so the ACP tile needs its own focus target.

### Launcher

- `Launcher.tsx` has its own hand-coded key listener (:359-450). `launchSelected` (:302) calls `CreateSession`.
- The worktree toggle (:567-604) is the precedent for a toggle that can be disabled with a visible reason.
- `AgentInfo` (`app_calls.go:32-46`) would gain the ACP availability fields.

### State display

- `sessionState` already maps `waiting_permission`.
- `isInferredSource` treats an unknown source as reported, so `acp` renders as authoritative with no change.

### Streaming

- `store/activity.ts` is the snapshot-plus-delta template.
- Server-push events arrive through `controlReadLoop`, which calls `EventsEmit` and then `events.ts`.
- The names `transcript:*` and `SearchTranscript` are taken by find-in-session (spec 431).

### Reusable components

- `Markdown` is XSS-safe. Use it for agent text.
- `components/activity/` already renders plan and tool rows.
- There is no textarea primitive yet.
- UI rules (`docs/design-docs/ui/README.md`):
  - tokens only;
  - sprite icons only;
  - a mock in `ui/mocks/` for any new visual choice;
  - `scripts/ui-lint.sh --strict` must pass.

### Commands and keys

- `restart-session` is the precedent for a palette and menu command with no default key.
- The ACP prompt box needs a `text-input` key scope, like `findBox`.
- Inline Allow/Deny keys need a `matched` scope, plus a `FIXTURES` entry in `every-shortcut.spec.ts`.

### Tests

- The mock bridge is `test/e2e/wails-mock.ts`.
- `bridge-harness-parity.test.ts` requires every bridge export to exist in both the mock and `e2e-real/wails-bridge.ts`.

## Folder trust (issue 505)

A PTY Claude session shows Claude's own trust dialog before the folder's hooks
or MCP servers run. An ACP session never does: Claude's headless/SDK path
skips both the workspace-trust dialog and the `.mcp.json` approval prompt,
so the daemon decides. `Registry.startACP` calls `acpFolderTrusted` at
every start (create, revive, restart, takeover), so `session/new` and
`session/load` always agree and a change applies on the next start.

Trust is an explicit, per-project setting (spec explicit-folder-trust),
persisted as `folder_trust` (`"trusted"` / `"untrusted"`) in the project's
metadata and reported as `ProjectInfo.folder_trusted`:

- A **new project** starts untrusted; the Add/Edit project dialog has the
  checkbox. Changing a project's folder resets it, so a grant never carries
  over to a different directory. A folder that is empty, `$HOME` or a
  filesystem root is refused a grant (`trust_refused`).
- A **legacy project** (no `folder_trust` on disk) migrates to trusted,
  except a home or root folder (symlinks resolved); `MigrateFolderTrust`
  writes the answer back once at daemon boot, then writes
  `projects/folder-trust.json`. From then on a missing field means
  untrusted, so a downgrade (an older daemon drops the field) followed by
  an upgrade cannot re-trust anything. ACP sessions that predate the
  setting are grandfathered the same way.
- A **worktree** is trusted only when its project is, it belongs to the
  project's own repository (same git common dir), and its agent-config
  surface on disk is byte-identical to a trusted commit. That commit is
  either the merge-base of `HEAD` and the project's default branch
  (`worktree.TrustedDefaultRef`: `origin/HEAD`'s target, else
  `origin/main` / `origin/master`, local `main` / `master` only without a
  remote; always a full `refs/...` name, since a short `origin/main`
  resolves to a local branch of that name first), or a commit the user
  granted with `TRUST_WORKTREE` that `HEAD` descends from. A grant is
  compared against the granted commit itself, not a merge-base: the user
  saw that commit, not the history before it. The grant names the commit
  the question showed (`revoked_heads`), and is refused if `HEAD` has
  moved since.
  The surface is the per-agent table `agentConfigSurface` in
  `internal/registry/trust.go` (`.claude/` at any depth, since Claude
  loads a subfolder's `.claude/skills`; `.mcp.json`, `.codex/`, `.pi/`,
  `.gemini/`, `.agents/`, `.claude-plugin/` at the root). It is compared
  without trusting git's index, which assume-unchanged, skip-worktree,
  sparse checkout or a forged stat can make lie: the trusted commit's
  tree is listed, the disk is walked (nested `.claude` folders are found
  with `git ls-files --cached --others`, which ignores no file), and
  every file found is hashed.
  Names match case-insensitively, since APFS and NTFS serve `.Claude/` as
  `.claude/`. A symlink or a submodule anywhere in the surface fails. So
  an agent's own commits keep a worktree trusted unless they touch that
  config, and a reset onto foreign history, a commit that edits a hook or
  a dropped-in `.mcp.json` (tracked, untracked or ignored) all lose it.
  `CLAUDE.md` and `AGENTS.md` are not in the surface (prompt text, not
  executable config), and repo git config and hooks are the git-exec-keys
  follow-up's. Judged at every start, so nothing is recorded per
  worktree. The rule guards against untrusted repository content, not a
  local actor with a shell. Known gaps, by decision: config that points
  outside the surface (Pi settings paths, Codex marketplace plugin
  folders), Gemini's `.env`, and git's `ident` attribute. One that was trusted under the old rule and
  fails this one is listed in `revoked_worktrees` until the user answers
  from its row.
- For a folder Hive owns — exactly a project's folder, or the session's own
  worktree — Hive's answer is final, either way. Any other folder falls
  back to Claude's own state file (`$CLAUDE_CONFIG_DIR/.claude.json`, else
  `~/.claude.json`, `projects[<cwd or ancestor>].hasTrustDialogAccepted`);
  `agent.ClaudeFolderTrusted` decodes only that flag, and unreadable means
  "not known", never "trusted".

`Registry.ProjectTrusted(id)` answers the project half from state alone, for
callers (the git layer) that must not shell out.

What an untrusted folder gets:

| Agent | Adapter (pinned) | Behaviour | What Hive does |
|-------|------------------|-----------|----------------|
| Claude | claude-agent-acp 0.85.1 | Defaults to `settingSources: ["user","project","local"]` (`acp-agent.js:6827`); `_meta.claudeCode.options` is spread over it (`:6718`) | Sends `settingSources: ["user"]` on `session/new` and `session/load`. Project hooks, `.mcp.json` servers and `apiKeyHelper` do not run; user settings and user-level hooks still do. A transcript notice says so. |
| Codex | codex-acp 2.1.1 | Writes `projects[<cwd>].trust_level = "trusted"` into the session config for every session (`dist/index.js:34203`), so `.codex/` project layers always load | Nothing can hold it back, so a start in an untrusted folder is refused (`untrusted_folder`) until the client sends `allow_untrusted_config`, after asking the user. The confirmation is stored on the session (`untrusted_config_ok`); `startACP` checks it on every start, so a restart or revive of an unconfirmed session is refused too. A create refused after its entry exists leaves neither the entry nor a worktree it made. A transcript notice repeats the warning. |
| Pi | pi-acp 0.0.34 | No trust concept in the adapter; loads `<cwd>/.pi/` prompts and settings | Runs Pi with `--no-approve` (honoured from Pi 0.79; older Pi ignores it), and asks first like Codex. Plugins can never send `allow_untrusted_config`. |

Evidence: `node scripts/acp-probe/untrusted-settings.mjs` starts the pinned
Claude adapter in a temp project with a `SessionStart` hook, an `.mcp.json`
server and an `apiKeyHelper`, under an isolated `HOME` and with no model call.
With the adapter's defaults all three ran; with `settingSources: ["user"]`
none did, so `strictMcpConfig` is not needed (and would also drop the user's
own MCP servers). Re-run it when the pinned adapter version changes. Codex
and Pi were read from the adapters' source, not run; Pi's `.pi/` behaviour is
from its README. Not a goal: reimplementing Claude's trust dialog, and PTY
sessions.

## Spike 492 facts the implementation must honour

- **Adapters**, pinned through `npx -y`:
  - `@agentclientprotocol/claude-agent-acp@0.85.1`
  - `@agentclientprotocol/codex-acp@2.1.1`
  - `pi-acp@0.0.34`
  - Gemini (`gemini --acp`) and Copilot (`copilot --acp --stdio`) are native but unprobed.
- **Methods proven:** `initialize`, `session/new`, `session/prompt`, `session/load` and `session/request_permission`.
- **Methods not proven:** `session/cancel`, `session/set_mode` and set-config.
- **Message shapes** are in `scripts/acp-probe/probe.mjs:152-184` and `:381-473`, and `testdata/fake-agent.mjs`. No real transcript is committed, so Go golden fixtures come from the fake agent plus one raw capture.
- **`session/load` replays history** as `user_message_chunk` and `agent_message_chunk`. That is how the transcript survives a restart without Hive storing it, although Hive may cache it as well.
- **The MCP servers must be re-sent on `session/load`.** The probe sent `[]`.
- **Permission identity:**
  - Claude puts `mcp__<server>__submit_result` in the request's `name` (F7).
  - Match on the exact structured identity, bound to that session's own server name, and fail closed when the identity is missing (`probe.test.mjs:124-147`).
- **F2.** In a PTY, Codex leaves a detached `codex app-server` (ppid 1, its own process group) that holds the thread's writer lock. No release mechanism is known. Hand-back must detect the lock and fail with a clear error, or release it.
- **F3.** Codex skipped `submit_result` in 1 of 5 runs. A missing result counts as a failure, never a success.
- **F4.** Codex's default mode `agent` raised no permission request, so the mode must always be set explicitly.
- **F5.** Pi ignores `mcpServers` and has no approval gate. Its `submit_result` comes from Hive's Pi extension.
- **F6.** Takeover means:
  1. stop the ACP child;
  2. run `ResumeArgs` in a PTY;
  3. on hand-back, close the PTY and run `session/load`.

  The PTY-to-ACP direction was never probed.
- **Environment.** Strip `CLAUDECODE`, `CLAUDE_CODE_CHILD_SESSION` and `HIVE_SOCKET` from adapter children, or Claude stops saving transcripts. Keep user preferences such as `CLAUDE_CODE_ENABLE_TODO_TOOLS`.
- **Go SDK.** There is no official one. `coder/acp-go-sdk` trails the schema. A small hand-rolled newline-delimited JSON-RPC client, like the probe's `Rpc`, is the expected path.

## What phase 1 built

- `internal/acp`: the JSON-RPC client (`conn.go`), the adapter process (`agent.go`: own process group, `AdapterEnv`, login-shell PATH, a stderr tail), and `Transcript`.
  - Message chunks coalesce, and tool updates merge by id.
  - Live user echoes are ignored, because `PromptACP` records the turn with its origin. During a `session/load` replay those echoes *are* the record.
- `internal/acp/acptest`: a Go fake agent that tests re-exec. It keeps one JSONL history per conversation so a second process can `session/load` it, and logs every call to `calls.log`.
- **Registry** (`internal/registry/acp.go`): `Entry.acp` sits beside `Entry.sess`.
  - Every revive path (boot, `Restart`, `Restore`) goes through `Revive`, which branches to `startACP(..., loadID)`.
  - Prompts are one at a time; a second is refused with `ErrACPBusy`.
  - A permission request waits for `AnswerPermission`, and the answer must name the pending request's id and one of the options it offered.
- **State** comes in-process with `Source: acp`. The tier has no staleness deadline, and hook or extension events for an ACP entry are dropped.
- **Wire:**
  - frames `0x3f`–`0x42`;
  - `SessionInfo.kind` and `spawned_by`;
  - `CreateSpec.kind`;
  - `CreateSpec.SpawnedBy` is `json:"-"` and is stamped by the daemon from the connection.
- **Attach.** Attaching to an ACP session gets `ErrCodeACPSession`. A create HELLO with `kind: acp` is refused, because it would turn into an attach.
- **Review-round hardening.**
  - The transcript is budgeted by its JSON-escaped size, so a snapshot always fits one frame (`wire.MaxPayload`).
  - Streamed chunks go out as `append` deltas.
  - A `session/load` replay is broadcast once, as a reset, when it ends. Broadcasting it per chunk could overflow a listener mid-replay.
- **GUI staleness.** `isStale` needs no change: the daemon sends no `stale_at` for the `acp` tier.

## What phase 2 built

- **Tile.** An ACP session gets an ordinary grid tile. `session-term.ts` marks its host `.acp` and never attaches: `ensureAttached` returns `deferred` for the kind, and `setInfo` attaches if the kind ever flips back to `pty`. `TileChrome.tsx` portals `components/acp/AcpTranscript.tsx` into the tile's overlay host, and `acp.css` hides the terminal body under it.
- **Store.** `src/store/acp.ts` holds one transcript per session, fed by `acp:transcript`. The fold is pure (`src/lib/acp.ts`):
  - a reset replaces everything;
  - a delta before the first snapshot is dropped, since the snapshot that follows already holds it;
  - a delta from another epoch marks the copy stale, and the view refetches;
  - `append` deltas add text to the end of their item;
  - every message overwrites the pending permission.
- **Snapshot ordering (contract 23).** Phase 1 wrote the `GET_ACP_TRANSCRIPT` reply directly while deltas went through the connection's fan-out goroutine, so a reply could overtake or trail a delta and the view would lose or double a chunk. `Registry.SendAcpTranscript` now queues the snapshot on the caller's own listener under `r.mu`, which orders it with the deltas. That is what lets the client fold in plain arrival order.
- **Launcher.** A Terminal/ACP radio pair, Terminal by default on every opening. It is offered only for a plain new session (no duplicate, opening prompt or continue). In ACP mode a row that cannot run it is disabled with `AgentInfo.acpReason` (`agent.Def.ACPAvailable`, judged on the GUI's login PATH — Q11), and unprobed adapters carry an `experimental` tag.
- **Keyboard.** Focusing an ACP tile focuses its prompt box. The `acp-prompt` key scope (text-input) gives it plain typing; Enter sends and Shift+Enter is a newline. The permission buttons have no key: they are ordinary buttons reached by Tab or a click, and answering one hands focus back to the prompt box. The prompt box counts as the tile's own input (`lib/focus.ts`, class `acp-prompt__input`), so switching to another tile moves focus off it as it would off a terminal.
- **Launcher Tab.** Tab now cycles the launcher's own fields: filter box, prompt box, worktree toggle, branch box and the Terminal/ACP radio group (one stop, at its checked radio). Before this it moved the agent selection whenever no prompt box was shown; the arrows still do that. The help overlay's "Launcher & dialogs" group says so.
- **Client bounds.** The client copy keeps at most `MAX_ITEMS` (2000, the daemon's cap) items, drops the oldest first, refetches rather than place a chunk for an item it does not hold, and keeps unchanged items by identity so memoized rows skip a re-render.
- **Refusals name their session.** `sendACPError` answers `GET_ACP_TRANSCRIPT`, `PROMPT_ACP` and `ANSWER_PERMISSION` refusals with `wire.Error.SessionID` set (the field `worktree_dirty` already uses). The GUI folds them into that session's store entry (`applyAcpError`): a prompt still pending goes back to its box, and a pending snapshot request becomes a failed one instead of loading until the next reconnect. A prompt counts as accepted once a delta records it as a user turn, which happens before `PROMPT_ACP` returns. Only deltas count (a snapshot may hold an older identical turn), the daemon's 64 KiB clip matches by its kept prefix, and a reconnect drops a pending prompt, since a refusal sent on the old connection can never arrive.

## What phase 3 built

- **Mode ceiling (criterion 5, F4).** `agent.ACPSpec` lists each adapter's permission modes, least permissive first, with a `DefaultMode`: Claude `plan < default < acceptEdits < auto < bypassPermissions` (default `default`), Codex `read-only < workspace-write < agent < agent-full-access` (default `read-only`). The ids were probed against the pinned adapters on 2026-10-04 (both accept every advertised id and reject an unknown one). The user's ceiling is `acp_mode_ceiling` in `agent-settings.json`, picked per agent in Settings → Agents; `Settings.ACPCeiling` falls back to the default for a missing or unknown value.
  - `startACP` sends `session/set_mode` after every `session/new` and `session/load` — Codex comes back from a load in its own default, `agent` — and refuses to run when the adapter does not advertise the mode or the call fails.
  - `CreateSpec.acp_mode` asks for a mode at or below the ceiling (for the workflow engine); one above it is refused with `acp_mode_above_ceiling`, never lowered. It is persisted, and each start clamps it to the ceiling as it is then, so lowering a setting reaches running sessions at their next restart.
  - A `current_mode_update` above the ceiling stands only when it is exactly the mode of the permission-card option the user just picked. `ACPSpec.ModeOptions` maps Claude's exit-plan option ids (`exit-plan-accept-edits` → `acceptEdits`, `exit-plan-auto`, `exit-plan-bypass`, `exit-plan-default` and the `-clear-` variants) to their modes; the choice is consumed by the next switch and cleared by the next tool call, prompt or turn end. Any other switch above the ceiling — after a plain allow, a deny, or to a different mode — is reset with `set_mode`, and the adapter is closed only if the reset fails. Switches reported before `startACP` has set the mode are not policed: the session id is not known yet, and the `set_mode` that follows replaces them.
  - **What the ceiling is and is not.** A mode is a policy the adapter applies to itself; Hive asks for one and polices what the adapter reports. That bounds an adapter *bug* — the pinned adapters emit `current_mode_update` only for a client `set_mode`, the exit-plan card, and Claude's auto-mode fallback, which only lowers — not a malicious adapter, which runs as the user and needs no mode to act. So the reset is asynchronous (up to `acpSetModeTimeout`, 30s, before the adapter is closed): the escalated mode is live until it lands, which is an accepted window, not a boundary.
- **Unprobed agents.** Gemini and Copilot have no `Modes`, so `Def.ACPRefusal` keeps ACP off for them with a reason; the launcher still shows the experimental chip.
- **Pi (F5).** Its ACP "modes" are thinking levels, so its `Modes` are Hive's own `off` / `unattended`, `NoApprovalGate` is set, no `set_mode` is sent and mode updates are not policed. A Pi ACP session starts only at `unattended`, checked at create and at every start. `agent.PiACPShim` writes `<stateDir>/pi/pi-acp-shim` (`.cmd` on Windows), which runs the login-PATH `pi` with `-e <stateDir>/pi/hive.ts`; `PI_ACP_PI_COMMAND` points pi-acp at it, and the session's `HIVE_SESSION_ID`, `HIVE_SOCKET`, `HIVE_SESSION_TOKEN` and `HIVE_SUBMIT_NONCE` go back on the adapter's env for the extension (its todo and plan-review tools are switched off there: an ACP session drops extension state reports).
- **Typed result (criterion 4).** Every other agent gets one stdio MCP server per start, `hive-<random>` running `hived mcp-submit`, sent on `session/new` and every `session/load`, with the session's `HIVE_*` values and a 32-byte nonce in its env only. Its `submit_result` tool (`{status: ok|error, summary?, data?}`, nonce absent from the schema) sends `SUBMIT_RESULT` (0x43) on a ModeSession connection and returns to the agent only after `SUBMIT_RESULT_OK` (0x44), so a turn cannot end before the daemon holds its result.
  - The daemon serves `SUBMIT_RESULT` only on a session connection, bound to the session its HELLO named; `Registry.SubmitResult` checks the nonce in constant time, requires a running turn and a JSON object of at most 64 KiB, and compacts it.
  - What the nonce stops: a process that only holds `HIVE_SOCKET` and a session id — another session's agent, a copied environment — submitting into a session. What it does not: a process running as the same user can read the submit server's (or Pi adapter's) environment, as it can ptrace the agent or drive the socket directly. Hive runs every agent as the user and is not a sandbox, so a peer-process check would add platform code without a boundary behind it.
  - `ACP_TRANSCRIPT` carries `prompt_id`, `result_status` and `result` on every message, like `permission`. Every prompt clears them; a turn that ends — the adapter dying included — with nothing submitted reports `none` (F3).
- **The one auto-allowed permission.** `acp.AutoAllowOption` (a port of the probe's `decidePermission`) selects an allow option only when the request's structured identity — ACP `name`, a `_meta` namespace's tool name, or `toolName`, from the request or the earlier `tool_call` with its id — is exactly `mcp__<server>__submit_result` for this start's server. The title and `rawInput` are never consulted: both are model-written, and `rawInput` is the tool's own arguments, so a `{server, tool}` there could name the submit tool on any call. The probe's `rawInput` branch is deliberately not ported. Everything else, including a request with no identity, goes to the user; a Codex session whose adapter reports no such identity asks the user to allow the submit.
- **Wire.** Contract 24. Phase 4's `SET_SESSION_KIND` moves to 0x45, since 0x44 is `SUBMIT_RESULT_OK`.
- **Not built.** The transcript view does not show the result yet; plugins and the engine read it from `ACP_TRANSCRIPT`.

## What phase 4 built

- **Takeover and hand-back (criterion 6).** `Registry.SetKind(id, kind)` persists the new kind, then calls `Restart`; `Revive` already branches on the kind, so a terminal resumes the conversation through `ResumeArgs(AgentSessionID)` and ACP reopens it with `session/load` of the same id. One `AgentSessionID` serves both kinds.
  - **Takeover is refused before anything stops** (`takeover_refused`) unless the CLI is sure to reopen this conversation: there must be an id; an agent with `TranscriptPaths` (Claude, Pi) must have its transcript on disk, because `ResumeArgs` falls back to a fresh session without one; Codex's `codex resume <id>` has no such fallback, so the id is enough. A turn in flight or a pending permission refuses it with `acp_busy` — a takeover would kill the turn.
  - **One switch at a time.** `SetKind` reserves the entry (`Entry.switching`, under `r.mu`) for the whole switch: a second `SetKind` (a double click, a retry) and any new `PROMPT_ACP` get `acp_busy` until it ends. Without it, two hand-backs interleave their restarts and the loser's failed load reverts the winner's healthy session, and a prompt accepted after the busy check is killed by the restart.
  - **Session ids.** Claude's and Codex's adapters use the CLI's own id (F6 reopened both in a PTY by it). Pi's is resolved through pi-acp's `~/.pi/pi-acp/session-map.json` (`ACPSpec.CLISessionID`); an id missing from the map is refused, and so is one mapped to a different Pi id, since Hive keeps one id for both kinds. The probe measured the two equal.
  - **A failed switch reverts**, in either direction: a hand-back whose load fails goes back to a terminal, and a takeover whose terminal fails to start goes back to ACP, each restarted once. The revert is best effort: if that restart fails too, the session is left down in its original kind and the error names both failures. Codex's `already has an active writer` (F2: a detached `codex app-server` holds the thread) becomes `acp_writer_locked` with a message naming the agent; Hive never kills a process it did not spawn.
  - The GUI tile follows the kind on the `SESSION_EVENT` the restart sends (phase 2's `setInfo` re-runs the attach), so it is the same tile before and after.
- **Wire.** `SET_SESSION_KIND` (0x45), run off the read loop like `RESTART_SESSION`. Contract 25.
- **Commands.** **Take Over in Terminal** (`take-over-session`) and **Hand Back to ACP** (`hand-back-session`): palette, File menu and the help overlay, no default key. Each declines on a session already of that kind. Hand back is offered for any terminal session; the GUI does not filter by agent. The daemon refuses an agent with no adapter (or one the user's settings keep off ACP) before stopping the terminal, and a load that fails reverts as above.
- **Tests.** `internal/registry/acp_takeover_test.go`: the no-lost-turn proof (`TestTakeoverHandBackLosesNoTurn` — two ACP turns, a third typed into the terminal, then Hive's own transcript holds all three once, the epoch moved, the fake saw one `session/load` of the original id and no second `session/new`, `kind` is persisted, a fourth prompt round-trips), the refusals, the Codex id-only precheck, the writer lock and the Pi map. The fake agent's `writer-locked` flag fails `session/load` the way codex-acp does.
- **Gate B** is rewritten in [acp-workflows.md](acp-workflows.md#gate-b-run-log) for Claude and Pi, with a run log the user fills from real tasks.

