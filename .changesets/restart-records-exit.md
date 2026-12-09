---
type: fixed
bump: patch
---

`hived wait --state exited` now reliably sees a restart's exit. Restarting a session always records the old process exiting before the new one starts, so a wait spanning a restart no longer hangs or passes depending on timing; this covers ACP sessions too, whose restarts were never recorded as an exit.
