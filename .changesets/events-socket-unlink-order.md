---
type: fixed
bump: patch
---

Restarting the daemon can no longer leave the new daemon without its events socket: the exiting daemon now removes its own events socket before the new one can start, so agents in the new daemon keep reporting status.
