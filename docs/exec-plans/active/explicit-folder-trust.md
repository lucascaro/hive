# Make agent folder trust an explicit choice

- **Spec:** [docs/product-specs/explicit-folder-trust.md](../../product-specs/explicit-folder-trust.md)
- **Issue:** —
- **Stage:** IMPLEMENT
- **Status:** active
- **Branch:** feature/explicit-folder-trust

## Summary

Folder trust stops being "Hive knows this folder" and becomes a per-project
setting the user chooses, default off. The registry answers "is this
project trusted?" from persisted state alone, so the follow-up
([repo-local-git-exec-keys](../../product-specs/repo-local-git-exec-keys.md))
can gate repo-local git exec keys on it without a git call.

## Research

- `hiveKnowsFolder` (`internal/registry/acp_trust_folder.go`) has one caller,
  `acpFolderTrusted`, called once per `startACP`. It trusts a cwd that equals
  any project folder (skipping empty, `$HOME` and FS roots), or the entry's
  own worktree. For Claude, `~/.claude.json` trust is checked first.
- **Codex** (`@agentclientprotocol/codex-acp@2.1.1`, `dist/index.js:34203`):
  `createSessionConfig` overwrites `projects` with `{[cwd]: {trust_level:
  "trusted"}}` for every session root. No flag or config can undo it.
- **Pi**: pi 0.79.0 (2026-06-08) added project trust. `--no-approve` "ignores
  trust-gated project-local configuration and resources" (`docs/cli.md`), and
  a command-line override wins over extensions and saved decisions
  (`docs/security.md`). In RPC mode with no override or saved decision, pi
  already skips project resources unless `defaultProjectTrust` is `always`.
  Before 0.79, pi accepts any unknown long flag as an extension flag
  (`dist/cli/args.js:169`, 0.78.1) and loads `.pi/` unconditionally, so the
  flag fails open on an old pi and Hive cannot tell which pi is installed.
  pi-acp 0.0.34 still reads `.pi/settings.json` and `.pi/prompts` itself
  (data only, no execution), and context files (`AGENTS.md`, `CLAUDE.md`)
  load regardless of trust.
- `RunWorktreeHooks` (#593) is the lock-step template for a per-project
  setting: persist, `Project`, `Info()`, `CreateProjectReq`,
  `UpdateProjectReq` `*bool`, a separate GUI setter, plugin refusal arms, the
  editor checkbox, both mock bridges.
- Worktrees: `git worktree add -b <branch> <path> <base>` writes a reflog entry
  `branch: Created from <base>` for the new branch
  (`core.logAllRefUpdates` defaults on), so the oldest reflog entry of a
  worktree's branch is the commit it was cut from. That is the base the
  provenance rule needs, and it exists for worktrees created before this
  change too.

## Decisions

1. **Persisted shape.** `project.json` gains `folder_trust`: `"trusted"`,
   `"untrusted"`, or absent. Absent means a project written before this change,
   and it loads as trusted unless its folder is empty, `$HOME` or a filesystem
   root, the folders `hiveKnowsFolder` never trusted. The first load after
   the upgrade writes the resolved value back, so migration runs once. Every
   new project writes an explicit value. The daemon refuses a grant on an
   empty, `$HOME` or root folder. Changing a project's folder resets it to
   untrusted unless the same request sets trust.
2. **API for the git layer.** `Registry.ProjectTrusted(projectID) bool` reads
   persisted state under `r.mu` and runs no git command. Git config is shared
   by a repo's main checkout and its worktrees, so project trust is the right
   gate for repo-local git keys. The follow-up threads it through ctx the way
   `hooksCtx` → `worktree.WithHooks` does today.
3. **Worktree provenance.** At every ACP start, a worktree session's folder
   is trusted when its project is trusted and the worktree's base is
   reachable from the project's default ref (`origin/HEAD`'s target, else the
   local default branch), or from a commit the user granted. The base is the
   oldest reflog entry of the worktree's branch, or `HEAD` when detached or
   the reflog is gone. The check is computed when needed, so no worktree
   records are added.
   - *Why reflog, not a recorded base:* a record would cover only worktrees
     Hive creates after this change. The reflog also covers adopted and
     pre-existing worktrees.
   - *Agent-writable `.git`:* a process that can rewrite the reflog or move
     `origin/<default>` can already edit the trusted checkout's own
     `.claude/` files, so this adds no new capability. The rule targets
     content authored elsewhere: a fetched fork or PR commit.
   - The default ref is resolved at check time, not pinned when trust is
     granted. Recorded as a deviation from the spec's wording.
4. **Re-grant a worktree.** `TRUST_WORKTREE{project_id, path, trust}`. With
   `trust: true`, the worktree's base commit is added to the project's
   `trusted_commits`, so any worktree cut from it is trusted. Either answer
   clears that path's migration notice.
5. **Migration notice.** On first load after the upgrade, every
   migrated-trusted project's worktree sessions are checked in the
   background, off `r.mu`. Worktrees that fail the rule are listed in
   `revoked_worktrees`, which is persisted and sent on `ProjectInfo`. Their
   rows show a "Trust revoked" button until it is answered.
6. **Claude store.** For a folder Hive owns (a non-excluded project folder or
   the entry's worktree), Hive's setting is authoritative and
   `~/.claude.json` is not consulted. Other folders, and excluded ones like a
   `$HOME`-rooted default project, keep the Claude-store fallback, so their
   effective trust is unchanged.
7. **Codex and Pi need a confirmation.** Hive enforces this, not the GUI. In
   an untrusted folder, a Codex or Pi ACP start from `CREATE_SESSION` or
   `SET_SESSION_KIND(acp)` is refused (`untrusted_folder`) unless the request
   carries `allow_untrusted_config: true`. Plugins are refused that field.
   Restart and revive don't ask again: the session was confirmed, or already
   existed, when it started. Pi also gets `--no-approve` through a second
   shim, so pi 0.79 or later loads none of the folder's config. Pi still
   needs the confirmation, because an older pi ignores the flag and Hive
   cannot tell the version. The confirmation copy says so. A follow-up can
   drop the confirmation behind a `pi --version` probe.
8. **Once-per-project notice.** Only for ACP sessions; PTY agents show their
   own trust dialogs. When the GUI starts an ACP session in an untrusted
   project, an info banner appears with `Trust folder` and dismiss. It is shown
   once per project, remembered in `localStorage` (`hive.trustNoticeShown`).
   The per-start transcript notice stays.
9. **Plugins** are refused `folder_trusted: true` on CREATE and UPDATE
   PROJECT, the whole `TRUST_WORKTREE` frame, and `allow_untrusted_config`.

## Steps

1. Registry: fields, persistence, migration, `ProjectTrusted`, `FolderTrusted`
   (replaces `hiveKnowsFolder`), `TrustWorktree`, background revoke scan.
2. Worktree package: `BranchBase(wtPath)` and `IsAncestorCommit`, both through
   `gitCmd`.
3. Wire: `ProjectInfo.folder_trusted`, `revoked_worktrees`;
   `CreateProjectReq.folder_trusted`; `UpdateProjectReq.folder_trusted`;
   `CreateSpec.allow_untrusted_config`; `SetSessionKindReq.allow_untrusted_config`;
   `TRUST_WORKTREE` frame and `TrustWorktreeReq`; `untrusted_folder` code.
4. Daemon: dispatch `TRUST_WORKTREE` (off the read loop, since it runs git),
   map the error code, plugin refusals.
5. ACP: gate in `finishCreateACP` and `SetKind`; Pi shim variant; Claude
   authority rule; notice wording.
6. GUI: `App.CreateProject(…, folderTrusted)`, `SetProjectFolderTrust`,
   `TrustWorktree`, `CreateSessionOpts.AllowUntrustedConfig`,
   `SetSessionKind(…, allowUntrusted)`; ProjectEditor checkbox; launcher
   confirmation (ChoiceDialog, `[enter]`/`[esc]`); trust banner; revoked
   button on session rows and worktree groups; both mock bridges.
7. `hived-ws-bridge` and `internal/wire/testclient` pass the JSON through
   unchanged. Grep for anything they build by hand.
8. DaemonContract bump, changeset, DESIGN.md (persistence rule), README,
   `docs/plugins.md` refusal table, `acp-session-kind.md` trust section.

## Tests

- Registry: new project untrusted; legacy project migrates trusted and writes
  the field back; a legacy `$HOME` project stays untrusted; grant refused on
  `$HOME`; a cwd change resets trust; `ProjectTrusted` round-trips a reopen.
- Provenance: a real git repo with `origin`; a worktree from `origin/main` is
  trusted; a worktree from a foreign commit (fetched from a second repo) is
  untrusted; after `TrustWorktree` it is trusted; a migration scan lists the
  foreign one in `revoked_worktrees`.
- ACP via the acp fake: untrusted Claude sends `settingSources ["user"]` and a
  trusted one does not, through the real trust path, not the test seam. An
  untrusted Codex create without the ack is refused with `untrusted_folder`;
  with the ack it starts. Pi gets the `--no-approve` shim.
- Daemon: plugin refusals for each new field and frame.
- DOM: ProjectEditor trust checkbox (create and edit); the launcher
  confirmation shows `[enter]`/`[esc]` hints and sends the ack; the revoked
  button.
- e2e (mock): the trust checkbox persists through the editor.

## Risks

- Old pi (<0.79) ignores `--no-approve`; covered by the confirmation.
- Codex cannot be enforced at all; covered by the confirmation.
- A local default branch counts as a trusted ref only when the repo has no
  `origin`.
- Downgrade then upgrade: an older daemon that rewrites a project's
  `project.json` (rename, recolour) drops `folder_trust`, and the next
  upgrade migrates it to trusted again. Accepted: downgrades are rare and
  the field is only lost on a project edit made under the old build.
- Reflog expiry (90 days by default) on an old worktree branch falls back to
  `HEAD`, so an old worktree with unmerged commits reads as untrusted until
  re-granted.

## Decision log

- **2026-12-10** — Complexity M → L: the setting touches registry,
  wire, daemon, ACP start, the Pi shim and four GUI surfaces.
- **2026-12-10** — Decisions 1–9 above, made from the spec and the code
  without a product-level gap. The advisor reviewed the approach.
- **2026-12-10** — Independent security review of PR #611. Fixed:
  - Refs are passed to git as full `refs/remotes/...` names: a short
    `origin/main` resolves to a local `refs/heads/origin/main` first.
  - The Codex/Pi gate moved into `startACP`, so restart, revive and boot
    revive enforce it too. The user's confirmation is persisted per
    session (`untrusted_config_ok`). ACP sessions that predate explicit
    trust are grandfathered once, as their projects are.
  - A create refused after its entry exists (an existing local branch at
    a foreign commit) removes the entry and the worktree it made, so the
    GUI's confirmed retry has no dead twin.
  - A worktree is trusted only when it shares the project's git common
    dir, and `TRUST_WORKTREE` refuses another repository's worktree.
  - The GUI keys its retry to the refused create's `req_id`, which the
    daemon already echoes on every error, instead of a 10 s slot.
  - A marker file (`projects/folder-trust.json`) written after the first
    migration means a missing `folder_trust` is untrusted, not legacy: a
    downgrade and upgrade no longer re-trusts a project.
  - `trustExcluded` resolves symlinks before the root check.
- **2026-12-10** — Open, escalated to the coordinator: the provenance
  rule judges a branch's creation point, so a branch reset onto foreign
  history after creation stays trusted. No sound rule that is also cheap
  keeps an agent's own later commits trusted; options are in the PR.
- **2026-12-11** — The user chose option C, the config-surface diff. A
  worktree is trusted iff `HEAD` has a merge-base with the trusted ref
  (or a granted commit) and the agent-config surface is byte-identical to
  that merge-base, on disk: tracked files (committed, staged or not) and
  any untracked or ignored file. The reflog base is gone.
  - The surface is one per-agent table, `agentConfigSurface` in
    `internal/registry/trust.go`: Claude `.claude/` and `.mcp.json`,
    Codex `.codex/`, Pi `.pi/`, and Gemini `.gemini/` (its
    `settings.json` declares MCP servers; it can run over ACP). The union
    is checked whatever the agent, since a session can change kind.
    Copilot is left out: no project-local executable config was
    confirmed for it.
  - Root `CLAUDE.md` and `AGENTS.md` are not in the surface. Claude does
    load `CLAUDE.md` as project memory, and Codex reads `AGENTS.md`, but
    both are prompt text: they cannot run a command without the agent's
    own permission flow, while hooks, MCP servers and `apiKeyHelper` run
    unasked. Agents also edit them routinely, so including them would
    drop trust on ordinary work.
  - A `TRUST_WORKTREE` grant now pins the worktree's `HEAD`, not its
    creation point.
  - Known cost: a gitignored `.claude/settings.local.json` written after
    creation (Claude writes one when a PTY user picks "always allow")
    makes the worktree untrusted until it is granted. That is the rule
    working: the file can hold hooks.
  - Repo git config and git hooks are not covered here. They are the
    git-exec-keys follow-up's, gated by `ProjectTrusted`.
- **2026-12-11** — Re-review of option C found bypasses; all fixed, each
  with a regression test that fails on the previous code or under a
  mutation.
  - H1, case variants: `.MCP.json` or `.Claude/` slipped past a
    case-sensitive pathspec and are the same file on APFS and NTFS.
    Names now match case-insensitively.
  - M1, M3, the index: assume-unchanged, skip-worktree, sparse checkout,
    a forged stat and an `ignore=all` submodule could all hide a change
    from `git diff` and `ls-files`. Rather than patch each, the check no
    longer reads the index. It lists the trusted commit's tree
    (`ls-tree`), walks the disk and hashes every file it finds
    (`hash-object --stdin-paths`, so a CRLF checkout of an LF blob still
    matches). A gitlink in the tree fails, and a submodule's files on
    disk fail as files the tree does not have.
  - L1: a symlink anywhere in the surface fails, in the tree or on disk.
  - Known ceiling: `hash-object` applies the worktree's own
    `.gitattributes`, so an `ident` attribute lets `$Id: …$` stand in for
    a committed `$Id$`. Pinning attributes to the trusted commit needs
    `--attr-source` (git 2.40+), which Apple's git does not have yet.
  - M2: a grant vouched for its merge-base with `HEAD`, history the user
    never saw. Now `HEAD` must descend from the granted commit, and the
    config is compared against that commit itself. The merge-base stays
    for the default ref only. The dialog says so.
  - L3: `TRUST_WORKTREE` carries `head`, the commit the question showed.
    `ProjectInfo.revoked_heads` supplies it (recorded by migration). A
    grant naming any other commit is refused, and `revoked_heads` is
    updated so the next question shows the new one.
  - L4: `session.json` now always writes `untrusted_config_ok`, and only
    an ACP session without the key (written by an older daemon) is
    grandfathered. A marker write is retried; one that keeps failing is
    logged as an error and not recorded as done.
  - L5: changing a project's folder drops its `TrustedCommits`,
    `RevokedWorktrees` and `RevokedHeads`.
  - L2, threat model: the rule guards against untrusted repository
    content, not a local actor with a shell (`git update-ref` of the
    remote ref), and is judged at start. A write between the check and
    the adapter reading its config is not seen. Both are recorded as
    non-goals in the spec.
  - Surface, from the agents' current docs: `.agents/` (Codex, Gemini,
    Pi: `.agents/skills`; Codex: `.agents/plugins/marketplace.json`) and
    `.claude-plugin/` (Codex reads `marketplace.json` from it) join the
    table. Sources: https://learn.chatgpt.com/docs/build-skills,
    https://developers.openai.com/plugins/build/plugins,
    https://geminicli.com/docs/cli/skills/,
    https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/skills.md.
  - Open, escalated: agents also load executable config from places a
    repo-root table cannot cover. Claude lazily loads skills (which can
    declare hooks and run `!`cmd``) from a nested `<subdir>/.claude/skills/`
    (https://code.claude.com/docs/en/skills). Config inside the surface
    can point outside it: Claude's local-directory marketplaces resolve
    against the main checkout
    (https://code.claude.com/docs/en/plugins/org), Pi's
    `.pi/settings.json` takes paths anywhere
    (https://github.com/badlogic/pi-mono/blob/main/packages/coding-agent/docs/settings.md),
    and Codex plugins live at any path a marketplace names. Gemini reads
    `.env` from the cwd up to the repo root
    (https://geminicli.com/docs/reference/configuration/). Options are in
    the PR.
- **2026-12-11** — The user decided the open items.
  - Nested Claude config, option (a): `.claude` counts at any depth,
    case-insensitively (`worktree.AnyDepth` in the table). The trusted
    side filters one repo-wide `ls-tree -r`. On disk, names come from
    `git ls-files --cached --others` with an icase glob, with no
    excludes, so ignored files count. Each name is then checked on
    disk and hashed. A symlink, a gitlink, or a nested repository or
    sparse directory entry (`dir/`) fails, as at the root. Cost: one
    untracked walk per start, `node_modules` included.
  - Config that points outside the surface (Pi settings paths, Codex
    marketplace plugin folders) is a documented gap. It is in the
    spec's non-goals and `trust.go`.
  - Gemini's `.env` is left out of the table and documented the same
    way.
  - The `ident` attribute ceiling is accepted and documented.
  - Not covered either: a submodule's own working tree (git does not
    list inside it). The gitlink is compared, and its content is the
    pinned commit unless someone edits it locally.

## Progress

- 2026-12-10 — Registry, wire, daemon, worktree provenance, Pi shim and
  migration landed with tests (commit 209ec7b5).
- 2026-12-10 — Clients in lock-step (hivegui, ws-bridge, testclient, both
  JS mock bridges, plugin SDK), GUI: project-editor checkbox, Codex/Pi
  confirmation (Enter = Start anyway, Esc = Cancel), retry of a daemon
  `untrusted_folder` refusal for creates and hand-backs, once-per-project
  banner, revoked-worktree row mark and dialog. DaemonContract 45. Docs.
  Deviation: the create pre-check also judges an existing worktree's
  provenance (`createTrusted(p, spec)`), so a trusted project's foreign
  worktree gets the same confirm-and-retry instead of a failed session.

## PR convergence ledger
