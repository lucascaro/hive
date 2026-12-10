---
type: security
bump: patch
issue: 529
---

Workflow engine (not yet enabled): agent nodes can use your own permission ceiling for the agent you choose; secrets in more formats (`KEY=value` assignments, Stripe and Google API keys, JWTs) are redacted from what the engine shows; check processes are tracked correctly across time zone changes and reboots, and stopped when a run can no longer resume.
