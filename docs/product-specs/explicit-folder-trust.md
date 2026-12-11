---
issue: null
title: "Make agent folder trust an explicit choice"
type: bug
complexity: L
priority: P1
stage: IMPLEMENT
---

# Make agent folder trust an explicit choice

- **Issue:** —
- **Type:** bug
- **Complexity:** L
- **Priority:** P1
- **Exec plan:** [docs/exec-plans/active/explicit-folder-trust.md](../exec-plans/active/explicit-folder-trust.md)
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
`internal/registry/acp_trust_folder.go` (`hiveKnowsFolder`, ~:23-60) treats any registered project folder, and any worktree Hive created from it, as **trusted**. For Claude ACP sessions, trust allows the repo's `.claude` hooks, `.mcp.json` servers and `apiKeyHelper` to run, so adding a freshly cloned untrusted repo as a project skips Claude's own trust dialog. The add-project UI never mentions this.

Workflow worktrees can be cut from any commit-ish (`docs/plugins.md` ~:496), so a fetched fork or PR commit inherits trust too. Codex and Pi ACP adapters run folder config regardless, and the user only gets a notice (`internal/registry/acp.go` ~:1234).

## Desired behavior
1. Folder trust is its own per-project setting, stored with the project. It defaults to **not trusted** for new projects. Existing projects keep their current effective trust (migration), so nothing changes silently for current users.
2. The add-project and edit-project dialogs show a "Trust this folder's agent config (hooks, MCP servers)" choice that names the consequence.
3. Starting a session in an untrusted project shows a non-blocking notice once, with a way to grant trust.
   - Claude ACP: the untrusted setting is enforced (no `.claude` hooks, `.mcp.json` or `apiKeyHelper`).
   - Codex and Pi: their adapters run folder config regardless, so Hive cannot enforce the setting. Before such a session starts in an untrusted project, Hive asks for confirmation that names what will run. The plan must check whether each adapter offers a flag to suppress folder config and use it if so.
4. Worktrees inherit trust only when their base commit is reachable from a ref the project already trusted at the time trust was granted, such as `origin/<default>` or a branch recorded with the grant. A local branch name alone is not proof of provenance, because a user can point one at a fetched foreign commit.
5. Migration: if the new rule revokes trust from an existing worktree, Hive shows it once on that worktree's row, with a way to re-grant.

## Success criteria
1. Registry tests:
   - a new project is untrusted
   - a migrated existing project keeps its trust
   - a worktree from a foreign commit is untrusted
2. The ACP Claude start passes the right trust decision. Tested with the acp fake.
3. UI copy follows the dialog policy (`[enter]`/`[esc]` hints).

## Non-goals
Sandboxing agents.

Defending against a local actor with a shell. The worktree rule guards
against untrusted repository content: a fetched fork, a PR head, a
branch reset onto foreign history. Someone who can run commands as the
user can move the remote-tracking ref (`git update-ref`) or edit
`~/.claude` directly, and nothing here stops that.

Closing the gap between check and start. Trust is judged when an agent
starts, from what is on disk then. A file written into the config
surface after the check and before the adapter reads it is not seen.
The window is the adapter's start-up, and writing into it takes local
access, which the previous paragraph already excludes.

Following config that points outside the compared paths. Pi's
`.pi/settings.json` can name extension and skill paths anywhere, and a
Codex marketplace names plugin folders anywhere in the repo. The
pointer is compared; the content it points at is not.

Gemini's `.env`, read from the working directory up to the repository
root. It is not compared, because a worktree with a copied `.env` would
otherwise lose its trust.

Git's `ident` attribute. File content is hashed with the worktree's own
`.gitattributes`, so `ident` lets `$Id: …$` stand in for a committed
`$Id$`. Closing that needs `git --attr-source` (2.40+), which Apple's
bundled git lacks.
