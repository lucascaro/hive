---
issue: 609
title: Sort the sidebar by recent use across projects
type: enhancement
complexity: L
priority: P2
pr: 618
shipped: 2026-12-11
stage: DONE
---

# Sort the sidebar by recent use across projects

- **Issue:** #609
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P2
- **Exec plan:** [docs/exec-plans/completed/609-sort-the-sidebar-by-recent-use-across-projects.md](../exec-plans/completed/609-sort-the-sidebar-by-recent-use-across-projects.md)

## Problem

The sidebar groups sessions by project in a manually ordered list. With many projects and accumulated sessions, the few sessions actively being worked on end up scattered across projects and buried under ones untouched for weeks. The ⌘P finder already ranks by recency, but only while it is open; there is no ambient, at-a-glance view of what the user is working on now.

## Desired behavior

- The sidebar has a sort mode: **Project** (today's view, the default) or **Recent**. It is switched from the palette and from a sidebar control that shows its key; the choice survives restart.
- **Recent** shows one list across all projects, ordered by last interaction, newest first, under the headings **Today / Yesterday / Last 7 days / Older** (empty headings hidden). Each row shows its project name, status dot and agent badge.
- **Interaction** means: typing or pasting into the session, a send from the dictation box, answering a prompt in Hive's UI (plan review, permission), or a message delivered from another session. Focusing, clicking or jumping to a session does **not** count. A session that has never had an interaction ranks by its creation time.
- The list reorders live as interactions happen.
- Sessions sharing a worktree stay together as a group, placed (and given a heading) by their most recent member.
- Interaction times survive a GUI reload and a daemon restart.
- In Recent mode: drag-to-reorder is off, project minimize is not offered, minimized sessions stay hidden, and the #608 Archived section stays at the bottom.
- ⌘1–9 (jump to nth session) and next/previous follow the Recent order: ⌘1 is the top row, and the displayed number hints match.
- The grid takes the Recent order when it opens; its tiles do not move while it stays open.
- Switching back to Project restores the exact manual order, collapse and minimize state.

## Success criteria

1. On a fresh profile or after upgrade, the mode is Project and the sidebar is unchanged from before.
2. The mode switches from a palette command and a sidebar control, both showing the key derived from the keymap; the every-shortcut sweep covers it; the mode survives an app restart.
3. In Recent, typing into the bottom session moves it to the top under Today, without a refresh.
4. Focusing, clicking, ⌘1–9 and next/previous without input leave the order unchanged.
5. A dictation send, a UI prompt answer, and a message from another agent each move their target session to the top, each covered by its own test.
6. The order and headings are identical after a GUI reload and after a daemon restart.
7. Headings use local calendar days: Today, Yesterday, Last 7 days (2–7 days ago), Older; a heading with no sessions is not shown.
8. Sessions sharing a worktree are adjacent, and the group is placed by its most recent member.
9. ⌘1–9 and next/previous walk the Recent order, and the displayed hints match.
10. A grid opened in Recent shows tiles in Recent order; an interaction while the grid is open moves no tile.
11. In Recent, drag is disabled and project minimize is absent; minimized sessions stay hidden; the #608 Archived section, when present, is at the bottom.
12. Switching back to Project leaves manual order, project collapse, minimize and worktree groups unchanged; the existing project-mode tests pass.

## Non-goals

- Sort modes other than Project and Recent (alphabetical, by state, by agent).
- Recency ordering inside Project mode.
- Filtering by project in Recent mode.
- Changing the ⌘P finder's ordering (#544/#562).
- Agent output or activity as a recency signal.
- Showing archived sessions (#608).

## Notes

- Corrects #608's Notes: ⌘1–9 is "jump to nth session" (README Keybinds), not a jump by project.
- Prior art (researched in the #608 brainstorm): Codex has a by-project / chronological toggle, but its "Last updated" sort only orders threads inside each project group — the confusion Recent mode avoids by applying to the whole list. Claude Code desktop groups by project with no recency sort; Conductor groups by repo, status or custom sections.
- The operator accepted that a message from another session bumps its target, so rows can move without the user typing.
