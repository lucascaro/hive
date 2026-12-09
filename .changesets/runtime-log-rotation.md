---
type: fixed
bump: patch
---

The daemon, GUI and menu-bar logs (`hived.log`, `hivegui.log`, `hivebar.log`) now rotate while the app is running, not only at launch, so a daemon that stays up for weeks no longer grows its log without limit.
