---
type: added
bump: minor
issue: 597
pr: 598
---

A plain-text `file://` URL in a session — say, a local HTML report an agent just wrote — is now a link: ⌘-click (Ctrl-click on Windows and Linux) opens it in its default app, ⇧⌘-click in your editor. It follows the same rules as a file path: underlined only when the file exists, and anything the OS would run is revealed in the file manager instead of opened.
