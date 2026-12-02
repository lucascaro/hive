---
issue: null
title: "Review lane: see and comment on an agent's changes per worktree"
type: enhancement
complexity: L
priority: P2
stage: PLAN
---

# Review lane: see and comment on an agent's changes per worktree

- **Issue:** —
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P2
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
As agents get more capable, the bottleneck moves from writing code to reviewing it. Competing tools are diff-first: Claude Code desktop, the Codex app, Conductor. In Hive, the Worktrees panel shows age and dirtiness but not *what changed*. Reviewing means leaving Hive for an editor or terminal, then typing feedback back into the agent by hand.

## Desired behavior
1. From a session or a worktree row, open a read-only review view of the worktree's changes against its base branch: file list with +/- counts, then a unified diff per file. It includes uncommitted changes.
2. Line comments: select lines, write a comment. "Send to agent" delivers all pending comments as one message through the existing `SEND_TO_SESSION` path, formatted as `file:line` references against the worktree's current content. A comment on a deleted line, or in a deleted file, carries the diff side, the base revision and the quoted deleted text instead, so the agent can locate it.
3. Optional **checks**: a per-project command (test/lint). It runs in the worktree after the agent's turn ends (idle), or on demand. Pass/fail and its age show on the session row, and the failure output can be sent to the agent the same way.
4. Actions: open the file in the configured editor (existing ⇧⌘-click editor), and open or create a PR via `gh` when available.

## Success criteria
1. The diff matches `git diff <base>...` plus uncommitted changes for the worktree. Tested against a temp repo.
2. Comments arrive at the agent as one message with correct `file:line` refs.
3. Check runs never block the daemon read loop, go through `internal/proc` and hardened git, and are cancellable. A failing check shows on the row.
4. Large diffs (>5k lines) stay responsive: virtualised list, or per-file lazy loading.

## Non-goals
An editor. Merge-conflict resolution. Any automatic changes to the user's repo.

## Open questions
- The wire shape for diffs (new frames vs. a generic worktree-query frame). Depends on the frame-table work.
- Where checks are configured (a project setting) and whether the workflow engine's `check` node shares it.
