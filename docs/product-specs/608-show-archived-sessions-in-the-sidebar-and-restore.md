---
issue: 608
title: Show archived sessions in the sidebar and restore them from there
type: enhancement
complexity: M
priority: P2
pr: 612
shipped: 2026-12-10
stage: DONE
---

# Show archived sessions in the sidebar and restore them from there

- **Issue:** #608
- **Type:** enhancement
- **Complexity:** M
- **Priority:** P2
- **Exec plan:** [docs/exec-plans/completed/608-show-archived-sessions-in-the-sidebar-and-restore.md](../exec-plans/completed/608-show-archived-sessions-in-the-sidebar-and-restore.md) (or completed/)

## Problem

Sessions the user no longer uses but doesn't want to lose pile up in the sidebar. Archive (#518) already puts a session away durably, but archived sessions are reachable only through a palette command that opens a modal, so archiving feels like a one-way trip and goes unused. Other tools show the same failure: Claude Code desktop users report archived sessions they can't find or restore.

## Desired behavior

- The sidebar has a **Show archived** toggle, off by default, reachable from a sidebar control that shows the archived count and from the palette, with its key shown at point of use.
- When on, a collapsible **Archived** section appears at the bottom of the sidebar, below every live session, newest-archived first. Each row shows name, agent badge, project and archive date, and is visually distinct from live rows.
- Each archived row has a keyboard-focusable **Restore** button that unarchives exactly as the #518 modal does; the session reappears among live sessions and leaves the Archived section.
- Archiving a session while the section is shown moves it there immediately.
- Archived rows are not running, so next/prev session navigation, ⌘B and the grid skip them.
- The toggle state survives restart.
- The #518 modal (search, delete) stays as is.

## Success criteria

1. On a fresh profile or after upgrade, the sidebar shows no archived sessions.
2. With the toggle on, the Archived section lists every archived session (same set as the #518 modal), below all live sessions.
3. Each archived row shows name, agent, project and archive date, newest archive first.
4. Restoring from a row brings the session back with name, colour, project, agent and worktree (#518 criterion 7); the row leaves the section; no reopen or restart needed.
5. Archiving a live session while the toggle is on puts it at the top of the Archived section without reopening anything.
6. Turning the toggle off hides the section; the state survives an app restart.
7. Next/prev session keys, ⌘B and the grid never land on an archived session.
8. The toggle shows its bound key (derived from the keymap) in the help overlay, palette and inline hints, and the every-shortcut e2e sweep covers it. Restore is a keyboard-focusable button on each row, with no global chord. (Amended at plan: the operator chose this at Phase 3Q.)
9. The #518 modal, unarchive, delete-archived, Close and ⌘Z reopen behave as before; their tests still pass.

## Non-goals

- A recency sort mode (separate spec B, to be brainstormed next).
- Bulk archive, "archive all in project", or automatic archiving.
- Mixing archived rows inline among live sessions.
- Hiding a session while it keeps running (that's minimize, #202/#407).
- Searching/filtering inside the Archived section, or deleting from the sidebar; both stay in the #518 modal.
- Changing what archive does (process stops, worktree kept).

## Notes

- Reverses #518's non-goal "a permanent sidebar Archived section."
- Prior art researched: Codex app (archived hidden, restore via Settings→Archived; archive-all-in-project), Claude Code desktop (archived sessions hard to find/restore — top complaint), Conductor (History pane restores archived workspaces incl. chat).
- Companion spec: #609 (sort the sidebar by recent use across projects).
