---
type: changed
bump: patch
issue: 529
---

Workflow engine (not yet enabled): Hive now ships three workflows, "Plan, implement, verify", "Implement and review" and "Split, fan out, verify". The Workflows window lists them and starts one with an agent chosen for each role. Roles that edit files run at the permission level you set for that agent in Settings. The check command is typed in the start form and shown word by word, exactly as it will run and without a shell. Workflows with a check step are refused on Windows for now.
