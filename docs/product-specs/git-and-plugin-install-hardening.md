---
issue: null
title: "Harden every daemon git call and plugin git installs"
type: bug
complexity: S
priority: P1
stage: IMPLEMENT
---

# Harden every daemon git call and plugin git installs

## Problem
`internal/worktree/workflow.go` has `safeGit` (~:510-533), which runs git with:
- hooks off (`core.hooksPath` pointing nowhere)
- `core.fsmonitor=false`
- no signing

`internal/worktree/gitversion.go` notes extra hook vectors beside the hooks directory. Only the workflow path uses `safeGit`. These unsandboxed daemon calls run plain git in agent-writable repos:
- `inventory.go:38` (`git()`)
- `worktree.go` (~:110 fetch, ~:276 worktree add, ~:485 status)
- `patch.go:134` (`diff --no-index`, without `--no-ext-diff`)

An agent running inside an OS sandbox (Codex workspace-write, Claude's sandbox) can write `.git/config` keys such as `core.fsmonitor`, `diff.external`, `core.hooksPath` or filters. The daemon then runs that command on its next git call, which is a sandbox escape. The same user is otherwise trusted (SECURITY.md); this is about not *amplifying* a sandboxed agent.

Plugin installs from git (`internal/plugin/install.go` ~:126, `manager.go` ~:334) have two gaps:
- They run `git clone` with the user's full global config before the trust prompt.
- They keep symlinks. `copyTree` strips symlinks for local installs, but the clone path does not, and `internal/plugin/pluginassets/assets.go` serves files via `os.DirFS`, which follows symlinks out of the plugin dir. It also serves disabled plugins.

## Desired behavior
1. Every git invocation in `internal/worktree` goes through one hardened runner. That runner keeps `inventory.go`'s existing traits (timeout, `LC_ALL=C`, `GIT_OPTIONAL_LOCKS=0`) and adds:
   - hooks off
   - `core.fsmonitor=false`
   - `--no-ext-diff --no-textconv` on diff-family commands
   - no signing where it creates commits

   Check that no hardening breaks behavior users rely on (for example fetch credential helpers must still work). Document anything you deliberately leave enabled, and why.
2. A test (an edict-style source scan, like `internal/proc/edict_test.go`) fails if `internal/worktree` runs git any other way.
3. A behavioral test sets a malicious `core.fsmonitor` and `diff.external` in a temp repo's config, runs each daemon-facing operation (list/inspect/status/patch), and asserts the command never ran (marker file absent).
4. Plugin git install:
   - clone with `GIT_CONFIG_GLOBAL=/dev/null` (or the Windows equivalent)
   - `-c core.hooksPath=<none>`
   - LFS and filters disabled
   - `--no-recurse-submodules` kept

   After the clone, refuse the install if the tree contains any symlink, with a clear error, or strip them as `copyTree` does. Pick the behavior consistent with local installs.
5. `pluginassets` refuses to serve a path that resolves (`Lstat` / `EvalSymlinks`) outside the plugin dir. It serves only plugins that are installed **and enabled**, if that information is reachable without breaking the leaf-package rule. If it isn't, say so in the PR and only do the symlink containment.

## Success criteria
1. The edict test and the malicious-config behavioral test pass. Remove the hardening and the behavioral test fails; prove this by mutation, staging your fix before mutating.
2. The plugin install test with a symlinked file is refused or stripped. The asset test with a symlink escaping the dir returns 404 or an error.
3. Existing worktree/plugin tests pass on darwin, with `GOOS=linux go vet` and `GOOS=windows go vet` clean.
4. Changeset `type: security`.

## Non-goals
Authenticating the control socket (spec 554). Windows update signing.
