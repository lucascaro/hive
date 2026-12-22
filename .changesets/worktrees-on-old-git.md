---
type: fixed
bump: patch
---

Hive finds the right repository when a project's folder is itself a git worktree and git is older than 2.31. Workflow worktrees now say they need git 2.36 or newer instead of failing with git's usage text.
