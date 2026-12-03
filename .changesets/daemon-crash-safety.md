---
type: fixed
bump: patch
---

The session daemon now writes crash traces to `hived.log`, survives a panic while serving one client, and survives a terminal-emulator panic caused by malformed agent output instead of ending every running session.
