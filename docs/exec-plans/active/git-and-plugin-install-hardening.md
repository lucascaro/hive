# Harden every daemon git call and plugin git installs

- **Spec:** [docs/product-specs/git-and-plugin-install-hardening.md](../../product-specs/git-and-plugin-install-hardening.md)
- **Issue:** —
- **Stage:** IMPLEMENT
- **Status:** active

## Summary

Only the workflow path (`safeGit`) ran git with hooks and fsmonitor off.
Every other daemon git call in `internal/worktree` (list, inspect, status,
patch, fetch, worktree add, branch ops) ran plain git in agent-writable
repos, so a sandboxed agent could plant `core.fsmonitor`, `diff.external`,
a textconv driver or a hook and have the daemon run it unsandboxed. Plugin
git installs cloned with the user's full global config before the trust
prompt and kept symlinks, which the asset server followed out of the
plugin dir; it also served disabled plugins.

## Steps

1. `internal/worktree/gitcmd.go`: `gitCmd(ctx, dir, args…) (*exec.Cmd, error)`,
   the single builder. It adds the hardening `-c` set, inserts
   `--no-ext-diff --no-textconv` after diff-family subcommands, and sets
   the env (`LC_ALL`/`LANG=C`, `GIT_OPTIONAL_LOCKS=0`,
   `GIT_TERMINAL_PROMPT=0`, redirecting `GIT_*` vars scrubbed). It is a
   builder, not a runner, because callers need different I/O: stdin
   (`cat-file --batch`), a two-process pipe (`patch-id`), exit 1 as
   success (`diff --no-index`), exit codes (`check-ignore`).
2. `git()`, `safeGit`, and every direct `proc.CommandContext("git", …)`
   in `inventory.go`, `patch.go` and `worktree.go` go through it.
   `safeGit` keeps only its workflow extras (`gc.auto=0`,
   `maintenance.auto=false`, `user.useConfigOnly`). `EnsureGitignore`'s
   check-ignore gains a timeout it never had.
3. `configHookEvents` moves to `gitcmd.go` and gains `pre-push`
   (`DeleteRemoteBranch` pushes).
4. Plugin clone (`internal/plugin/install.go`): `GIT_CONFIG_GLOBAL` set to
   an empty file in the staging dir, `core.hooksPath` set to an empty dir
   there, `core.fsmonitor=false`, LFS off (`filter.lfs.smudge/process`
   empty, `required=false`, `GIT_LFS_SKIP_SMUDGE=1`),
   `--no-recurse-submodules`. It clones into a scratch dir, then
   `copyTree`s into the install dir, the same path a local install takes,
   so symlinks and `.git` are dropped.
5. `pluginassets`: serve through `os.OpenRoot(...).FS()`, which refuses
   symlinks that resolve outside the plugin dir, and only for ids that
   `plugins.json` lists as enabled. The leaf reads the store itself, with
   `StoreFile` moved into the leaf beside `InstallDir`. It imports nothing
   new. The frontend only loads UI for enabled, running plugins, and
   `SetEnabled` persists before it starts the runner, so no legitimate
   load is refused.

## Files

- `internal/worktree/gitcmd.go` (new), `inventory.go`, `patch.go`,
  `worktree.go`, `workflow.go`, `gitversion.go`, `hookspath_*.go` (comments)
- `internal/worktree/edict_test.go`, `hardening_test.go` (new)
- `internal/plugin/install.go`, `store.go`, `install_harden_test.go` (new)
- `internal/plugin/pluginassets/assets.go`, `assets_test.go`
- `cmd/hived-ws-bridge/main_test.go`, `cmd/hivegui/plugin_assets_test.go`
  (their fixtures now mark the plugin enabled)
- `DESIGN.md` (new hard rule), `docs/plugins.md`

## Config keys: what is turned off, what is left on

The line is drawn by who can write the key. A sandboxed agent writes
`.git/config`, `.git/info/attributes` and `.gitattributes` in the repo.
It does not write `~/.gitconfig` or system config. Repo-local copies of
every key below are still agent-writable.

| Key / mechanism | Runs code on | Agent-writable | Decision | Why |
|---|---|---|---|---|
| hooks dir (`.git/hooks`, `core.hooksPath`) | worktree add, commit, merge, fetch, push, branch | yes | **off** (`core.hooksPath`→/dev/null or empty dir) | No daemon operation needs the user's hooks. Exception, per-project opt-in (`run_worktree_hooks`, default off): the `git worktree add` that creates a worktree for that project keeps the repo's hooks (`WithHooks` in `gitcmd.go`); everything else stays off. |
| config hooks (`hook.<ev>.command`, git 2.54+) | same events | yes | **off** per event (`hook.<ev>.enabled=false`) | As above. |
| `core.fsmonitor` | status, diff, add, checkout | yes | **off** | A performance aid; the daemon's calls are bounded and short. |
| `diff.external` | porcelain `diff`, `log -p`, `show` | yes | **off** (`--no-ext-diff`) | Output is parsed (patch ids, patches); an external diff would also corrupt it. |
| `diff.<drv>.textconv` | porcelain diff family | yes (config and attributes) | **off** (`--no-textconv`) | Same; textconv also skewed patch ids. |
| `protocol.ext.allow` (`ext::` remote) | fetch, push | yes | **off** (`never`) | `ext::` is off by default, so only a planted opt-in turns it on. No cost to users. |
| `commit.gpgSign` / `gpg.program` | commit, merge | yes | **off** | Workflow commits only; no interactive pinentry from a daemon. |
| `credential.helper` | fetch, push (https) | yes | **left on** | Needed to authenticate fetch/push for the user's private repos. |
| `core.sshCommand`, `GIT_SSH*` | fetch, push (ssh) | yes (config) | **left on** | Per-repo deploy keys are a common use. |
| `remote.<n>.uploadpack` / `receivepack` | fetch, push | yes | **left on** | Legitimate for non-standard servers. Overriding it would break them. |
| `core.askPass`, `url.*.insteadOf`, `http.*` | fetch, push | yes | **left on** | Auth and routing conveniences. |
| `filter.<drv>.clean/smudge/process` (incl. LFS) | status, diff, worktree add, add | yes (config and attributes) | **left on** | LFS checkouts in new worktrees need smudge. Without clean, LFS files read as dirty, and dirty state gates the refusal of destructive ops. This repeats `safeGit`'s earlier decision. |
| merge drivers (`merge.<drv>.driver`) | merge (workflow) | yes | **left on** | The user's own merge setup; unchanged from `safeGit`. |
| `core.pager`, `core.editor`, `sequence.editor` | never invoked (no tty, `--no-edit`) | yes | n/a | Not reached by any daemon call. |

**Residual risk, stated plainly.** A sandboxed agent can still reach code
execution through the "left on" rows: a planted `core.sshCommand` or
`credential.helper` on the next daemon fetch, or a planted filter driver on
the next status. Closing those means choosing between ignoring repo-local
values for those keys (breaking deploy keys and per-repo helpers) and
re-reading them from global/system scope only. That is a design decision,
filed as a follow-up, not made silently here. Resolved by [repo-local-git-exec-keys](repo-local-git-exec-keys.md): trust-gated, so an untrusted repo's own values for those keys are ignored.

**Git version.** Config-defined hooks exist from 2.54. Older git has none to
suppress and ignores the `hook.*.enabled` keys. Workflow paths already refuse
2.54 (`checkGitVersion`), because its event-level disable is unproven. The
read paths (list/inspect/status) do **not** refuse 2.54: that would blank the
worktree view for every 2.54 user. On 2.54, a config hook on an event these
paths fire (`reference-transaction` on fetch/branch, `post-checkout` on
worktree add) may still run. This is recorded as a residual gap.
`--no-textconv`/`--no-ext-diff` and `-c core.fsmonitor=false` predate every
git Hive supports.

**Plugin clone.** The global config is replaced by an empty file. As a result,
a private https plugin repo that relies on a credential helper in
`~/.gitconfig` no longer clones; ssh still works. The spec requires this,
because the clone runs before the user trusts the source. System config is
kept: on some platforms it carries TLS and credential setup, and Git for
Windows defines LFS there, which is why LFS is disabled by name. Other filter
drivers in system config are admin-installed and stay as they are.

## Test strategy

- `TestGitOnlyThroughGitCmd` (edict): an AST scan of `internal/worktree`'s
  non-test files for any `Command`/`CommandContext` call through `os/exec`
  or `internal/proc`, aliases included. Only `gitcmd.go` and the
  `git version` probe are allowlisted. A fixture test proves the scan
  catches each shape, and a `scanned` floor stops it going vacuous.
- `TestTrappedRepo_TrapsAreLive` (control): plain git on the trapped repo
  fires every trap (fsmonitor, extdiff, textconv, post-checkout).
- `TestDaemonGit_RepoConfigRunsNothing`: runs List, ListBranches
  (squash-merge probe), Inspect, UncommittedStatus, DumpPatch and
  CreateWorktreeAt on the trapped repo, and asserts no marker.
- Mutations, each run with the fix staged first:
  - dropping `core.fsmonitor=false` fails 4 subtests;
  - dropping the diff flags fails ListBranches and DumpPatch;
  - dropping `core.hooksPath` fails CreateWorktreeAt;
  - `TestWithHooks_OnlyWorktreeAddRunsHooks`: with the opt-in, CreateWorktreeAt,
    AddNewBranch and AddExistingBranch fire exactly post-checkout; without it
    nothing; other git calls under an opted-in ctx fire nothing. Mutations:
    ignoring the opt-in fails the `/on` cases, honouring it for every git call
    fails the "other git calls" case.
- `TestInstallGit_StripsSymlinksAndGitDir`, `TestInstallGit_UserConfigRunsNothing`:
  traps in global config (template hook, fsmonitor, filter) and in system
  config (`core.hooksPath`, LFS smudge/process). Mutations: dropping the
  global override, the LFS override or the hooks override fails, and so
  does renaming the clone in place of `copyTree`.
- `TestAssetHandler_RefusesSymlinkOutOfPluginDir` (in-dir links still
  served), `TestAssetHandler_ServesOnlyEnabledPlugins` (disabled,
  unlisted, missing store, corrupt store).

## Risks

- Users relying on `post-checkout` hooks in Hive-created worktrees lose
  them unless the project opts in (Edit project > "Run this repo's git hooks
  when creating worktrees", off by default). Opted-in hooks run as the daemon,
  outside any agent sandbox, and an agent can plant one in `.git/hooks`, so
  the option is a deliberate trade the user makes per project. The add keeps
  fsmonitor/ext-diff/textconv/ext/signing hardening; only hooks come back.
  `buildinfo.DaemonContract` is bumped (43) because the field is new on the wire.
- A git that rejects `--no-textconv`/`--no-ext-diff` on a diff-family
  command. Both are long-standing diff options. The package's actual uses
  (`diff`, `diff-index`, `log`) pass the suite on git 2.55. Older releases
  were not run locally; CI runs the runner images' git.
- Asset gating reads `plugins.json` on every request. It is a small file,
  and requests are few (one module and one stylesheet per plugin load).
- Windows, unverified: if a GUI asset read holds `plugins.json` open while
  the daemon's atomic save renames over it, the rename may fail (Go's
  `os.Open` does not request `FILE_SHARE_DELETE`). `SetEnabled` would then
  return an error and the user retries. The window is the duration of a
  single read. Filed as a follow-up.

## PR convergence ledger
