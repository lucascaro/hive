---
type: changed
bump: patch
---

On Windows, a plain shell session now opens PowerShell (7 if installed, otherwise Windows PowerShell) instead of cmd.exe. Set the `SHELL` environment variable to use another shell. Agents start as before.
