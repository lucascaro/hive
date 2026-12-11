---
type: added
bump: minor
issue: 529
---

Workflows: Hive now ships a Workflows plugin, off until you turn it on in Settings → Plugins. Once it is on, File → Workflows… (⇧⌘R, Ctrl+Shift+R elsewhere) lists three bundled multi-agent workflows, starts one from a typed form and shows the run on its graph. When a run ends its sessions are archived (their worktrees stay with them) and worktrees no session used are removed; a session you took over in a terminal is never archived. Plugins no longer inherit `HIVE_WF_*` variables from the daemon's environment. A user-installed plugin with the id `workflows` is replaced by the bundled one and keeps its enabled state.
