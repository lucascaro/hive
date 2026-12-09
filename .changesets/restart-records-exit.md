---
type: fixed
bump: patch
---

Restarting a session is now predictable. `hived wait --state exited` reliably sees a restart's exit, including for ACP sessions, instead of hanging or passing depending on timing. An opening prompt you had not placed yet stays offered for the restarted agent rather than sometimes vanishing, and a Codex or Copilot session restarted before Hive learned its conversation id picks the id up from the new process, so later restarts resume the right conversation.
