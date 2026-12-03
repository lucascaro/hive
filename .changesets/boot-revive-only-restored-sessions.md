---
type: fixed
bump: patch
---

A session you start while Hive is still restoring your sessions after a launch is no longer touched by that restore: it could be restarted after it had exited, or started a second time on top of itself, losing its state.
