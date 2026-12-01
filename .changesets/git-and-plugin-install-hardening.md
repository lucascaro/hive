---
type: security
bump: patch
---

Hive's own git commands no longer run code that a repository's config names. Listing, inspecting, status checks, patch capture, fetch and worktree creation now turn off hooks, fsmonitor, external diff and textconv, so an agent in a sandbox cannot use them to run commands outside it. As a result, `post-checkout` hooks no longer run in worktrees that Hive creates. Plugin installs from git now ignore your global git config and skip hooks, LFS and submodules. They also drop symlinks and `.git`, as local installs already did, so a private HTTPS plugin repository that relies on a credential helper in your global config must be installed over SSH. A plugin's UI files are served only while the plugin is enabled, and never through a symlink that leads outside its directory.
