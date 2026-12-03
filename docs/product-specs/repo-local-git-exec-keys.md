---
issue: null
title: "Stop repo-local git config from running code through the daemon"
type: bug
complexity: M
priority: P2
stage: TRIAGE
---

# Stop repo-local git config from running code through the daemon

- **Issue:** —
- **Type:** bug
- **Complexity:** M
- **Priority:** P2
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)
- **Follows:** git-and-plugin-install-hardening (PR #593), "Residual risk"

## Problem
PR #593 turns off hooks, fsmonitor, external diff, textconv, `ext::` and signing for every git command the daemon runs. On purpose, it leaves on the keys that authentication and LFS depend on.

A sandboxed agent can write `.git/config` and `.gitattributes`, so it can still plant any of the keys below. The daemon then runs that command outside the sandbox on its next fetch, push or status call.

| Key | Fires on |
|---|---|
| `credential.helper` | fetch / push (https) |
| `core.sshCommand` | fetch / push (ssh) |
| `core.askPass` | fetch / push |
| `remote.<n>.uploadpack` / `receivepack` | fetch / push |
| `filter.<drv>.clean/smudge/process` | status, diff, worktree add |
| `merge.<drv>.driver` | workflow merge |

## Decision needed (PLAN stage)
1. **Global/system scope only.** For these keys, the daemon ignores repo-local and worktree values and re-reads them from `--global`/`--system`.
   - Cost: per-repo deploy keys (`core.sshCommand`) and per-repo helpers stop working for Hive's own fetch and push.
2. **Allowlist.** Repo-local values are honored only when they match a value the user approved, stored per project by the registry, never in the repo.
3. **Trust-gated.** Repo-local values are honored only for projects marked trusted. This reuses [explicit-folder-trust](explicit-folder-trust.md).

Option 3 is the likely fit, since trust already decides what repo-controlled config may run.

## Success criteria
1. The trapped-repo harness from #593 (`internal/worktree/hardening_test.go`) gains a trap for each key in the table. With the project untrusted, or under the chosen gate, no daemon git call fires any trap.
2. LFS checkout and LFS dirty-state detection still work when filters are defined in global or system config.
3. Fetch and push with a credential helper or ssh command defined in global config still work.
4. Each guard has a mutation test: removing it fails the trap test for that key.

## Non-goals
- Git commands that agents or the user run themselves. Hive does not wrap those.
- Plugin install. #593 already isolates it from global config.
