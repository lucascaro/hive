# Sort the sidebar by recent use across projects

- **Spec:** [docs/product-specs/609-sort-the-sidebar-by-recent-use-across-projects.md](../../product-specs/609-sort-the-sidebar-by-recent-use-across-projects.md)
- **Issue:** #609
- **Status:** completed
- **PR:** #618
- **Branch:** feature/609-sort-the-sidebar-by-recent-use-across-projects

## Summary

Add a sidebar sort mode, Project (today) or Recent. Recent lists every project's sessions in one list, newest interaction first, under calendar-day headings. The daemon records and persists each session's last-interaction time. The GUI owns the mode, the ordering and the rendering.

## Research

### Relevant code: GUI (paths under `cmd/hivegui/frontend/`)

- `src/app/selectors.ts:30-48`: `orderedSessions()` is already the single "painted order" source. Consumers:
  - `nextAttentionId` (:57) and `adHocGridSessions` (:139)
  - `Sidebar.tsx:115` `keyHints`
  - `actions.ts:394` `switchToNthSession` and `actions.ts:594` `moveActiveSession` (next/prev; `reorder=true` writes `.order` at :603-617)
  - `commands.ts:365` switch-N bounds
  - `view.ts:556` status bar
  - `events.ts:603` `neighbourOf` and `events.ts:1047` boot focus
  - `MinimizedTray.tsx:73` and `grid-layout.ts:302` (grid-all)
  - Bypassing it: `grid-layout.ts:308-321` (grid-project), the Sidebar body (`Sidebar.tsx:659`, per-project `clusterSessions`) and the ⌘P finder.
- `src/components/Sidebar.tsx`:
  - `Sidebar()` is at :616-716 and `ProjectItem` at :489-573.
  - `renderRows` (:374-487) wraps `WorktreeGroup`; labels come from `project.worktree_labels[key]` (:426).
  - `SessionItem` (:253-336) uses `dragRowProps` (`src/lib/drag-row.ts:52`, always draggable).
  - `SidebarHeaderControls` (:771-815) holds the portaled `IconButton`s, the place for the mode control.
- `src/components/SessionRow.tsx:185` renders the hint `[n]` and :221 spreads the drag props.
- `src/lib/worktree-groups.ts`:
  - `worktreeKey` is at :45-49.
  - `clusterSessions` (:94-121) assumes one project per call (:53).
- `src/store/store.ts`:
  - `minimized` is not persisted (:103, :533).
  - `minimizedProjects` and `collapsed` are persisted per daemon (:407-452).
  - The persisted-pref pattern (`SHOW_ARCHIVED_STORAGE_KEY`, `setShowArchived` :1416) is from #608.
- `src/components/GridView.tsx:53-63`: the signature includes `gridScopeSessions()` ids and re-tiles on any order change. `setView` (`src/app/view.ts:499-505`) is the grid entry point. No snapshot exists today.
- `src/lib/ideas.ts:17` `relativeAge` is the only time helper; no calendar-day bucketing exists.
- `src/lib/session-finder.ts:111-146`: the ⌘P `recencyOrder` is built from nav (focus) history. It is not reusable: the spec forbids focus as a signal.
- `src/app/session-term.ts:785-803`:
  - `_writePty` sends to `WriteStdin`.
  - `term.onKey` and the DOM `paste` event call `noteUserInput` (`events.ts:317`), which today only clears attention.
  - The custom key handler writes (~631-700), `term.paste()` for Ctrl+Shift+V (:735) and the image paste (:743) bypass `onKey`.

### Relevant code: daemon

- The attach `FrameData` path goes `internal/daemon/daemon.go:2794` → `Session.Write` (`internal/session/session.go:567`).
  - That stream also carries xterm's automatic replies: DA, CPR, and focus-in/out `\e[I`/`\e[O` under `?1004h`.
  - So stamping there would bump on focus, which the spec forbids. Typing has to be reported by the GUI.
- `Registry.SendToSession` (`internal/registry/deliver.go:111`) has one success path for dictation, the message sheet, `hived msg`, and agent-to-agent through `SendFromSession` (:440 → :472). Delivery is an inbox, an ACP prompt, typing into the PTY, or a queue.
- ACP:
  - `FramePromptAcp` handler: `daemon.go:2085` → `PromptACPTurn` (`internal/registry/acp.go:756`); it carries an origin. The create-time opening prompt (`acp.go:345`) must not count.
  - Permission answers: `daemon.go:2146` → `AnswerPermission` (`acp.go:718`).
- Plan review: `daemon.go:2621` → `ResolvePlanReview` (`internal/registry/planreview.go:139`). Timeout and no-client finishes (`planreview.go:120`, `registry.go:1098`) must not count.
- Wire and persistence:
  - `SessionInfo` (`internal/wire/control.go:215`) has `Created` (RFC 3339, persisted). The TS `SessionInfo` (`src/app/state.ts:28`) does not declare it.
  - `FocusedAt` (`control.go:281`, in memory, focus-driven) is not reusable.
  - `persistEntryLocked` (`registry.go:2351`) → `writeJSONDurable` (`persist.go:187`, fsync) is "never per output byte". `writeAtomic` (`persist.go:120`) is the cheap variant.
  - `metaFromEntry` / `entryFromMeta` (`registry.go:2361-2400`) are guarded by `TestEntryMetaRoundTripCoversEveryField`.
  - `TestMetaFileUnchangedByState` (`state_test.go:328`) requires that agent state never touches `session.json`.
- Events:
  - Narrow `session:event` kinds (`title`, `attention`, `state`, `focus`; `control.go:665-690`) go through `broadcastLocked` (`internal/registry/events.go:68`). The GUI handles each kind in `app/events.ts:1080+`.
  - `focusRepeatWindow` (`internal/registry/hud.go:25`) is the only existing coalescing pattern. `SetFocused` makes stamps strictly increasing (`hud.go:49-53`).
- `buildinfo.DaemonContract` is 44 (`internal/buildinfo/contract.go:372`). A new request frame plus a new `SessionInfo` field means a bump to 45.

### Constraints

- An older daemon would drop the GUI's interaction report, which is why the contract bump is needed.
- A durable write per keystroke is too expensive, so the daemon throttles. `Close` must flush a pending stamp.
- Number hints and ⌘N count from `orderedSessions()`, which includes minimized sessions on purpose for the tray. Recent hides minimized rows, so this has to be decided (see the Decision log).
- The grid needs an explicit snapshot to stay put while open; today it re-tiles on every order change.

### Prior lessons

- Brain:
  - "recency sidebar": no hits.
  - "session input timestamp": the only near hit (`heal-state-reports-by-replaying-keyed-edges`) is tangential. It reinforces using the daemon's receipt clock, never a client clock.
  - Project lesson from #608 (`hive-daemon-replies-are-requester-only`): cross-window freshness has to ride a broadcast `session:event`, not a reply frame. That fits a new broadcast kind for interaction stamps.
- Decision records: no accepted records. `docs/decisions/20261210-session-recency-means-user-interaction-never-agent.md` is **proposed** (from the #609 brainstorm). This plan follows it.

### Conventions card

- Build: `./build.sh`
- Lint:
  - `(for os in darwin linux windows; do GOOS=$os go vet ./... || exit 1; done)`
  - `npx biome ci .` and `npm run typecheck` (in `cmd/hivegui/frontend`)
  - `scripts/ui-lint.sh`
- Tests: `scripts/test.sh` (go · unit · dom · e2e); `npm run test:e2e:real` for the real-daemon suite.
- Conventions this feature touches:
  - Keybinding policy:
    - The binding goes in `lib/bindings.ts` and the command in `app/commands.ts`.
    - Add a help row in `lib/shortcuts.ts` and a README Keybinds row.
    - Update the parity tests (`keymap-parity`, `shortcut-labels-parity`, `commands.test` order).
    - The every-shortcut sweep covers the binding automatically.
  - Wire: `snake_case` JSON tags. Update the GUI (`app_calls.go`), `hived-ws-bridge` and `testclient` in lock-step, plus any JS `snake_case ?? camelCase` readers.
  - Bump `DaemonContract` with a history entry. Never bump `PROTOCOL_VERSION`.
  - Atomic registry writes only. `TestEntryMetaRoundTripCoversEveryField` must cover the new field.
  - Add a changeset (added, minor), a `site/features.json` entry (Unreleased), and README updates.
  - Run local Playwright with `CI=1`. E2E stays isolated via `HIVE_SOCKET`/`HIVE_STATE_DIR`.

## Approach

The work splits in two.

- **The daemon records interaction time.** It owns the persisted per-session interaction stamp, so the order survives a GUI reload and a daemon restart, and every window sees the same order. It stamps through one registry chokepoint, `Registry.NoteInteraction(id)`, and stamps only on the paths the spec lists.
- **The GUI owns the sort mode.** It owns the mode, the ordering, the headings and the grid snapshot. The mode is a branch inside `orderedSessions()`, which is already the single "painted order" every navigation consumer reads, so ⌘1–9, next/prev, ⌘B, the status bar and the grid follow it without further change.

**Why the GUI reports typing instead of the daemon stamping attach input.** The attach `FrameData` stream also carries xterm's automatic replies, including focus-in/out (`\e[I` / `\e[O` under `?1004h`). The daemon cannot tell those bytes from keystrokes. If it stamped on that stream, focusing a session would bump it, which the spec forbids (criterion 4). The GUI already has a hook that sees only real user input (`noteUserInput`, fed by `term.onKey` and the DOM `paste` event), so it reports typing through a new control request. The daemon's clock does the stamping, never the client's.

### Daemon

1. **The stamp.** Add `Entry.lastInteraction time.Time` to the registry entry. It is persisted as `MetaFile.LastInteraction` (RFC 3339 nano, omitempty) and exposed as `wire.SessionInfo.LastInteraction` (`json:"last_interaction,omitempty"`).
2. **`noteInteractionLocked(e *Entry) bool`** is the only writer. `Registry.NoteInteraction(id string) bool` is a thin wrapper that takes `r.mu` and calls it, modelled on `SetFocused` (`hud.go:38-55`). Callers that already hold `r.mu` (`AnswerPermission`, `ResolvePlanReview`) call the `Locked` form, so neither can deadlock.
   - Under `r.mu`, the stamp is the daemon's `now`, forced strictly increasing across all sessions (the same trick as `SetFocused`, `hud.go:49-53`), so two sessions never tie.
   - **Coalescing.** When the target is already the most recently stamped session, and its stamp is less than 1 second old, the call does nothing. Continuous typing then costs at most one durable write and one broadcast per second. Typing that alternates between two sessions is never skipped, because each call moves the top.
   - **Persisting.** Every accepted stamp is broadcast at once as a new narrow `session:event` kind, `interaction`, carrying the session. The durable write (`persistEntryLocked`) runs at most once per second per session: a stamp inside that window only marks the entry dirty. A dirty entry is written by a one-shot timer when its window ends, by its next stamp, and by `Close`. A crash loses at most one second of recency for one session. When the coalescing rule skips a stamp, the in-memory time can lag real typing by up to one second; tests do not assert a refreshed stamp inside the window. This keeps fsyncs under `r.mu` rate-limited even when typing alternates between sessions A and B. The `interaction` kind is additive: older clients ignore unknown kinds, and the `control.go` kind comment says so, as it does for `title`.
   - Never called from state, output, focus, attach or resize, so `TestMetaFileUnchangedByState` still holds.
3. **Callers. Each stamps only after a successful user-facing action.**
   - **Typing and paste.** A new control frame, `FrameNoteInteraction {session_id}`, has a handler that calls `NoteInteraction`.
     - It is accepted only on full control connections.
     - It is refused on a session's restricted connection, so an agent cannot bump itself. The default refusal in `sessionModeFrames` (`daemon.go:1523`) already does this, so it needs a test, not code.
     - It is refused on plugin connections, through a new entry in `pluginRefusedFrames` (`daemon.go:1548`), and documented in `docs/plugins.md`.
     - An unknown session id returns an error reply. It never panics.
   - **Sends (dictation, the GUI message sheet, `hived msg`, agent-to-agent).** `Registry.SendToSession` stamps when the text is actually delivered, per the operator's answer "when delivered":
     - the inbox, ACP-prompt and typed-into-PTY branches stamp at their success point;
     - the queued branch does not stamp at enqueue. `drainOne` (`deliver.go:294-325`) pops the message and calls `sess.Write` outside `r.mu`; it stamps through the unlocked `NoteInteraction` wrapper, only after that write succeeds. A failed write, which is only logged today, does not stamp.
     - The ACP branch of `SendToSession` stamps for any origin, including a principal (agent) origin. That is the "message from another session" case, so it must stamp. Only the `FramePromptAcp` composer handler filters origin: user prompts stamp; plugin and workflow prompts do not.
     - Agent-to-agent comes through `SendFromSession`, which calls `SendToSession`.
   - **ACP composer prompts.** The `FramePromptAcp` handler stamps after `PromptACPTurn` succeeds, only when the origin is the user. Plugin-origin prompts do not stamp. The create-time opening prompt (`acp.go:345`) never goes through this handler, so it never stamps.
   - **Permission answers.** `Registry.AnswerPermission` stamps on success.
   - **Plan review.** `Registry.ResolvePlanReview` stamps only when it returns true, which is the user's answer. A timeout or no-client finish never stamps.
4. **Contract.** Bump `buildinfo.DaemonContract` from 44 to 45, with a history entry. An older daemon would silently drop the GUI's typing reports. `PROTOCOL_VERSION` is unchanged.
5. **Clients in lock-step.**
   - `cmd/hivegui/app_calls.go` gets a `NoteInteraction(id)` bridge method.
   - `cmd/hived-ws-bridge/main.go` passes it through.
   - `internal/wire/testclient` gets the same.

### GUI (`cmd/hivegui/frontend/`)

6. **Types and events.**
   - `SessionInfo` in `src/app/state.ts` gains `created?` and `last_interaction?`, read through the existing `snake_case ?? camelCase` helpers.
   - `src/app/events.ts` handles the `interaction` kind by upserting the session, the same way as the `state` and `title` kinds.
7. **Typing report.** In `src/app/events.ts`, `noteUserInput(id)` also calls `reportInteraction(id)`, a client-side throttle (at most once per second per session, leading edge) around `bridge.NoteInteraction`. `src/app/session-term.ts` adds explicit `noteUserInput` calls where xterm's `onKey` does not fire:
   - the custom key handler's own `_writePty` writes (Shift+Enter, line-edit keys, `\x15`);
   - `term.paste()` for Ctrl+Shift+V;
   - the image-paste key.
   Focus, attach and resize call nothing.
8. **Mode state.** `src/store/store.ts` adds:
   - `sidebarSort: 'project' | 'recent'`, persisted as `hive.sidebarSort` with `readStorage` / `writeStorage` and defaulting to `'project'`;
   - `setSidebarSort`;
   - `gridOrder: string[] | null`, for the grid snapshot.
   `src/app/sidebar-sort.ts` (new) holds the `toggleSidebarSort()` action, which also flashes "Sidebar: Recent" or "Sidebar: by project".
9. **Pure ordering.** `src/lib/recent-order.ts` (new) has two functions.
   - **`recentOrder(sessions)`.**
     - Groups by project plus `worktreeKey` (a single session is a group of one).
     - Each group's time is the newest of its members' `last_interaction ?? created`.
     - Groups sort newest first; ties break on id, so the result is deterministic.
     - Members inside a group keep their manual cluster order, so a group never reshuffles internally.
   - **`dayBucket(ts, now)`** returns `today`, `yesterday`, `week` (2–7 local calendar days ago) or `older`. It compares local midnights, not 24-hour spans.
10. **Selectors** (`src/app/selectors.ts`).
    - `orderedSessions()` returns `recentOrder(all sessions)` in Recent and today's list in Project. It still includes hidden sessions, because the tray chips and grid scopes filter for themselves.
    - **New `numberedSessions()`** is `orderedSessions().filter(s => !isSessionHidden(s.id))`.
      - It is used by `keyHints` (`Sidebar.tsx:115`), `switchToNthSession` (`actions.ts:394`) and the switch-N bounds check (`commands.ts:365`).
      - Operator decision: ⌘1–9 always skips minimized sessions, and sessions of minimized projects, in **both** modes, so the numbers match the visible rows.
      - Rows a collapsed project hides are unchanged.
    - Next/prev already skips hidden sessions (`moveActiveSession`), so it needs no change.
11. **Recent rendering.**
    - `src/components/RecentList.tsx` (new) renders inside `#projects` when the mode is Recent, in place of `visible.map(ProjectItem)` in `Sidebar()`.
      - It renders one `<ul>` under bucket headings, and a heading with no rows is not rendered.
      - Rows reuse `SessionItem` / `SessionRow`, with a new `projectName` prop that shows the project's name and colour swatch on the row.
      - Worktree groups reuse `WorktreeGroup`, with the label taken from the group's own project's `worktree_labels`.
      - No drag props are passed.
      - Hidden sessions (`isSessionHidden`) are not rendered.
    - The minimized-project tray stays, so a minimized project can still be restored. `ProjectCard` (with its minimize button) does not render, so project minimize is not offered.
    - The #608 Archived section is a separate portal below `#projects` and stays at the bottom with no change.
12. **Reorder off.** `moveActiveSession(delta, reorder=true)` returns early in Recent and flashes "Reordering is off in Recent sort". Drag is already absent because no drag props are passed.
13. **Other `orderedSessions()` consumers in Recent.** These follow the live Recent order on purpose, because each one reads the order the user currently sees:
    - ⌘B next-attention (`selectors.ts:57`);
    - the status-bar name (`view.ts:556`);
    - next/prev (`actions.ts:594`, :631);
    - the minimized-tray chip order (`MinimizedTray.tsx:73`);
    - boot or after-removal focus (`events.ts:1047`), which picks the Recent top;
    - `neighbourOf` (`events.ts:599`) outside grid-select.
    The ad-hoc grid-select view (`adHocGridSessions`, `selectors.ts:139`, and `neighbourOf`'s grid-select branch) uses the grid snapshot below, so selected tiles never reorder mid-selection.
14. **Grid snapshot.**
    - `setView` (`src/app/view.ts:499`), when entering any grid scope in Recent, stores `gridOrder` as the ids of `gridScopeFor(scope)` at that moment.
    - `gridScopeFor` (`src/app/grid-layout.ts:300-321`) orders by `gridOrder` when it is set. Ids not in the snapshot (new sessions) go at the end, and ids no longer present drop out.
    - `grid-project` uses `recentOrder` for its members in Recent, per the operator's answer that both scopes use Recent.
    - `adHocGridSessions` (grid-select) applies the same snapshot.
    - Leaving the grid, or switching mode, clears `gridOrder`.
    - The tile signature in `GridView` then stays stable while the grid is open, so an interaction moves no tile.
15. **Control and command.**
    - Command `toggle-sidebar-sort`, titled "Toggle Sidebar Sort: Project / Recent", goes in `src/app/commands.ts`.
    - Default chord: ⇧⌘R on macOS, and Ctrl+Alt+Shift+R (plus the `[KeyR]` code form) elsewhere, in `src/lib/bindings.ts`.
    - Help row in the View group of `src/lib/shortcuts.ts`: "Sidebar: sort by project or by recent use".
    - Sidebar control: an `IconButton` in `SidebarHeaderControls` (`Sidebar.tsx:771-815`).
      - It uses a new `clock` icon (Lucide `clock`, added to `src/lib/icon-sprite.ts` per `docs/design-docs/ui/` icon rules).
      - It has `aria-pressed` and a tooltip/label that includes `useShortcutLabel('toggle-sidebar-sort')`.
    - No native menu item, so no `MENU_COMMANDS` or `menu_darwin.go` change.
16. **Docs and release notes.**
    - README: a Keybinds row, and a paragraph on the Recent sort and on what counts as an interaction.
    - `.changesets/sidebar-recent-sort.md` (added, minor, issue 609).
    - `site/features.json` entry, `since: "Unreleased"`.
    - `docs/plugins.md`: `last_interaction` in the `SessionInfo` field list, and `FrameNoteInteraction` among the plugin-refused verbs. `plugins/sdk/hive-plugin.mjs`, and any plugin `.mjs` that mirrors `focused_at`, gains `last_interaction`.
    - `DESIGN.md` gets one line under the registry's persisted session metadata: the interaction stamp and its "user input only" rule. That is a persistence rule, so it counts as structural.

### Files to change

0. `internal/wire/frame.go`: the `FrameNoteInteraction` constant, its control-frame set entry (~:370) and its name/constructor switch entry (~:513).
1. `internal/wire/control.go`: `SessionInfo.LastInteraction`, `FrameNoteInteraction` plus its request struct, and the `SessionEventInteraction` kind.
2. `internal/registry/registry.go`:
   - `Entry.lastInteraction`, the last-stamped id and time, and `NoteInteraction`;
   - `metaFromEntry` / `entryFromMeta`;
   - the `SessionInfo` builder.
3. `internal/registry/persist.go`: `MetaFile.LastInteraction`.
4. `internal/registry/deliver.go`: stamps at the success points of `SendToSession` and in `drainOne`.
5. `internal/registry/acp.go`: the stamp in `AnswerPermission`.
6. `internal/registry/planreview.go`: the stamp in `ResolvePlanReview` when it returns true.
7. `internal/daemon/daemon.go`:
   - the `FrameNoteInteraction` handler, and its `pluginRefusedFrames` entry;
   - the user-origin stamp in the `FramePromptAcp` handler.
8. `internal/buildinfo/contract.go`: 44 → 45, with a history entry.
9. `cmd/hivegui/app_calls.go`: `NoteInteraction`.
10. `cmd/hived-ws-bridge/main.go`: pass-through.
11. `internal/wire/testclient/*.go`: `NoteInteraction`.
12. `cmd/hivegui/frontend/wailsjs/go/main/App.{js,d.ts}`: regenerated binding.
13. `src/bridge.ts`: the `NoteInteraction` export.
14. `src/app/state.ts`: the `created` and `last_interaction` fields.
15. `src/app/events.ts`: the `interaction` kind handler and `noteUserInput` → `reportInteraction`.
16. `src/app/session-term.ts`: explicit `noteUserInput` on the custom key writes, `term.paste` and image paste.
17. `src/store/store.ts`: `sidebarSort`, `setSidebarSort`, `gridOrder`.
18. `src/app/selectors.ts`: the mode branch and `numberedSessions()`.
19. `src/app/actions.ts`: `switchToNthSession` uses `numberedSessions`, and reorder is blocked in Recent.
20. `src/app/commands.ts`: the `toggle-sidebar-sort` command, and the switch-N bound via `numberedSessions`.
21. `src/app/view.ts`: the grid snapshot on enter, cleared on leave.
22. `src/app/grid-layout.ts`: `gridScopeFor` honours the snapshot, and grid-project uses Recent.
23. `src/components/Sidebar.tsx`: the mode branch, `keyHints` via `numberedSessions`, and the header control.
24. `src/components/SessionRow.tsx`: an optional `projectName` / colour swatch.
25. `src/lib/bindings.ts`, `src/lib/shortcuts.ts`: the binding and the help row.
26. `src/lib/icon-sprite.ts`: the `clock` icon.
27. `src/theme/components/sidebar.css` (or the matching file): bucket heading and project-label styles, tokens only.
28. `test/e2e/wails-mock.ts`: `NoteInteraction` emits an `interaction` event with a mock clock.
29. Bridge mocks in dom tests that enumerate bridge exports: add `NoteInteraction`.
30. `README.md`, `DESIGN.md`, `site/features.json`, `docs/plugins.md`, `plugins/sdk/hive-plugin.mjs` (plus plugin `.mjs` mirrors of `SessionInfo`).
31. `src/app/selectors.ts` `adHocGridSessions` and `src/app/events.ts` `neighbourOf`: grid-select reads the snapshot.

### New files

- `src/lib/recent-order.ts`: `recentOrder`, `dayBucket`.
- `src/app/sidebar-sort.ts`: the `toggleSidebarSort` action.
- `src/components/RecentList.tsx`: the Recent-mode sidebar body.
- `.changesets/sidebar-recent-sort.md`.
- The tests below.

### Tests

**Go**

- `internal/registry/interaction_test.go`:
  - `TestNoteInteraction_StampsPersistsAndBroadcasts`: the stamp is set, `session.json` carries it, and one `interaction` event is broadcast.
  - `TestNoteInteraction_CoalescesWhileTopWithinWindow`: a second call within 1 second on the top session does nothing, with no event and no write.
  - `TestNoteInteraction_AlternatingSessionsNeverCoalesce`: A, B, A within 1 second ends with A on top.
  - `TestNoteInteraction_StrictlyIncreasing`: no two sessions ever have equal stamps.
  - `TestNoteInteraction_SurvivesRegistryReload`: reopening the registry from the state dir keeps the stamps (criterion 6, daemon restart).
  - `TestFocusAttachResizeDoNotStamp`: `SetFocused` and resize leave `lastInteraction` unchanged.
- `internal/registry/deliver_test.go`:
  - `TestSendToSession_TypedDeliveryStamps` (dictation and message-sheet path).
  - `TestSendFromSession_StampsTarget` (agent-to-agent, criterion 5).
  - `TestSendToSession_QueuedStampsOnDrainNotEnqueue`.
  - `TestSendToSession_FailedDeliveryDoesNotStamp`.
  - `TestDrainOne_FailedWriteDoesNotStamp`.
  - `TestSendToSession_AcpPrincipalOriginStamps`.
- `internal/registry/interaction_test.go`, more cases:
  - `TestNoteInteraction_PersistRateLimitedAndFlushedOnClose`: a second stamp within 1 second broadcasts but does not write; `Close` writes the dirty entry.
  - `TestNoteInteraction_UnknownIDNoPanic`.
  - `TestAnswerPermissionAndPlanReview_NoDeadlock`, run under `-race` with a timeout.
- `internal/registry/acp_test.go`: `TestAnswerPermission_Stamps` (UI prompt answer, criterion 5).
- `internal/registry/planreview_test.go`: `TestResolvePlanReview_StampsOnUserAnswer` and `TestPlanReviewTimeout_DoesNotStamp`.
- `internal/registry`: extend `TestEntryMetaRoundTripCoversEveryField`, which covers the new field. `TestMetaFileUnchangedByState` must still pass.
- `internal/daemon/daemon_test.go`:
  - `TestNoteInteractionFrame_ControlConnStamps`.
  - `TestNoteInteractionFrame_RestrictedAndPluginRefused`.
  - The frame-table and every-frame-is-named test in `internal/wire`, if one exists, covers the new frame.
  - `TestPromptAcp_UserOriginStamps_PluginOriginDoesNot`.
- The `daemon-contract` self-test passes with the bump.

**Frontend unit**

- `test/unit/recent-order.test.ts`:
  - newest first across projects;
  - falls back to `created`;
  - a worktree group stays adjacent and is placed by its newest member;
  - a group's internal order is stable;
  - same-key sessions in two projects are not merged;
  - deterministic ties.
- `test/unit/day-bucket.test.ts`:
  - local-midnight boundaries for Today, Yesterday, 2 days (Last 7 days), 7 days (Last 7 days), 8 days (Older);
  - a DST-crossing week (run with `TZ` pinned).

**DOM**

- `test/dom/sidebar-recent.test.tsx`:
  - the default mode is Project and renders as today (criterion 1);
  - Recent renders the bucket headings and hides empty ones (criterion 7);
  - rows show the project name;
  - no row is draggable and no project minimize button exists;
  - minimized sessions are absent;
  - an `interaction` event moves the bottom row to the top under Today, live (criterion 3);
  - switching back to Project restores manual order, collapse and minimize state (criterion 12).
- `test/dom/recent-nav.test.ts`:
  - in Recent, ⌘1 is the top row, hints match the visible rows, and minimized sessions are skipped;
  - next/prev walks the Recent order;
  - focus, click, ⌘N and next/prev send no `NoteInteraction` and leave the order unchanged (criteria 4 and 9);
  - Project-mode ⌘N skips minimized sessions (operator decision).
- `test/dom/interaction-report.test.ts`:
  - `onKey`, the DOM paste, the custom-key writes, `term.paste` and image paste each call `NoteInteraction`, throttled to once per second;
  - focus, attach and resize do not call it.
- `test/dom/recent-consumers.test.ts`:
  - in Recent, closing the active session focuses its Recent-order neighbour, and a boot with no active session picks the Recent top;
  - ⌘B cycles in Recent order;
  - grid-select tiles do not reorder on an `interaction` event.
- `test/dom/grid-recent-snapshot.test.tsx`:
  - a grid opened in Recent is in Recent order, for both scopes;
  - an `interaction` event while it is open changes no tile order;
  - a new session appends at the end;
  - closing and reopening re-snapshots (criterion 10).
- `test/dom/sidebar-sort-persist.test.ts`: the mode survives `resetStore` / a reload (criterion 2), and the control shows the derived key.
- Updated parity and order tests: `keymap-parity.test.ts` (approved delta), `shortcut-labels-parity.test.ts`, `commands.test.ts`, `bindings.test.ts` (chord pin, no collision), and any minimize test that pins Project-mode ⌘N numbering with minimized sessions.

**E2E**

- `test/e2e/recent-sort.spec.ts` (mock):
  - toggle via the palette and via ⇧⌘R;
  - typing into the bottom session moves it to the top;
  - the mode and order hold after `page.reload()` (criteria 2, 3 and 6, GUI reload).
- The every-shortcut sweep picks up the binding automatically.
- `test/e2e-real/recent-sort.spec.ts` (real daemon): type into the bottom of three sessions and it moves to the top. A Go reload test covers the daemon-restart half of criterion 6.

### Verification

- `go test ./internal/registry/ -run 'Interaction|SendToSession|SendFromSession|AnswerPermission|PlanReview|EntryMeta|MetaFileUnchanged'`
- `go test ./internal/daemon/ -run 'NoteInteraction|PromptAcp'`
- `scripts/check-daemon-contract.sh origin/main HEAD`
- From `cmd/hivegui/frontend`:
  - `npx vitest run test/unit/recent-order.test.ts test/unit/day-bucket.test.ts test/dom/sidebar-recent.test.tsx test/dom/recent-nav.test.ts test/dom/interaction-report.test.ts test/dom/grid-recent-snapshot.test.tsx test/dom/sidebar-sort-persist.test.ts`
  - `CI=1 npx playwright test test/e2e/recent-sort.spec.ts test/e2e/every-shortcut.spec.ts`
- `npm run test:e2e:real -- recent-sort`
- The full conventions-card run: build, lint (three GOOS), `biome ci`, typecheck, `ui-lint`, `scripts/test.sh`, `test:e2e:real`.
- Mutation checks: each of these must turn a named test red.
  - Remove the `NoteInteraction` call in `deliver.go`.
  - Stamp on `SetFocused`.
  - Drop the `gridOrder` read.

### Risks and open questions

- **Durable write cost.** A held key costs one fsync per second per session. That is bounded by the coalescing rule, and the alternating case is bounded by how fast a user can switch sessions.
- **Re-render cost.** A live reorder re-renders the Sidebar list, and `SessionItem` memo keys stay per id. `useRevealActiveRow` may scroll when the active row moves to the top; that is acceptable, since it is the row being typed into.
- **Interaction from another window** (typing in window A) reorders window B's sidebar through the broadcast. That is intended.
- **Changed Project-mode behaviour.** ⌘N numbering now skips minimized sessions (operator decision), which changes today's Project-mode behaviour. Some existing tests may pin the old numbering. They are updated, and the change gets a line in the changeset.
- **`hived msg` from a script** bumps its target. The spec accepts this.
- **Alternative ruled out: stamping on attach `FrameData`** (focus-in/out bytes make it bump on focus).
- **Alternative ruled out: a GUI-only timestamp in localStorage** (it does not survive across windows or a daemon-side restore, and uses the client clock).
- **Alternative ruled out: reusing `FocusedAt`** (focus-driven and in memory only).

## Decision log

- 2026-12-11 — Default chord ⇧⌘R (Ctrl+Alt+Shift+R elsewhere): operator answer (Phase 3Q); both chords unbound today.
- 2026-12-11 — ⌘1–9 always skips minimized sessions, in both modes, so numbers match the visible rows: operator answer ("always skip minimized, numbers match the order of visible sessions in the sidebar"). Changes Project-mode numbering.
- 2026-12-11 — Both grid scopes (all, project) use Recent order while Recent is on: operator answer.
- 2026-12-11 — A queued message stamps its target when delivered, not at enqueue: operator answer.
- 2026-12-11 — Assumption: the GUI reports typing through a control frame; the daemon stamps with its own clock (attach stream carries focus-in/out bytes, so stamping there would bump on focus).
- 2026-12-11 — Plan approved by operator (chat).
- proposed records: none — the direction-setting decision (recency = user interaction only) is already proposed as docs/decisions/20261210-session-recency-means-user-interaction-never-agent.md.
- 2026-12-11 — The stamp is Unix ms in an `int64` (wire `last_interaction`), not `time.Time`: mirrors `focused_at`, compares without parsing in JS, and `omitempty` drops it for a never-touched session.
- 2026-12-11 — The sidebar's sort button runs the command through `command-registry` rather than importing `sidebar-sort`: that chain reaches `grid-layout.ts`, which builds a ResizeObserver at import time and broke every jsdom suite that mounts the sidebar.

## Progress

- 2026-12-11 — Daemon side committed (f36ab081): stamp, NOTE_INTERACTION, callers, DaemonContract 45.
- 2026-12-11 — GUI committed (48f5e42e): Recent mode, day buckets, numbering, grid snapshot, typing reports; unit, DOM, mock e2e and real-daemon e2e specs green.
- 2026-12-11 — Docs: README, changeset, features.json, DESIGN.md, plugins doc + SDK mirrors.

## Second opinion

- Round 1 — verdict: revise; confidence 7; 6 must-fix (Locked-caller deadlock, drainOne stamp placement, frame.go missing, plugin docs/SDK/pluginRefusedFrames, orderedSessions consumers + grid-select snapshot, ACP principal-origin test). All 6 applied.
- Round 2 — verdict: approve; confidence 8; no must-fix. Applied nice-to-have: one-shot timer flush and stamp-lag wording inside the coalescing window.

## PR convergence ledger

- **2026-12-11 iter 1** — verdict: COMMENT; mergeable: MERGEABLE; findings_hash: be2370a357d513e615e354595041f41e860ae35c70d5b67cd415e589f9b4e459; threads_open: 0; action: escalated:risky-fix-needs-human-decision; head_sha: 64683e0b.
- **2026-12-11 iter 2** — verdict: REQUEST_CHANGES; mergeable: MERGEABLE; findings_hash: fab552d44a27026e04d06ecd9e2df88c5c492ff23728c1023255faba394699da; threads_open: 13; action: escalated:risky-fix-needs-human-decision; head_sha: 915a1456.
- **2026-12-11 iter 3** — verdict: APPROVE; mergeable: MERGEABLE; findings_hash: empty; threads_open: 0; action: stop; head_sha: 7ead6e97.
- **2026-12-11 iter 4** — verdict: APPROVE; mergeable: MERGEABLE; findings_hash: empty; threads_open: 0; action: stop; head_sha: a19ab53e.

## Gate verdict

- **2026-12-11** — verdict: NEEDS_FOLLOWUP; phase: —; checks: 9 passed / 0 failed / 3 followups; followups: none (closed on the branch); one-line: criteria 5, 6, 11 were met by the code but lacked the tests that prove them (frame-level dictation delivery, restart/reload order identity, Archived at bottom in Recent).
  - 2026-12-11 dimensions:
    - acceptance — NEEDS_FOLLOWUP — 5: dictation covered only via registry SendToSession; 6: restart/reload tests asserted stamp/mode, not order+headings; 11: no Archived-at-bottom test
    - non-goals — PASS — Project path unchanged; ⌘P finder reads raw sessions; stamps only from NOTE_INTERACTION, user-origin PROMPT_ACP, AnswerPermission, ResolvePlanReview, delivered SendToSession
    - doc accuracy — PASS — README, changeset, features.json, shortcuts row, DESIGN, plugins.md, SDK copies identical, DaemonContract 45
    - decision records — PASS — hs-decision check: 0 rules; no accepted records
  - 2026-12-11 Progress: follow-ups closed in 0c2a514a — TestSendToSessionFrame_UserDeliveryStamps, TestInteractionStamps_SurviveDaemonRestart, e2e-real reload order+headings identity, mock e2e Archived-at-bottom; all pass.
- **2026-12-11** — verdict: PASS; phase: —; checks: 12 passed / 0 failed / 0 followups; followups: none; one-line: every success criterion has implementing code and a passing test; non-goals untouched; docs match the code.
  - 2026-12-11 dimensions:
    - acceptance — PASS — criteria 1–12 each cited with code + passing test (Go -race registry/daemon, vitest, mock e2e, e2e-real recent-sort)
    - non-goals — PASS
    - doc accuracy — PASS
    - decision records — PASS — no accepted records
  - 2026-12-11 proposed records: none — the recency decision is already proposed as docs/decisions/20261210-session-recency-means-user-interaction-never-agent.md
