---
type: security
bump: patch
---

Hive's own git calls no longer run a repository's local git config unless you trust the folder. For a project or worktree you have not trusted, a planted ssh command, credential helper, filter or merge driver, or upload/receive-pack program is ignored and your global git config is used instead, so an agent that can edit `.git/config` cannot make Hive run code outside its sandbox. Trusting the folder in the project settings restores the repo's own values; the change applies to the next git call, with no restart.
