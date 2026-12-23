---
type: changed
bump: patch
---

Sessions now always see `TERM_PROGRAM=hive`. Before, they inherited the name of whichever terminal had started Hive, so agents and shell startup files could behave differently from one launch to the next.
