---
issue: 586
title: "Show commit and edit age on every row in the Worktrees panel"
type: enhancement
complexity: M
priority: P2
pr: 587
shipped: 2026-11-30
stage: DONE
---

# Show commit and edit age on every row in the Worktrees panel

- **Issue:** #586
- **Type:** enhancement
- **Complexity:** M
- **Priority:** P2
- **Exec plan:** [docs/exec-plans/completed/586-show-commit-and-edit-age-on-every-row-in-the-workt.md](../exec-plans/completed/586-show-commit-and-edit-age-on-every-row-in-the-workt.md)

## Problem

Over time a project collects worktrees and branches with no worktree. When the user opens the Worktrees panel (⌘E) to clean up, every row looks equally current. A row shows its branch, its status and its tip commit subject, but nothing says whether the work is from this morning or three months ago. Today the only way to find abandoned worktrees is to inspect each one in a terminal, so cleanup gets skipped and the list keeps growing.

## Desired behavior

- Every worktree row, including the main checkout, shows how long ago its branch tip was committed, as a relative time ("committed 3 weeks ago").
- A worktree with uncommitted changes also shows how long ago its newest uncommitted edit was made ("edited 2 hours ago"), next to the existing "uncommitted changes" flag. A clean worktree shows only its commit age.
- Each row in "Branches with no worktree" shows its commit age.
- Rows keep their current grouping (main, active, holding, idle). Within each group they sort newest first, by the more recent of the commit and edit times.
- Opening ⌘E is no slower than it is today. If the edit time is not ready yet, the row shows its commit age first and adds the edit age when it arrives, or marks it unknown. The panel never blocks on it.
- Relative times have an absolute date and time available on hover.

## Success criteria

1. In a repo with worktrees whose last commits are of different ages, each row in ⌘E shows a commit age that matches `git log -1 --format=%cr` for that worktree's HEAD, within relative-time rounding.
2. A worktree with an uncommitted file modified N minutes ago shows an edit age of about N minutes, alongside the existing "uncommitted changes" text. A clean worktree shows no edit age.
3. Each row under "Branches with no worktree" shows its tip's commit age.
4. Within one group, a worktree with more recent activity appears above an older one, whatever the branch names.
5. Hovering an age shows its absolute timestamp.
6. ⌘E's time to first paint does not regress measurably against `main` on a repo with ≥10 worktrees. A worktree whose edit time can't be computed still shows its commit age and never leaves the panel stuck loading.
7. The existing worktree tests (go, dom, e2e) still pass. New tests cover age rendering, the clean versus dirty difference, and the in-group sort order.

## Non-goals

- No age display in the sidebar. Only the ⌘E panel changes.
- No filtering or hiding rows by age.
- No "stale" badge, dimming or threshold setting. The UI shows the age only.
- No last-session-activity time. Age comes from git and the files only.
- No more detail on dirty state, such as file counts or modified versus untracked. The existing yes/no flag stays as it is.
- No bulk or "delete all stale" cleanup action. That would be its own spec if wanted.

## Notes

- Open question: "edit age" is defined as the newest change time among uncommitted (modified or untracked) files. Research should confirm whether ignored files are excluded and how deletions count.
- Open question: the operator did not list bulk cleanup as a non-goal when asked. It was excluded here as a separate future spec.
- Prior art: the panel already shows `uncommitted` (bool) and `subject` per row (`internal/wire/control.go` `WorktreeInfo`, `cmd/hivegui/frontend/src/lib/worktrees.ts` `statusLabel`/`sortWorktrees`).
