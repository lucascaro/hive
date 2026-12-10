---
type: changed
bump: patch
issue: 529
---

Workflow engine (not yet enabled): when a run finishes, fails or is cancelled, its agent sessions are archived (restorable from the archive), except any you have taken over, and the clean worktrees no session uses are removed, keeping every branch; worktrees with uncommitted work, the failing step's and a conflicted merge are kept. A run that ends while the engine has lost its connection to Hive stops its agents' running turns once it reconnects.
