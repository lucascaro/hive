---
type: fixed
bump: patch
---

Session and project state now survives a power loss or crash: files are fsynced, a corrupt state file is set aside as `.corrupt-<time>` and logged instead of silently dropping the session or project, a session waiting on the worktree choice stays parked after a damaged index, and a failed create no longer reappears after restart.
