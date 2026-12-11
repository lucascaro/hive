# Show archived sessions in the sidebar and restore them from there

- **Spec:** [docs/product-specs/608-show-archived-sessions-in-the-sidebar-and-restore.md](../../product-specs/608-show-archived-sessions-in-the-sidebar-and-restore.md)
- **Issue:** #608
- **Status:** completed
- **Branch:** feature/608-show-archived-sessions-in-the-sidebar
- **PR:** #612

## Summary

Spec 518 shipped archive, but archived sessions are reachable only through a palette modal. This plan adds a persisted "Show archived" toggle and an Archived section at the bottom of the sidebar, with a Restore button on each row. It is a GUI-only change: the wire, daemon and registry stay as they are.

## Research

`F` = `cmd/hivegui/frontend/src`.

### Relevant code

- **Wire.** `internal/wire/control.go:550-559` defines `ArchivedSessionInfo{session_id, name, color, agent, project_id, project_name, worktree_branch, archived_at}`. The TS mirror is `F/app/state.ts:187-196`.
- **Daemon.** `internal/daemon/daemon.go:1973,1993,2020,2031,2057` answers list, archive, unarchive and delete with `archived:list`, written **only to the requesting connection**. Other windows don't hear it. The live session's removal is broadcast as a `session:event` `removed`. An unarchive reaches other windows only as a broadcast `session:event` `added`: `session:restored` goes to the asking window alone (`daemon.go:2023`). This was corrected at review iteration 1; the first draft said `session:restored` was broadcast.
- **Frontend data.**
  - `F/app/events.ts:1039` handles `archived:list` by calling `onArchivedList` (`F/app/archive.ts:71`), which calls `setArchived` (`F/store/store.ts:1403`). The slice is `archived` (store.ts:153, "newest first").
  - The only fetch is `refreshArchived()` (`F/app/archive.ts:37`), called from `openArchivedSessions` (`F/app/modals/archived-sessions.ts:29-33`). **Nothing fetches at boot.**
  - `unarchiveSession(id)` (`F/app/archive.ts:60`) is what the modal's Unarchive button calls, after closing the modal.
- **Sidebar.**
  - `F/components/Sidebar.tsx:616` `Sidebar()` renders project cards into `#projects` and portals minimized-project chips into `#minimized-projects`, with a `useLayoutEffect` toggling `.hidden` on the container (:649-651).
  - The DOM order is `#projects`, then `#minimized-projects`, then `footer#sidebar-hints`, in `cmd/hivegui/frontend/index.html:100-113`.
- **Reusable pieces.**
  - The modal's `ArchivedRow` (`F/components/modals/ArchivedSessions.tsx:~165-210`).
  - `relativeAge` (`F/lib/ideas.ts:17`).
  - `agentCode` (`F/components/SessionRow.tsx:150`, private).
  - `useCollapseTransition` and `COLLAPSE_MS` (`F/lib/use-collapse.ts`), as used in `ProjectCard.tsx:66`.
- **Persisted UI prefs.** localStorage through `readStorage`/`writeStorage` (`F/store/store.ts:336-357`). The template is `ACTIVITY_PANEL_STORAGE_KEY = 'hive.activityPanel'` (:75, read :546, written :1124).
- **Command and binding template (`toggle-activity`).**
  - `F/app/commands.ts:267-270`
  - `F/lib/bindings.ts:87-97`, which has `{mac, other}` pairs
  - `F/lib/shortcuts.ts:343-345`, the help row
  - `MENU_COMMANDS`, needed only when `menu_darwin.go` has an item
  - Key labels come from `useShortcutLabel(id)` (`F/app/bindings.ts:81`) and `withKey` (`F/lib/chord-label.ts:74`), as in `ProjectCard.tsx:68-69,172`.
- **Navigation.** `orderedSessions()` (`F/app/selectors.ts:30`), `nextAttentionId()` (:56), `handleArrow` (`F/app/actions.ts:226`) and the grid (`F/app/grid-layout.ts:28,39`) all read `appData().sessions`. Archived entries live in a separate slice, so they are excluded by construction (criterion 7).
- **Existing tests.**
  - unit: `test/unit/archived.test.ts`, `bindings.test.ts`, `shortcuts.test.ts`
  - dom: `test/dom/archived-sessions.test.tsx`, `sidebar-harness.tsx`, `minimize-project.test.tsx`, `keymap-menu-sync.test.ts`
  - e2e: `test/e2e/archive.spec.ts`, `every-shortcut.spec.ts`
  - e2e-real: `test/e2e-real/archive.spec.ts`
  - Go: `internal/registry/archive_test.go`

### Constraints / dependencies

- Because `archived:list` reaches only the requesting window, the GUI must refetch it itself: at boot or reconnect, when the toggle turns on, and on session removal or restore.
- `⇧⌘A` is not in `DEFAULT_APP_BINDINGS` today. The collision test in `bindings.test.ts` must stay green.
- The UI token and icon rules are in `docs/design-docs/ui/` and enforced by `scripts/ui-lint.sh`.

### Prior lessons

- No prior lessons matched (brain: "archive sidebar", "sidebar section").
- [[validate-css-fixes-in-browser]] (memory): layout must be checked in a real browser through the Wails mock, not only in vitest.
- Decision records: none apply. The one proposed record, on session recency, concerns #609.

### Conventions card

- **Build:** `./build.sh`
- **Lint:** `(for os in darwin linux windows; do GOOS=$os go vet ./... || exit 1; done)`, then `npx biome ci .` and `npm run typecheck` (in `cmd/hivegui/frontend`), then `scripts/ui-lint.sh`
- **Tests:** `scripts/test.sh` (go · unit · dom · e2e); `npm run test:e2e:real`
- Every change ships with its test, using `CI=1` for local Playwright.
- Keybinding change checklist:
  - the binding
  - the command, with a title
  - the help row in `shortcuts.ts`
  - the README Keybinds table
  - a changeset
  - `MENU_COMMANDS` only if there is a menu item

  The every-shortcut sweep covers new bindings automatically.
- A user-visible feature needs a `.changesets/<slug>.md` entry (`bump: minor`) and a `site/features.json` entry with `since: "Unreleased"`.
- Labels are derived from the keymap; never hard-code a key.

## Approach

**One control, not two.** The "Show archived" toggle *is* the Archived section's header. The section sits at the very bottom of the sidebar, just above the version footer, and shows only a button reading `Archived (N)` plus the toggle's key hint while it is off, which is the default. When the toggle is on, the rows open beneath that header. A separate header icon plus a separate collapse chevron would be two controls for one bit of state. When there are no archived sessions the whole section is hidden.

1. **State.**
   - `showArchived: boolean` in the store, read from and written to localStorage under `hive.showArchived`, following the `activityPanel` template.
   - `setShowArchived(on)` writes it and, when turning on, calls `refreshArchived()`.
2. **Freshness.** `refreshArchived()` also runs:
   - on every `session:list` snapshot (boot and reconnect), so the count is known before the user opens the section;
   - on `session:event` `removed`, which fires when another window archives a session (and on close, where the extra fetch is cheap and harmless);
   - on `session:event` `added`, which is how an unarchive in any window reaches the others (corrected at review iteration 1; see the Decision log).

   That keeps every window current with no daemon change. Deleting an archived entry from *another* window stays stale until the next refetch, an accepted limit recorded in the Decision log.
3. **Command and binding.**
   - New command `toggle-archived` with title "Toggle Archived Section in Sidebar" in `commands.ts`. That title does not contain "Archived Sessions", so the existing `palette(page, 'Archived Sessions')` calls in `archive.spec.ts` keep matching the modal command. The implementation confirms this against the `palette` helper's match rule.
   - Default binding `{ mac: 'Mod+Shift+A', other: 'Ctrl+Alt+Shift+A' }` in `bindings.ts`, matching `toggle-activity`'s pattern.
   - A help row in `shortcuts.ts` and a README Keybinds row.
   - No macOS menu item, so `MENU_COMMANDS` and the accelerator fixture stay untouched.
4. **Component.** A new `ArchivedSection` is portalled by `Sidebar()` into a new `#archived-sessions-sidebar` container that sits after `#minimized-projects` in `index.html`. The container is passed the same way as the tray: a new `archivedEl` prop on `SidebarProps`, filled in `App.tsx` with `mustEl('archived-sessions-sidebar')`. If the toggle is pressed with nothing archived, the section stays hidden and the status line flashes "No archived sessions", so ⇧⌘A always gives feedback.
   - Its header button carries `aria-expanded`, the label `withKey('Archived (N)', key)` and the chevron.
   - The rows use `useCollapseTransition`.
   - Rows are sorted by `archived_at` descending in the component rather than trusting the daemon's order.
   - Each row shows the colour swatch, name, agent code (`agentCode` exported from `SessionRow.tsx`), project name and `archived <relativeAge>`, and has a focusable **Restore** `<button>` that calls `unarchiveSession(id)`.

   The rows are muted with tokens only, which is how they look different from live rows.
5. **Navigation.** No change. `orderedSessions` never sees the `archived` slice. Criterion 7 is locked in with a test rather than new code.
6. **Docs.**
   - A changeset (`added`, minor).
   - A `site/features.json` entry (`since: "Unreleased"`).
   - A README Keybinds row.
   - Spec criterion 8 amended per the Phase 3Q answer.

### Files to change

1. `F/store/store.ts`: add the `showArchived` slice, `SHOW_ARCHIVED_STORAGE_KEY`, and `setShowArchived`.
2. `F/app/archive.ts`: add `toggleShowArchived()`, which flips the slice and refetches when turning on.
3. `F/app/events.ts`: call `refreshArchived()` on `session:list`, on `session:event` `removed`, and on `session:event` `added`.
4. `F/app/commands.ts`: add the `toggle-archived` command with its title.
5. `F/lib/bindings.ts`: add the default chord for `toggle-archived`.
6. `F/lib/shortcuts.ts`: add the help row next to the "Archived Sessions…" row, in the same group.
7. `F/components/Sidebar.tsx`: add the `archivedEl` prop to `SidebarProps` (next to `trayEl`, :104) and portal `ArchivedSection` into it.
7a. `F/components/App.tsx`: pass `archivedEl={mustEl('archived-sessions-sidebar')}` next to `trayEl` (:131).
7b. `cmd/hivegui/frontend/test/dom/sidebar-harness.tsx`: add the container to `SIDEBAR_HTML` (:21-30), and pass `archivedEl` in `mountSidebar`.
8. `F/components/SessionRow.tsx`: export `agentCode`.
9. `cmd/hivegui/frontend/index.html`: add `<section id="archived-sessions-sidebar" class="hidden" aria-label="Archived sessions">` after `#minimized-projects`.
10. `F/theme/components/archived.css`, which already holds the modal's styles: add the sidebar section and row styles, using tokens only.
11. `README.md`: add the Keybinds row, and fix the stale "Archiving has no default key" sentence at :457 so it names the toggle's default chord.
12. `site/features.json`: add the feature entry.
13. `docs/product-specs/608-…md`: amend criterion 8.

### New files

- `F/components/ArchivedSection.tsx`: the section header (toggle) and the rows.
- `cmd/hivegui/frontend/test/dom/archived-refetch.test.ts`: the refetch wiring tests.
- `.changesets/archived-sessions-in-sidebar.md`: the changeset.
- `cmd/hivegui/frontend/test/dom/archived-sidebar.test.tsx`: the DOM tests.

### Tests

- `test/dom/archived-sidebar.test.tsx`, mounting through `sidebar-harness`:
  - `hidden by default`: with archived entries in the store, no archived row renders and the header shows `Archived (2)` (criterion 1).
  - `toggle shows every archived session below live sessions`: every entry renders, and the section is after `#projects` in DOM order (criterion 2).
  - `rows show name, agent, project, date, newest first`: an out-of-order list renders sorted by `archived_at` descending (criterion 3).
  - `restore calls UnarchiveSession and the row leaves on the next list`: clicking Restore calls the mocked bridge, and once `archived:list` arrives without the entry the row is gone (criterion 4).
  - `archiving while shown adds the row on top`: a new `archived:list` with a newer entry renders first, with no remount (criterion 5).
  - `toggle state persists`: `setShowArchived(true)` writes `hive.showArchived=1`, and a fresh store reads it back as on (criterion 6).
  - `section hidden when nothing is archived`.
  - `restore is a focusable button`.
  - `pressing the toggle with nothing archived flashes "No archived sessions"`.
- `test/dom/archived-refetch.test.ts`, which goes through the real `EventsOn` handlers registered by `events.ts` with the bridge mocked. Each of the following fires a `ListArchivedSessions` call:
  - a `session:list` snapshot
  - a `session:event` of kind `removed`
  - a `session:event` of kind `added` (and `session:restored` alone does not)
  - `setShowArchived(true)`

  A `session:event` of kind `updated` does not. This makes the freshness path fail if `events.ts` stops calling `refreshArchived`.
- The persistence test above writes through real jsdom `localStorage`, calls `resetStore()` (or re-imports the store), and asserts `showArchived === true`. It never just asserts that a write call was made.
- The restore test asserts the `UnarchiveSession` bridge mock was called with the row's `session_id`.
- `test/unit/bindings.test.ts`: `toggle-archived` defaults to `Mod+Shift+A` on mac and `Ctrl+Alt+Shift+A` elsewhere, and the existing collision test stays green.
- `test/unit/selectors.test.ts` (or the existing nav test file): `archived entries never reach orderedSessions / nextAttentionId`. With the store's `archived` populated and the live sessions set, both functions return only live ids (criterion 7).
- `test/e2e/archive.spec.ts`, new case `sidebar: toggle, archive, restore`:
  1. Run the palette command "Toggle Archived Section in Sidebar".
  2. Archive the active session; it appears in the sidebar section.
  3. Restore it; it returns to the project list.

  This is criteria 2, 4 and 5 through the mock bridge. The every-shortcut sweep covers the new binding automatically (criterion 8).
- The existing `archived-sessions.test.tsx`, `archive.spec.ts` and registry `archive_test.go` stay green (criterion 9).

### Verification

```bash
cd cmd/hivegui/frontend && npx vitest run test/dom/archived-sidebar.test.tsx test/dom/archived-refetch.test.ts test/unit && CI=1 npx playwright test test/e2e/archive.spec.ts test/e2e/every-shortcut.spec.ts
cd cmd/hivegui/frontend && npx biome ci . && npm run typecheck
scripts/ui-lint.sh && scripts/test.sh
```

Then check visually through the Wails mock (the memory rule): the section sits at the bottom, collapses, and the rows are legible.

## Second opinion

- **Reviewer:** independent agent (`hs-reviewer`), two rounds.
- **Round 1:** `revise`, confidence 7, 6 must-fix items, all applied:
  - the `archivedEl` portal wiring through `App.tsx` and `sidebar-harness`
  - the palette title colliding with `archive.spec.ts`'s substring matches
  - the stale README:457 sentence
  - the refetch wiring had no test going through the real handlers
  - the persistence test only asserted a write call
  - the restore test didn't assert the call's arguments
- **Round 2:** `revise`, confidence 8, 1 must-fix item, applied: the Verification command was missing `archived-refetch.test.ts`. The reviewer confirmed:
  - the retitle is safe, because `CommandPalette.tsx:176-180` matches substrings case-insensitively;
  - ⇧⌘A / Ctrl+Alt+Shift+A collide with nothing (`RESERVED_CHORDS` holds only Ctrl+Shift+A, and `session-term.ts:704` rejects altKey);
  - there is no decision-record conflict.
- **Disposition:** presented to the operator after round 2, as the loop's one-revise rule requires.

## Decision log

- **2026-12-10**: The toggle's default chord is ⇧⌘A on macOS and Ctrl+Alt+Shift+A elsewhere. Why: the operator chose it at Phase 3Q over no default chord.
- **2026-12-10**: Restore is a keyboard-focusable row button with no global chord, and spec criterion 8 is narrowed to the toggle. Why: operator answer at Phase 3Q; Restore is a per-row action.
- **2026-12-10**: Other windows are kept fresh by GUI refetches (boot or reconnect, toggle on, session removed or restored), not by a daemon broadcast. Why: operator answer at Phase 3Q, which avoids a DaemonContract bump. Accepted limit: deleting an archived entry in another window stays stale until the next refetch.
- **2026-12-10**: The toggle is the Archived section's header, so one control does both jobs. Why: a separate toggle and collapse chevron would be two controls for one bit of state.
- **2026-12-10**: Operator approved the plan. proposed records: none — no direction-setting decision.
- **2026-12-10**: Deviation from the plan: `ArchivedSection` is portalled from `App.tsx` straight into `#archived-sessions-sidebar`, rather than through a new `archivedEl` prop on `Sidebar`. Why: it shares no state with `Sidebar`, so the prop, the `SidebarProps` change and the `sidebar-harness` change were dead weight. The dom test mounts the component directly, and `app-root.test.tsx` checks the portal target exists in `index.html`. The `:empty` CSS rule hides the container instead of a `.hidden` toggle.
- **2026-12-10**: Adding the binding needed three existing tables that pin the command and key lists updated: `commands.test.ts`, a new approved delta `AR` in `keymap-parity.test.ts`, and a row delta in `shortcut-labels-parity.test.ts`. Six dom tests' bridge mocks gained `ListArchivedSessions`, because session events now refetch the list.
- **2026-12-10**: Review iteration 1 found that `session:restored` is not broadcast. Other windows now refetch on `session:event` `added` instead, and the redundant refetch on `session:restored` is gone. "No archived sessions" now shows only when the section is opened, not when it is closed. Operator approved applying both.
- **2026-12-10**: The plan stop used an inline chat draft, not plan-html. Why: the operator's standing instruction is to keep cost down.

## Progress

- **2026-12-10**: Research complete; plan drafted.
- **2026-12-10**: Implemented and opened PR #612. All local checks green: build, vet x3, biome, typecheck, ui-lint, test.sh (all layers), e2e-real (36).

## PR convergence ledger

- **2026-12-10 iter 1**: verdict REQUEST_CHANGES; mergeable MERGEABLE; findings_hash 66a2563c8508d18f76bc986bc24c549d125450c946fc519a62e9f662fea2d711; threads_open 0; action escalated:risky-fix-needs-human-decision; head_sha e4e7dd67.
- **2026-12-10 iter 2**: verdict APPROVE; mergeable MERGEABLE; findings_hash empty; threads_open 0; action stop; head_sha a32498f6.

## Gate verdict

- **2026-12-10**: verdict PASS; phase —; checks: 9 criteria + 6 non-goals + docs + records all passed, 0 failed, 0 followups; followups: none. The Archived sidebar section ships every success criterion, GUI-only, with no non-goal bleed.
  - 2026-12-10 dimensions:
    - acceptance: PASS. Criteria 1–9 are each evidenced: vitest 70 tests across 6 files; Playwright archive + every-shortcut, 67 passed; `go test ./internal/registry -run Archive` ok; selectors and grid never read `archived`.
    - non-goals: PASS. No recency sort, no bulk or auto archive, no inline archived rows, no search or delete in the sidebar, and no daemon, registry or wire diff (0 lines under internal/, cmd/hived, cmd/hivegui/*.go).
    - doc accuracy: PASS. README Keybinds row and archive paragraph, `.changesets/archived-sessions-in-sidebar.md` (added, minor), `site/features.json` entry (Unreleased), help-overlay row. No DESIGN.md change is needed: nothing structural changed.
    - decision records: PASS. `hs-decision check`: 0 rules ok. There are no accepted records; the only record is a proposal for #609 and is unrelated.
  - 2026-12-10 proposed records: none. The verdict set no direction.

## Open questions
