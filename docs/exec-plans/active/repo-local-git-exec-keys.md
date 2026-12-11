# Gate repo-local git exec keys on folder trust

- **Spec:** [docs/product-specs/repo-local-git-exec-keys.md](../../product-specs/repo-local-git-exec-keys.md)
- **Issue:** —
- **Stage:** IMPLEMENT
- **Status:** active
- **Branch:** feat/repo-local-git-exec-keys

## Summary

Option 3 of the spec (trust-gated), which also closes B-10b / F3 of the
workflow-engine review. PR #593 pinned the exec keys no daemon operation
needs. This plan handles the ones fetch, push and LFS do need. For a repo
the user has not trusted, `gitCmd` replaces every such key the repo's own
config sets with the user's system/global value, or a neutral one. For a
trusted repo nothing changes: git behaves as the user's own.

## Design

- **Where.** `internal/worktree/execkeys.go` (rules, parsing, overrides) and
  `gitcmd.go` (applies them). Still the only place the package builds a git
  command; the one extra process, `git config --list -z --show-scope
  --includes`, is started from `gitcmd.go` too.
- **Mechanism.** For an untrusted dir, list the effective config with scope.
  Every key from `execKeyRuleFor` that has a `local` or `worktree` entry is
  overridden with `-c key=<last system/global/command value, else neutral>`.
  `--includes` matters: `--local` skips `include.path`, so an agent could hide
  a key in an included file. Credential helpers are multi-valued: an empty
  `-c credential.helper=` resets the list, then every non-repo helper
  (URL-scoped ones included) is replayed in order. Only keys the repo sets are
  touched, so a user's global setup is never clobbered.
- **Keys git reads first-value-wins.** A later `-c` cannot replace the repo's
  value for `remote.<n>.uploadpack` / `receivepack` (git warns "more than one
  uploadpack given, using the first") and `core.gitProxy`. They are pinned
  another way: `--upload-pack=git-upload-pack` on `fetch` / `ls-remote`,
  `--receive-pack=git-receive-pack` on `push`, and `GIT_PROXY_COMMAND=` in the
  environment. Cost: a user's own *global* per-remote uploadpack is ignored on
  an untrusted repo. Nothing sensible lives there.
- **Trust.** The worktree package knows nothing about folders. The registry
  registers `repoConfigTrusted(dir)` through `worktree.RegisterRepoConfigTrust`
  in `Open`, and it is asked on every git call, so a trust flip applies to the
  next call, not the next start. No registration, an unknown dir, or an error
  means untrusted. The provenance checks (`FromTrusted`, `CommonDir`, ...) run
  under `untrustedCtx`, which skips the ask, so the check cannot recurse.
- **Project vs worktree.** `dir` is trusted when every project that owns it is
  trusted (`Project.trusted()`: not `$HOME`, not a filesystem root) and, for a
  worktree (a session's `WorktreePath` or anything under `<root>/.worktrees`),
  `worktreeTrusted` also passes. A worktree whose agent config left the trusted
  history is untrusted for git too, even in a trusted project. Nothing is
  cached: provenance is re-checked on every call (several git processes), so a
  checkout or edit that leaves trusted history takes effect on the next call.
  The match is by path,
  no git run: exact project cwd, its repo root found by walking up to `.git`,
  a session's worktree, or `<root>/.worktrees/*`. A project whose cwd is itself
  a linked worktree does not match its main root, so it is untrusted: fail
  closed.
- **Recursion switches.** Every untrusted call sets
  `fetch.recurseSubmodules=false`, `submodule.recurse=false` and
  `push.recurseSubmodules=no`: a submodule's own config (`.git/modules/*`) is
  not in the listing.

## Key table

"Untrusted" is what the daemon does for a repo the user has not trusted.

| Key | Fires on | Untrusted | Verified by |
|---|---|---|---|
| `core.sshCommand` | fetch/push over ssh | global value, else `ssh` (or `$GIT_SSH`) | trap, plus mixed-case, `include.path`, `config.worktree` variants |
| `core.askPass` | https auth | global, else empty | trap against a 401 server |
| `credential.helper`, `credential.<url>.helper` | https auth | reset, global helpers replayed | traps (plain and URL-scoped) |
| `remote.<n>.uploadpack` / `receivepack` | fetch, push to a local path | first-wins: pinned by flag | traps |
| `core.gitProxy` | `git://` | first-wins: `GIT_PROXY_COMMAND=` | trap |
| `filter.<d>.clean/smudge/process` | status, add, checkout, worktree add | global, else empty (no filter) | traps; content stays as written |
| `merge.<d>.driver` | merge (workflow) | global, else `false` (a conflict, never a silent "ours") | trap; conflict asserted |
| `core.editor`, `sequence.editor` | commit -e, rebase -i | global, else `true` | trap for `sequence.editor` |
| `gpg.program`, `gpg.<fmt>.program`, `gpg.ssh.defaultKeyCommand`, `push.gpgSign`, `tag.gpgSign` | signing | global, else a stock program / false | trap via `tag.gpgSign` |
| `trailer.<t>.command/cmd` | commit --trailer | global, else empty | trap |
| `core.pager`, `pager.<cmd>`, `diff.external`, `diff.<d>.command/textconv` | tty paging; diff family (already `--no-ext-diff`/`--no-textconv`) | neutralized | classification only: unreachable without a tty or already off |
| `core.alternateRefsCommand`, `remote.<n>.vcs`, `submodule.<n>.update`, `lfs.customtransfer.*.path`, `lfs.extension.*.clean/smudge`, `lfs.standalonetransferagent` | server side or PATH-bound or LFS | neutralized | classification only |
| `core.fsmonitor`, `core.hooksPath`, `hook.*`, `protocol.ext.allow`, `commit.gpgSign` | | off for every call, trusted or not (#593) | `hardening_test.go` |

Out of scope, on purpose: `url.*.insteadOf` and `http.*` (routing and auth
conveniences, no local execution once `protocol.ext.allow=never`), and
`alias.*` (the daemon never runs one).

Verified against git 2.55 and the git-config docs. `git-lfs` is not exercised
by a trap: its config keys are classified, not fired.

## Residual risk

- **TOCTOU.** Dynamically named keys are found by listing config just before
  the command. An agent that rewrites `.git/config` in a tight loop can slip a
  key in between the two. Closing it needs git to ignore local config, which it
  cannot do.
- **Shared config.** `.git/config` is shared by a repo and every worktree.
  Gating is per call: a trusted worktree's calls read whatever an agent in an
  untrusted sibling wrote. The untrusted sibling's own calls are the guarded
  ones. Trusting a project means trusting the agents you run in it with the
  main checkout's calls.
- **Required filters fail closed.** A planted `filter.x.required=true` with a
  blanked clean command makes `add` fail instead of staging unfiltered content.
- **Per-call cost.** An untrusted call costs one extra `git config --list`; a
  call in a trusted project's worktree costs a provenance check.
- **Submodule status (open).** The recursion switches keep fetch and push out
  of submodules, but `git status` (`UncommittedStatus`) still inspects an
  initialized submodule with that submodule's own config, so a clean filter
  planted in `.git/modules/*/config` runs. `--ignore-submodules=dirty` stops it
  but hides submodule changes from the deletion safety check. Needs a safe
  per-submodule inspection; left as a follow-up.
- Hive pins a repo's `remote.<n>.uploadpack/receivepack` to git's defaults even
  when the user's global config sets one (git cannot override them).

## Files

- `internal/worktree/execkeys.go` (new), `gitcmd.go`, `provenance.go`,
  `inventory.go` (`CommonDir`)
- `internal/registry/gitconfigtrust.go` (new), `registry.go` (register in
  `Open`, withdraw in `Close`)
- `internal/buildinfo/contract.go` (46)
- `cmd/hivegui/frontend/src/components/modals/ProjectEditor.tsx` (hint copy),
  `README.md`, `DESIGN.md`, `.changesets/repo-local-git-exec-keys.md`

## Test strategy

- `execkeys_test.go`: a trap per fireable key, run three ways on a fresh repo:
  plain git must fire it (control), the daemon's git on an untrusted dir must
  not, on a trusted dir must. Variants: included file, `config.worktree`,
  mixed-case spelling, URL-scoped credential helper. Global-config traps still
  fire for an untrusted repo, while the repo's own conflicting one does not.
  Trust flip: the answer is re-read each call. Neutral values fail safe.
  Classification and override-shape tables.
- `gitconfigtrust_test.go`: `repoConfigTrusted` for a trusted project, a good
  and a foreign worktree, a stranger dir and a trust flip; and the real
  `HasUncommitted` against a planted clean filter across untrust and re-trust.
- Mutations, each run on committed work, each fails named tests: dropping the
  override application in `gitCmd` (ssh, credential, askpass variants), the
  upload-pack pin, the receive-pack pin, the `GIT_PROXY_COMMAND` pin, the
  credential reset, the always-trusted gate (worktree and registry), skipping
  project trust, skipping worktree provenance, the recursion switches, and the
  `untrustedCtx` check (infinite recursion, a timeout). Two mutations survive
  and are equivalent on git 2.55: `--includes` (it is the default for a
  listing with no file, kept explicit) and the merge-driver neutral value (an
  empty driver also ends in a conflict).

## Decision log

- 2026-12-11 — Option 3 (trust-gated) chosen by the user, with B-10b / F3 in
  scope. "Honoured only for trusted" is implemented as "untrusted ignores the
  repo's value and falls back to global/system", because spec criteria 2 and 3
  need global filters and helpers to keep working.
- 2026-12-11 — `ProjectTrusted`'s doc says project trust is the gate because
  git config is shared across worktrees. The user asked for worktree-level
  trust as well, so both are required; the shared-config residual is recorded
  above rather than dropped.
- 2026-12-11 — A path-keyed authority, not a context value threaded through
  ~60 call sites, because most read paths are context-free and would otherwise
  silently default to untrusted for trusted users.

## PR convergence ledger
