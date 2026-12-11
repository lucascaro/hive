# DESIGN.md

Top-level design overview for Hive — the Wails GUI + `hived` daemon. The *shape* of the project: domains, layers, cross-cutting concerns, and the architectural rules that hold everything together.

Per-decision detail belongs in `docs/design-docs/`. This file is the map. The GUI's visual system (tokens, themes, components) is in `docs/design-docs/ui/`.

## Domains

- **Sessions** (`internal/session/`) — PTY lifecycle, VT parsing, scrollback buffer. One `Session` owns one child process and the in-memory terminal state.
- **Registry** (`internal/registry/`) — the daemon's source of truth for open sessions, projects, ordering, and per-session metadata (name, color, agent type). Owns on-disk persistence.
- **State dir** (`internal/statedir/`) — where Hive's state lives and how to reach the daemon: `Path()` (`HIVE_STATE_DIR` or the platform default), the socket-path and socket-directory-safety helpers, and the size-capped diagnostic logs (`OpenLog`, rotating at runtime to `name.1`, one prior generation). A leaf — it imports nothing from Hive — so the GUI and hivebar resolve paths without linking the registry, PTY or ACP stacks. The registry still owns everything *written under* it.
- **Wire protocol** (`internal/wire/`) — versioned IPC frames between GUI and daemon. Pure types + framing; no I/O policy.
- **Daemon** (`internal/daemon/`, `cmd/hived/`) — multi-session PTY host (plus `hived mcp-submit`, the ACP result tool server above, and `hived mcp-pin`, the stdio MCP server that gives Claude its `pin` tool, spec 566). Accepts Unix-socket connections, dispatches by HELLO mode (`control` / `attach` / `create`), spawns/kills sessions through the registry.
- **GUI** (`cmd/hivegui/`, `hivegui/frontend/`) — Wails desktop app. Thin client over the wire protocol; xterm.js renders terminal output, and a React 19 + zustand frontend owns sidebar/layout/agent UX. Terminals stay imperative behind a stable boundary (`src/app/session-term.ts`) — which owns the xterm instance and its host elements but no longer renders their chrome; everything else, the tile header and overlays included, renders from the store. Frontend conventions: [FRONTEND.md](FRONTEND.md). The Workflows panel (spec 530) is app code that talks to the `workflows` plugin over `PLUGIN_MESSAGE`; the frontend imports the workflow IR types and `condLabel` from `plugins/workflows/` at build time (type and pure-function source only, no runtime coupling; `allowImportingTsExtensions` in `tsconfig.json`, the plugin's source dir in `vite.config.js` `server.fs.allow`).
- **Worktrees** (`internal/worktree/`) — git worktree lifecycle for agent sessions: create, inventory (`List`/`ListBranches`), safety status (`Inspect`), rename and removal. Tracks uncommitted and unpushed state so the registry can refuse destructive operations.
- **Agents** (`internal/agent/`) — canonical agent catalog (`claude`, `codex`, `gemini`, …) and human-readable name generation.
- **ACP** (`internal/acp/`) — Hive's Agent Client Protocol client (spec 496): newline-delimited JSON-RPC 2.0 over an adapter's stdio, the adapter process (own process group, scrubbed env, login-shell PATH), and the transcript an ACP session's `session/update` stream folds into. Speaks only the methods spike 492 and phase 3's probe proved, including `session/set_mode`: every start sets the session's mode at or below the user's per-agent ceiling (`acp_mode_ceiling`), and the registry resets any escalation the user did not choose. Each start also hands the adapter a per-session MCP server, `hived mcp-submit` (Pi gets the same tool from Hive's Pi extension instead), whose one tool, `submit_result`, reports the session's typed result back over `SUBMIT_RESULT`; it is the only permission the daemon allows itself ([acp-session-kind.md](docs/design-docs/acp-session-kind.md)). The registry owns each running adapter as `Entry.acp`, beside `Entry.sess` for a PTY; an entry has one or the other, by `Entry.Kind`. `Registry.SetKind` (wire `SET_SESSION_KIND`) moves an entry between the two kinds in the same conversation — takeover in a PTY and hand-back to ACP — by persisting the new kind and restarting it; it holds the entry (`Entry.switching`) for the whole switch, refuses one the agent's CLI might not resume (`takeover_refused`), and reverts a failed switch to the kind it had (Codex's held thread surfaces as `acp_writer_locked`). `acp/acptest` is a fake agent tests re-exec.
- **Agent state** (`internal/agentstate/`) — the state machine behind `SessionInfo.state`: working / idle / waiting_input / waiting_permission / exited / error, plus which tier reported it. Pure domain code with no clock and no locks — every method takes `now` from its caller — so the registry can drive it from PTY output, agent hooks and agent extensions without those three agreeing on anything. Its single owner is `registry.Entry`, under the registry mutex. It also holds each session's **activity** — a bounded in-memory ring of recent tool calls plus the latest plan snapshot ([agent-activity.md](docs/design-docs/agent-activity.md)) — for the same lifecycle reason: a fresh `Machine` on create/restart/revive discards it, and deleting the entry frees it, so there is no second place to clear. Activity is in-memory only and dies with the daemon, like the PTY.
- **Laya** (`internal/laya/`) — the optional client for a user-run Laya decision model, and the labelled screen corpus it is scored against (spec 458, [laya-state-classifier.md](docs/design-docs/laya-state-classifier.md)). Imported by `internal/daemon/`, which classifies sessions, by `cmd/hivegui/` for the Settings screen's connection test, and by the offline `scripts/laya-scrub` for its secret scrubber. It is never imported by the registry: the registry decides *when* to classify a session and takes the call as a plain `registry.Classifier` func, so it never learns about HTTP, settings or the API key, and the call is always made with the registry mutex released. Every call goes through `laya.NewClient`, which never follows a redirect.
- **Plugins** (`internal/plugin/`) — user-installed plugins: programs `hived` supervises as child processes, and/or app modules the GUI loads (spec 471). Owns the manifest (`hive-plugin.json`), installs (a local directory copy, or a shallow `git clone` pinned to its commit), and a `Manager` that runs one supervisor per *enabled* plugin — restart with backoff, a crash-loop cutoff, a process-tree kill. A plugin is an ordinary wire client on a socket of its own: the daemon opens a fresh `<sock>.plugin-<hex>` listener per run and tags every connection on it, so a plugin gets the verbs a GUI gets except the user's own decisions (terminal input on an attach, `SEND_TO_SESSION`, a `RESOLVE_PROMPT` paste, `ANSWER_PERMISSION`, `RESOLVE_PLAN_REVIEW`, `RESOLVE_WORKTREE_CHOICE`, `SHUTDOWN`, installing, enabling or removing plugins, another plugin's config, `PROMPT_ACP` into a session it did not spawn, and the capture-HUD verbs: `mode_not_allowed`, listed in docs/plugins.md), is never counted as a client that can answer a dialog, and spends from a per-plugin rate budget. A plugin may also declare a `ui` entry: an ES module the GUI imports (`cmd/hivegui/frontend/src/app/plugin-host.ts`) to add a session view, palette commands, sidebar badges and a Settings section, each rendered inside a per-plugin error boundary so a broken plugin fails alone. The GUI and `hived-ws-bridge` serve those files read-only from `plugins/<id>/` through the leaf package `internal/plugin/pluginassets`. Author guide: [docs/plugins.md](docs/plugins.md).
- **Notifications** (`internal/notify/`) — platform-specific desktop notifications. Bell/audio support (`internal/audio/`) is planned but not yet implemented.

## Layers

In-process Go dependency direction is one-way:

```
Wire (types)
  ↓
Session  ·  Agent  ·  Worktree         (pure domain)
  ↓
Registry                                (persistence boundary)
  ↓
Daemon                                  (transport: Unix socket, dispatch)
```

Runtime process topology is separate from the dependency graph:

```
hived process  ⇄  hivegui process       (Unix socket; daemon survives GUI close)
                        │
                        └── Wails frontend (React 19 + zustand / xterm.js,
                            in-process with hivegui)
```

- `internal/wire/` imports nothing from Hive; `internal/session/`, `internal/acp/`, `internal/agent/` and `internal/agentstate/` know nothing about persistence; `internal/registry/` knows nothing about the socket; `internal/daemon/` is the only place that owns the connection state machine.
- The GUI is a *client* of the daemon. It never opens a PTY itself, never reads daemon state files directly — both go through the wire protocol.

## Cross-cutting concerns

- **IPC** — single channel: `internal/wire/`. Every cross-process call (GUI ⇄ daemon, future remote clients) is a wire frame. No side-channel files, no shared sqlite.
- **Persistence** — owned by `internal/registry/`. The daemon main loop never writes session state directly. State location is resolved by `statedir.Path()` — see `internal/statedir/statedir.go` for platform-specific paths. Writes are atomic (temp + rename). Alongside `sessions/` and `projects/`, the registry owns `ideas/` — one flat `ideas/<id>.json` per captured idea, with no index file because ideas have no order beyond their creation time — and `closed/`: one tombstone per recently closed session (plus, for a close that deleted a worktree, a recovery patch of its uncommitted state), written before the teardown so a close can be undone. Bounded to the last 20 closes and 7 days. Next to it, `archived/` holds the durable counterpart (spec 518): one record per archived session, written (fsynced) before the process stops, never pruned by count or age, and honoured by the orphan-worktree reclaim, since an archive keeps its worktree on disk. Archive and unarchive are their own frames (`ARCHIVE_SESSION`, `LIST_ARCHIVED`/`ARCHIVED`, `UNARCHIVE_SESSION`, `DELETE_ARCHIVED`) rather than a flag on `KILL_SESSION`, so an older daemon rejects them instead of silently closing the session. Each session's `sessions/<id>/session.json` carries `last_interaction` (spec 609), the Unix-ms stamp of the user's last interaction — typing (reported by the GUI over `NOTE_INTERACTION`, because the attach stream also carries xterm's own replies), a delivered message, a user-origin prompt, a permission or plan-review answer — and never agent output or focus. Stamps broadcast at once but persist at most once a second per session, flushed on close; they are seeded on load so a new stamp always sorts after a persisted one. It orders the GUI's Recent sidebar. **Pinned responses** (spec 566) live in `sessions/<id>/pins/`, two files per pin (`<pid>.json` header, `<pid>.md` body), on the `Entry` rather than in agentstate, so they survive restart, revive and a daemon restart. A close or an archive moves them beside the record (`closed/<id>.pins/`, `archived/<id>.pins/`), a reopen or unarchive moves them back, and `discardRecord` deletes them with the record — so "permanently closed" means the tombstone was pruned or the archive deleted. Agents add pins with `ADD_PIN` on their own session connection; the GUI reads them as paged headers (`GET_PINS`/`PINS`) and fetches a body on demand (`GET_PIN_BODY`), because bodies are what make a set large (up to 1000 pins of 64 KiB each, `MaxPinsPerSession`, a refuse-not-evict safety bound) ([agent-activity.md](docs/design-docs/agent-activity.md#pinned-responses)).
- **Build & version** — `internal/buildinfo/` is the single source for version/commit; `cmd/version.go` and the GUI menu both read it. It also owns `DaemonContract`, the integer naming the compatibility generation of everything the daemon exposes; the GUI compares it (from `WELCOME`, and from `hived --version --json` on a staged update bundle) to decide between relaunching the GUI alone and restarting the daemon. See [docs/design-docs/daemon-contract.md](docs/design-docs/daemon-contract.md).
- **Dictation box** — `internal/dictation/` is the dictation box's logic, shared by its two hosts: the menu bar on macOS (`cmd/hivebar`, specs 553 and 573) and each GUI window on Windows (`cmd/hivegui/dictation_windows.go`, spec 575). It holds the box state machine (`HUD`), the hotkey controller, the Handy driver, and on Windows the box's own control connection (`Conn`) and the hotkey-owner election (`Owner`). It is cgo-free; each host supplies only the native view and hotkey registrar. The Windows connection names itself `hive-dictation/` in its HELLO, and the daemon treats it as headless like hivebar: no plan review or worktree choice is parked on it.
- **Notifications** — `internal/notify/` is the only entry point for desktop notifications. Platform splits (`notify_darwin.go`, `notify_linux.go`, `notify_windows.go`, `notify_darwin.m`) live behind one Go interface.
- **Child processes** — every non-PTY child (git, gh, `claude --version`, `tasklist`, the staged bundle's `hived --version`) is created through `internal/proc/`. It exists because `hivegui.exe` is a GUI binary and `hived.exe` is started detached, so neither owns a console: on Windows a console child spawned from either one is handed a brand new console *window*. PTY children are `internal/session/`'s and go through a ConPTY instead.
- **Logging** — stdlib `log`. Daemon logs to a file under the platform state dir; GUI logs to stdout in dev, file in production.

## Hard rules

Architectural invariants. Each one should ideally be enforceable by `gc-sweep` or a custom lint.

- **`hivebar` is a client, like the GUI.** The menu-bar agent
  (`cmd/hivebar/`, darwin only) may not open a PTY, import
  `internal/session`, or write anything under `statedir.Path()`
  except its own singleton lock and its log file (`hivebar.log`, the
  same courtesy `hived` and `hivegui` already take — a bundled agent
  has no terminal for its stderr). Everything it knows arrives on one control
  connection. The one other process it starts is `hivegui
  --menubar-login-item=…`, a headless early-exit mode that reads and flips
  its own login-item registration (SMAppService only works from the
  `Hive.app` bundle, and `hived` stays cgo-free); it also relaunches
  itself for Restart Menu Bar. It never spawns `hived` on its own — only as
  the explicit Restart Daemon action — so a menu bar cannot resurrect a
  daemon the user just quit. Its dictation capture HUD (spec 553) sends
  text to a session only through `SEND_TO_SESSION`, and only after the
  user confirms in the panel: there is no socket, CLI or frame that puts
  text into the HUD or past it. The HUD's own frames
  (`SET_FOCUSED_SESSION`, `SET_DICTATION`, `DICTATION`) carry a
  session id, a key chord and switches, never text, and plugins are
  refused both requests. With Handy auto-start on (spec 573), the menu
  bar runs Handy's own `--toggle-transcription` / `--cancel` when the
  HUD opens and closes; Handy still pastes into the HUD, so the confirm
  step stays. On Windows (spec 575) each GUI window hosts the same box
  logic (`internal/dictation`) under the same rules, over its own
  dial-only control connection that never spawns `hived`.
- **A GUI reload never touches the daemon.** `App.ReloadGUI` relaunches the
  GUI process and leaves `hived` and every PTY it owns running; only
  `App.RestartDaemon` may send `FrameShutdown` or signal the daemon. Grep
  guard: no `FrameShutdown` write and no `killRunningHived` call reachable
  from the reload path. The two are told apart by the daemon contract, never
  by build ID.
- **`CLIENT_COMMAND` is a relay, not an operation.** The daemon validates the
  verb against `wire.ClientCommands` and fans it back out as
  `CLIENT_BROADCAST`; it never acts on one. The verbs describe client-side UI
  state, so the fan-out hub lives in `internal/daemon/`, not in the registry —
  the registry writes persisted state, and "relaunch your window" is not
  state.
- **Adding a wire frame does not bump `PROTOCOL_VERSION`.** The daemon refuses
  a mismatched `hello.Version` outright, so a bump makes a new client unable
  to handshake at all — including with the daemon it needs to interrogate.
  Unknown frames are logged and ignored, which is what makes additions safe.
  Bump `PROTOCOL_VERSION` only for a genuine break (a frame whose meaning
  changed, a field an old peer would misread), and bump `DaemonContract`
  alongside it.
- **The daemon never blocks on a client.** Every write to a client conn is
  bounded — a per-write deadline (`writeBounded`) or, for attach output, a
  bounded per-connection queue drained by its own writer goroutine
  (`frameSink`) — and no conn write ever happens under `Session.mu`. A
  client that stops reading, falls past the backlog, or loses an event
  subscription is hung up on; clients reconnect and re-snapshot. Waiting
  on a slow client freezes a live agent or hangs shutdown; keeping a
  desynced one connected shows stale state with no signal. See
  [docs/design-docs/slow-client-policy.md](docs/design-docs/slow-client-policy.md).
- **Wire JSON is `snake_case` on the wire, `CamelCase` in Go.** Every field in `internal/wire/` carries an explicit `json:"snake_case"` tag. JS readers in `hivegui/frontend/` use `snake_case ?? camelCase` at the boundary.
- **The GUI never opens a PTY.** All PTY operations go through the wire protocol. `internal/archtest` enforces it on the full transitive dependency set, for every GOOS: `cmd/hivegui` and `cmd/hivebar` link none of `creack/pty`, `internal/session`, `internal/registry`, `internal/acp` or `internal/daemon`, and `cmd/hived` does not link `internal/activity` (cgo). The same test pins the layer direction above. State-dir and socket-path resolution therefore live in the leaf `internal/statedir`, which imports nothing from Hive.
- **The registry is the only writer of persisted *session* state.** No file writes under `statedir.Path()` from `internal/daemon/`, `internal/session/`, or anywhere else. Atomic writes only — never partial truncates. The GUI owns six files in that same directory that are *not* session state and never cross the wire: `agents.json` (custom agents, also read by hived), `agent-settings.json` (agent behaviour settings, also read by hived at spawn), `window.json` (window geometry), `update.json` (update channel + source-repo override), `editor.json` (the ⇧⌘-click editor), and `keymap.json` (the user's shortcut overrides, spec 477). (Ideas are registry-owned state, not GUI-owned, so they do not change that count.) `hived` owns one more: `pi/hive.ts`, the Pi reporter extension it writes at startup from an embedded copy (`internal/agent/pi.go`) and passes to Pi sessions as `-e <path>`. `hived` (`internal/plugin/`) also owns the plugin set: `plugins.json`, the installed copies under `plugins/<id>/` (including the bundled plugins it writes there on every start from the repo's `plugins/` package, the same way as `pi/hive.ts`), and each plugin's `plugin-data/<id>/` (its config and log, and a UI plugin's `ui-config.json`, written only by `SET_PLUGIN_CONFIG`) — not session state either. The Manager writes `config.json`, `ui-config.json` and the log; a *running plugin* may also write its **own** files under its `plugin-data/<id>/` (`HIVE_PLUGIN_DATA_DIR`), atomically or transactionally (the workflow engine's `runs.db`, mode 0600), and nothing else under the state directory. What a plugin may not do: create or merge a worktree on a project (it asks for `PREPARE_WORKTREE` / `COMMIT_WORKTREE`, and `internal/worktree` and the registry do the git work, with hooks off), or write session or registry state (sessions go through the frames and the registry stays their only writer). It runs with the user's access, so this is a rule about who owns what, not a sandbox. The GUI and `hived-ws-bridge` read `plugins/<id>/` to serve UI plugin files, and never write it. All of them follow the same temp + rename discipline. Anything the daemon must agree about goes through the wire protocol and the registry instead.
- **Hive never reads Claude Code's per-session key files** (`~/.claude/sessions/*.key`). They are bearer credentials for Claude's cross-session inbox; session messaging (`SEND_TO_SESSION`, spec 338) is delivered through Claude's inbox socket (located via the `*.json` registrations only), typed into the PTY, or submitted as a turn for an ACP session, and never uses them. `TestNoClaudeSessionKeyReads` (`internal/agent/`) fails the build on a source file that could build such a path.
- **`SEND_TO_SESSION` is control-only.** It is refused for plugin principals (`mode_not_allowed`) and is absent from `sessionModeFrames`: a process inside a session cannot type into a sibling until it is explicitly granted that (spec 389). The registry owns the delivery (`internal/registry/deliver.go`): the text is sanitised for a PTY (no ESC or other control bytes); a live Claude Code session takes it through its inbox socket, and a Pi session through its Hive extension's (`HIVE_PI_INBOX`), working or idle and never overtaking queued notes, and any other session has it typed only when idle, and otherwise refused or — when the sender asked — held in a bounded per-session queue drained one message per idle transition. `SESSION_EVENT(idle_ping)` is the one-shot "this session stopped working" signal for sessions armed with `notify_when_idle`; clients fire the notification, the daemon never does.
- **`SESSION_EVENT(added)` means "the entry exists", not "you may attach".**
  A session carries a lifecycle phase (`wire.Phase*`, in-memory on the daemon,
  never persisted); it is attachable only when `alive == true` **and** the
  phase is `PhaseReady`. Attaching earlier is answered with
  `wire.ErrCodeSessionStarting`, not an error the client should treat as death.
- **Attach replays scrollback, not just the visible screen.** Reattaching a
  session — GUI restart included — must restore the history above the viewport,
  not a snapshot of the current screen. The daemon sends it during the `replay`
  phase and closes it with `pty:event kind=scrollback_replay_done`; anything
  that narrows the replay to the visible rows breaks the contract.
- **A worktree outlives its sessions unless it is pristine.** `Kill` and the
  startup orphan reclaim remove a worktree only when `worktree.Inspect`
  reports no uncommitted changes AND no unpushed commits AND a resolvable
  comparison base (`Status.Pristine`). Anything else survives and is managed
  explicitly through the worktree frames. An unanswerable base counts as
  "holds work", never as "safe to delete" — the conservative direction is
  load-bearing, since the other reading silently destroys commits.
  `git worktree list` is the source of truth for what exists; the registry
  stores no worktree records of its own.
- **Worktree setup never degrades silently.** When the pre-branch
  `git fetch origin` fails, or `git worktree add` itself fails, the daemon does
  NOT branch from the cached `origin/HEAD` and does NOT fall back to a plain
  session in the project directory. It parks the create — `SessionInfo`
  carries `pending_worktree_choice`, the phase is `blocked`, and
  `RESOLVE_WORKTREE_CHOICE` answers it — and waits indefinitely for the user to
  retry, accept the degraded outcome, or cancel. Where no control client is
  connected to be asked, the create fails outright rather than choosing. The
  parked state is resumable data (`{spec, plan}` in the registry), never a
  blocked goroutine and never held across `gitMu`: an unbounded wait must not
  stall any other create or kill.
- **Plan review parks as data, with the requester's connection held.** An
  agent's plan (Claude's `ExitPlanMode`, Pi's `hive_submit_plan`) waiting
  on the user is `SessionInfo.pending_plan_review`. It is not a phase: the
  session is alive and its own approval prompt is on the terminal too. The
  requester holds a `plan_review` connection on the events socket, and its
  closing withdraws the review. That HELLO proves its session with the
  session's spawn token, and may only ask about its own session. The review's UI is the bundled
  plan-review plugin, not core: review is on while that plugin is
  enabled, and a review parks only for a window whose `SET_CLIENT_UI`
  says it runs that plugin's UI. With none (hivebar and plugins never
  count), the request fails fast, so the agent never waits on a dialog
  nobody can see. See `docs/design-docs/control-plane.md`.
- **Control-frame handlers that shell out to git run off the read loop.**
  `CREATE_SESSION`, `KILL_SESSION`, `RESTART_SESSION`, `KILL_PROJECT`,
  `RESOLVE_WORKTREE_CHOICE`, and the
  worktree frames (`LIST_WORKTREES`, `REMOVE_WORKTREE`, `CREATE_WORKTREE`,
  `RENAME_WORKTREE`, `DELETE_BRANCH`, and a workflow run's `PREPARE_WORKTREE`
  and `COMMIT_WORKTREE`) are
  dispatched to goroutines owned by the daemon (drained in `Close`), so a slow
  `git worktree add`/`remove`/`list` can't stall every other client request. The git
  subprocesses themselves are serialized by the registry, and its lock
  ordering rule is one-way: never take that git lock while holding `r.mu`.
- **`internal/worktree` runs git only through `gitCmd`.** The repos are agent-writable, so anything their config or attributes name that an ordinary git command would execute runs outside an agent's sandbox, as the daemon. `gitCmd` turns off hooks (directory and config-defined), fsmonitor, external diff and textconv, the `ext::` transport and commit signing; credential helpers, `core.sshCommand` and filters stay on (they are how fetch authenticates and LFS checks out). Enforced by `TestGitOnlyThroughGitCmd`; the per-key reasoning is in the exec plan for spec `git-and-plugin-install-hardening`.
- **Wire mode is immutable for the connection.** Whatever mode a client picks in HELLO (`control` / `attach` / `create`) is the mode for the connection's lifetime. Daemon dispatch must reject frames that don't belong to the negotiated mode.
- **No I/O in `internal/wire/`.** Types and frame encoding only — no sockets, no filesystem, no `os.Getenv`. Keeps dependency direction clean and lets the protocol be tested in isolation.
- **Cross-platform parity is verified per release.** `notify`, `worktree`, `os_terminal`, and PTY paths all have platform splits — every release exercises macOS, Linux, and Windows builds (`scripts/release-artifacts.sh`, run by `.github/workflows/release.yml`). No `runtime.GOOS == "darwin"` shortcuts in domain code; gate at the package boundary.
- **Child processes go through `internal/proc`, never `os/exec` directly.** `proc.Command` / `proc.CommandContext` mark the child `CREATE_NO_WINDOW` on Windows; a direct `exec.Command` compiles and runs fine, and puts a console popup on screen for every Windows user on every call. Enforced by `TestNoDirectExecOnWindows` (`internal/proc/edict_test.go`), which scans every Windows-buildable file and carries the allowlist: the two detached spawns in `cmd/hivegui/` (`DETACHED_PROCESS` already leaves the child consoleless, and Windows ignores `CREATE_NO_WINDOW` when it is set alongside it) and `os_terminal.go` (where a visible window is the point).
