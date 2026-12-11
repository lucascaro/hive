# Writing a Hive plugin

A Hive plugin extends Hive in one of two ways, or both:

- **In the background.** A program Hive runs for you. It sees what every
  session is doing — which agent started working, which one is waiting
  on you, which one exited — and can act: rename a session, prompt an
  ACP agent, start or stop one, file an idea. A webhook when an agent needs
  you, a bridge to a chat app, a rule that restarts a crashed agent.
- **In the app.** A JavaScript module the Hive app loads, which adds
  to the app itself: a view for a session, commands in the command
  palette, a badge on sidebar rows, and a section in Settings. See
  **[App surfaces](#app-surfaces)**.

Plugins are how features that are too specific for Hive itself get
built.

This page is the contract. The two reference plugins are written
against it and nothing else: [`plugins/webhook/`](../plugins/webhook/)
runs in the background, and
[`plugins/session-notes/`](../plugins/session-notes/) lives in the
app.

> **Plugin API 0.2 — experimental.** Until the plugin API reaches 1.0 it
> is best-effort: any Hive release may change it, and a plugin is only
> loaded by a Hive that implements exactly the `api_version` it names.
> From 1.0 on, compatibility follows semantic versioning. What changed in
> each version is under **[API versions](#api-versions)**.

## Trust

**A plugin runs as you, with everything you can do.** There is no
sandbox. It can read and write your files, reach the network and start
programs. Through Hive it can start, restart and kill sessions,
prompt the ACP sessions it created, and read every session's output.
Install plugins you would be comfortable running yourself.

An app plugin is no different: its module runs inside the Hive app,
with the app's full access — every session's screen, every action the
app can take — and it can change what the app shows you.

Because of that, Hive installs every plugin **disabled**. Nothing a
plugin contains runs until you enable it, and the Hive app asks you
first, showing the plugin's name, source and the command it will run
(or the module it will load into the app).
That prompt is the app's; the protocol itself does not ask anyone.
The app's own connection, and any other client on Hive's main socket,
can install, enable and remove plugins directly. A plugin's own socket
cannot: Hive refuses it the decisions that belong to you, so the trust
prompt cannot be skipped through a plugin's own socket, and a plugin never
approves on your behalf what an agent may do. The full list is under
**[What a plugin cannot do](#what-a-plugin-cannot-do)**.

These refusals keep a plugin — and anything steering it, such as text
an agent wrote — to its role. They are not a sandbox: a plugin runs as
you, so hostile code could connect to the main socket as the app does.
The trust prompt is the boundary; the refusals make sure everything a
plugin does through its own socket stays inside what that prompt
showed you.

## Layout

A plugin is a directory with a manifest, `hive-plugin.json`, at its
root:

```json
{
  "id": "webhook",
  "name": "Webhook",
  "version": "0.1.0",
  "api_version": "0.2",
  "description": "POSTs a JSON message to a URL whenever a session starts waiting on you.",
  "main": { "command": ["node", "main.mjs"] }
}
```

| Field | Required | Meaning |
|-------|----------|---------|
| `id` | yes | Lowercase letters, digits and hyphens, up to 63 characters. Unique among installed plugins. |
| `name` | yes | Shown to the user, including in the install prompt. `name`, `version`, `description` and the `main.command` arguments may not contain control characters, invisible formatting characters (bidi overrides and isolates, zero-width characters) or line separators. |
| `version` | no | Your plugin's own version. |
| `api_version` | yes | The plugin API you target. Must be `0.2` for this Hive. |
| `description` | no | One sentence, shown to the user. |
| `main.command` | one of `main`, `ui` | The program and arguments Hive runs, in the plugin directory. A first element starting with `./` is relative to the plugin; anything else is looked up on Hive's `PATH`, then on your login shell's `PATH` (see [Node.js](#nodejs)). |
| `node` | no | The oldest Node.js `main` needs, as `MAJOR.MINOR.PATCH` (for example `"26.0.0"`). Only valid with `main`. Hive runs `node --version` before every start and refuses the plugin when Node is older or cannot be run. See [Node.js](#nodejs). |
| `ui.entry` | one of `main`, `ui` | The ES module the app loads (`.js` or `.mjs`), relative to the plugin directory. See [App surfaces](#app-surfaces). |
| `ui.style` | no | A stylesheet (`.css`) the app links while the plugin is loaded. |

A plugin needs `main`, `ui`, or both. `ui` paths must stay inside the
plugin directory: no `..`, no leading `/`, no URL.

Any language works. The reference plugin uses Node (a supported LTS,
22 or newer) and the SDK below.

## Installing

Users manage plugins in the Hive app under **Settings → Plugins**:
paste a folder path or git URL and press Install, and Hive shows what the
plugin is, where it came from and the exact command it will run, with a
full-privileges warning. Accepting enables it; cancelling removes it
again. Turning a plugin on from the tab's toggle shows the same trust
prompt; turning it off acts at once, and removing it asks you to confirm
first. None of these needs a
daemon restart. It sends the same `INSTALL_PLUGIN` /
`SET_PLUGIN_ENABLED` / `REMOVE_PLUGIN` requests described below, so any
other client on Hive's main socket can do the same. A plugin's own socket
cannot: see [What a plugin cannot do](#what-a-plugin-cannot-do).

A plugin is installed from either:

- **a local directory** — an absolute path (or `~/…`). Hive copies it,
  skipping `.git` and symlinks, so later edits to the original do not
  reach the installed copy. Reinstall to pick them up.
- **a git URL** — `https://`, `ssh://`, `git://`, `file://`, or
  `user@host:path`. Hive makes a shallow clone and **pins the commit it
  cloned**; it never pulls. Reinstall to update. Git and ssh never
  prompt: a repository that needs a password or an unknown host key
  fails the install instead. The clone ignores your global git config
  (so a credential helper set there is not used; ssh keys still work),
  runs no hooks, filters or LFS, and fetches no submodules. The
  checkout is then copied like a local directory: `.git` and symlinks
  are dropped.

Hive serves a plugin's UI files only while the plugin is enabled, and
never through a symlink that leads outside its install directory.

Installing an id that is already installed is refused; remove it first.

### Bundled plugins

Some plugins ship inside Hive. Today that is **Plan review**
([plugins/plan-review](../plugins/plan-review)), which shows an agent's
plan in the app before it runs, and **Workflows** ([plugins/workflows](../plugins/workflows),
see [Workflows](#workflows)), which runs multi-agent workflows. `hived` writes a bundled plugin into its
state dir on every start, so it always matches the Hive you run, and
lists it with `"source": "builtin"` and `"builtin": true`. It starts
disabled like any other plugin. It can be enabled and disabled (the app
does not ask for trust first: it is part of Hive), but not removed, and
installing another plugin under its id is refused. A bundled plugin is
written against this document only; it uses nothing a third-party
plugin cannot.

### Workflows

The bundled Workflows plugin (`plugins/workflows`) runs typed multi-agent
workflows: three bundled ones today (`plan-implement-verify`,
`review-loop`, `fan-out-then-verify`), started from the app's Workflows
window (File → Workflows…). It is off until the user turns it on, needs
Node 26 or newer, and keeps every run in a 0600 `runs.db` in its data
directory. Its topics ride `PLUGIN_MESSAGE` to the app: `workflows.list`,
`run.start`, `runs.list`, `run.get`, `run.nodes`, `node.get`, `run.events`,
`run.cancel`, `run.retry` and `human.answer`, plus `run.event` pushes. The
event schema, the IR and the engine's design are in
[workflow-engine.md](design-docs/workflow-engine.md).

- **Trust.** A workflow's agents run with the user's access, at the
  permission mode the user set for that agent in Settings, never above it.
  A secret an agent prints is stored raw in `runs.db`.
- **Run end.** Its node sessions are archived (with `expected_kind: "acp"`,
  so a session the user took over is kept) and worktrees nothing used are
  removed; branches are always kept.
- **Test seam.** `test.start-run` and the pause points turn on when the
  plugin's own environment carries `HIVE_WF_*`. `hived` always strips those
  variables from a plugin's environment, so under `hived` the seam can never
  be on; only the e2e harness, which runs the plugin differently, reaches it.

## Lifecycle

| Status | Meaning |
|--------|---------|
| `stopped` | Installed and disabled (or enabled but not started yet). Never running. |
| `running` | The process is alive. A plugin with only a `ui` has no process: it is `running` whenever it is enabled. |
| `crashed` | The process exited; Hive restarts it after a backoff that doubles from 1s up to 30s. |
| `failed` | It exited more than 5 times within 60s. Hive stops restarting it, shows a notice, and offers **Restart** in Settings → Plugins (on the wire, `SET_PLUGIN_ENABLED` with `enabled: true` on the already enabled plugin starts a fresh run and resets the restart count). |
| `refused` | It cannot run as installed: its `api_version` is not this Hive's, its command is not on `PATH`, or Node is older than its `node` floor or cannot be run. `status_detail` says which, for example `requires Node.js 26.0.0 or newer (found v24.11.0 at /usr/local/bin/node)`. Hive checks again on every start, so upgrade Node and press **Restart**. |

Any exit while enabled counts as a crash — a plugin is expected to run
until Hive stops it. On disable, remove or daemon shutdown Hive sends
the plugin's process group `SIGTERM`, waits 3 seconds, then kills the
whole group (on Windows, `taskkill /T`). Do not daemonise or detach
child processes; they would escape that.

**Exit when your connection closes.** Hive starts a fresh copy whenever
it needs one, on a fresh socket. A plugin that reconnects on its own
would, after a daemon restart, run twice. The SDK does this for you.

## Environment

| Variable | Value |
|----------|-------|
| `HIVE_SOCKET` | The plugin's own socket for this run. Connect here. |
| `HIVE_PLUGIN_ID` | The plugin's id. |
| `HIVE_PLUGIN_API` | The plugin API version Hive implements. |
| `HIVE_PLUGIN_DIR` | The installed copy. Treat it as read-only; it is replaced on reinstall. |
| `HIVE_PLUGIN_DATA_DIR` | Your data directory. Put configuration and state here. It survives removing and reinstalling the plugin. |

Everything else in the environment is inherited from the daemon —
anything secret you exported in the shell that started Hive included —
except Hive's own `HIVE_SESSION_ID`, `HIVE_SESSION_TOKEN` and `HIVE_PLUGIN_*`
variables, every `HIVE_WF_*` variable (the Workflows plugin's test seam: a
plugin never inherits one, so none can turn it on), and
`PATH`, which is the PATH Hive found your command on (the daemon's own,
or your login shell's when the daemon has none; see
[Node.js](#nodejs)).

The working directory is `HIVE_PLUGIN_DIR`. Everything the plugin
writes to stdout and stderr goes to `plugin.log` in its data directory
(capped at 1 MiB, with one rotated `plugin.log.1`).

Hive's data directory is `plugin-data/<id>/` under its state directory
(`~/Library/Application Support/Hive` on macOS, `$XDG_STATE_HOME/hive`
or `~/.local/state/hive` on Linux, `%LOCALAPPDATA%\Hive` on Windows).

You may write your own files there, atomically or transactionally. You
may not write anything else in the state directory, and you never run
`git worktree` or merge on a project: ask the daemon for a worktree
(`PREPARE_WORKTREE`) and it does the git work.

## Node.js

A plugin started from the Finder or Dock gets the minimal `PATH` the
system gives GUI apps, which has no Node. So Hive looks a `main.command`
that is not `./`-relative up on its own `PATH` first, then on your login
shell's (the same probe Hive uses to find ACP adapters; on Windows, the
process `PATH`). The `PATH` that found it is the `PATH` the plugin gets
(with `node` set, the one that found `node`), so a script that runs `node`
itself finds the same one. The `node` check is advisory: it examines the
first absolute `node` on that `PATH` when Hive starts the plugin.

Set `node` in the manifest to a floor. Hive then looks `node` up the same
way (not `argv[0]`: your `main` may be a script that runs it), runs
`node --version` with a 5 second limit before every start, and shows
`refused` with the reason when the check fails.

- **Engine:** the workflow engine needs Node 26.0.0 or newer (it uses
  `node:sqlite`, a release candidate from v25.7.0). Node 26 is the Active
  LTS line from 2026-10-28.
- **Other plugins:** a supported Node.js LTS, 22 or newer. The SDK uses
  only `node:net` and `node:events`.
- **Run a long-lived plugin with `--disable-sigusr1`**, for example
  `"command": ["node", "--disable-sigusr1", "./main.mjs"]` (added in
  v23.7.0 and v22.14.0). It stops a `SIGUSR1` from opening Node's
  inspector, which would otherwise let a sandboxed child of the plugin
  force it to.
- **`node --permission` is a seat belt, not a boundary.** It fences the
  network only from v25.0.0 (`--allow-net`), and Node's docs say it gives
  no guarantees against malicious code (`process._debugProcess` is not
  gated by it). Use it to contain mistakes, not to run untrusted code.

Facts checked against nodejs.org's v26 documentation on 2026-11-09.

## The protocol

A plugin is an ordinary Hive client: it speaks the same wire protocol
as the Hive app, on the socket in `HIVE_SOCKET`. Every connection to
that socket — including ones opened by programs your plugin starts — is
treated as your plugin.

Each frame is a 1-byte type, a 4-byte big-endian payload length, and
the payload (at most 1 MiB): JSON for everything except `DATA`, which
carries raw terminal bytes. Field names are `snake_case`.

A connection opens with `HELLO`:

```json
{ "version": 1, "client": "plugin/webhook", "mode": "control" }
```

and the daemon answers `WELCOME` (or `ERROR`). Three modes are served
on a plugin socket:

- **`control`** — the management connection. Right after `WELCOME` the
  daemon sends a `PROJECTS` and a `SESSIONS` snapshot, then every
  broadcast below as it happens. A reply is the next frame of its type,
  and a failure is an `ERROR`; to tell your requests' answers apart, see
  **Correlating replies** below.
- **`attach`** (`"session_id": "…"`) — one session's terminal. The
  daemon replays the scrollback, then streams output as `DATA`;
  `REQUEST_REPLAY` replays it again. A plugin's attach is **read-only**:
  `DATA` (typing) and `RESIZE` from it are refused. The first one is
  answered with an `ERROR` (`mode_not_allowed`, carrying the
  `session_id`); later ones are dropped without a reply.
- **`create`** (`"create": { … }`) — create a session and attach to it
  in one step. The attach is read-only in the same way. To give a new
  session its first prompt, put it in the `CreateSpec`
  (`initial_prompt`), or use `PROMPT_ACP` for an ACP session.

### Everything a plugin can do

A plugin can send the control requests the Hive app can, except the
ones under [What a plugin cannot do](#what-a-plugin-cannot-do), which
the table marks. The request and reply payloads are the Go structs of
the same name in [`internal/wire/`](../internal/wire/control.go).

| Request | Payload | Answered by |
|---------|---------|-------------|
| `LIST_SESSIONS` | `ListSessionsReq` | `SESSIONS` |
| `CREATE_SESSION` | `CreateSpec` | `SESSION_EVENT` (added); with a `req_id`, also `ACK` carrying the new `session_id` as soon as the session exists. `workflow_run_id` labels it `plugin:<id>/workflow:<run>`; `result_schema` (ACP only) types its `submit_result`. An ACP Codex or Pi session in a folder the user has not trusted is refused with `untrusted_folder`; `allow_untrusted_config`, which overrides that, is `mode_not_allowed` from a plugin. See below |
| `KILL_SESSION` | `KillSessionReq` | `SESSION_EVENT` (removed); with a `req_id`, also `ACK` |
| `UPDATE_SESSION` | `UpdateSessionReq` | `SESSION_EVENT` |
| `RESTART_SESSION` | `RestartSessionReq` | `SESSION_EVENT`; with a `req_id`, also `ACK` once the restart succeeded |
| `RESTORE_SESSION` | `RestoreSessionReq` | `SESSION_RESTORED`, `CLOSED` |
| `LIST_CLOSED` | `ListClosedReq` | `CLOSED` |
| `ARCHIVE_SESSION` | `ArchiveSessionReq` | `SESSION_EVENT` (removed), `ARCHIVED`; with a `req_id`, also `ACK` carrying the `session_id`. `expected_kind` (`acp` or `pty`; anything else is `bad_request`) makes the daemon refuse with `kind_mismatch` when the session's kind differs, so a plugin that listed a session as `acp` never archives a terminal the user has since taken over. `expected_kind_gen` (with `expected_kind`) also refuses when it differs from the session's `kind_gen`, the count of kind switches since the daemon started: a session taken over and handed back is `acp` again but no longer generation 0. A session mid kind switch is `archive_busy` |
| `LIST_ARCHIVED` | `ListArchivedReq` | `ARCHIVED` |
| `UNARCHIVE_SESSION` | `UnarchiveSessionReq` | `SESSION_RESTORED`, `ARCHIVED` |
| `DELETE_ARCHIVED` | `DeleteArchivedReq` | `ARCHIVED` |
| `WAIT_SESSION` | `WaitSessionReq` | `WAITED`, or `ERROR`. Not for plugins: it is served to a session's own connection only (spec 390), so a plugin socket gets `mode_not_allowed`; a plugin already has the event stream |
| `LIST_PROJECTS` | `ListProjectsReq` | `PROJECTS` |
| `CREATE_PROJECT` | `CreateProjectReq` | `PROJECT_EVENT` (added) |
| `KILL_PROJECT` | `KillProjectReq` | `PROJECT_EVENT` (removed) |
| `UPDATE_PROJECT` | `UpdateProjectReq` | `PROJECT_EVENT`. From a plugin socket, `run_worktree_hooks: true` (here and in `CREATE_PROJECT`) is `mode_not_allowed`: running a repo's git hooks outside the sandbox is the user's choice. So is `folder_trusted: true`, for the same reason: a trusted folder's own agent config (hooks, MCP servers) runs. `false` and every other field are allowed |
| `LIST_WORKTREES` | `ListWorktreesReq` | `WORKTREES` |
| `REMOVE_WORKTREE` | `RemoveWorktreeReq` | `WORKTREES`; with a `req_id`, also `ACK` once the removal succeeded. A plugin that sends `workflow_run_id` (and `delete_branch: false`) may remove a worktree whose own branch is under `hive/wf/<run>/` despite unpushed commits; dirty and in-use worktrees are still refused |
| `CREATE_WORKTREE` | `CreateWorktreeReq` | `WORKTREES` |
| `RENAME_WORKTREE` | `RenameWorktreeReq` | `WORKTREES` |
| `DELETE_BRANCH` | `DeleteBranchReq` | `WORKTREES` |
| `SET_WORKTREE_LABEL` | `SetWorktreeLabelReq` | `PROJECT_EVENT` |
| `TRUST_WORKTREE` | `TrustWorktreeReq` | `PROJECT_EVENT`. Not for plugins: a plugin socket gets `mode_not_allowed`, because whether a folder's agent config may run is the user's choice |
| `LIST_IDEAS` | `ListIdeasReq` | `IDEAS` |
| `ADD_IDEA` | `AddIdeaReq` | `IDEA_EVENT` (added) |
| `UPDATE_IDEA` | `UpdateIdeaReq` | `IDEA_EVENT` |
| `REMOVE_IDEA` | `RemoveIdeaReq` | `IDEA_EVENT` (removed) |
| `RESOLVE_PROMPT` | `ResolvePromptReq` | `SESSION_EVENT`. A plugin may only dismiss (`"paste": false`): a paste types into the session, so with `"paste": true` a plugin socket gets `mode_not_allowed` |
| `RESOLVE_WORKTREE_CHOICE` | `ResolveWorktreeChoiceReq` | `SESSION_EVENT`. Not for plugins: a plugin socket gets `mode_not_allowed`, because the worktree-setup question is the user's |
| `GET_ACTIVITY` | `GetActivityReq` | `ACTIVITY` |
| `SEARCH_TRANSCRIPT` | `SearchTranscriptReq` | `TRANSCRIPT_MATCHES` |
| `GET_TRANSCRIPT_LINES` | `GetTranscriptLinesReq` | `TRANSCRIPT_LINES` |
| `GET_PLAN_REVIEW` | `GetPlanReviewReq` | `PLAN_REVIEW` |
| `RESOLVE_PLAN_REVIEW` | `ResolvePlanReviewReq` | `SESSION_EVENT`. Not for plugins: a plugin socket gets `mode_not_allowed`, because whether a plan runs is the user's decision. The bundled plan-review plugin decides through the app's `hive.actions.resolvePlanReview`, which the app sends on its own connection |
| `CLIENT_COMMAND` | `ClientCommand` | `CLIENT_BROADCAST` |
| `SHUTDOWN` | empty | the daemon exits. Not for plugins: a plugin socket gets `mode_not_allowed`, because it ends every session |
| `LIST_PLUGINS` | empty | `PLUGINS` |
| `INSTALL_PLUGIN` | `InstallPluginReq` | `PLUGIN_EVENT` (added). Not for plugins: a plugin socket gets `mode_not_allowed`, because installing from a plugin would skip the app's trust prompt |
| `SET_PLUGIN_ENABLED` | `SetPluginEnabledReq` | `PLUGIN_EVENT`. Not for plugins: a plugin socket gets `mode_not_allowed`, because enabling from a plugin would skip the app's trust prompt |
| `SET_PLUGIN_CONFIG` | `SetPluginConfigReq` | `PLUGIN_EVENT` (updated). From a plugin socket only for the plugin's own `id`; any other is `mode_not_allowed` |
| `SET_CLIENT_UI` | `SetClientUIReq` | nothing. The Hive app's own announcement of which plugin UIs it runs; ignored from a plugin |
| `REMOVE_PLUGIN` | `RemovePluginReq` | `PLUGIN_EVENT` (removed). Not for plugins: a plugin socket gets `mode_not_allowed`, because which plugins are installed is the user's choice |
| `GET_ACP_TRANSCRIPT` | `GetAcpTranscriptReq` | `ACP_TRANSCRIPT` (snapshot). Start an ACP session with `CREATE_SESSION` and `"kind": "acp"` (Claude, Codex; Pi only where the user allows unattended tool use; Gemini and Copilot not yet). It runs at the user's mode ceiling for that agent, or at `"acp_mode"` when that is at or below it (`acp_mode_above_ceiling` otherwise). It records `spawned_by: "plugin:<id>"` |
| `PROMPT_ACP` | `PromptAcpReq` | `ACP_TRANSCRIPT`, `SESSION_EVENT` (state). From a plugin socket only into a session that plugin created (its `spawned_by` is `plugin:<id>`, with or without a workflow run); any other session, or an unknown one, is `mode_not_allowed`. The turn's origin is recorded as `plugin:<id>`, or `plugin:<id>/workflow:<run>` with `workflow_run_id`. With a `req_id`, also `ACK` once the turn has started, carrying that turn's `prompt_id` and `epoch` |
| `CANCEL_ACP` | `CancelAcpReq` | Asks the session's running turn to stop. Idempotent: with no turn running it does nothing. With a `req_id`, `ACK` with `was_busy`: a turn was running and was *asked* to stop (absent = false). The turn is over when `ACP_TRANSCRIPT` carries its `stop_reason` (`cancelled` normally); until then `PROMPT_ACP` answers `acp_busy`. Pass the `prompt_id` and `epoch` from that turn's `PROMPT_ACP` ACK to aim the cancel at it: if the session has moved on, nothing is stopped and `was_busy` is false. Errors: `session_dead` means the adapter is gone or the cancel could not be written; `acp_busy` here means the daemon-wide cap of 64 cancels still waiting on their prompt write is reached (unlike `PROMPT_ACP`, where it means a turn is running). That cap is shared by every connection, and it drains when the stuck session is killed. Not served on a session connection |
| `LIST_ACP_AGENTS` | `ListAcpAgentsReq` | `ACP_AGENTS` |
| `PLUGIN_MESSAGE` | `PluginMessage` | Nothing: no `req_id`, no reply. The daemon stamps your plugin id and relays it to every client that shows UI (the Hive app); a client sends one back to a plugin the same way. A bad `topic` is `invalid_plugin_message`, a frame over 64 KiB `plugin_message_too_large`, and a client message to a plugin that is not running `plugin_not_running`. Not served on a session connection. See below |
| `PREPARE_WORKTREE` | `PrepareWorktreeReq` | `PREPARED_WORKTREE` (`request()` resolves on it): a worktree on a run-owned branch, optionally with other run branches merged in. See below |
| `COMMIT_WORKTREE` | `CommitWorktreeReq` | `ACK` with `committed` and `head`: everything in the run branch's worktree is committed (`committed` absent when the tree was clean). See below |
| `ANSWER_PERMISSION` | `AnswerPermissionReq` | `ACP_TRANSCRIPT`; with a `req_id`, also `ACK`. Not for plugins: a plugin socket gets `mode_not_allowed`, because what an agent may do is the user's decision. A plugin sees the request on `ACP_TRANSCRIPT` and can show it; the user answers in the app |
| `SUBMIT_RESULT` | `SubmitResultReq` | `SUBMIT_RESULT_OK`, `ACP_TRANSCRIPT` (result). Not for plugins: a plugin socket gets `mode_not_allowed`. An ACP session's own submit server (`hived mcp-submit`) sends it on a session connection, with that session's nonce |
| `SEND_TO_SESSION` | `SendToSessionReq` | `SENT`, or `ERROR`. Not for plugins: a plugin socket gets `mode_not_allowed`, because typing into another session's terminal is the confused-deputy case until a plugin can be granted it explicitly |
| `SET_FOCUSED_SESSION` | `SetFocusedSessionReq` | `SESSION_EVENT` (focus) stamping the session's `focused_at`. Not for plugins: a plugin socket gets `mode_not_allowed`, because the newest focus is the default target of the dictation box (specs 553, 575) |
| `SET_DICTATION` | `SetDictationReq` | `DICTATION` to every control client when a setting changed; only the fields it names change. Not for plugins: a plugin socket gets `mode_not_allowed`, because it rebinds a system-wide key and decides whether opening the HUD turns a microphone on |
| `ADD_PIN` | `AddPinReq` | `ADD_PIN_OK`, `PINS_CHANGED`; `pin_too_long`, `pin_invalid`, or `pin_limit` at 1000 pins. Not for plugins: a plugin socket gets `mode_not_allowed`. A session's own agent pins a response to its own session on a session connection (spec 566) |
| `GET_PINS` | `GetPinsReq` | One or more `PINS` pages of headers, newest first; the last has `done` |
| `GET_PIN_BODY` | `GetPinBodyReq` | `PIN_BODY`, or `no_such_pin` |
| `UNPIN` | `UnpinReq` | `PINS_CHANGED`, `SESSION_EVENT` (updated). Not for plugins: a plugin socket gets `mode_not_allowed`, because which pins to keep is the user's choice |
| `UNPIN_ALL` | `UnpinAllReq` | `PINS_CHANGED`, `SESSION_EVENT` (updated). Not for plugins, like `UNPIN` |
| `SET_SESSION_KIND` | `SetSessionKindReq` | `SESSION_EVENT` (updated, with the new `kind`). `"kind": "pty"` takes an ACP session over in a terminal in the same conversation; `"acp"` hands it back. Refused with `takeover_refused` when the agent's CLI might start a fresh conversation instead, `acp_busy` mid-turn, `acp_writer_locked` when Codex still holds the conversation (the session is then back in a terminal), and `untrusted_folder` for a hand-back of Codex or Pi in an untrusted folder (`allow_untrusted_config` is `mode_not_allowed` from a plugin) |

And everything the daemon sends on a control connection:

| Frame | When |
|-------|------|
| `WELCOME` | Handshake accepted. Carries `boot_id`, random and fixed for one `hived` process: a different one after a reconnect means the daemon restarted, and the transcript `epoch`s and item ids restarted with it. |
| `ERROR` | A request failed (`code`, `message`). Echoes the `req_id` of the request it answers. |
| `ACK` | The success reply to a request that carried a `req_id` and has no reply frame of its own (see the table). |
| `PREPARED_WORKTREE` | Answer to `PREPARE_WORKTREE`: the worktree's `path` and `branch` (authoritative), whether it was `reattached`, the `base_sha` it started from, its `head_sha`, the branches `merged`, and a `conflict` if a merge stopped. |
| `ACP_AGENTS` | Answer to `LIST_ACP_AGENTS`: each ACP-capable agent with its permission `modes` (least permissive first), `default_mode`, the user's `ceiling`, `no_approval_gate`, `experimental`, and whether it is `available` now (`reason` when not). |
| `SESSIONS` | Snapshot after `WELCOME`; answer to `LIST_SESSIONS`. |
| `DICTATION` | After `WELCOME` and on change: the dictation box's settings, its `hotkey` (`key_code`, Carbon `modifiers`, `enabled`, in macOS terms on every platform; spec 553) and `handy_auto_start` (spec 573). Safe to ignore. |
| `SESSION_EVENT` | Broadcast. `kind` is `added`, `removed`, `updated`, `title`, `attention`, `state` or `focus`; `session` is the whole `SessionInfo`. |
| `PROJECTS` | Snapshot after `WELCOME`; answer to `LIST_PROJECTS`. |
| `PROJECT_EVENT` | Broadcast: a project was added, removed or updated. |
| `WORKTREES` | A project's worktree inventory. |
| `CLOSED` | The sessions that can be reopened. |
| `SESSION_RESTORED` | A reopen succeeded. |
| `ARCHIVED` | The archived sessions (spec 518). |
| `WAITED` | Answer to `WAIT_SESSION`: the state reached, or `timeout` / `gone`. Never sent to a plugin. |
| `CLIENT_BROADCAST` | Broadcast: a relayed `CLIENT_COMMAND`. |
| `IDEAS` | Answer to `LIST_IDEAS`. |
| `IDEA_EVENT` | Broadcast: an idea was added, removed or updated. |
| `ACTIVITY` | Broadcast: what an agent is doing inside its turn (tools, plan). |
| `TRANSCRIPT_MATCHES` | Answer to `SEARCH_TRANSCRIPT`. |
| `TRANSCRIPT_LINES` | Answer to `GET_TRANSCRIPT_LINES`. |
| `PLAN_REVIEW` | Answer to `GET_PLAN_REVIEW`. |
| `PLUGINS` | Answer to `LIST_PLUGINS`. |
| `PLUGIN_EVENT` | Broadcast: a plugin was installed, removed, or changed status. |
| `ACP_TRANSCRIPT` | Answer to `GET_ACP_TRANSCRIPT` (`reset`), and broadcast as an ACP session's transcript changes. Every message also carries the latest prompt's typed result: `prompt_id` (that prompt's user item), `result_status` (`submitted`, `none` once the turn ended without one, or absent while it runs) and `result` (the canonical `{status, summary, data}` envelope the daemon validated and stored: keys in that order, `data` dropped when `status` is `error`). It also carries `stop_reason` (how the latest prompt ended: `end_turn`, `cancelled`, `max_tokens`, `max_turn_requests`, `refusal`, or `error` if the adapter call failed; absent while it runs) and `usage` (the adapter's latest `usage_update` for that prompt). A new prompt clears both. |
| `SUBMIT_RESULT_OK` | Answer to `SUBMIT_RESULT`: the result is recorded. |
| `ADD_PIN_OK` | Answer to `ADD_PIN`: the new pin's `id`. Never sent to a plugin, which is refused. |
| `PINS` | Answer to `GET_PINS`: one page of a session's pin headers (`id`, `title`, `created_at`, `body_len`), newest first, at most 200 per page; `done` on the last. |
| `PIN_BODY` | Answer to `GET_PIN_BODY`: one pin's markdown `body`. |
| `PINS_CHANGED` | Broadcast: a session's pins changed — one `added`, some `removed_ids`, or `cleared`. The session's `pin_count` follows on `SESSION_EVENT`. |
| `SENT` | Answer to `SEND_TO_SESSION`: how the note was delivered (`typed`, `queued` or `acp`). Never sent to a plugin, which is refused. |

### What a plugin cannot do

Hive refuses these on a plugin's own socket with `mode_not_allowed`.
Each one is a decision that belongs to you, or a way to act as you
inside a session. The same requests still work from the app.

- **Type into a session.** `DATA` and `RESIZE` on an `attach` or
  `create` connection, `SEND_TO_SESSION`, and `RESOLVE_PROMPT` with
  `"paste": true`. A plugin's attach is read-only.
- **Prompt an agent it did not start**: `PROMPT_ACP` reaches only the
  ACP sessions the plugin created itself.
- **Answer an agent's permission request**: `ANSWER_PERMISSION`.
- **Decide a plan review**: `RESOLVE_PLAN_REVIEW`.
- **Answer a worktree-setup question**: `RESOLVE_WORKTREE_CHOICE`.
- **Manage plugins**: `INSTALL_PLUGIN`, `SET_PLUGIN_ENABLED`,
  `REMOVE_PLUGIN`, and `SET_PLUGIN_CONFIG` for any plugin but itself.
  `LIST_PLUGINS` stays available.
- **Stop Hive**: `SHUTDOWN`.
- **Remove an agent's pins**: `UNPIN` and `UNPIN_ALL`. `GET_PINS` and
  `GET_PIN_BODY` stay available.
- **Steer the dictation box**: `SET_FOCUSED_SESSION` and
  `SET_DICTATION`.
- **Act as a session**: `WAIT_SESSION`, `SUBMIT_RESULT` and `ADD_PIN` are served
  to a session's own connection only, and the `event`, `session` and
  `plan_review` modes are not served on a plugin socket.

A plugin can still notice that one of these is needed and tell you,
with a notification of its own or a `PLUGIN_MESSAGE` to its app
surface. There is no way yet to grant a plugin any of them.

### Correlating replies

Any control request may carry an integer `req_id` of your choosing. The
daemon then echoes it on every `ERROR` it raises for that request.
Only these verbs also answer success with a frame carrying the id:

- `CREATE_SESSION`: `ACK` with `session_id`.
- `KILL_SESSION`, `RESTART_SESSION`, `ANSWER_PERMISSION`: `ACK` with `session_id`.
- `PROMPT_ACP`: `ACK` with `session_id`, `prompt_id`, `epoch`.
- `CANCEL_ACP`: `ACK` with `session_id`, `was_busy`.
- `SEARCH_TRANSCRIPT`, `GET_TRANSCRIPT_LINES`: their own reply, `TRANSCRIPT_MATCHES` / `TRANSCRIPT_LINES`.
- `LIST_ACP_AGENTS`: `ACP_AGENTS`.
- `PREPARE_WORKTREE`: `PREPARED_WORKTREE`.
- `COMMIT_WORKTREE`: `ACK` with `committed`, `head`.

`PLUGIN_MESSAGE` takes no `req_id`; correlate through a nonce in its `data`.

Every other verb (`LIST_SESSIONS`, `UPDATE_SESSION`, the worktree and
project verbs, …) still answers success the way the table above says,
with no id: its failures echo the `req_id`, but a success cannot be
matched to it. A request with no `req_id` behaves exactly as before.

- `CREATE_SESSION`'s `ACK` comes as soon as the session exists, before
  its worktree is set up and its adapter starts: watch `SESSION_EVENT`
  (the `phase`) for readiness. If that later fails, you get an `ERROR`
  carrying the `req_id` and the `session_id`, including when the user
  closed the session mid-create. That `ERROR` arrives *after* the `ACK`
  settled `request()`, so it only reaches you as an `ERROR` event: listen
  for `ERROR` and filter on `session_id`.
- `PROMPT_ACP`'s `ACK` carries the transcript item id of the turn
  (`prompt_id`) and the transcript `epoch` it is in. The transcript's
  `result` belongs to that turn when its `prompt_id` matches. Item ids
  and epochs restart with the daemon; compare `WELCOME.boot_id`.

### Workflow runs and typed results

`workflow_run_id` (`[a-z0-9][a-z0-9-]{0,62}`) on `CREATE_SESSION`, on a
create-mode `HELLO` and on `PROMPT_ACP` tags the work with a run. The
daemon records `plugin:<id>/workflow:<run>` as the session's
`spawned_by` and the turn's origin, which the Hive app shows as "From
workflow `<run>` (plugin `<id>`)". It is a label so the user sees which
plugin and run sent a turn, not a defence: a plugin runs with your full
access (see **Trust**). A bad id is `invalid_workflow_run_id`, and a run
id from anything but a plugin is `mode_not_allowed`. The orchestrator
grant is never given to a plugin's session.

`result_schema` on an ACP `CREATE_SESSION` types the session's
`submit_result`: a JSON schema for `data`, limited to `string` (with an
optional `enum`), `number`, `boolean`, `array` (with `items`) and
`object` (every property listed in `required`, `additionalProperties:
false`), an object at the top, nested at most 8 deep, in at most 8 KiB.
Anything else is `invalid_result_schema`, and on a terminal session
`not_acp_session`; nothing is created either way. The agent sees the
schema in the tool; the daemon checks the result when it is submitted,
and a result that does not match is refused with the failing path
(`data.findings[2].severity: "urgent" is not one of high|low`) so the
agent can call `submit_result` again. `status: "error"` carries no data:
it is not checked and any `data` is dropped. The envelope's keys are matched
exactly (a stray `Status` or `DATA` is refused, as is any key but `status`,
`summary`, `data`), and, in a session with a `result_schema`, a `number` outside float64 range is refused. (A session without a schema has no data check at all; its `data` is stored as sent.) `summary` must be a string when present, never `null`.

`CANCEL_ACP` without the `prompt_id` and `epoch` of the turn it is for is a race: the cancel stops whichever turn is running when it is handled, so one issued just as that turn ends can cancel the *next* prompt. Pass both from the `PROMPT_ACP` ACK. The `{status, summary, data}` envelope is unchanged,
and the daemon refuses any `status` other than exactly `ok` or `error`.

### Plugin messages

`PLUGIN_MESSAGE` `{plugin_id, topic, data}` is a side channel between a
plugin and the Hive app, in both directions. `topic` matches
`[a-z][a-z0-9._-]{0,63}`; `data` is any JSON; the whole frame is at most
64 KiB. There is no `req_id` and no reply.

- **Plugin to app.** Whatever `plugin_id` you send, the daemon replaces
  it with yours, then relays the frame to every client that shows UI (the
  Hive app, the browser bridge). It reaches no other plugin, no menu-bar
  client and no session. In the app it arrives as the `plugin:message`
  event. The SDK sends it with `hive.postMessage(topic, data)`.
- **App to plugin.** `plugin_id` names the target; the frame goes to that
  plugin's live control connections, and `plugin_not_running` comes back
  when it has none. It arrives as a `'PLUGIN_MESSAGE'` event on the SDK
  connection.
- **Slow readers.** A client that stops reading is disconnected, like
  any other fan-out (see `docs/design-docs/slow-client-policy.md`), and
  reconnects. Make state recoverable: have the app ask you for it on
  connect (a topic of your own) rather than relying on every message
  arriving.

It adds no privilege. Anything the app can ask of a plugin the user can
already do, and a plugin already runs with the user's full access. The
stamped `plugin_id` is an integrity label, not a boundary: it keeps one
plugin from speaking as another through its own socket, but a plugin can
find the main socket from `HIVE_SOCKET` and connect as any client, as it
could always do (see **Trust**). So never treat a `PLUGIN_MESSAGE` from
the app as the user's approval of anything.

### Workflow worktrees

`PREPARE_WORKTREE` `{req_id, project_id, workflow_run_id, branch, base,
merge?}` makes a git worktree for a workflow run. A plugin never runs
`git worktree` or `git commit` on a project itself: it asks the daemon.

- **`branch`** must be `hive/wf/<workflow_run_id>/<name>`, ASCII
  `[A-Za-z0-9._/-]`, a valid ref name, and not start with `-`; otherwise
  `invalid_workflow_branch`. Compose `<name>` from a workflow node key
  with the SDK's `encodeWorkflowKey(key)` (`fix[2]/work` becomes
  `fix_2/work`): it is injective, and the daemon does not encode.
  Namespaces are by run id, not plugin; ids are random, so a collision
  between plugins is accepted.
- **`base`** is any commit-ish (a branch, tag or SHA). The daemon
  resolves it to a SHA with `rev-parse --verify` and hands git *that
  SHA*, never the name, so a ref that moves later changes nothing. One
  that does not resolve, or that looks like an option, is `invalid_base`.
  The reply's `base_sha` is the SHA used.
- **A new branch is created strictly**; an existing one is never
  clobbered. If the run branch **already exists**, it is *re-attached*:
  the worktree that has it checked out, or a new worktree on it, comes
  back with `reattached: true`, `base` is ignored and `base_sha` is
  absent. That is how a plugin recovers after a crash, or after Hive
  removed a pristine worktree at boot. Only `hive/wf/<run>/` branches are
  ever re-attached.
- **Agent config** (untracked `.claude/` and similar) is **not** linked into
  a prepared worktree; it is a plain checkout of the branch. Linking is
  planned for session adoption.
- **`path`** is chosen by the daemon under the project's `.worktrees/`; a
  taken directory gets a `-2`, `-3` suffix, never the branch. Use the
  `path` and `branch` of the reply as given.
- **`merge`** lists run branches (same `hive/wf/<run>/` rule) merged
  into the worktree in order with `--no-ff`, as the user. On the first
  conflict the merge is aborted, the worktree is kept at `base` plus the
  merges that succeeded (`merged`), and the reply carries `conflict:
  {branch, files}`, so the user can resolve it by hand. Merging what is
  already merged does nothing, so repeating `merge` on a re-attached
  branch is safe. At most 64 branches. A worktree with uncommitted
  changes is not merged into (`worktree_dirty`), because aborting a
  conflicting merge could not give those changes back. A repo with no
  `user.name`/`user.email` fails with `git_identity_missing`: there is no
  fallback identity.

`COMMIT_WORKTREE` `{req_id, project_id, workflow_run_id, branch,
message}` stages everything in the worktree that has `branch` checked
out (`git add -A`) and commits it as the user, without hooks.
`ACK {committed, head}`; a clean tree is a no-op with `committed`
absent, so it is safe to repeat. Anything outside `hive/wf/<run>/`
is `invalid_workflow_branch`, and a branch with no worktree
`worktree_not_found`.

Both refuse with `git_unsupported` on git 2.54 (the one release whose
config-defined hooks cannot be turned off here). Every git command in both runs with the repo's hooks
(directory and config-defined, including `pre-auto-gc`), `fsmonitor` and auto-gc/maintenance turned off, and without signing, so a hook cannot run code on your behalf.
Merge drivers and filters from the repo's own configuration still apply:
that is the user's repo.

The two things to watch most plugins need are `SESSION_EVENT`'s `state`
(`working`, `waiting_input`, `waiting_permission`, `exited`, `error`,
or empty for idle) and `needs_attention` (the terminal rang its bell).

## Limits

A plugin is automation, and two things follow from that. Both are
guard rails against a *buggy* plugin — a runaway loop, a stuck reader —
not a security boundary: a plugin runs as you, so a hostile one could
simply connect to Hive's main socket as the app does. See **Trust**.

- **It never counts as someone who can answer a question.** When a
  worktree fails to set up or an agent asks for its plan to be
  reviewed, Hive only waits if a person could see the question. A
  connected plugin does not count, whatever it calls itself. For a plan
  review, only an app window running the bundled plan-review plugin's
  UI counts: the app announces that with `SET_CLIENT_UI`, which Hive
  ignores from a plugin.
- **It has a rate budget.** Cheap reads cost 1, changes that are
  broadcast to every client cost 10, and anything that starts or
  destroys something (creating, restarting or killing a session,
  worktree changes, installing a plugin) costs 100, against 1000 per
  second with a burst of 2000. Past it, Hive stops reading the plugin's
  requests until the budget refills — nothing is dropped, requests just
  slow down. Requests that are broadcast also wait, for up to two
  seconds, while any connected app window is behind on the updates
  already sent to it, so a plugin cannot flood a window off its
  connection. Plugins take turns to broadcast, so a plugin whose own
  requests are slow to finish can briefly delay other plugins'
  broadcasts; it never delays the app's windows or your sessions.

A connection that stops reading what Hive sends it is disconnected,
the same as any client.

## The SDK

[`plugins/sdk/hive-plugin.mjs`](../plugins/sdk/hive-plugin.mjs) is a
single dependency-free file for a supported Node.js LTS (22 or newer). **Copy it into your plugin**
next to your entry point — it is deliberately not a package, so an
install from a git URL needs no build or `npm install`.

```js
import { connect } from './hive-plugin.mjs';

const hive = await connect(); // HIVE_SOCKET, HELLO, WELCOME

hive.on('SESSION_EVENT', (ev) => {
  if (ev.session.state === 'waiting_input') {
    console.log(`${ev.session.name} is waiting`);
  }
});

hive.send('ADD_IDEA', { project_id: '…', text: 'from a plugin' });

const term = await hive.attach(sessionId); // watch a session (read-only)
term.on('data', (buf) => process.stdout.write(buf));
```

`connect()` emits every frame by name with its decoded payload, and
`send(name, payload)` sends any request in the table above.
`request(name, payload, { timeoutMs })` sends it with a fresh `req_id`
and returns a promise of the reply (`ACK`, `ACP_AGENTS`,
`PREPARED_WORKTREE`, `TRANSCRIPT_MATCHES` or `TRANSCRIPT_LINES` payload).
`request()` accepts only the
verbs in the **Correlating replies** list (`REQUEST_VERBS` in the SDK);
any other rejects at once with `.hive.code` `unsupported_request`,
because a success could never be matched. It rejects with an
`Error` whose `.hive` is the daemon's `ERROR` payload, on timeout (30 s
by default) and when the connection closes. `request()` numbers its requests
from 2^30, so a small `req_id` you pick yourself on `send()` never collides
with one. Only those reply frames
settle it — a broadcast never does, whatever its payload holds. Under Hive
it exits the process when the connection closes, as required above.

`postMessage(topic, data)` sends a `PLUGIN_MESSAGE` to the app.
`encodeWorkflowKey(key)` turns a workflow node key into a branch-name
segment and throws on a key outside the grammar (see **Workflow
worktrees**). Typed shapes for the main payloads are in the file's JSDoc.

## App surfaces

A plugin with a `ui` entry adds to the Hive app. Its module is loaded
into the app when the plugin is enabled and unloaded when it is
disabled or removed; a reinstall loads the new copy. The module's
default export is an `activate` function. Hive calls it once, with a
`hive` object, and it returns what the plugin contributes:

```js
export default function activate(hive) {
  const h = hive.React.createElement;
  return {
    commands: [{ id: 'hello', title: 'Say hello', keys: { key: 'L', shift: true }, run: () => {} }],
    badge: (session) => (session.name === 'main' ? { text: 'Main' } : null),
    sessionView: {
      modal: { title: 'Hello', component: ({ session, close }) => h('p', null, `Hi ${session.name}`) },
      panel: { title: 'Hello', component: ({ session }) => h('p', null, session.name) },
      banner: (session) => null,
    },
    settings: () => h('p', null, 'Nothing to set'),
    deactivate() {},
  };
}
```

Every field is optional. `activate` may be `async`.

### The `hive` object

| Member | What it is |
|--------|------------|
| `apiVersion` | `"0.2"`. |
| `pluginId` | Your plugin's id. |
| `React` | The app's React (19). Build components with it — `hive.React.createElement`, hooks — and never bundle your own copy: two Reacts on one page break hooks. |
| `components` | App components you may render: `Button` (`{ label, kind?: 'primary', onClick, id? }`), `Kbd` (a key hint), `Markdown` (`{ source }`: renders markdown safely — no raw HTML). |
| `useSessions()` / `getSessions()` | Every session, as the app sees it (the wire `SessionInfo`). The `use` form is a hook that re-renders on change. |
| `subscribeSessions(callback)` | Calls `callback(sessions)` on every change to the session list, for code outside a component. Returns an unsubscribe function; it also ends when the plugin unloads. |
| `useActiveSessionId()` / `getActiveSessionId()` | The focused session's id, or `null`. |
| `on(event, callback)` | Subscribes to an app event and returns an unsubscribe function. Events are the app's own names for daemon broadcasts — `session:event`, `project:event`, `idea:event`, `plugin:event` and the rest — with the payload already parsed. Subscriptions end when the plugin unloads. |
| `actions.switchTo(sessionId)` | Focuses a session. |
| `actions.getPlanReview(sessionId, reviewId)` | Asks for the plan text of a session's pending plan review (its `pending_plan_review.review_id`). The answer arrives as a `planreview:plan` event, or a `control:error` event with code `plan_review_stale` when that review is already over. |
| `actions.resolvePlanReview({ session_id, review_id, decision, comments?, feedback? })` | Answers a pending plan review: `decision` is `approve` or `deny`, `comments` is `[{ quote, text }]`. Resolves once sent. The daemon parks a review only while some window runs the bundled plan-review plugin's UI; see **Limits**. |
| `actions.externalPlanReviewers()` | Resolves to the other tools set up to review Claude's plans: `[{ kind: 'settings' \| 'plugin', id, active }]`. |
| `settings.get()` / `settings.use()` / `settings.set(object)` | Your plugin's settings, a JSON object of up to 64 KiB. `set` replaces the whole object; it is shown at once and saved in the background. See below. |
| `openSessionView(sessionId, props?)` | Opens your modal for a session. Resolves `'closed'` when your component calls `close()`, or `'dismissed'` when the user pressed Escape, the view was replaced, or the plugin unloaded. |
| `closeSessionView()` | Closes your modal if it is open. |
| `togglePanel()` | Opens or closes your panel beside the terminal. It shares the activity inspector's column: opening one closes the other. |

For anything else — creating sessions, sending input, filing ideas —
give your plugin a `main` process too and use the wire protocol.

### What a plugin contributes

- **`sessionView.modal`** — `{ title, component, hints? }`. A dialog for
  one session, opened with `openSessionView`. `title` is a string, or
  `(session, props) => string` for one that names the session.
  `component` gets
  `{ session, props, close }`. Hive draws the dialog frame, the title
  and the Escape handling; `hints` lists key hints shown in its footer
  (default `[esc] close`). Put your own buttons in the body.
- **`sessionView.panel`** — `{ title, component }`. A panel beside the
  terminal for the focused session, toggled with `togglePanel`.
  `component` gets `{ session }`.
- **`sessionView.banner`** — `(session) => { text, action? } | null`.
  A one-line bar above the status bar while that session is focused;
  `action` is `{ label, run }`. One plugin banner shows at a time.
- **`commands`** — `[{ id, title, keys?, run }]`. Listed in the command
  palette. `keys` is `{ key, shift? }`: the platform modifier (⌘ on
  macOS, Ctrl elsewhere), optionally Shift, and one letter or digit.
  Hive shows the chord in the palette and in the ⌘/ shortcuts overlay.
  **Hive's own shortcuts always win:** a chord Hive already uses is
  refused (the command stays, without a key), and if two plugins want
  the same chord the plugin whose id sorts first keeps it.
- **`badge`** — `(session) => { text, title?, tone? } | null`. A short
  marker on the session's sidebar row. `tone` is `'neutral'`, `'info'`
  or `'warn'`. Keep `text` to a word; it is cut at 12 characters.
- **`settings`** — a component rendered under your plugin's row in
  **Settings → Plugins**. Enter inside it is yours: Settings does not
  treat it as save-and-close.
- **`deactivate()`** — called when the plugin unloads. Clear timers
  here.

`badge` and `banner` are recomputed when sessions or your settings
change. Keep them cheap: they run while the sidebar renders.

### Settings

A plugin's settings live in `ui-config.json` in its data directory, so
they survive removing and reinstalling the plugin. They are sent to
every app window, which is how two windows stay in step: a change in
one reaches the other. Only UI plugins have them — Hive never reads,
sends or overwrites a plugin's own `config.json`, which is where
background plugins keep things like tokens. `settings.set` shows the
new value at once; if Hive cannot save it, the value goes back to the
saved one. Writes are coalesced: calling `set` in a loop saves the
latest value, not every one.

### Styling

Your stylesheet is loaded into the app page, so it is global. Prefix
every class with your plugin id (`.session-notes-…`) and use Hive's
theme tokens — `var(--fg)`, `var(--fg-muted)`, `var(--surface)`,
`var(--surface-raised)`, `var(--border)`, `var(--space-1)` to
`var(--space-6)`, `var(--text-xs)` to `var(--text-lg)`,
`var(--radius-sm)`, `var(--state-info)`, `var(--state-attention)`,
`var(--state-error)` — so your plugin follows the theme the user
picked. Do not hard-code colours or pixel font sizes.

### When a plugin breaks

The app contains a plugin that misbehaves. If its module does not load
within 10 seconds, `activate` does not finish within 5, a component it
rendered throws or stays suspended for 5 seconds, or one of its
callbacks throws, Hive unloads it from the app and shows **Stopped in
the app** with the reason in its row in **Settings → Plugins**, next to
a **Disable** button. The rest of the app carries on. It stays stopped
until it is disabled and enabled again, or reinstalled. Your module
runs on the app's main thread, so a synchronous endless loop freezes
the app like any other page script would — don't block.

### Testing an app plugin

Install it by directory into an isolated Hive (`scripts/dev-iso.sh`)
and open the app against it. Hive serves your files from the installed
copy, so edit the original, then reinstall to pick the change up.

## Testing a plugin

Run it against an isolated Hive, never your real one:
`scripts/dev-iso.sh` starts a throwaway daemon with its own socket and
state directory. Install your plugin there by directory, enable it, and
watch `plugin.log` in its data directory.

## API versions

This page is the single source of truth for the plugin API: the
manifest, the environment, the wire protocol as a plugin sees it, the
SDK and the `hive` object. When the API changes, this page changes in
the same pull request, and so does this section.

**How the version moves.** Until 1.0, a manifest's `api_version` must
equal the version Hive implements exactly, so changing the version refuses every
installed plugin until its author updates it. The version therefore
changes only when a plugin written for the previous one could break:
a frame, field, `hive` member or manifest field removed or renamed, or
one whose meaning changed. Additions — a new frame, a new field, a new
`hive` member — leave it alone before 1.0, so check for what you use rather than
assuming a version implies it. From 1.0 on, an addition raises the
minor version and a break raises the major one, and Hive loads any
plugin whose major version matches.

Each entry names the Hive release that first shipped it.

### 0.2

Hive: 2.10.0.

- **App plugins.** A manifest may declare `ui` (`entry`, optional
  `style`) instead of, or as well as, `main`. The app loads the module
  and calls its default export with the `hive` object — see
  [App surfaces](#app-surfaces).
- New requests: `SET_PLUGIN_CONFIG` (a UI plugin's settings) and
  `SET_CLIENT_UI` (the app's own; ignored from a plugin).
- `PluginInfo` gains `ui`, `config` and `builtin`; `source` may be
  `builtin` (see [Bundled plugins](#bundled-plugins)).
- The `hive` object's `subscribeSessions`, `actions.getPlanReview`,
  `actions.resolvePlanReview` and `actions.externalPlanReviewers`
  arrived within 0.2, after its first surfaces.
- **Breaking:** a manifest must say `"api_version": "0.2"`. A `0.1`
  plugin is shown as `refused` until it does. Nothing else a `0.1`
  plugin could use changed.
- Within 0.2, after 2.10.0: a plugin socket refuses typing into a
  session over `attach`/`create` (`DATA`, `RESIZE`),
  `ANSWER_PERMISSION`, `RESOLVE_PLAN_REVIEW`, `RESOLVE_WORKTREE_CHOICE`,
  `SHUTDOWN`, `INSTALL_PLUGIN`, `SET_PLUGIN_ENABLED`, `REMOVE_PLUGIN`,
  `RESOLVE_PROMPT` with `"paste": true`, `CREATE_PROJECT`/`UPDATE_PROJECT` with `run_worktree_hooks: true`, `SET_PLUGIN_CONFIG` for another
  plugin, and `PROMPT_ACP` into a session it did not create, all with
  `mode_not_allowed`. See
  [What a plugin cannot do](#what-a-plugin-cannot-do).

### 0.1

Never in a Hive release; it existed only between pull requests.

- Background plugins: `main.command`, the plugin socket and
  environment, every control request and event, and the Node SDK.
