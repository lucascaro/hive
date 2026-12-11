# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
The menu bar can now be stopped, restarted and kept from starting at login without touching your sessions: new "Quit Menu Bar" and "Restart Menu Bar" items leave the daemon and every running agent alone, and a "Start at Login" checkmark flips the same login item as Settings. "Quit Hive" still stops everything, after confirming.
Dictate into a session from any app on macOS: ⌃⌥Space opens a small box from the menu bar that any dictation tool (macOS Dictation, Handy) or the keyboard can fill. It names the session the text will go to (the one a Hive window last showed you; ↑/↓ picks another), and nothing is sent until you press Enter. Rebind or remove the hotkey under Settings › Shortcuts. Hive asks for no microphone or Accessibility permission.
One key to dictate with Handy on macOS: with Handy installed, turn on "Start Handy recording when the dictation box opens" under Settings › Menu bar, and ⌃⌥Space opens the dictation box with Handy already listening. Stop Handy with its own key to read the text before sending, or press Enter while it records to stop it and send the transcription as soon as it arrives. Esc, or anything else that closes the box, cancels Handy. Off by default. Installing this update restarts Hive's daemon, which ends running sessions.
Dictate into a session on Windows: while a Hive window is open, Ctrl+Shift+Space anywhere opens the same confirm-before-send dictation box as on macOS. Enter sends, Shift+Enter starts a new line, Up/Down picks the target session and Esc discards. With Handy installed, Settings › Dictation offers the same "Start Handy recording when the dictation box opens" switch. Installing this update restarts Hive's daemon, which ends running sessions.
The Worktrees panel (⌘E) now shows how old each worktree is: when its last commit was made, and for one with uncommitted changes, when those files were last edited. Branches with no worktree show their last commit too, and both lists put the most recently touched first within each group, so abandoned work sinks to the bottom. Hover an age for the exact time. Ages across the app (the idea inbox, archived sessions) now switch to weeks, months and years instead of counting days.
A plain-text `file://` URL in a session — say, a local HTML report an agent just wrote — is now a link: ⌘-click (Ctrl-click on Windows and Linux) opens it in its default app, ⇧⌘-click in your editor. It follows the same rules as a file path: underlined only when the file exists, and anything the OS would run is revealed in the file manager instead of opened.
Archived sessions now have a home in the sidebar: an **Archived** section at the bottom lists them newest first, with the project, agent and when each was archived, and a **Restore** button that brings a session back. It starts closed and remembers whether you left it open; toggle it with ⇧⌘A (Ctrl+Alt+Shift+A on Windows and Linux) or from the command palette.
Pinned responses: Claude and Pi sessions (except ACP Pi) can pin an important answer — a decision, a root cause, a recipe — with a title, and Hive keeps it in a Pinned section of the inspector (⌘J), newest first, collapsible so the activity view stays usable. Copy a pin, unpin it, or unpin all after a confirm; the sidebar row shows each session's pin count, activity-grid tiles list the titles, and pins survive restarts, reopen and unarchive. Agents pin on their own initiative by default; turn it off under Settings → Agents.

### Changed
Go to session (⌘P) now lists sessions that are waiting on you — for input, a permission, or after a failure — right after the session you just left, and a waiting session wins a tie while you type. The highlight also stays on the session you picked if the list reorders while the finder is open.
Claude and Pi now actually pin answers worth keeping — a root cause, a command recipe, a decision, a summary of findings — without being asked. The earlier, softer instruction was being ignored; trivial replies are still not pinned.
The sidebar now follows the active session. However you switch (⌘B, ⌘↑/⌘↓, the session finder, going back, clicking a grid tile, or a session that just started), its row scrolls into view, and a collapsed project or worktree group shows that one row without expanding. Clicking a row that is already visible never moves the list.
Granting "May direct other sessions" now notes that the grant limits only agents that use Hive's messaging, since any agent with a shell can reach Hive directly; SECURITY.md gains a Trust model section explaining what that means and how to run untrusted agents safely.
Workflow engine (not yet enabled): when a run finishes, fails or is cancelled, its agent sessions are archived (restorable from the archive), except any you have taken over, and the clean worktrees no session uses are removed, keeping every branch; worktrees with uncommitted work, the failing step's and a conflicted merge are kept. A run that ends while the engine has lost its connection to Hive stops its agents' running turns once it reconnects.
Workflow engine (not yet enabled): Hive now ships three workflows, "Plan, implement, verify", "Implement and review" and "Split, fan out, verify". The Workflows window lists them and starts one with an agent chosen for each role. Roles that edit files run at the permission level you set for that agent in Settings. The check command is typed in the start form and shown word by word, exactly as it will run and without a shell. Workflows with a check step are refused on Windows for now.

### Fixed
Closing a session no longer deletes a worktree holding uncommitted work when Hive cannot reach the project's git repository (project folder moved or deleted, project removed, git unavailable, a transient git failure): the worktree is kept on disk instead. A close that cannot check the worktree for changes now asks for confirmation instead of assuming it is clean.
Hive's background worktree checks no longer make your own commit, add or worktree commands fail with "index.lock exists".
A session you start while Hive is still restoring your sessions after a launch is no longer touched by that restore: it could be restarted after it had exited, or started a second time on top of itself, losing its state.
Confirmation dialogs (Unpin all, Delete idea, worktree and branch deletes, archived-session deletes) now confirm on Enter, as their `[enter]` hint said. Before, Cancel held focus, so Enter cancelled. Each hint now names the action its key performs, and follows focus when you Tab to another button. Follow-up questions that appear after a refusal and would destroy work (closing a session with uncommitted changes, removing a dirty worktree, deleting a project's ideas) still default to Cancel, and holding Enter never answers a dialog.
Confirmation dialogs now show their keys — `[enter]` to choose and `[esc]` to cancel — as every overlay should.
The session daemon now writes crash traces to `hived-crash.log` in its state folder, survives a panic while serving one client, and survives a terminal-emulator panic caused by malformed agent output instead of ending every running session.
Internal: removed a data race in the daemon test suite that made CI fail intermittently; no change in behaviour.
Restarting the daemon can no longer leave the new daemon without its events socket: the exiting daemon now removes its own events socket before the new one can start, so agents in the new daemon keep reporting status.
The new-session launcher no longer runs off the bottom of the window for a project near the bottom of the sidebar: it opens above the project header when it does not fit below, and scrolls when the window is too short for either.
The menu bar now restarts when Hive starts from a newer build, so it no longer keeps showing the old version until you log out.
Session and project state now survives a power loss or crash: files are fsynced, a corrupt state file is set aside as `.corrupt-<time>` and logged instead of silently dropping the session or project, a session waiting on the worktree choice stays parked after a damaged index, and a failed create no longer reappears after restart.
Reopening or unarchiving a session while its close is still finishing is now refused with "still closing; try again" instead of silently losing the reopened session's files and pins.
Restarting a session is now predictable. `hived wait --state exited` reliably sees a restart's exit, including for ACP sessions, instead of hanging or passing depending on timing. An opening prompt you had not placed yet stays offered for the restarted agent rather than sometimes vanishing, and a Codex or Copilot session restarted before Hive learned its conversation id picks the id up from the new process, so later restarts resume the right conversation.
The daemon, GUI and menu-bar logs (`hived.log`, `hivegui.log`, `hivebar.log`) now rotate while the app is running, not only at launch, so a daemon that stays up for weeks no longer grows its log without limit.
The New/Edit project dialog now shows its `[enter]` and `[esc]` hints, the grid tile attention pulse honours reduced motion and matches the sidebar rhythm, and hovering a terminal link shows where it really goes. A link whose text looks like a URL for a different site now asks before opening.
What's New no longer lists signed builds as a future feature. macOS releases have been signed and notarized since 2.7.0. Signed Windows updates are listed as planned instead.
Windows: pasting with Ctrl+Shift+V while the clipboard holds an image and no text no longer fails with "paste failed: The operation completed successfully." In Claude Code and Codex sessions Hive now sends the agent its image-paste key (Alt+V), so the agent attaches the image itself; other sessions show "Clipboard holds an image, not text" instead.
Closing or starting a session no longer freezes at "Removing worktree" when a git fetch hangs on a bad network: a timed-out git now takes its ssh/credential helpers down with it, and a closed worktree is moved aside and deleted in the background, so a huge folder no longer holds up other closes and creates. A cancelled half-created session now cleans up its worktree entry and branch instead of leaking them. Slow git steps are logged in `hived.log`.

### Security
Updated dependencies to pick up upstream security fixes: `golang.org/x/net`, `x/crypto`, `x/sys` and `x/text` in the shipped binaries, plus echo (Wails dev server only) and vite, vitest and ws (build and test tooling only).
Folder trust is now an explicit choice per project. A new project starts untrusted, so agents skip a repository's own hooks and MCP servers until you tick "Trust this folder's agent config" in the project settings; existing projects keep their trust, except one rooted at your home folder or a filesystem root. A worktree whose agent config (`.claude/` in any folder, `.mcp.json`, `.codex/`, `.pi/`, `.gemini/`, `.agents/`, `.claude-plugin/`) differs from the project's default branch is not trusted even in a trusted project, and a worktree that lost its trust this way is marked on its row until you decide. Codex and Pi, whose adapters can load a folder's config regardless, ask before starting in an untrusted folder, and the first agent session in an untrusted project says once what it is skipping.
Hive's own git commands no longer run code that a repository's config names. Listing, inspecting, status checks, patch capture, fetch and worktree creation now turn off hooks, fsmonitor, external diff and textconv, so an agent in a sandbox cannot use them to run commands outside it. As a result, `post-checkout` hooks (husky, npm install) no longer run in worktrees that Hive creates unless you tick "Run this repo's git hooks when creating worktrees" in the project's settings. That option is off by default, and the hooks it enables run outside any agent sandbox. Plugin installs from git now ignore your global git config and skip hooks, LFS and submodules. They also drop symlinks and `.git`, as local installs already did, so a private HTTPS plugin repository that relies on a credential helper in your global config must be installed over SSH. A plugin's UI files are served only while the plugin is enabled, and never through a symlink that leads outside its directory.
Built with Go 1.27.5 and `golang.org/x/net` v0.64.0, which fix two HTTP/2 vulnerabilities (GO-2026-7051, GO-2026-7052) in the Go standard library and `x/net` that Hive's binaries link against.
Update the WebSocket library (gorilla/websocket) past GO-2026-6278, which generated WebSocket mask keys from a weak random source.
Hive's sockets and settings files are now private to your user account, and the dictation HUD marks shell sessions.
Plugins can no longer type into sessions, answer agents' permission prompts, approve plans, answer worktree-setup questions, stop Hive, or install, enable, remove or reconfigure other plugins, and they can only prompt agents they started themselves.
A program running inside one Hive session can no longer act as, or report state for, a different session: each session now proves its identity to the daemon with a secret only its own processes receive.
Workflow engine (not yet enabled): agent nodes can use your own permission ceiling for the agent you choose; secrets in more formats (`KEY=value` assignments, Stripe and Google API keys, JWTs) are redacted from what the engine shows; check processes are tracked correctly across time zone changes and reboots, and stopped when a run can no longer resume.

## [2.10.0] — 2026-11-12

### Added
Message a session. ⇧⌘M hands the active session a note — typed into its terminal when it is quiet, or queued for when it next settles if it is working (an ACP session takes it as a turn, and refuses it while busy). A Claude Code session receives it through Claude's own inbox, and a Pi session through Hive's Pi extension, when one is available, working or not, without anything being typed; otherwise it is typed or queued as above. ⌥⌘B, or the bell on a session's row, notifies you once when the session stops working. `hived msg <session> <text…>` does the same from a shell.
A session can now be allowed to message its siblings: tick "May direct other sessions" in the launcher (or toggle it later from the command palette) and that session's agent can run `hived msg <session> <text>` to hand another agent session in the same project a note. The note arrives marked as coming from the sending session by name, is always queued behind whatever the target is doing, and plain shell sessions are refused. The grant is off by default, is yours alone to give, survives a restart, and takes effect or is revoked on the very next message.
A session's agent can now see and wait on its siblings. From inside any session in a project, `hived session list` prints that project's sessions (id, name, agent, state), and `hived wait <id-or-name>` blocks until the session is idle, exited or in error (or a state you choose with `--state`), then exits — failing after `--timeout` (default 10 minutes, at most 30). Run `hived wait --after-working` right after `hived msg`, since the target is still idle until its agent picks the note up. No grant is needed: it reveals nothing a process of yours could not already read.
- **A Help button in the sidebar, next to What's new.** It opens a Help panel that explains what projects, sessions, worktrees and agents are, links out to the README, docs, issue tracker and releases, and points at the keyboard-shortcuts overlay with its binding shown. Reachable from the command palette too. `⌘/` still opens the shortcuts list directly.
Settings → Agents can now tailor the new-session menu. Untick an agent to hide
it from the launcher — its running sessions keep working — and pin favourites
to put them at the top in the order you drag them into (or ⌥↑/⌥↓). Everything
you have not pinned keeps sorting by how often you launch it.
⌘-click a file path in a session to open it. Paths are underlined on
hover only when the file exists, and relative paths resolve against the
session's worktree or project directory. A file the OS would run — an
application, a script, an installer — is revealed in the file manager
rather than launched, since terminal output is not always yours.
⇧⌘-click opens the file in the editor you pick in Settings › Appearance
(VS Code, Cursor, Zed, Sublime Text, a custom command or a macOS app),
jumping to the `:line:col` in the clicked text. Ctrl replaces ⌘ on
Windows and Linux.

The Windows and Linux paths are built and unit-tested on their own CI
runners, but the code that actually hands a file to the OS there —
ShellExecute, `explorer /select,`, `xdg-open`, the file-manager reveal —
has not yet been exercised in a running app. macOS has been verified by
hand.
- **Review agent plans in Hive before they run.** Enable the Plan review plugin, which ships with Hive, under Settings → Plugins, and Claude leaving plan mode, or Pi calling the `hive_submit_plan` tool Hive gives it, waits for you. Hive shows the plan as formatted markdown. You select passages to comment on, then approve or request changes, and the agent gets each comment with the passage it is about. Esc keeps the agent waiting, and a bar brings the review back. With no Hive window open, the agent falls back to its own approval prompt.
- If plannotator or another plan reviewer is installed, it keeps reviewing Claude's plans unless you choose Hive in the Plan review plugin's settings, which disables that plugin for the Claude sessions Hive starts.
Optional Laya state detection: point Settings → Agents → Agent state detection at a Laya decision model you run locally, and sessions without agent hooks (Aider, Codex, shells, custom agents) — or hooked ones that have stopped reporting — get their state classified from the visible screen instead of guessed. Off by default; screen text only goes to the URL you set, and the API key comes from `HIVE_LAYA_API_KEY`.
Headless plugins: Hive can now run and supervise plugins — small programs in any language that watch your sessions and act on them, such as the included webhook plugin that notifies a URL when an agent is waiting on you. Plugins install from a folder or a git URL, always install disabled, and run with your full user privileges. Manage them from the new Settings → Plugins tab: installing shows exactly what the plugin will run and asks before enabling it, and enable, disable and remove take effect without restarting Hive. Plugin authors start from docs/plugins.md.
Plugins can now add to the Hive app itself: a view for a session (a dialog, a panel beside the terminal, a bar above it), commands in the command palette with their own shortcuts, a badge on sidebar rows, and a section in Settings → Plugins. A plugin that breaks — throws, never finishes loading, or floods the app — is stopped on its own and shown as such in Settings with a Disable button, and the rest of the app carries on. The new example plugin, `plugins/session-notes`, pins a note to a session. Plugin API is now 0.2: plugins written for 0.1 must update their `api_version`, and until then Hive shows them as refused.
Hive now ships its first bundled plugin, **Plan review**. It is listed under Settings → Plugins on every install, disabled until you turn it on, and it can be disabled but not removed. Plan review is on while the plugin is enabled, and its reviewer choice (let another installed reviewer such as plannotator handle Claude's plans, or review them in Hive) is in the plugin's own settings rather than on the Agents tab. A plan now waits for you only when a Hive window is actually running the plugin; otherwise the agent falls back to its own terminal prompt at once.
Settings → Shortcuts can export your shortcuts to a file and import one. An import first shows a preview: you choose whether it replaces your shortcuts or adds to them, every key it skips says why (unknown command, reserved or unreadable key), and each conflict asks you to reassign the key or skip it. Nothing changes until you confirm, and confirming says so. Escape cancels an open import wherever focus is in Settings, rather than closing Settings. A `null` entry in a hand-edited keymap.json now costs only that entry instead of resetting every shortcut (an entry of the wrong type still stops the file loading, so saving can't overwrite your edit), and the Shortcuts and Editor sections say why they can't be edited when their file could not be read.
Settings → Shortcuts lets you rebind any command, including plugin commands: press a key to add it, give a command several keys or none, and reset one command or all of them. A key another command already uses is flagged on both rows and has to be reassigned or cancelled before you can save. A plugin key that clashes with a built-in one shows as a conflict instead of being dropped silently, and a command left without its key after an upgrade is flagged too. Keys macOS or the terminal reserve are refused with the reason, and keys that programs in a session also use show a warning. The terminal's own editing keys are listed but can't be changed. New keys work right away, in every window, on the native menu, and in every hint.
Plugins can now start Claude or Codex — or Pi, where the user allows it unattended tool use — as an ACP session: the agent runs over the Agent Client Protocol instead of in a terminal. A plugin can read the session's transcript, send it prompts, and answer its permission requests, and the session reports exact working, idle and waiting-for-permission states. Sessions a plugin creates record which plugin created them.
An ACP session can now be taken over in a terminal and handed back. **Take Over in Terminal** (File menu or command palette) reopens the same conversation in the agent's own CLI, and **Hand Back to ACP** returns it to the transcript view with every turn, including the ones you typed in the terminal. Hive refuses a takeover it cannot do safely — before the agent has saved the conversation, or mid-turn — and when Codex still holds the conversation open, a hand-back says so and leaves the session in its terminal.
New sessions can run as ACP instead of in a terminal: pick **ACP** in the new-session popup (Terminal stays the default) for Claude or Codex (or Pi, once you allow it unattended tool use in Settings → Agents), and the tile shows the conversation as a transcript (agent messages, plan steps and tool calls) with a prompt box. When the agent asks to use a tool, the request appears in the transcript and you allow or deny it in place. Agents that can't run as ACP on your machine are shown disabled with the reason, and adapters Hive hasn't tested yet are marked experimental.
ACP sessions now run in a permission mode you choose per agent in **Settings → Agents** — Claude starts in Manual and Codex in Read-only unless you allow more — and Hive switches an agent back if it raises its own mode without you choosing it on a permission card. Pi runs as an ACP session only once you allow unattended tool use for it there, since Pi never asks before using a tool. Gemini and Copilot stay off as ACP until Hive can cap their modes. An ACP session can also return a typed result through a `submit_result` tool, which plugins read from the session's transcript; it is the only tool request Hive answers on its own.
- **Archive a session and bring it back later.** The command palette gains **Archive Session**, which stops the focused session but keeps its worktree and a record that never expires (unlike Close, whose undo lasts 20 closes or 7 days), and **Archived Sessions…**, a searchable list grouped by project that restores any archived session with its name, project, worktree and, where the agent supports it, its conversation. Archiving asks nothing, even when the worktree has uncommitted changes, because it never touches the worktree; deleting an archived session for good is a separate, confirmed action.
A plugin that keeps crashing now raises a notice when Hive gives up on it, and Settings → Plugins offers a Restart button for failed and refused plugins.
Go to session. ⌘P (Ctrl+P on Windows and Linux) opens a finder over every session in every project, including collapsed ones. Type part of a session's name, window title, git branch or project name — it matches loosely, so `fab` finds `fix-auth-bug` — and press Enter to jump there. With nothing typed, the session you were just in comes first, so ⌘P then Enter flips back. Also in the command palette as "Go to Session…".
⌘-click (Ctrl-click on Windows and Linux) sessions in the sidebar to tile just those in a grid, across projects. ⌘-click (Ctrl-click) more sessions to add or remove tiles; a plain click leaves the grid. A setting under Appearance switches this to mark-then-⌘G if you'd rather open the grid yourself.
The "Session ended" card now has a **Restart** button, so an exited session can be brought back in place without going through the session's menu. Press `r` on the card to restart, `Enter` to close, `Esc` to dismiss — each button now shows its key.
Find text in a session with ⌘F (Ctrl+Shift+F on Windows and Linux). On a regular
shell it searches the terminal's scrollback and highlights matches in place. On a
full-screen agent like Claude or Pi — where the terminal keeps no scrollback and
holds a single screenful — it searches that session's transcript on disk instead,
so it finds output that scrolled away long ago. Hive picks the right source on its
own; sessions with no readable history say so plainly. Search runs from the bottom
up — the first match is the most recent, and Enter steps back through older ones —
and results update live while the box is open, without losing your place.
The transcript reads like the agent session it came from: your prompts stand out,
each tool's output sits under the tool's name with long output collapsed, and it
opens on the most recent output with older history loading as you scroll up.
The sidebar header shows how many sessions you have, as a small number next to
the Hive title. It counts every session, including minimized ones and those in
minimized projects, updates as sessions open and close, and hides when there are
none. Hover it for "N sessions".

### Changed
The activity grid now shows what each agent is working on, in words. A tile's
body is the session's task list — one line per step, the current one
highlighted and scrolled into view — instead of a row of dots whose text you
could only reach by hovering. The live tool feed is still there, in whatever
height the tasks leave over: on a roomy tile you get both, and on a long plan
the tasks win. Sessions with no plan are unchanged.
Starting a session from an idea now opens the agent launcher with "Create in
git worktree" already ticked, since an idea is usually a self-contained piece
of work. ⌘T and the other plain New Session buttons no longer remember the
checkbox from your last launch — they always start with it off, and ⇧⌘T is
still the one-key way to launch in a worktree.
The sidebar is easier to scan. The selected session is now filled with the accent colour, and still pulses when it needs you. Worktree groups indent behind a thin rail in the group's colour, so they stand apart from other sessions. Project headers carry a line in the project's colour. The session list runs edge to edge: the resize handle now sits just outside the sidebar, so each row's colour bar stays clickable.
Plugins: a plugin's broadcast requests now wait (up to two seconds) while any Hive window is behind on the updates already sent to it, so a burst of changes from one or several plugins can no longer make the daemon disconnect a window.
On Windows and Linux, Ctrl+Shift+↑/↓ now reorders the active session in a grid too, as ⇧⌘↑/↓ already did on macOS. Before, in a grid it only moved between tiles like Ctrl+↑/↓. Every shortcut hint in the app (help overlay, palette, status bar, tooltips) is now derived from the actual key bindings.
Keyboard shortcuts now fire only on the exact keys they show. Adding ⌥/Alt to a ⌘/Ctrl shortcut no longer triggers it: on Windows and Linux, Ctrl+Alt+T no longer acts as Ctrl+T, so AltGr characters type normally. The shortcuts defined with Ctrl+Alt (session back/forward, the agent-activity grid) still work. ⇧⌘E and ⇧⌘S no longer act as ⌘E (worktrees) and ⌘S (sidebar). The keyboard-shortcuts overlay and Help modal close only with ⌘/ (Ctrl+/ on Windows/Linux) or Esc. "Capture Idea…", "Ideas…" and "Keyboard Shortcuts" in the command palette now toggle exactly as their shortcuts and menu items do.
Three default shortcuts moved to make room for Go to session on ⌘P: Duplicate Session is now ⌘K (was ⌘P), Duplicate Session (choose tool) is ⇧⌘K (was ⇧⌘P), and the command palette is ⇧⌘P (was ⇧⌘K). Ctrl replaces ⌘ on Windows and Linux. Shortcuts you have rebound in Settings › Shortcuts are unchanged.
Claude sessions started by Hive now fill the plan pie much more often. Claude
had the task tools but rarely used them, so Hive had no progress to show. When
the Claude task tools setting is on, Hive now tells each session at startup to
track multi-step work in its task list.
The command palette (⇧⌘P) and Go to session (⌘P) are now one box with two lists, like VS Code's file and command pickers: pressing the other chord swaps the list in place, and pressing the same chord closes it. Session rows now also show the window title, so you can see why a session matched.
Pressing Esc to interrupt Claude Code now returns its session to idle right away instead of leaving it "working" until the activity timeout, and a Claude question raises "needs attention" even if its hooks are unavailable. Hive reads the status Claude reports in the terminal (OSC 7501) and answers the query that turns it on.
Hive is now licensed under the GNU GPL v3 (GPL-3.0-only) with additional terms under Section 7 (see `LICENSE` and `ADDITIONAL-TERMS.md`). Releases up to and including v2.9.0 remain available under the MIT License. Help now has an About section with the copyright, warranty notice and required attribution, and `hived`, `hivegui`, `hivebar` and `hived-ws-bridge` print the copyright and license with `--version`.
The sidebar drops the gaps around worktree groups and between projects. Hairlines and each project's colour rule are now the only separators, and where two lines meet they draw as one.
Clicking the sidebar update icon when an update is available now starts installing it straight away, instead of showing a banner with a second Update button.
A background update check no longer pops the update banner. When a new version
is available, the sidebar's ⤓ "Check for updates" button shows a dot instead;
click it to see the version and install it. Updates you start still show their
progress in the banner.
Terminals now show a scrollbar. Upgrading the terminal renderer to xterm.js 6
replaces the old hidden native scrollbar with one hive themes itself, so it
matches the sidebar's and tells you where you are in the scrollback instead of
leaving you to guess.

### Fixed
On Linux, the daemon log no longer records a spurious `pty read: input/output error` every time a session exits.
- **Show the real reason a self-update fails, with the full build log one click away.** A git failure (for example, an unaccepted Xcode license) was reported as "checkout has no upstream branch to track", and a failed build quoted Wails' sponsorship link instead of the error. The update banner now shows git's own message and the last meaningful build line, plus a **View log** button that opens the complete build output in a scrollable modal. Hive launched from Spotlight or Finder now also runs the same `git` as your terminal.
New worktree sessions no longer start on stale code without telling you. When
Hive cannot reach `origin` before creating the branch — off VPN, or a fetch
that times out on a large remote — it now asks what to do instead of quietly
branching from the last state it fetched. The session waits, visible in the
sidebar, with git's own error and how old the cached state is, and you can
retry, use the cached state deliberately, or cancel. The same prompt covers a
`git worktree add` that fails, which previously dropped the worktree and
started the session in the project directory without saying so.
A window or client that stops reading from the daemon can no longer freeze a
running agent, stall other windows watching the same session, or hang quitting
and restarting the daemon. The daemon now hangs up on a client that falls
behind, and that client reconnects with a fresh view instead of quietly
missing updates. A terminal whose connection is dropped this way reattaches on
its own, without you having to switch sessions and back.
Restarting or reviving a Claude session now resumes its conversation when the session's folder name contains `_`, a space, or other punctuation, instead of failing with "Session ID … is already in use". Transcript search finds those sessions' history too.
Plugins started from the Finder or Dock now find Node.js on your login shell's PATH, and a plugin that needs a newer Node than yours shows "requires Node.js X or newer" in Settings → Plugins instead of failing silently.
- **New Project's Browse… button works again for a Hive launched from a junction on Windows.** Wails checks the picker's starting folder with `Lstat`, so a junction such as `C:\Users\me\git` → `D:\git` was refused as "does not exist" and the folder dialog never opened — silently, because the project editor dropped the error. The starting folder is now resolved to its real path first, the dialog is retried with no starting folder if the runtime still refuses it, and a picker that fails to open is reported in the status bar. Separately, a Hive started from the Start menu or a shortcut on Windows now writes `hivegui.log`: the logger stopped at the first failed write to the (absent) console before reaching the file.
- **macOS now explains why Hive asks for Local Network access.** Commands run in a session (agents, `curl`, SSH, MCP servers) reach your LAN, VMs and dev servers under Hive's permission; the prompt previously gave no reason, making it easy to deny and silently break those connections. If you denied it, re-enable Hive under System Settings → Privacy & Security → Local Network.
A Pi session that started with plan review on no longer skips approval when review is switched off, or when no reviewer is reachable and Pi has no dialog: the agent now shows its plan in the conversation and waits for you to approve it.
Restart Session, Take Over in Terminal and Hand Back to ACP no longer flash "session ended" (overlay and notification) while the session restarts.
The update button no longer gets stuck disabled when an update check runs after an update was already staged; it now shows Reload/Restart instead of a dead "Update".

### Security
Built with Go 1.27.4, which fixes a `net/http` vulnerability (GO-2026-6859) in the Go standard library that Hive's binaries link against.
ACP Claude sessions no longer run a folder's project hooks, `.mcp.json` servers, `env` or `apiKeyHelper` unless the folder is a Hive project or you trusted it in Claude. In any other folder those do not run (your own user settings and user-level hooks still apply) and the transcript says so. Codex and Pi sessions in a folder that isn't a Hive project start with a warning, because their adapters offer no way to hold the folder's config back.

## [2.9.0] — 2026-09-17

### Added
See what a Claude or Pi session is doing without reading its scrollback. ⌘J
(Ctrl+Shift+J on Windows and Linux) opens an inspector beside the terminal: the
agent's plan, with the tool calls each step ran nested under it, and the full
timeline below. In a grid, the same key turns every tile into its session's plan
and live tool feed, and ⇧⌘J (Ctrl+Alt+Shift+J) gets there from any view. Grid
shortcuts keep working, and typing never reaches a hidden terminal. If an agent
stops reporting mid-turn, its activity greys out and says how long it has been
quiet; shells and other agents that report nothing say so instead.
Sessions running Claude now show how far the agent is through its own plan.
A small pie under the session's state dot fills as the agent works through its
task list, taking its colour from the session state and fading to grey when
the agent stops reporting.

Recent Claude models only provide their task-list tools when a session opts in,
so Hive now turns them on for the Claude sessions it starts. They use some of
the model's context; turn them off under Settings → Agents ("Show Claude's plan
progress in the sidebar"). The change applies to newly started sessions, and a
`CLAUDE_CODE_ENABLE_TODO_TOOLS` you set yourself is always left alone. Hive already received the plan and every tool call
on each hook and threw them away; it now keeps the last 200 tool calls per
session in memory, ready for the activity panel and grid to come.

Tool arguments never leave the machine that ran them: the hook derives a short
label — a file's basename, a command's first word, a URL's host — and only
that is sent, so a command carrying a token or password cannot reach the
daemon, another window, or the menu bar.
Claude sessions that hand work to subagents now show how many are running, as a
small number on the corner of the plan pie in the sidebar. A subagent's tool
calls no longer take over the session's "running" tool or count against the
parent's plan steps, and a subagent still working after the main agent has
finished no longer flips the session back to working. The plan pie is also
easier to read on dark themes: it's now outlined in the session's state colour,
and it stays tucked under the state icon.
Two new theme presets in Settings → Appearance → Theme, under Community:
**Alucard** and **Hex**. Alucard is a warm-black and antique-gold palette
sampled off Ayami Kojima's *Symphony of the Night* artwork — cream type, gold
accent, moonlight-blue for informational state, and red kept for errors alone.
Hex is the dark-purple one: ink-violet grounds with an amethyst accent, the
saturation held in the chrome so body text stays near-neutral. Neither is a
port of another editor's theme, so unlike the twelve palettes beside them both
are held to the full WCAG contrast gate rather than opting out of it.
Pi sessions now report their tool calls and plan the same way Claude sessions
do. The plan pie fills as Pi works through its plan, and hovering the pie
names the tool Pi is running.

Pi has no task list of its own, so Hive's Pi extension adds a `hive_todo` tool
to the Pi sessions Hive starts. It uses some of the model's context; turn it off
under Settings → Agents ("Show Pi's plan progress in the sidebar"). The change
applies to newly started sessions. A resumed Pi session shows its plan straight
away, and a new conversation no longer shows the previous one's.

As with Claude, a tool's arguments never leave the machine: the extension sends
only the tool name and a short label, such as a file name, a command name or a
host.

### Changed
`hivegui.log` now records why the window started and why it closed: each launch
logs its parent process and whether it was opened from inside a Hive session, and
each quit says whether it came from Quit, the close button, or a signal such as
`killall`. Notification clicks and page reloads are logged too. When Hive restarts
itself unexpectedly, the log now points at what did it. Nothing else changes.

### Fixed
A tool label that ends in a non-ASCII character (a filename, for example) is no longer cut mid-character when it is shortened to fit the activity view.
A Pi session no longer loses its "needs attention" state when a state report from Pi goes missing: Pi now re-sends its latest state every few seconds, so a question shows as waiting within about 5 seconds even if the first report was lost. A live Pi session also stays on reported state instead of falling back to guessing from terminal output, so the state tooltip reads "reported by the agent" more often. Updating restarts the daemon.

## [2.8.0] — 2026-09-14

### Added
Worktree groups can be named. Double-click a group's title in the sidebar, type a
name, and the header shows it with the branch beside it — so a group of sessions
sharing a worktree can be called "the auth refactor" instead of only being labelled
by whatever git called the branch. Emptying the field clears the name again.

The name belongs to the group, not to its sessions: nothing is renamed, and members
still carrying the branch-derived default name go on showing their window title
instead. It is stored by the daemon against the worktree, so it survives a reload
and a daemon restart, and every open window updates the moment it changes.
Sessions that share a git worktree are now linked in the sidebar. They take the
colour of the session whose worktree they joined, show that colour as a bar on
the right edge of the row, and carry a count on the branch icon; the worktrees
browser names the sessions occupying each worktree instead of only counting
them. Linked sessions also sit together in the sidebar. Dropping one outside its
group — or pressing the reorder keys once it is at the group's edge — moves the
whole group; dropping it on another member, or pressing the reorder keys while
it has room among its own members, reorders it inside the group. Keyboard
navigation, ⌘1-9, the tray and the command palette now all follow the order the
rows are actually painted in.
A session that needs your attention now pulses its sidebar row, so it is
noticeable without reading any row. The pulse is an overlay on whatever ground
the row already has, so a selected row still reads as selected; with animation
disabled it settles to a static tint that stays quieter than the selection
background.
Collapsing a project or a worktree group in the sidebar now animates open and
shut instead of snapping. Collapsed content leaves the keyboard tab order, and
the animation respects the system "reduce motion" setting.
The System theme now lets you pick which preset it uses for each OS scheme — say
Dracula when the OS is dark and GitHub Light when it is light. Two pickers appear
under Theme in Settings → Appearance while System is selected; the defaults are
Hive Dark and Hive Light, so nothing changes until you change it. The choice
applies at boot (no flash of the wrong preset) and follows the OS live.
In-app update now works on Windows, on both the release and the latest channel.
Windows previously got "download it manually on this platform" — advice that was
wrong on the latest channel, which tracks a git checkout and has no release
artifact to download at all. The Update → Updating… → Restart button, the
progress lines and the Reload-vs-Restart distinction are the same as on macOS.

Replacing a running `hivegui.exe` needs no helper process and no elevation:
Windows refuses to overwrite or delete a mapped image but allows renaming one,
so the update renames the running binaries aside, installs over them, and sweeps
the displaced copies at the next start. A failure part-way through rolls back,
leaving a launchable Hive.

If an update is interrupted in the instant between moving `hived.exe` aside and
moving the new one in, the next start puts it back, preferring the incoming
image. Before, the startup sweep deleted both halves, leaving no `hived.exe` and
no way to get one back from inside the app. The same interruption for
`hivegui.exe` leaves Hive unable to start, so it cannot repair itself: rename
`.hivegui.exe.new` (or `.hivegui.exe.old`) in the install directory back to
`hivegui.exe`.

While an incoming file is less than a couple of minutes old, startup cleanup
and repair leave the install directory alone, so opening a second window cannot
break an update still running in the first.

Two refusals are reported up front rather than after the work: an install
directory Hive cannot write to (move it somewhere you own — `%LOCALAPPDATA%\Programs\Hive`
is the usual spot), and, on the latest channel, running Hive out of the checkout's
own `cmd/hivegui/build/bin`, which the build step has to erase.

The latest channel builds through Git for Windows' bash. A `bash` on the PATH
that launches a WSL distro is skipped rather than used: it cannot reach the
checkout by its Windows path and could not produce a Windows binary anyway, so
it is reported as a missing Git for Windows up front instead of failing part-way
through the build.

The banner also stops telling latest-channel users to "open the releases page
manually", which pointed at a download that does not exist for that channel, and
the button's platform check now comes from the backend — so when an update can't
be applied, the banner says which reason applies instead of blaming the platform.

Note for Windows: the download is checksum-verified but, unlike macOS, not
signature-verified — no Windows release binary is signed, so there is no
publisher to pin.

### Changed
New sessions are no longer named after the agent they run. An auto-generated
name is now just `adjective-noun`, and a session started in a worktree takes the
branch name alone — every surface that shows a name shows the agent beside it,
so carrying it in the name said the same thing twice. Sessions created before
this change keep the names they have, and renaming is unaffected.
Sidebar rows no longer print the agent twice. An auto-generated session name
ends in the agent's own id ("rising-shore claude"), which the row then repeated
as a two-letter code; the name now drops that trailing id at display time — the
stored name is untouched, so rename, search and the `hive` CLI are unaffected,
and a name you chose yourself is never altered. The two-letter code now carries
the agent's own colour as a tint, so the agent is visible at a glance without
reading the row. Agents that declare no colour render the code plain.
A session's colour is now a bar on the right edge of its sidebar row instead of
a filled square in its own column, and the bar is the colour control: hover it
or tab to it and it widens, and clicking opens the same colour picker as before.
The row reserves the widened width at all times, so nothing moves when it grows.
The compact sidebar density keeps the window title as its single line instead of
the session name. The title is what tells apart two sessions that share a
worktree — they are named after the branch — so it is the line worth keeping. A
session that has published no title still shows its name.
The project header in the sidebar is now a flat uppercase label with a hairline
rule instead of a bordered card, and the active project is marked by the label
taking the accent colour. Both the project label and a worktree group's branch
header stay on screen while you scroll, the group header pinned directly under
the project label, so rows are never visible without the project and branch
they belong to.
The worktree group in the sidebar is now a flat band rather than a rounded,
inset card: a hairline above and below, running the full width of the list.
It matches the project label directly above it, which stopped being a card in
the same release, and it gives the width back — sessions inside a group line
up with the sessions outside one and their window titles get 18px more room
instead of being the narrowest rows in the sidebar.
The window title under a sidebar session name now uses the full width of the
row. It was boxed into the name's column and truncated early, while the space
beside it went to icons that only line 1 uses. Row height is unchanged.
Sessions that share a git worktree now render as a group: a bordered panel
headed by the branch name and the number of sessions in it, collapsible from
the header. Because a worktree session is named after its branch, those rows
used to be identical to each other; inside the panel each row leads with its
window title instead, and the branch is stated once at the top. A session you
renamed yourself keeps its name. The colour bar belongs to the panel — the
whole group shares one colour — while the colour picker stays on each row.

### Fixed
A Claude or Pi session that finishes its turn now shows "Waiting for you" and pulses
in the sidebar, instead of dropping quietly to idle — the agent is done and ready for
you whether or not it asked a question. Switching to the session or typing into it
clears it, the same as any other wait.

A failed turn now stays visible too. A Claude API failure used to flip to error and
then fade back to idle the next time the screen redrew, and Pi never reported its
failures at all. Both now show the error glyph, raise a notification, and keep it
until you look.
Custom agents whose command runs `claude` or `pi` now report their state like the
built-in agents do: working, waiting for you, finished turns and errors, instead of
guessing from terminal output. A wrapper script around them (for example a
`claude-lite` shell script) is not recognised and still guesses.

The command field in Settings ▸ Agents now keeps what you type, including a trailing
space, and no longer lets macOS turn `--` into an em dash.
A failed Claude turn now keeps its error glyph until you look at the session. About a
minute after any turn, Claude sends an "idle" notification, and that was quietly
turning the red cross into a plain "Waiting for you" before you had a chance to see
what went wrong.
Minimized sessions no longer stay in the sidebar as dimmed rows that ⌘↑/⌘↓ skip over. Minimizing a session now takes it out of the sidebar, the same way minimizing a project does, so every row you see can be reached from the keyboard. Get it back from the tray above the status bar or with ⌘K. If the session you are on is minimized, its row stays until you move to another session.

⇧⌘↑ / ⇧⌘↓ also skip minimized sessions now. The active session moves past the next visible session instead of swapping places with one you can't see, and the minimized session keeps its place in the order.
`Ctrl+Shift+V` pastes once instead of twice. The terminal read the clipboard and
wrote it to the session itself, but never cancelled the keypress, so the webview
also ran its own paste on top — the same text arrived twice on every use. The
paste now also goes through xterm's paste path, so multi-line clipboard content
keeps its newline normalisation and bracketed-paste framing instead of being
written raw, which had agents submitting once per pasted line.
Pasting, mouse tracking and arrow keys keep working after a session is
reattached or the layout changes width. Repainting a tile begins with a soft
reset, which clears the DEC private modes the running program set — and the
program never sends them again, because it has no idea a new client attached.
Only the cursor and alt-screen were being restored, so everything else was lost
for the life of that tile. Bracketed paste was the visible casualty: without it
agents guess where a paste starts and ends, and anything over about 1 KiB
arrived as several separate pastes, because that is where the operating system
splits a write to the terminal. The daemon now tracks those modes and re-asserts
whatever was live, both in the reattach snapshot and in the resize replay — and
turns off the ones the program switched off while nobody was attached, so a
finished TUI no longer leaves mouse tracking on and spraying click codes into
the shell that follows it.
A session that had printed more than 8 MiB of output got slower and slower to write
to — permanently. The raw scrollback ring trimmed itself by allocating a new buffer
at exactly the retained size and copying the whole thing across, so every later PTY
read re-copied the full 8 MiB and threw away ~19 MB of garbage: about 1.7 ms of CPU
per read. On Windows, where ConPTY hands back roughly one line at a time, that cost
was paid per line of output and capped a busy session at tens of KB/s.

The ring is now a fixed circular buffer allocated once, so trimming is a pointer
move: no copying, no allocation, and the same bytes come back on reattach. Writes
past the cap are roughly a thousand times faster, and steady-state scrollback churn
allocates nothing at all.
Sessions no longer render monochrome when the GUI happened to be launched from
a shell with `NO_COLOR` set. Hive built every session's environment from the
daemon's own, overriding only `TERM`, so a `NO_COLOR` that reached `hivegui` by
inheritance was handed down to every agent and shell in every tile and stayed
there for the life of the daemon — with no setting anywhere to explain it. A
tile is a colour-capable xterm.js terminal whatever the GUI was started under,
so the variable is now dropped when a session's environment is built, for the
same reason `TERM` is already forced.
Review fixes for the sidebar redesign: sessions sharing a worktree no longer
paint a second colour bar on every row, a shell session's name drops its
repeated "shell" suffix like every other agent's (so two shells on one worktree
are told apart), a grouped session with no window title shows its name instead
of an empty line, the agent glyph stays legible on light themes, and a collapsed
worktree group reports any session inside it that needs you rather than hiding
it.
The JSON files Hive expects people to hand-edit survive a UTF-8 byte order mark.

Windows PowerShell's `Set-Content -Encoding utf8` always writes one — 5.1 has no
BOM-less UTF-8 at all — and Notepad long did the same, so a file written by a
setup script or corrected by hand is likely to carry one. `encoding/json` does
not skip a BOM, so the read failed on the very first byte.

In `update.json` that killed the update check with `invalid character '\ufeff'
looking for beginning of value`, and the update button then stayed dead with
nothing in the app to undo it: the only way back was to find the file on disk and
re-encode it. In `agents.json` it was quieter and worse — a parse failure there
is answered by disabling every custom agent and logging the reason to the daemon
log, so custom agents simply disappeared from the launcher with nothing on screen
to explain it.

Both now drop a leading BOM before parsing. A BOM is an encoding marker rather
than content, so this does not make either file more forgiving of real mistakes:
settings that are genuinely malformed are still reported instead of being
silently replaced, and a file in an encoding Hive cannot read at all — UTF-16,
which is what PowerShell's `Out-File` and `>` write by default — still fails,
which is the honest answer for a file that really is unreadable.
The latest-channel updater now says why it cannot update a checkout that has
wandered off its upstream, instead of relaying git.

Leave an integration or feature branch checked out with its upstream still set
to `main` and the periodic check keeps finding commits the running build lacks,
so the banner keeps offering an update. Pressing it ran `git pull --ff-only`,
which has nothing to fast-forward, and the banner showed exactly what git said:
`Not possible to fast-forward, aborting.` — with the command line pasted in
front of it, and no word about which branch, how far off it was, or what to do.

The updater now compares the branch against its upstream before it pulls, the
same place it already refuses a dirty tree, a detached HEAD, or a foreign
remote, and refuses only when the branch has truly diverged — commits ahead
*and* behind at once, which `pull --ff-only` cannot reconcile. A branch that
is only ahead (or only behind) still updates normally, exactly as before this
change. When it does refuse, it does so in its own words: the branch, how far
ahead and behind it is, and the way back — `git checkout main` for a
differently-named branch, or to push or move the local commits when the
diverged branch is the one upstream itself tracks (e.g. `main`). The
comparison is made against a freshly fetched upstream, not the one the last
periodic check saw hours ago, so the answer is the one the pull would have
found; nothing in the checkout has moved by the time it says so. The four
checkout refusals now live in one place shared by macOS and Windows rather
than two copies that had to be edited in step.
Confirmation dialogs now work on Windows. Deleting a project, killing a live
session, restarting Hive and applying an update all go through a native
confirmation, and every one of them silently did nothing on Windows: the dialog
appeared, but answering it always read as a refusal, so the action was abandoned
before it reached the daemon — with no error to show why. Wails ignores our
button labels on Windows and substitutes a native Yes/No, and Hive only
recognised the macOS `OK` as consent. It now accepts the labels each platform
actually reports.
Hive no longer flashes console windows across the screen on Windows. Neither
`hivegui.exe` nor the detached `hived.exe` owns a console, so every helper they
ran — the `git` behind worktree inventory and the update check, `gh` for merged
branches, `claude --version`, the daemon probe — was handed a console window of
its own by Windows. It arrived in bursts: a stray popup on every poll, and a
volley when checking for an update. Child processes are now created with no
console window, so the work happens where it always should have, out of sight.
Hive no longer gets quietly demoted to Windows' efficiency mode. Windows moves
processes that are not the foreground window to EcoQoS — parked on the
efficiency cores, clocked down — and both halves of Hive fit that description by
design. The session daemon is the one that matters: it runs detached with no
window at all, so it can never be foreground, and it is the half that carries
every byte of agent output through a single-threaded path on its way to your
screen. Nothing had ever told Windows otherwise, so on a machine with
performance and efficiency cores the scheduler was free to decide, and it often
decided wrong — which you felt as a terminal that lagged behind your typing for
no visible reason.

Both the daemon and the window now opt out of execution-speed throttling at
startup, the counterpart to the App Nap opt-out macOS has had all along. On
older Windows, where the API predates the setting, Hive notes it in the log and
carries on: this is a speed-up, never a reason to fail to start.
Sessions on Windows now notice when their process exits. When an agent finished,
a user typed `exit`, or a tool crashed, the tile stayed alive forever: nothing in
Hive waited on the child, and the session only ever learned about an exit from a
PTY read error — which never came, because conhost keeps the ConPTY output pipe
open until Hive closes the pseudoconsole. The read stayed parked for minutes, so
the session never went to `exited`, its post-spawn session-id capture kept
polling, and the reader goroutine, its OS thread, the conhost process and the
pseudoconsole all leaked for the life of the daemon. Hive now waits on the
process itself and releases the PTY once the child is gone, after a short grace
period so the last thing the agent printed still lands on the tile.
Ctrl+wheel and trackpad pinch no longer zoom the page out from under the
terminals on Windows. Hive has always owned zoom itself — Ctrl +/- drives a
font size every xterm re-reads — but the GUI never passed Wails any
Windows-platform options, so WebView2 kept its own page zoom running
alongside. The two stacked: pinching resized the page without telling the
terminals, leaving their canvases and their reported rows and columns
disagreeing, and the shell drawing to the wrong geometry.

Two more Windows fixes ride on the same options block: resizing the window
with several terminals open is debounced instead of repainting at every
intermediate size, and dropping a file on the window is ignored, where before
the webview navigated to it — replacing the whole app with a view of that file
and no way back. Dragging sessions around the sidebar is unaffected. macOS and
Linux behave exactly as they did.

## [2.7.0] — 2026-09-07

### Added
- Claude Code sessions now report their own state instead of relying on
  a guess from terminal output alone. Every session Hive spawns gets
  `HIVE_SESSION_ID` / `HIVE_SOCKET` in its environment, and Claude
  sessions get hooks wired through `claude --settings` that call
  `hived hook` on prompt submit, turn end, and permission prompts. A
  waiting-for-permission session now shows exactly that — not a guess
  from "no output for two seconds" — and the sidebar/tile glyph and
  tooltip get a real prompt/summary instead of nothing. Falls back to
  the existing heuristic tier automatically when `claude` predates the
  hooks it needs.
- Pi sessions now report their own state, the way Claude Code sessions
  already do. Hive ships a small Pi extension with the daemon and loads
  it into every Pi session it spawns, so the sidebar and tile glyphs
  show what Pi is actually doing — working on your prompt, waiting on a
  confirmation, or settled after a reply — with the last thing Pi said
  in the tooltip. Nothing to install: the extension is written to
  Hive's state directory at startup and is inert if you run `pi`
  yourself. Falls back to the existing heuristic tier if it cannot be
  written.
- Every session now shows what it is doing. The sidebar row and the grid
  tile header carry a state glyph — working, idle, waiting for you,
  exited — so a screen of ten agents can be read at a glance instead of
  clicked through one at a time. Hovering names the state in words.
  Hive reads the state from what the terminal actually renders, so it
  works for every agent and for plain shells, and a session that is
  waiting on you keeps saying so until you look at it.
- Ideas in the GUI: **⌘I** opens a capture sheet from anywhere — type
  the note, pick idea / bug / feedback, pick the project (the one you
  are working in, prefilled) — and Enter files it and hands focus
  straight back to the terminal. Each project card shows a badge with
  how many ideas are waiting; clicking it, or **⇧⌘I**, opens that
  project's inbox, where a row can be edited in place, marked done
  (the note is kept, it just leaves the inbox) or deleted behind a
  confirm. Ideas filed from a session's shell with `hived idea add`
  show up in the same list, live. Deleting a project now asks before
  it discards the ideas captured for it.
- **Start a session from an idea.** Every open note in the inbox gets a
  **Start session** action: it opens the usual agent launcher with the
  project pinned and an opening prompt built from the note, worktree
  checkbox and all. The prompt is an instruction, not a label — a bug
  asks the agent to reproduce it and find the root cause before
  touching code, an idea asks it to propose a plan first — with your
  note as the subject — and editable right there in the launcher, since
  the note was jotted down mid-task and this is the last moment to
  sharpen it (sharpening it does not change the stored note). Claude and
  Pi receive it as their opening argument, and for them the idea flips to *started* and links back to its session,
  whose sidebar row carries a small idea glyph. Every other agent gets
  the prompt **offered** instead of typed in: a bar above the grid
  shows the note with **Paste** and **Dismiss**, so you place it once
  you can see the agent is actually ready — Hive cannot tell an agent's
  input box from its startup "do you trust this directory?" gate, and
  you can. Paste drops it in without sending it and links the idea;
  Dismiss leaves the note in the inbox. The plain shell and your own
  custom agents get no prompt at all, and the launcher says so before
  you start.
- **A mis-filed idea can be corrected.** The inbox's Edit now opens the
  same sheet you captured it with, so the note, its kind *and* the
  project it belongs to are all editable — the capture sheet fills the
  project in from whatever session you happened to be in, so getting it
  wrong is ordinary, and deleting and retyping was not a fix.
- Ideas: capture a note against a project without interrupting what
  you are doing. From inside any Hive session's shell,
  `hived idea add "the grid loses focus"` files one against that
  session's project (`-k bug` or `-k feedback` for the other kinds),
  and `hived idea list` shows what is waiting — `--all` for every
  project. Ideas outlive the session that filed them, so closing it
  loses nothing. Deleting a project deletes its ideas, and Hive now
  refuses that delete while any of them are still open rather than
  discarding captured work silently. The ⌘I capture sheet and the
  in-app inbox follow.
- Hive can now tell you what changed. The gift in the sidebar header opens a
  What's New list — everything that has shipped, grouped by release and newest
  first, plus what is coming next — and carries a dot until you have read the
  current release. It reads the same curated feature list the website shows, is
  bundled with the build, and needs no network.
- macOS text editing in a session now covers the full set: ⌥⌦ deletes the
  word after the cursor and ⌘⌦ deletes to the end of the line, mirroring the
  ⌥⌫ and ⌘⌫ that already worked. Both chords previously did nothing at all —
  xterm encoded them as `\x1b[3;3~` / `\x1b[3;9~`, which no shell binds.
  The keyboard-shortcuts overlay (⌘/) and the README now list every
  terminal-level editing key, not just some of them.

### Changed
- The menu bar's summary now reads "2 waiting on you" instead of
  "2 need you", and says the same thing the dots beside the sessions
  do. The collapsed project card in the main window uses the same
  wording, so the two surfaces no longer describe the same count
  differently.
- Hovering a session's state icon, in the sidebar or on a tile, now
  shows what that session was asked to do, the last thing the agent
  said, and whether the state was reported by the agent or guessed from
  its terminal output.
- Desktop notifications say which kind of answer is wanted: "waiting
  for permission" when an agent is blocked on a yes/no, "waiting for
  input" otherwise.
- A minimized project chip now shows how many sessions the project holds
  and how many of them are waiting on you, next to the same state icon the
  sidebar rows and grid tiles use — so a minimized project tells you what
  a collapsed one does, including whether a session is waiting for
  permission rather than just waiting.
- A minimized chip and a collapsed project card now derive "needs you"
  from one shared rule, so the two can no longer disagree. That rule is
  stricter than the old one on both: a session that has exited, or that
  has not finished starting, no longer counts as waiting on you, so a
  stale bell can't outlive the session that raised it.
- CI is a little faster and its cancellation rules are now correct. The
  Windows leg spent three minutes of every run enabling a Windows media
  codec feature that no test uses, and two pushes to the same pull request
  both ran the full three-platform matrix instead of the first being
  superseded. Developer-facing only — nothing about the app itself changes.
- On a minimized project chip in the sidebar, the session count is now
  right-aligned instead of sitting next to the project name, with the
  attention badge immediately to its left. Counts line up down the list.

### Fixed
- A session's state glyph no longer gets stuck showing the wrong thing
  when an agent reports two events at almost the same moment. Each
  report arrives on its own connection, so a fast pair could be applied
  out of order and leave a finished session showing "working" (or a
  resolved prompt still showing "waiting") until the next event. Reports
  that arrive late are now ignored in favour of what the daemon already
  knows. Affects Claude and Pi sessions alike.
- A session whose agent stopped reporting no longer claims the agent
  said it was idle. When Hive falls back to guessing because an agent's
  hooks went quiet, the state icon's tooltip now says "guessed from
  terminal output" instead of continuing to credit the agent for a
  state it never sent.
- A grid tile's header now shows the same thing its sidebar row does.
  Both read the session the daemon broadcasts, where the header
  previously rendered from a copy refreshed only when the grid was
  rebuilt — so a session could disagree with itself depending on where
  you looked, and a tile's window title could stay blank for a session
  whose tile had been rebuilt or was never attached.
- Minimized and collapsed projects stay that way across a restart when
  you run more than one Hive daemon. Every GUI process shares one
  webview storage area, so instances attached to different state
  directories were overwriting each other's sidebar state — each launch
  pruned the other's project ids as "projects that no longer exist" and
  emptied the tray. The two keys (`hive.minimizedProjects`,
  `hive.collapsedProjects`) are now suffixed with an id derived from the
  daemon's state directory. Your existing sidebar state carries over to
  one instance; the others start from a clean slate once and keep their
  state from then on.
- The in-app build button no longer fails with "build.sh failed" on
  Apple Silicon Macs. An app launched from Finder inherits only the
  system PATH, which does not include Homebrew's /opt/homebrew prefix or
  a Node version manager's directory, so the build died looking for npm.
  The build script now runs with the PATH the user's own login shell
  reports, probed the way VS Code does it — interactive login shell,
  marker-delimited output, per-shell argument forms. When the toolchain
  still cannot be found, the button now names the missing tool instead
  of reporting a bare "build.sh failed".
- Hive sets `HIVE_RESOLVING_ENVIRONMENT=1` while it asks your shell for
  its PATH. Guard the expensive parts of your shell rc file with it if
  an interactive startup does work you would rather Hive skipped.
- Restarting Hive no longer risks leaving the daemon unreachable. When
  the old `hived` shut down while its replacement had already taken
  over the socket path, it could delete the replacement's socket —
  inode numbers get reused, so "is this still my socket?" answered yes
  for a file the old daemon never bound. The dying daemon now asks the
  socket instead of the filesystem, and leaves any socket that is still
  being served alone.
- Clicking a link in a terminal now only opens http, https and mailto
  URLs. A program could previously print a link labelled with one thing
  that pointed at a local file or another app's URL scheme, and a click
  would launch it.
- The daemon socket moved out of the shared `/tmp` into a directory only
  your user can reach — `$TMPDIR/hive/` on macOS, `$XDG_RUNTIME_DIR/hive/`
  on Linux — and Hive now checks that directory's owner and permissions
  before trusting it, whether it is binding to it or dialing it. On a
  shared machine another account could previously plant a fake socket
  there and read everything you typed.
- Programs running inside a Hive session can now only report their state
  back to Hive and capture ideas for their own project (`hived idea`). They
  could previously use the same connection to create, attach to or kill
  sessions, remove worktrees, shut the daemon down, or list every session
  you have open. This raises the bar rather than sealing a boundary — an
  agent runs as you and Hive does not sandbox it — so `SECURITY.md` now says
  so plainly. Requires a daemon restart, which Hive will prompt for after
  the update.
- `hived idea list --all` is refused from inside a session, where `hived idea
  list` now shows that session's project. `--all` works from an ordinary
  shell, which it did not before — it needed a session's environment and
  was therefore unreachable in every context the moment the in-session case
  was closed.
- Hive refuses to start a second daemon against one state directory. The
  old guard was the socket file, which only worked while the socket path
  stayed put; it is now a lock on the state directory itself, which is
  the thing that can only have one writer.
- Upgrading is handled for you. Because the socket moved, a Hive daemon
  left running from before the update would otherwise have been invisible
  to the new one, and you would have ended up with two of them managing
  the same sessions. The app now finds that older daemon and offers the
  same "restart to finish updating" banner it shows for any out-of-date
  daemon; restarting from there shuts the old one down and starts the new
  one. Nothing to do by hand.
- The "latest" update channel now checks that the source checkout's
  remote is exactly github.com/lucascaro/hive before pulling and
  building from it. A URL that merely contained that text used to pass.

### Security
- macOS releases are now signed with an Apple Developer ID certificate,
  notarized by Apple, and stapled. A fresh install no longer trips the
  "unidentified developer" warning, and no right-click-Open workaround
  is needed.
- The in-app updater now refuses any downloaded release that is not
  signed by Hive's Apple Developer team, and says so specifically
  rather than reporting a generic checksum error. Previously the only
  check was a SHA-256 manifest published alongside the download, which
  catches a corrupted transfer but not a tampered one. The installed
  app is left untouched when the check fails.

## [2.6.0] — 2026-09-04

### Added
- **Reload GUI** — pick up a new GUI build without restarting the daemon.
  Every running shell and agent keeps going, with its scrollback intact.
  Available from **File ▸ Reload GUI**, the command palette, and the
  menu bar. Hive decides whether a restart is really needed by comparing
  the two builds' *daemon contract*: only a change the daemon actually
  exposes costs you a full restart now, so a frontend-only build no
  longer kills your sessions. The stale-daemon banner follows the same
  rule, and no longer nags about a daemon that is simply a different
  build of the same behaviour.
- Hive now has a macOS menu-bar icon. It shows the running daemon's
  version, how many sessions are open across which projects, and which
  ones are waiting on you — and it keeps working when every window is
  closed. Click a session to jump straight to it (Hive opens if it
  isn't running), or use it to reload the GUI, restart the daemon, or
  check for updates. Settings gains a "Start at login" toggle for it,
  which needs a signed build; until then the menu bar appears whenever
  the daemon or a window starts.

### Changed
- Sessions that ring the terminal bell are now tracked by the daemon
  rather than by each window on its own. Every window agrees on which
  sessions want you, a window that was closed or reloaded still learns
  what rang while it was away, and focusing a session clears the flag
  everywhere at once.
- **File ▸ Restart Hive…** is now **Restart Daemon… (ends all sessions)**.
  It sits next to the new Reload GUI item, which looks similar and costs
  nothing, so the destructive one names its cost.
- The update button now says what applying it will cost. A GUI-only
  update reads **Reload** and applies without a confirmation prompt,
  because it ends nothing; one that replaces the daemon reads **Restart**
  and still warns first. Hive tells them apart by asking the staged
  build's daemon for its contract before you commit to anything.
- Settings is now split into tabs — Agents, Appearance and Updates, plus Menu
  bar on macOS — instead of one long scroll. It opens on Agents, so the
  custom-agent list is the first thing you see however many agents you have,
  and the theme picker and update channel are one click away rather than a
  scroll away. Switching tabs never discards an edit in progress, and the tabs
  are keyboard-navigable with the arrow keys.
- The terminal tile's chrome — its header, the dead-session card and the
  loading panel a starting session shows — now renders from the same React
  tree as the rest of the app, and the frontend's last imperative DOM
  primitives are gone with it. The terminal itself is untouched: hosts are
  still reparented rather than recreated, so scrollback, WebGL slots and PTY
  attachments survive every repaint exactly as before. No visible change; the
  markup, classes and keyboard behaviour are identical.

## [2.5.0] — 2026-09-03

### Added
- In-app updates. Settings now carries an update channel: **Release**
  follows tagged versions, **Latest** follows the tip of your source
  checkout (auto-detected when Hive is running from one, or pointed at a
  directory you pick). Hive still only *checks* in the background —
  nothing is downloaded or built until you press **Update**. The button
  reports progress while it works and turns into **Restart** when the new
  build is ready; pressing it swaps the app in place and relaunches on
  the new version. Release downloads are verified against a SHA-256
  manifest now published with every release, and a mismatch is discarded
  rather than installed. The in-place swap is macOS-only for now —
  Windows and Linux keep the existing Download link.
- Undo for an accidental session close. Closing a session now leaves a
  record behind, so it can be reopened — with its name, colour, project,
  worktree and (for agents that support resume) its conversation. An
  **Undo** banner appears the moment you close something, and **⌘Z** /
  **File ▸ Reopen Closed Session** reopens the most recent close at any
  time, including after a restart. Reopening is honest about what it
  cannot bring back: scrollback is always gone, and the banner says so
  along with anything else that was lost. Closing a session and deleting
  its worktree now saves a recovery patch of the uncommitted changes
  first, so even that path is no longer a dead end.
- Added twelve theme presets ported from popular editor palettes: Dracula,
  Nord, Gruvbox Dark, Tokyo Night, Catppuccin Mocha, One Dark, Neon (the
  classic Monokai palette), Solarized Dark and Light, Catppuccin Latte, and
  GitHub Dark and Light. They appear under a "Community" heading in
  Settings › Appearance, which now groups the theme list into Hive / Native /
  Community. Each one repaints the whole app and every open terminal, ANSI
  palette included, the same way the built-in presets do.

  Unlike the built-in presets, the community palettes ship at their published
  upstream values rather than being adjusted to meet Hive's contrast bar, so
  some of their text sits below WCAG AA. They are opt-in; the presets you can
  land on without choosing one are unaffected.
- Added a "Check for updates" button to the sidebar header, next to the
  "New project" (+) button. It runs the same check the macOS app menu's
  "Check for Updates…" item ran, and reports the result in the usual update
  banner — up to date, update available, or check failed. Until now that check
  had no in-window trigger at all, and none whatsoever outside macOS.

- Changed the "New project" (+) button to the app's standard icon-button
  styling so it matches its new neighbour. At rest it is now flat and its
  glyph is dimmed, the same as every other icon button in the app; hovering
  restores the full-strength glyph and brings the background back, now with
  the same short fade the app's other icon buttons use.
- ⌘⏎ (Ctrl+Enter off macOS) in a grid view now focuses the active session,
  switching to single view on the tile you navigated to. The binding is
  deliberately one-way — single → grid stays on ⌘G / ⇧⌘G — so that in single
  view the key falls through to the terminal, where Claude and Codex bind
  Cmd+Enter themselves.
- Theme presets groundwork. `localStorage['hive.theme']` accepts `classic`
  (default), `hive-dark`, `hive-light`, `system`. No visual change by
  default, except that the terminal cursor and selection now use the accent
  colour.

### Changed
Settings now shows its confirm and cancel key hints (`[esc]` / `[enter]`) in the dialog footer, like every other overlay.
- Rewrote the desktop GUI's frontend in React 19 with a zustand store, region by
  region, replacing ~13k lines of hand-written DOM bookkeeping. The app looks and
  behaves identically — this is an internal change — but the sidebar, chrome,
  modals and grid now repaint only the parts that actually changed instead of
  rebuilding a whole region on every update. Terminals are untouched: xterm keeps
  its own imperative lifecycle, and no terminal is ever recreated by a re-render.
- Reskinned chrome: notice banners, a real status bar with inline mode
  shortcuts, grid tile headers with state icons, and consistent launcher and
  command-palette rows.
- Every dialog — Settings, the worktree browser, the project editor, the help
  overlay and the confirm prompts — is now built on one shell with consistent
  Escape, backdrop and focus behaviour, and one set of form fields.
- New Settings > Appearance: pick a theme preset (System, Hive Dark, Hive
  Light, Classic) and override any design token by hand. Changes apply as you
  make them, reach open terminals, and are remembered.
- Terminal colours now follow the theme: each preset carries its own ANSI
  palette, so Hive Light no longer renders program output in colours tuned
  for a dark background.
- **New look by default.** Hive now follows your system light/dark setting out
  of the box instead of starting on the v2.4 pure-black theme. The v2.4
  appearance is still there as Settings > Appearance > Classic.
- Three more presets: Native Dark, Native Light and Terminal, each with its own
  terminal colour palette. Every preset — and every ANSI colour on a light
  background — is checked against WCAG AA contrast in CI, so no theme ships
  with text you cannot read.
- IBM Plex Sans and JetBrains Mono are bundled with the app, so the Hive themes
  look the same on macOS, Windows and Linux instead of falling back to whatever
  the machine happens to have. The terminal font follows the theme too.
- GUI icon sprite. The GUI's controls and session-state indicators are now
  SVG icons instead of Unicode symbols, so they render identically on every
  platform. Session state reads as a shape as well as a colour: a triangle
  for running, a diamond when the agent needs you, a dotted ring while
  starting, a square when exited, and a cross on error.
- The sidebar is rebuilt on the design system: two-line rows (name over the
  live window title, or its state when there is none), project cards,
  geometric state icons, and `[n]` hints showing which session ⌘1–9 selects.
  Exited sessions stay in the list, struck through, with restart and kill on
  hover. Minimum sidebar width is now 220px.

### Fixed
- Fixed the `e2e-real` test harness, which had been failing on `main` for
  reasons unrelated to any diff. `hived-ws-bridge` dispatched every JSON-RPC
  frame on its own goroutine, so under CPU contention adjacent `WriteStdin`
  keystrokes reached the pty out of order and the commands the specs typed
  were not the commands the shell ran. `WriteStdin` is now applied in arrival
  order. Test-only: the shipped GUI does not use this bridge.
- Re-instated the CI quarantine on the `e2e-real` test "viewport converges to
  the bottom after a mode switch", which PR #307 lifted on insufficient
  evidence. It failed CI macOS on both attempts with the same
  `resizeDecisions() === 0` symptom it was originally quarantined for. Test-only.
- Keyboard switching now skips what you minimized. ⌘↑ / ⌘↓ step over
  sessions in the tray and sessions whose project is minimized — they no
  longer pull you back into a project you put away, or drop you out of a
  grid view when they do. ⌘[ / ⌘] likewise cycles only projects still in
  the sidebar. A minimized project stays reachable from its tray chip,
  the sidebar, and ⌘K.
- Fixed raw escape characters in the update banner. Build output shown in
  the update banner is now plain text — ANSI colour codes, cursor-control
  sequences and carriage-return redraws from `build.sh` no longer leak
  through as literal `ESC[32m` garbage.
- Fixed the layout of minimized projects in the sidebar. A minimized
  project now spans the full width of its tray with the restore `+`
  pinned to the right edge, and clicking anywhere on the row restores
  the project instead of only the project name.
- Fixed keyboard focus being silently lost in the sidebar and the grid. A
  daemon `session:event` update — one arrives on every phase step, on every
  surviving session after a kill, and whenever the agent-session-id capture
  poll lands, up to 30s after a session starts — rebuilt the whole sidebar,
  destroying whatever the user had focused. `renderGrid` had the same problem
  from re-parenting every tile on every repaint. Session updates now patch the
  existing rows in place, the grid reorders only when the order actually
  moved, and both paths restore focus if a genuine rebuild moves it.
- The worktree browser, the launcher, the command palette, the help overlay and
  the dead-session overlay follow the chosen theme. They carried 31 hard-coded
  colours, so on a light preset the worktree list painted near-black rows on a
  white panel.
- State colours are text now, not just icon fills, so they are held to WCAG AA
  on every ground they are painted on: `hive-light`'s "running", "attention" and
  "error" darken, and `native-dark`'s "error" lightens, so the worktree status
  lines, the merged badge and the destructive action stay readable under every
  preset.
- The merged badge loses its green tint; its text and border carry it.
- Dragging a session in the sidebar now drops it exactly where the indicator
  showed. The drop slot was resolved against the sibling list that still
  contained the dragged row, so a row dragged downwards consistently landed
  one position too low.
- The drop indicator is now a placeholder the size of the dragged item, and
  the dragged row leaves the layout while the drag is in flight — so the
  sidebar's height stays fixed and content no longer jumps on drop. Project
  cards get the same affordance as session rows.
- `build.sh` now fails with install instructions when the `wails` CLI on
  `PATH` does not match the version pinned in `scripts/ci-bootstrap.sh`,
  instead of silently building against a stale toolchain after a Wails
  bump.
- Added `scripts/check-changeset.sh`, a local mirror of the changesets CI
  gate that can be installed as a `pre-push` hook.
- Closing a session no longer moves you to a different session while the
  "Close this session anyway?" confirmation is on screen. The jump used to
  happen during the daemon's pre-flight worktree check — before you had been
  asked anything — so the dialog appeared over a neighbouring session and
  cancelling left you there. Focus now moves only once the session is really
  closing.
Renaming a worktree no longer loses the edit when the daemon repaints the list underneath it.

## [2.4.0] — 2026-08-29

### Added

- Projects can be minimized out of the sidebar. The `–` button on a
  project header — the same glyph that minimizes a session tile — drops
  the whole project to a compact, name-only list at the bottom of the
  sidebar, and hides its sessions from grid views. The sessions keep
  running and stay reachable from the chip, the command palette and
  ⌘[ / ⌘]. A `＋` on the chip puts the project back exactly where it was:
  minimizing never touches project order, so restoring cannot shuffle
  your list, and reordering the projects you left visible produces the
  same result it would with nothing minimized. The set survives a
  restart. Clicking anywhere on a minimized project's row brings it
  back, not just the `＋`.
- Sessions can be minimized from the sidebar too. Every session row
  carries the same `–` control the grid tile has, so a session can be
  pushed out of the grid without first finding its tile. A minimized
  row dims and its control flips to `＋` to bring the session back.

- The sidebar now shows what each session is actually doing. Under every
  session name sits a second, quieter line carrying the window title the
  running program publishes — the task Claude is working on, the command
  a shell is running, the file an editor has open. It updates live, and
  it is there for every session in the list, including ones you have
  never opened in this window and ones that were already running before
  you launched the app. Sessions whose program sets no title look exactly
  as they did before, with no empty space reserved and no change in row
  height.

- Worktrees are now something you can see and manage. A per-project
  worktree browser (⌘E, the ⎇ button on a project row, or "Worktrees…"
  in the command palette) lists every git worktree in the project along
  with what it holds — which sessions are running in it, whether it has
  uncommitted changes, and how many commits it has that aren't pushed —
  plus the local branches that have no worktree at all. From it you can
  start a session in an existing worktree to pick that work back up,
  create a worktree for a branch that was left stranded, rename a
  worktree (which renames its branch and moves its directory to match),
  and delete the ones you're done with. Deleting is deliberately hard to
  do by accident: it is refused outright while a session is running in
  the worktree, and uncommitted changes, unpushed commits, or a branch
  with no remote to compare against each require a confirmation that
  names exactly what would be lost. The branch is kept by default when a
  worktree is deleted, so the commits stay recoverable; deleting it too
  is a separate opt-in.

- Closing a session with uncommitted changes now offers to delete the
  worktree as part of the close, alongside keeping it. The clean-up
  option is marked destructive and is never the default.

- The worktree browser offers **Continue** as well as **New session**.
  Continue starts the agent with its path-scoped resume, picking up the
  last conversation in that worktree; New session starts a fresh one.

- Orphaned branches can be deleted from the worktree browser, not just
  given a worktree. Deleting a branch that still holds unmerged commits
  says how many and requires a second confirmation.

- The worktree browser now recognises squash merges. A branch merged
  with GitHub's "Squash and merge" is not part of the default branch's
  history — its commits were rewritten — so the browser used to report
  finished work as unmerged, sort it to the top as "may still hold
  work", and ask you to force-delete it past a warning about losing
  commits. Such branches now carry a **merged** badge, sort down with
  the rest of the finished work, and delete without the destructive
  confirmation. Detection compares the branch's changes against the
  default branch's history, and consults GitHub for the merges that
  comparison cannot see (which needs the `gh` command; without it, or
  offline, everything still works — some squashes just keep reading as
  unmerged). A branch you have committed on since its merge is never
  treated as merged, whatever GitHub says about it.

- Deleting a branch from the worktree browser can now delete it on the
  remote too. It is a separate button, never the default, and it only
  appears for a branch that actually tracks a remote.

- Worktree and branch rows now show the tip commit's subject line. The
  branch name says what the work was called; the subject says what is
  actually in it, which is what you need when deciding whether a branch
  can go.

- The new-session popup can now name the worktree's branch. Ticking
  "Create in git worktree" reveals a branch-name field; leave it empty to
  keep the previous behaviour of an auto-generated adjective-noun name.

- Sessions now show what they are doing while they start. Opening a session
  used to leave the tile blank — often for many seconds when a git worktree
  had to be created — and then hand you a terminal already painting your
  shell's startup output. The session's area now shows a loading panel with
  the live step list (registered → fetching origin → creating the worktree →
  starting the agent) and only reveals the terminal once it has settled, so
  you land on a clean prompt and can see which step is slow. Restarting a
  session says "Restarting…" the same way.

- The new-session popup (⌘T) now filters as you type. A filter box sits at
  the top of the agent list and narrows it to agents whose name contains what
  you typed. The `1`–`9` row shortcuts still work while the box is empty; once
  you start typing, digits go into the query and the row numbers disappear
  rather than advertising a shortcut that no longer fires. Escape still closes
  the popup, and every opening starts with an empty filter.

- Worktree sessions now inherit the project's agent config. A fresh `git
  worktree add` only materializes tracked files, so an untracked
  `.claude/skills` (or `.agents/skills`, `commands`, `hooks`, `plugins`,
  `output-styles`, `settings.local.json`) stayed behind in the main
  checkout and the agent in the worktree couldn't see any of it. Hive now
  symlinks those entries into each new worktree — symlinks, so a skill you
  add or edit in the main checkout shows up in every worktree
  immediately. Anything already present is left alone, so a committed
  `.claude/settings.json` is never clobbered, and per-checkout state in
  the same directories (lock files, task queues) is deliberately not
  shared. Where symlinks aren't available — Windows without Developer
  Mode or elevation — the entries are copied instead, which works but
  won't pick up later edits from the main checkout. The linked config
  doesn't count as uncommitted work, so a pristine worktree session still
  closes without a "discard changes?" prompt.
- GUI: back / forward navigation between sessions, like an editor or a
  browser. **⌃-** returns to the session you were in before this one and
  **⌃⇧-** goes forward again (**Ctrl+Alt+-** / **Ctrl+Alt+Shift+-** on
  Windows and Linux, where Ctrl+- is already zoom out). History records
  every way of switching — clicking a session in the sidebar, clicking a
  tile in grid view, ⌘1–9, ⌘arrows, ⌘B, or the app switching you itself —
  so "take me back to what I was working on" always works. A session you
  had minimized is restored on the way in; sessions killed while you were
  away are skipped. Also available in the command palette as
  **Go Back** / **Go Forward**.

### Fixed

- A session could go solid black when you entered grid mode or switched
  between sessions in a grid, and stayed black until you resized the
  window. Focusing a terminal made the browser scroll it out of its own
  box to bring the (invisible) input target into view, so the text was
  still there, just parked above the visible area. Nothing is scrolled
  on focus any more.

- The worktree browser kept showing a branch it had already deleted. A
  delete that got partway — the local branch removed, deleting it on
  the remote refused — reported the failure and stopped there, so the
  list was never repainted and the row stayed until the panel was
  reopened. Every worktree action now repaints the list afterwards,
  whether it succeeded, was refused, or half succeeded.

- Restarting hive briefly showed "The process failed to start." on the
  first session you were looking at, which then started working on its
  own a moment later. The daemon starts answering clients before it has
  respawned the shells of the sessions restored from the last run, and
  those sessions were reported as finished rather than as still
  starting, so the session you had focused painted an ended-session
  overlay. They now report as starting until their shell is up, and a
  restored session repaints itself without needing you to click away and
  back.

- The worktree browser was slow to open on a repository with a lot of
  branches — several seconds, during which the panel sat empty. It now
  opens in about a second on a repository with 169 branches, by asking
  git for every branch's state in one go instead of once per branch,
  and by running the remaining checks at the same time as each other
  rather than one after another.

- A long list of branches used to squeeze the worktree list out of the
  worktree browser: with a hundred branches the worktrees were a few
  pixels tall and effectively unreachable. The panel is now a single
  list — worktrees first, then the branches without one — with headings
  that stay put as you scroll.

- Reordering sessions sometimes moved the wrong one, or nothing at all.
  A session's order number is the position the daemon splices at, but
  closing a session used to leave a hole in the sequence rather than
  closing it up. The next session opened then reused a number another
  session still held, which made the sidebar sort ambiguous, and every
  move after that landed a slot or more off — or clamped to the bottom
  of the list. Order is now always recomputed from the actual position,
  and the sessions that shift are told about it; restarting Hive
  repairs a list that had already drifted. Deleting a project had the
  same hole and the same fix.

- Closing a session could delete the directory you were working in. When
  a project's working directory is itself a git worktree — which is how
  hive is often run, from inside its own `.worktrees/` — a session there
  claimed that directory as hive's own, and closing the last session
  removed it along with everything committed in it. Hive now only ever
  deletes worktrees it created, and never the directory a project lives
  in. Introduced during this release; no tagged version shipped it.

- Worktrees are no longer deleted on the strength of a check that could
  not be completed. A permissions or I/O error while inspecting a
  worktree, or a failure to compare a branch against its remote, now
  count as "may hold work" instead of silently reading as clean.

- Modal dialogs no longer strand the keyboard. Tab now stays inside the
  worktree browser, the settings form, the help overlay and any
  confirmation dialog instead of walking into the page behind them
  (where the next stop is a hidden terminal, so keystrokes went
  somewhere invisible). Closing one returns focus to the terminal, and
  cancelling a dialog or an inline rename returns it to the control that
  opened it. Escape inside a rename cancels the edit rather than closing
  the surrounding panel.
- Closing a session in grid mode now repaints the grid. The only repaint on
  the removal path fired when the *active* session was the one closed, so
  closing any other tile left the layout with a hole where it used to be.

- Closing a session no longer leaves a broken tile behind. The daemon
  announces the teardown up front, so focus moves to the next session
  immediately and the closing tile is dimmed instead of frozen — and the red
  `[attach failed: …]` / `[hived: no_such_session: …]` lines that used to be
  painted into a pane on its way out are gone.

- Creating or closing a session no longer freezes the rest of the app. Both
  ran on the daemon's single control connection loop, so every other action
  in every window — renaming, switching projects, opening another session —
  waited behind `git fetch`, `git worktree add`, or `git worktree remove`.
  That work now runs off the loop, with git serialized so concurrent
  sessions in one repo can't collide.

- GUI: ⌘← and ⌘→ (and ⇧⌘← / ⇧⌘→) now move the cursor to the start / end of
  the line in focused mode, the way they do in any macOS terminal. Grid view
  still uses all four arrows to move between tiles. Two things were in the
  way: the app swallowed the keys, and on macOS they were also registered as
  native menu accelerators that consumed them before the app ever saw them —
  those four duplicate menu items are gone. Since a terminal has no text
  selection to extend, the shifted pair moves the cursor rather than
  selecting.
- GUI: ⌘G, ⇧⌘G and ⌘Enter no longer enter a "grid" holding a single tile —
  a view that looks like focused mode but loses its keybindings. They stay
  in focused mode instead, and a grid that shrinks to one tile (the other
  session killed or minimized) returns to focused mode on its own.
- GUI: ⇧⌘↑ / ⇧⌘↓ now move a session one row at a time within its project,
  wrapping at the ends, and never disturb another project. They previously
  sent a position from the project's own list while the daemon read it as a
  position in its global list, so a session in any project but the first
  jumped to an unrelated spot — and sessions created alternately across two
  projects would not move at all.
- GUI: a new or duplicated session (⌘T / ⌘P) now appears directly beneath the
  session it was created from, instead of at the very bottom of the sidebar.
- Codex sessions no longer lose their session ID when Hive happens to read
  the rollout file while codex is still writing it. The file was rejected
  for good on the first unreadable poll, so nothing was captured and the
  session couldn't be resumed after a restart.
- GUI: fixed a startup slowdown that degraded to a freeze when several
  full-screen agent sessions (Claude, etc.) were open in grid view. On
  attach the daemon replayed each session's entire multi-MB scrollback
  ring into the terminal — tens of MB parsed on the main thread across
  all tiles at once, ballooning webview memory until it stalled.
  Full-screen (alt-screen) sessions now replay only a one-screen snapshot
  (no scrollback, which they don't use anyway); normal-screen sessions
  still get their full history. Grid tiles also now attach lazily (active
  tile first, the rest on idle) instead of all at once.
- GUI: recover the control connection automatically. A dropped
  connection to the daemon (sleep/wake, a daemon upgrade) previously left
  the window frozen with no way back except a full restart; it now
  reconnects with backoff and re-syncs.
- GUI: cap repeated WebGL context-loss recovery so a flapping GPU context
  can't spin into a busy loop that freezes the window; the tile falls back
  to the DOM renderer instead. Also bound the number of simultaneous WebGL
  contexts so a many-tile grid can't exhaust the browser limit (which
  showed as magenta blocks in place of terminal text).

### Changed

- ⌘Enter (Ctrl+Enter elsewhere) no longer toggles between grid and
  single view. It was a duplicate of ⌘G, and because the app swallowed
  the chord before the terminal saw it, it was unusable inside an agent
  session. The chord is now unbound and left to the session. ⌘G and
  ⇧⌘G still toggle the project grid and the all-sessions grid, and
  Shift+Enter still inserts a newline without submitting.

- CI is a real gate again. The three scroll/replay end-to-end specs that had
  been quarantined since spec 245 are back on, so CI runs 20 of the 22
  real-daemon tests instead of 2 of the 12 it had then. Most of them were
  never flaky: they demanded that a resize fire a scrollback replay, in a
  scenario where the terminal is following the bottom and the replay is
  deliberately skipped — so they failed against correct code, every time.
  Two tests stayed behind and are documented in spec 245: one is genuinely
  load-dependent, the other never reaches the state it means to assert on.
  A retry no longer turns a failed test into a green check either; it only
  buys a second trace.

- Prompts that risk losing work no longer use a native OS alert. Closing
  a session with uncommitted changes, and deleting a worktree or branch,
  now open an in-app dialog that spells out what is at stake and offers
  the real choices as buttons — deleting a worktree can keep its branch
  or remove both, and cancelling is always available and pre-selected.
  The old alert could only ask yes/no, so the branch question had to be
  asked separately and there was no way to back out of it.

- Closing a session no longer destroys its worktree unless the worktree
  is empty. Previously the worktree was removed as soon as its last
  session closed — force-closing a session with uncommitted changes threw
  that work away, and any worktree not currently held by a session was
  also force-removed the next time the daemon started. A worktree with
  uncommitted changes or unpushed commits now outlives its session and
  stays listed in the new worktree browser, where removing it is an
  explicit, confirmed act. Worktrees with nothing in them are still
  cleaned up automatically on close and at startup, so throwaway sessions
  don't leave directories behind.

- Logs: `hived.log` and `hivegui.log` now rotate at 8 MiB (one prior
  generation kept) instead of growing unbounded. Added always-on
  diagnostic breadcrumbs — a main-thread heartbeat plus per-attach
  replay/timing lines — to make future freezes diagnosable from the logs.

## [2.3.0] — 2026-07-19

### Added

- Agents: define your own tools. A new Settings screen (`⌘,` on macOS, also
  under **File ▸ Settings…** and in the command palette; `Ctrl+,` or the
  command palette elsewhere) lets you add custom
  agents with a name, command line, and color — for example a `claude-lite`
  that runs `claude --model haiku`. Custom agents appear in the `⌘T` launcher
  alongside the built-ins, with the same PATH availability check, and persist
  and revive across restarts. Definitions live in `agents.json` in the Hive
  state directory and can be hand-edited. Built-in agent ids cannot be
  redefined, and custom agents do not support conversation resume — Restart
  re-runs their command rather than continuing the prior session.

- GUI: `⌘B` jumps to the next session that rang the bell (the pulsing
  ones), cycling through them and wrapping — no more hunting for the
  flashing row with the mouse. `⇧⌘B` jumps back to the session you were
  working in before the first `⌘B` — so a round of bells can bounce you
  through several sessions and one keystroke still returns you to the
  work you interrupted. A minimized session that rings its bell is
  restored on the way in and returned to the tray on the way back. Both are in the ⌘/ help overlay, the
  command palette, and the macOS Session menu (`Ctrl+B` / `Ctrl+Shift+B`
  on Windows and Linux).

- Agents: [Pi](https://pi.dev/) (`@earendil-works/pi-coding-agent`) is now
  a launchable agent. Hive pins each session's id via `pi --session-id`, so
  Restart resumes the exact conversation by id — unambiguous even when
  sibling sessions share a worktree (same guarantee as Claude/Gemini).
- GUI: keyboard-shortcuts help overlay on `⌘/`, listing every binding —
  including the ones no menu shows (terminal-level `Ctrl+Shift+C/V/A`
  copy/paste/select-all, `⇧↩` newline, launcher digit keys, sidebar
  resizer keys). Also reachable from the command palette ("Keyboard
  Shortcuts") and the macOS Help menu. The palette's shortcut column
  and the overlay render from one shared table (`lib/shortcuts.js`)
  so they cannot drift, and non-mac platforms now see `Ctrl+`-style
  hints instead of mac glyphs.
- GUI: actionable empty states. First run shows "No sessions yet" with
  a New session button; an empty project and an all-minimized grid get
  their own hints — replacing the bare CSS placeholder text (or a
  fully blank pane in single mode).
- GUI: sidebar project collapse state persists across launches
  (`localStorage`, `hive.collapsedProjects`; pruned when projects are
  deleted).
- GUI: the agent launcher opens instantly with a "Loading agents…" row
  (then "No agents found" when the list is empty) instead of popping
  in fully-formed a beat after the keypress; creating a session
  flashes "creating session…" in the status bar.
- GUI: accessibility pass — the sidebar footer hint no longer claims
  the palette is on ⌘K (it is ⇧⌘K); project collapse carets are real
  buttons with `aria-expanded` and keyboard focus rings; the dead
  session overlay is an `alertdialog`; palette input, tile headers,
  and tray chips carry aria-labels; keyboard-focus rings on sidebar,
  tile, tray, and banner controls.

- GUI: minimize sessions to hide them from grid views. Each tile in
  the project-grid and all-sessions-grid now has a small minimize
  button on the right of its header (`–`). Minimized sessions are
  removed from the grid and appear as chips in a tray below the
  terminals; clicking a chip restores the session to the grid and
  switches to it. Minimized sessions stay alive (output keeps
  buffering) and remain reachable in single-session mode via the
  sidebar, command palette, and `⌘[/]` cycling. State is per-app-run
  (not persisted across launches). (#202)
- Frontend test harness. `scripts/test.sh` runs four layers: Go
  (existing), Vitest unit tests for the new `cmd/hivegui/frontend/src/lib/`
  pure modules, jsdom DOM tests, and a Playwright E2E suite that
  drives the GUI through an in-browser Wails-mock bridge
  (`test/e2e/wails-mock.js`). Grid layout math (`computeGridDims`,
  `buildGridLayout`, `computeSpatialMove`), the visibility gate for
  xterm `fit()`, the snake/camel wire normalizer, and the
  cross-platform `cmdOrCtrl` helper are now covered as pure
  functions — the regression classes behind the recent ctrl-arrow,
  grid-mode-revert, and canvas-resize bugs all have direct unit
  tests. Linux CI runs every layer on every PR.
- Daemon integration tests covering update/restart/resize and
  multi-control-conn broadcast fan-out.
- GUI: last view (single / grid-project / grid-all) persists across
  launches. Previously the GUI always booted into single-focus mode
  regardless of how it was left; now it restores the mode you last
  used. Stored in `localStorage` under `hive.view`. (#187)

### Changed

- GUI: `Ctrl+?` now opens the keyboard-shortcuts panel on Windows and
  Linux, alongside the existing `Ctrl+/`. macOS already accepted both
  `⌘?` and `⌘/` via the Help menu item; those platforms have no native
  menu, so only `Ctrl+/` worked there.
- GUI: the sidebar footer now shows the running version and build of
  `hive` and `hived` instead of the keyboard-shortcut hints. It shows a
  single line when both binaries come from the same build, and expands
  to one line each — highlighted — when they differ, making a stale
  daemon visible at a glance rather than only via the restart banner.
  The shortcut hints are still available via the command palette
  (`⇧⌘K`) and the keyboard-shortcuts overlay (`⌘/`).
- GUI: the Debug menu is relabeled "Toggle Debug Trace" / "Copy Debug
  Trace" (was "Scroll Debug" / "Scroll Trace"); the captured trace now
  covers grid relayout, focus, keydown routing, a main-thread heartbeat,
  and inbound daemon traffic — not just scrolling.

### Fixed

- GUI: "Restart Hive" now actually replaces the daemon — or says why it
  can't. It asks `hived` to exit over the control connection Hive
  already holds, then confirms the socket has gone quiet before
  relaunching, so the new window can no longer come back attached to
  the daemon it was supposed to replace (the stale-build banner
  returning immediately after a "restart" was this bug). Signalling the
  pid recorded in `<sock>.pid` remains as a fallback, but the pidfile is
  no longer trusted as proof: three of its paths could report success
  having killed nothing. If the daemon survives both attempts, the
  restart fails visibly in the banner instead of quitting into a broken
  state. Restarts are also no longer stalled ~5s by a liveness check
  that could never observe the daemon exiting.
- GUI: `hived` exiting no longer deletes a *newer* daemon's pidfile,
  which left Restart Hive with no handle on the running daemon at all.
- GUI: **Restart Hive…** is now in the File menu and the command
  palette. It was previously reachable only from the daemon-stale
  banner, so when the GUI and daemon builds matched there was no way to
  restart Hive from inside the app.
- GUI: errors are written to `hivegui.log` in the Hive state directory,
  next to `hived.log`. Under LaunchServices the GUI's stderr goes to
  `/dev/null`, so failures previously left no trace anywhere on disk.
- GUI: renaming a session from its tile header no longer throws a
  `ReferenceError` and silently discards the new name. The tile
  rename's commit handler called `UpdateSession` without it being
  imported, so the rename input closed but the daemon call never
  fired.
- GUI: full-screen agent sessions (claude/codex/pi and other alternate-
  screen TUIs) no longer freeze for seconds on resize or a single↔grid
  toggle. Such a resize requested a full scrollback replay — the daemon
  re-streams its entire raw byte ring (toward an 8 MB cap on a long-lived
  session) and the GUI parsed it in one synchronous write — but the
  alternate screen has no user-facing scrollback and the program repaints
  itself from SIGWINCH, so the replay was pure cost. It is now skipped on
  the alternate screen; normal-buffer (shell) sessions still replay.

- GUI: scrollback replays no longer destroy the reading position
  ("scrolling jumps around with codex"). When a window resize, sidebar
  drag, or grid reflow triggered a scrollback replay while the user
  was scrolled up reading history, the replay's buffer reset dumped
  them at the bottom — the #213 don't-snap flag only suppressed the
  final explicit snap, after the position was already gone. The replay
  now captures the reader's distance from the bottom before the wipe
  and restores it once the replay has fully parsed. The reset and the
  final viewport placement are also parse-ordered now (xterm's write
  queue is async), so under codex-rate output a replay can no longer
  interleave with unparsed live bytes and paint duplicated lines.
  Deliberate mode switches still snap to the bottom. Adds a scroll
  tracer (`localStorage hive.debug = '1'`, dump
  `window.__hive_scrolltrace`) for field diagnosis, and a real-daemon
  e2e suite (`scroll-codex.spec.js`) that reproduces the bug on the
  old code and locks the invariants.
- GUI: action failures are no longer silent. Copying/pasting inside a
  terminal, creating/duplicating/restarting/closing a session, renaming
  or recoloring or reordering sessions and projects, saving a project,
  and opening the agent launcher now show an error in the status bar
  when the underlying daemon call fails (e.g. connection lost) —
  previously the click just did nothing, with no trace. Status-bar
  errors are guaranteed a minimum visibility window (1.5s), pulse red,
  auto-hide (errors 6s, info 2.5s), revert to the persistent status
  ("connected" / session name) instead of going blank, and are
  announced to screen readers (`role="status"`, `aria-live="polite"`).
  Also fixed: opening the launcher when its sidebar anchor row isn't in
  the DOM could throw and leave the launcher unopened with no feedback.
- GUI: Enter now commits and Escape now cancels inline renames (session
  rows, project rows, and tile headers). A capture-phase
  `stopPropagation()` listener on the rename input was cancelling the
  same input's bubble-phase Enter/Escape handler (DOM dispatch skips
  the bubble invocation once the stop-propagation flag is set), so
  Enter did nothing and Escape couldn't cancel — the rename only ever
  committed when the input lost focus, including after an attempted
  Escape. The handlers now live in the single capture-phase listener.
- Daemon diagnosability hardening: failures that were previously
  swallowed are now logged. Registry metadata-persist failures (12
  sites — session/project entries and order indexes) warn with the
  operation that lost the write; dropping a slow session/project event
  listener warns instead of silently desyncing the GUI (and the event
  buffers grew 16→64 so a many-session reorder can't overflow a
  healthy listener); pidfile cleanup failures are logged at shutdown.
  Worktree creation failures now report every attempted strategy
  (joined errors instead of last-attempt-only), and existing-branch
  detection uses `git rev-parse` exit codes instead of matching git's
  locale-dependent error text. The `hived-ws-bridge` test shim rejects
  malformed JSON-RPC params instead of running handlers on zeroed
  structs, and serializes concurrent frame writes per daemon
  connection so racing writers can't corrupt the wire stream.
- GUI: keystrokes typed immediately after switching to a grid view are no
  longer dropped. Switching to grid reparents the active tile and triggers
  async resize/fit on neighbour tiles, both of which momentarily blurred the
  active terminal to `<body>`; a character typed in that sub-frame gap was
  silently lost (e.g. `hello` → `ello`). A synchronous focus guard now
  reclaims the terminal the instant it blurs during the post-switch settle
  window, and the focus-retry loop no longer re-focuses an already-focused
  textarea (which cleared pending input). (#186)
- GUI: `Shift+Enter` in an agent session now inserts a newline instead
  of submitting, so you can compose multi-line prompts for Claude/Codex.
  xterm sends a bare `\r` for `Shift+Enter` and drops the Shift, so the
  agents couldn't distinguish it from plain Enter and submitted. The
  custom key handler now intercepts `Shift+Enter` and writes Ctrl+J
  (`\x0a`) — the newline byte both agents accept with no terminal
  configuration. Plain Enter still submits; `⌘/Ctrl+Enter` still toggles
  grid-project view. Works on all platforms. (#217)
- GUI: scrolling discipline on mode switch and resize. Switching
  display modes (focused / grid / grid-project) now always snaps
  every visible tile to the bottom — mode toggles are deliberate
  user actions, so the previous "land wherever the buffer happened
  to be" behavior is gone. Resize keeps the existing 2-line
  sticky-bottom tolerance (#163). The viewport is never automatically
  moved away from where the user has placed it: when a window resize
  triggers a scrollback replay while the user is reading deliberate
  scrollback, the replay no longer yanks them to the bottom on
  completion. (#213)
- GUI: three grid-mode regressions and lock-in tests. (1) The first
  time entering grid mode after restart no longer mis-anchors the
  scrollback replay baseline against xterm's 80-column default,
  preventing repeated spurious replays as DPR/fit jitter crosses the
  threshold. (2) Minimizing or restoring a session no longer triggers
  spurious scrollback replays in the remaining tiles when their
  column widths reflow. (3) After resizing the window, toggling the
  sidebar with `⌘S` no longer strands keystrokes on `document.body`
  — the keyboard handler now routes through `toggleSidebar()` and
  the toggle re-asserts keyboard focus the same way `setView` does
  after grid/single transitions. Adds unit coverage for the rebaseline
  helper (`applyRebaseline`) and Playwright e2e regressions for all
  three (plus an R-control case asserting that legitimate window-resize
  replays still fire). (#208)
- GUI: scrollback no longer renders at the narrow grid width after a
  single → grid → single transition, and live output no longer
  overwrites already-scrolled lines. The daemon now keeps a per-session
  raw-byte ring buffer (8 MiB) and re-streams it through a new
  `REQUEST_REPLAY` wire frame whenever the GUI's column count changes
  by ≥4 cols; the frontend `term.reset()`s on a `scrollback_replay_begin`
  event so the replay paints onto a clean buffer. Initial attach uses
  the same path, so reattach scrollback is no longer capped at the old
  500-row vt10x history. (#200)
- Worktrees: surface a log warning when `git fetch origin` fails or
  `origin/HEAD` is not configured, instead of silently falling back to
  local HEAD (or worse, silently basing a new worktree on a stale
  cached `origin/HEAD`). Closes the spec gap in #192's "remote
  unreachable" success criterion.
- Worktrees now branch from `origin/<default-branch>` (typically
  `origin/main`) instead of local HEAD. Previously, creating a
  session-backed worktree from a stale checkout produced a worktree
  on outdated code, wasting agent work on rebases and rediscovering
  already-fixed bugs. `internal/worktree.CreateWorktree` performs a
  best-effort `git fetch origin` and resolves
  `refs/remotes/origin/HEAD` before `git worktree add`. Repos with no
  remote, offline environments, or unreachable upstreams fall back to
  HEAD-based branching transparently. (#192)
- GUI: switching from single-focus mode to grid mode no longer leaves
  the active session visually highlighted but unable to receive
  keystrokes (regression of #181). Single → grid is the only transition
  that fires a synchronous `display:none` flip on the active tile
  during `renderGrid`'s parent class swap, which blurs the xterm
  helper-textarea; ResizeObserver-driven xterm fits on newly-visible
  neighbour tiles then re-blurred it ~10ms after the rAF that #181
  used to re-focus. `setFocusedTile` now polls across up to 8 frames
  and re-establishes focus whenever `document.activeElement` drifts
  off the target's helper-textarea, idempotently. The gate decision
  is extracted into a pure `decideFocusAction` helper with unit
  tests, and the regression class is now covered by Playwright E2E
  via a real xterm + Wails-mock harness. (#186)
- macOS: "Restart Hive" killed hived but the new GUI never appeared.
  `spawnNewGUI` re-execed the inner Mach-O directly, which spawns a
  process but doesn't go through LaunchServices, so the relaunched
  Wails/WebKit window never gained focus (often never rendered). When
  running inside a `.app` bundle we now relaunch via `open -n
  <bundle.app>`; `-n` forces a fresh instance even while the dying
  parent is still around. Dev builds (binary outside a bundle) keep
  the existing re-exec path.
- GUI: switching from single-focus to grid mode no longer leaves the
  previously focused session visually highlighted but unable to receive
  keystrokes. Visual focus (`.term-focused`) and keyboard focus
  (xterm helper-textarea) are now reconciled atomically through a
  single state-driven writer, so they can no longer drift across view
  transitions, modal open/close, or rename input. (#181)
- Windows: starting a session with an agent (Claude, Gemini, Copilot,
  …) opened a bare `cmd.exe` prompt instead of running the agent. The
  session spawner unconditionally invoked `<shell> -l -i -c <line>`,
  but on Windows the shell falls back to `cmd.exe`, which treats
  `-l -i -c` as garbage and drops the command. The spawn path now
  branches on GOOS: Unix keeps `<shell> -l -i -c <line>` (load-bearing
  for fnm/nvm/asdf PATH setup); Windows uses `%ComSpec% /C <line>`
  with cmd.exe-aware quoting, which also correctly handles `.cmd`
  shims like `claude.cmd`. (#183)
- GUI: terminal text no longer gets stuck displaying garbled glyphs in
  long-lived sessions until the user resizes the window. The xterm.js
  WebGL renderer can lose its GL context (browsers cap simultaneous
  contexts process-wide, so many-tile sessions can trigger this) or
  silently invalidate its glyph atlas on device-pixel-ratio changes
  and visibility transitions. Each session tile now recovers from
  context loss by re-attaching the WebGL addon (or falling back to the
  DOM renderer) and forcing a full repaint, and clears the glyph atlas
  on DPR changes and on becoming visible again. The GL context is also
  disposed explicitly when a tile is destroyed to reduce pressure on
  the per-process context cap. (#190)

## [2.2.1] — 2026-05-10

### Fixed

- Windows: the "Restart Hive" button in the daemon-stale banner now
  actually restarts hived. Previously the platform stub returned
  `restart not supported on this platform` and the relaunch never
  fired. Windows now reads `<sock>.pid`, verifies the recorded pid is
  hived.exe via `tasklist`, and TerminateProcess-es it (matching the
  unix SIGKILL fallback). Stale pidfiles whose pid was recycled to an
  unrelated process are removed without signaling. (#177)
- Windows / Linux: toggling grid mode (`Ctrl+G` / `Ctrl+Enter`) no
  longer flashes the grid then snaps back to single-session view, and
  `Ctrl+Up` / `Ctrl+Down` / `Ctrl+Left` / `Ctrl+Right` no longer feel
  reversed. The native menu's keyboard accelerators were firing
  alongside the in-window JS keyboard listener, so every shortcut ran
  twice. The native menu is now darwin-only — JS owns every shortcut
  on Windows and Linux. macOS is unchanged. (#177)
- GUI: huge-text flash on grid → zoom → session switch (regression of
  the #168 fix). Synchronously fitting in `show()` updates xterm's
  cols/rows, but xterm-webgl's renderer schedules the canvas pixel
  resize on rAF, so the next paint frame composited the stale
  (grid-cell-sized or last-zoom-sized) canvas CSS-stretched into the
  new body. `show()` now hides the body via `visibility: hidden`
  across the rAF gate, then reveals on the next frame once the
  renderer has caught up; `hide()` and `destroy()` cancel any
  in-flight reveal so the next show starts clean. (#176)

## [2.2.0] — 2026-05-09

### Added

- VT snapshot conformance corpus
  (`internal/session/testdata/conformance/`) and a `scripts/vtcapture`
  PTY-recording tool. The corpus pins the byte-exact snapshot output
  for the fixture set against the current backend (hinshun/vt10x);
  CI fails on any unintentional drift. Synthetic fixtures cover RGB,
  reverse-video, alt-screen, scrollback eviction, OSC 8, and CJK wide
  chars, with chunk boundaries declared so per-Write contracts (like
  the eviction heuristic) are exercised faithfully. This is Phase 0
  of the in-house VT emulator plan and is independently valuable as a
  regression floor.
- `HIVE_SOCKET` and `HIVE_STATE_DIR` environment variables override the
  daemon socket path and state directory respectively. Setting both
  lets you run an isolated dev daemon (and dev GUI build) alongside a
  production one without touching its sessions or registry. Export the
  variables in every process that talks to the daemon (the daemon
  itself and any client — GUI or CLI); a client without them will
  dial or spawn the platform-default daemon instead. The platform
  defaults are unchanged when the variables are unset.

### Fixed

- Restarting a Claude session before any message had been sent failed
  with `No conversation found with session ID: <uuid>`. Claude only
  writes the transcript jsonl after the first user message, so a fresh
  pinned session has no on-disk record for `claude --resume <id>` to
  find. Restart/Revive now stat the expected transcript path
  (`~/.claude/projects/<encoded-cwd>/<id>.jsonl`) and re-pin the same
  id via `claude --session-id <id>` when it doesn't exist, preserving
  the Hive entry id ↔ claude conversation id mapping.
- An isolated dev daemon (`HIVE_STATE_DIR` set) no longer reaps
  worktrees owned by the canonical/prod daemon at startup. The
  on-disk `<project>/.worktrees/` namespace is shared across daemon
  instances even when registries are isolated, so the orphan-worktree
  reclaim now runs only when `HIVE_STATE_DIR` is unset. Iso runs that
  leak their own worktrees on SIGKILL still get reaped on the next
  prod-daemon startup, matching the existing orphan contract.
- GUI: Keyboard shortcuts no longer accept both ⌘ and Ctrl on macOS.
  Platform-adaptive bindings (⌘T, ⌘N, ⌘W, ⌘1–9, etc.) now require
  ⌘ on macOS and Ctrl on Windows/Linux exclusively, matching the
  native menu accelerators. Conversely, Ctrl+\` (open OS terminal)
  is now Ctrl-only on every platform — on macOS ⌘\` is reserved for
  native window cycling, so it's no longer swallowed by the app.
- Restart: Restarting a Claude, Codex, Gemini, or Copilot session no
  longer reattaches to a sibling's conversation when multiple sessions
  share a worktree or cwd. For Claude and Gemini, Hive pins each
  session to its entry id at first launch (`--session-id <uuid>`) and
  resumes via `<agent> --resume <uuid>`. For Codex and Copilot (which
  have no flag to inject an id at launch), Hive captures the
  agent-generated session UUID from
  `~/.codex/sessions/.../rollout-*.jsonl` (codex) or
  `~/.copilot/session-state/<uuid>/workspace.yaml` (copilot) shortly
  after spawn, matching the spawn cwd to disambiguate concurrent
  sessions. The pinned id is persisted on the session metadata so
  daemon restart respawns each session against its own conversation
  rather than collapsing back to "most recent in cwd". Restart is now
  unambiguous regardless of how many siblings live in the same
  directory. Aider retains today's behavior (no resume command
  available). (#165, #172)
- GUI: Toggling between grid and single view (⌘\, ⌘[) now reliably
  returns keyboard focus to the active session. Previously the
  sidebar still showed the session as selected but keystrokes were
  dropped because xterm's internal focus flag was stale after the
  view-toggle's focusin/focusout churn — focusing the helper-textarea
  DOM node directly bypasses the stale flag and fires a real focus
  event. (#159)
- GUI: Resize no longer strands the user mid-history when the viewport
  is 1–2 lines short of the bottom. Codex (and similar TUIs) sometimes
  leave the viewport just above the bottom; the resize handler now
  treats anything within 2 lines of bottom as "at bottom" and re-snaps
  after reflow. Deliberate scrollback (3+ lines up) is still preserved.
  (#163)
- Session snapshot: 24-bit RGB foreground/background colors now
  round-trip across GUI reattach. Previously `writeColor` dropped the
  RGB-encoded `vt10x.Color` to default, so modern prompts (starship,
  p10k) and TUIs (Claude, Codex, lazygit) came back uncolored until
  the app repainted. Truecolor SGR (`38;2;R;G;B` / `48;2;R;G;B`) is
  now emitted for the RGB range; sentinels still fall through. (#144)
- Session reattach now preserves scrollback above the visible viewport.
  Lines that scrolled off the top of a running session reappear in the
  GUI's scrollback after a restart, restoring the contract that PR #141
  inadvertently broke when it switched the reattach repaint to a vt10x
  visible-screen snapshot. Up to 500 evicted rows per session are kept
  with their SGR styling intact. (#143)
- GUI: Pressing Enter while editing a session or project name in the
  sidebar now reliably commits the new name and exits edit mode,
  matching the tile-rename behavior. Previously the input could linger,
  fire `UpdateSession` twice via the blur path, or be swallowed by the
  dead-session overlay's Enter handler. (#155)

## [2.1.0] — 2026-05-07

### Added

- GUI: Restart Session command (palette + File menu) recycles the
  active session's agent process in place. The sidebar slot, name,
  color, order, and worktree are preserved; the agent is relaunched
  with its resume flag (`claude --continue`, `codex resume --last`,
  etc.) so the prior conversation is picked back up. Useful for
  picking up new skills/config without losing state.
- GUI: ⌘P duplicates the active session into the same cwd/worktree;
  ⇧⌘P opens the launcher pinned to that cwd to pick a different tool.
  The duplicate adopts the source's worktree (no nested `.worktrees/*`
  is created), shows the worktree badge in the sidebar, and the
  worktree directory is only cleaned up when the last session in it
  is killed. New entries also appear in the command palette and the
  File menu.
- GUI: in-app "Update available" banner. The desktop app now polls
  GitHub releases on load and every 6h, surfacing a banner with a
  one-click link to the release page when a newer tagged build
  exists. Manual trigger via File → "Check for Updates…". Untagged
  dev builds skip the check.

### Changed

- Sidebar: more visible selected-session styling. Selection now uses an
  18% session-color tint plus a 3px left accent bar (full row height),
  replacing the prior 6% white overlay and 2px right-edge line.

### Fixed

- GUI: after Restart Session, keyboard focus now returns to the
  resumed terminal instead of leaving the window without a focused
  element. The reattach path on `pty:disconnect` + `session:event(updated, alive)`
  now calls `focusActiveTerm()` for the active session.
- Session start: when a saved session's working directory no longer
  exists, fail with a clear error naming the missing directory instead
  of the misleading `fork/exec <shell>: no such file or directory`
  Go produces on `chdir` failure (which sent users hunting for a
  missing shell when the real cause was a deleted project directory).

## [2.0.1] — 2026-05-05

### Security

- Bump `golang.org/x/crypto` to 0.45.0, picking up fixes for two
  moderate `ssh`/`ssh-agent` advisories (panic on malformed message,
  unbounded memory consumption).
- Bump `vite` (frontend dev dependency) to 8.0.10, closing a moderate
  path-traversal advisory in optimized-deps `.map` handling.

## [2.0.0] — 2026-05-05

First stable release of the v2 native rewrite. See
[2.0.0-alpha.1](#200-alpha1--2026-05-01) and
[2.0.0-alpha.2](#200-alpha2--2026-05-02) for the full v2 feature set;
the entries below are the changes since alpha.2.

### Added

- Native OS notifications for session bells.
- Native app menu mirrors every keyboard shortcut.
- Detect session-process exit and surface it via `Alive=false`.
- Resizable sidebar.
- Command palette (Cmd+Shift+K) with keybinding overhaul, delete-project, terminal title surfacing.
- Daemon version handshake with stale-daemon banner in the GUI.
- Help menu for macOS search; launcher usage-sort + digit shortcuts; drag-reorder projects.
- Project-inherited session color gradient with random palette.
- Cmd+Backspace and click-to-position in terminal.

### Changed

- Reattach renders the visible terminal state instead of replaying bytes from the scrollback.
- Dim non-focused tiles for clearer focus.
- Palette shortcut moved from Cmd+K to Cmd+Shift+K (Cmd+K alone now opens palette only).
- Branch model: `main` is v2, `release/v1` carries v1 maintenance.

### Fixed

- Focus border tracks the actually-focused session.
- Notification clicks no longer hide Hive when it's already focused.
- Inline rename inputs no longer lose focus to other handlers.
- Don't reattach to dead sessions; reset xterm on revive.
- Surface a clear error when a session fails to start.
- Terminal links remain clickable while mouse reporting is active.
- Palette focus returns correctly after closing.
- `forceWorktree` no longer leaks into the next launcher open.
- Click-to-position no longer spams cursor-move sequences.

## [2.0.0-alpha.2] — 2026-05-02

### Added

- Per-session git worktrees (port from v1): launcher checkbox, ⌥⌘N
  shortcut, ⎇ glyph in sidebar/grid, automatic cleanup with dirty-tree
  confirmation, daemon-startup orphan reclaim.
- Drag-to-reorder sessions in the sidebar (same-project drops only).
- ⌘-click URLs in a session to open them in the default browser.
- Window position and size persisted across launches.
- Daemon log file at `~/Library/Application Support/Hive/hived.log`.

### Changed

- WebGL renderer (same as VS Code) replaces the DOM renderer for major
  typing-latency wins on older Macs.
- Cursor blink off by default; smooth-scroll animation off.
- Visible grid tile borders + session-tinted title bar.
- macOS scrollbar styling overrides "Always show scrollbars".

### Fixed

- Sessions defined as shell aliases or via fnm/nvm/asdf spawn correctly
  (agents run via `$SHELL -l -i -c <cmd>`).
- Editing a session no longer reorders sessions in sidebar/grid.
- Rename via dblclick works in grid mode and on grid tile names.
- Trackpad momentum scroll capped to ±8 lines per wheel event.
- ⌘[/] navigation works for empty projects.
- Grid layout relayouts on window resize (not just on session switch).
- Two-session grid is always side-by-side.
- Launcher: agents not detected on PATH remain clickable.

## [2.0.0-alpha.1] — 2026-05-01

First alpha of the v2 native rewrite — a desktop GUI app backed by its
own session daemon, replacing the v1 tmux + Bubble Tea architecture.

### Added

- `hived` daemon owns PTYs and persists session/project metadata across
  GUI restarts.
- Wails GUI with xterm.js: full keyboard control, font scaling,
  rename/recolor, dark theme.
- Projects group sessions, each with a working directory (native folder
  picker).
- Agent launcher for Claude, Codex, Gemini, Copilot, Aider, plain shell;
  detects which are on PATH.
- Grid view: per-project (⌘G) or all sessions (⇧⌘G) with spatial arrow
  navigation; last-row gaps absorbed.
- Multi-window (⇧⌘N) — independent windows sharing the same daemon.
- Bell notifications: unfocused sessions emitting BEL pulse in
  sidebar/grid and fire an OS notification.
- No telemetry in shipped binaries.

[Unreleased]: https://github.com/lucascaro/hive/compare/v2.10.0...HEAD
[2.10.0]: https://github.com/lucascaro/hive/compare/v2.9.0...v2.10.0
[2.9.0]: https://github.com/lucascaro/hive/compare/v2.8.0...v2.9.0
[2.8.0]: https://github.com/lucascaro/hive/compare/v2.7.0...v2.8.0
[2.7.0]: https://github.com/lucascaro/hive/compare/v2.6.0...v2.7.0
[2.6.0]: https://github.com/lucascaro/hive/compare/v2.5.0...v2.6.0
[2.5.0]: https://github.com/lucascaro/hive/compare/v2.4.0...v2.5.0
[2.4.0]: https://github.com/lucascaro/hive/compare/v2.3.0...v2.4.0
[2.3.0]: https://github.com/lucascaro/hive/compare/v2.2.1...v2.3.0
[2.2.1]: https://github.com/lucascaro/hive/compare/v2.2.0...v2.2.1
[2.2.0]: https://github.com/lucascaro/hive/compare/v2.1.0...v2.2.0
[2.1.0]: https://github.com/lucascaro/hive/compare/v2.0.1...v2.1.0
[2.0.1]: https://github.com/lucascaro/hive/compare/v2.0.0...v2.0.1
[2.0.0]: https://github.com/lucascaro/hive/compare/v2.0.0-alpha.2...v2.0.0
[2.0.0-alpha.2]: https://github.com/lucascaro/hive/compare/v2.0.0-alpha.1...v2.0.0-alpha.2
[2.0.0-alpha.1]: https://github.com/lucascaro/hive/releases/tag/v2.0.0-alpha.1
