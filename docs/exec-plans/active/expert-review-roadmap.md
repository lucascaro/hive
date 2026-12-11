# Expert-review roadmap (2026-12)

- **Issue:** — (local specs by the user's choice)
- **Status:** active
- **Source:** six parallel expert reviews on 2026-12-01: UX, security, reliability, architecture, performance, AI-era product strategy. The findings were spot-checked against the code before ranking.

## Summary

The aim is a Hive that is more cohesive, robust, secure and performant.
- **Round 1** is small fixes. Each ships as an independent PR carrying its own spec and exec plan.
- **Round 2** is larger pieces. They are specced here and get their own exec plans through `/hs-feature-plan` before implementation.

## User decisions (2026-12-01)

- **Plan review** stays an opt-in experiment, disabled by default.
- **Laya** stays an experiment and disabled by default (`laya_enabled: false` already). No hardening work until it gets traction.
- **Dictation** is used and stays a supported feature. It is not frozen.
- **Default keybindings** stay as they are.
- **Attention queue** lives in the right sidebar, redesigned as the **context sidebar**.
- **Orchestration** should work the same across agents.
- **Workflow engine** gets a review, then gets finished.
- **Specs are local:** no GitHub issues. Round-1 work ships as pushed PRs.

## Round 1: small fixes (implemented by subagents, one PR each)

| Slug | What | PR |
|---|---|---|
| `daemon-crash-safety` | `SetCrashOutput`; `recover` at the connection boundary and in the VT wrapper; `FuzzVTWrite` | — |
| `registry-state-durability` | one `entryFromMeta` (fixes the dropped `awaitingChoice`); quarantine corrupt state files; fsync; failed creates never revive | — |
| `git-and-plugin-install-hardening` | every worktree git call hardened like `safeGit`; plugin git installs isolated from global config and stripped of symlinks; asset server contained | — |
| `small-ux-a11y-fixes` | ProjectEditor key hints; tile pulse honours reduced motion; OSC 8 links show their target | — |
| `architecture-guardrails` | `internal/statedir` leaf package; `arch_test` enforcing layers and GUI/hivebar deps; `-race` in CI; runtime log rotation | after crash-safety |

Docs fixes ship in the roadmap PR itself:
- AGENTS.md contradictions (graphify rebuilds, CHANGELOG) and the empty build/lint/test commands
- a stale `site/features.json` entry
- `PRODUCT_SENSE.md`, drafted for review

## Round 2: specced, sequenced

Order follows dependency and leverage. Each item gets an exec plan before code.

1. [wire-frame-descriptor-table](../../product-specs/wire-frame-descriptor-table.md) (P1, L).
   - Ship the frame table and allowlist policy first (the security win), then capabilities, then codegen.
   - It unblocks 3, 8 and 9.
2. [windows-update-signature](../../product-specs/windows-update-signature.md) (P1, M). Independent. Key custody is the user's decision.
3. [explicit-folder-trust](../../product-specs/explicit-folder-trust.md) (P1, M). Can start before 1. Item 1 only gives its trust setting a capability-gated wire shape.
4. [workflow-engine-review-and-completion](../../product-specs/workflow-engine-review-and-completion.md) (P1, L). Review first, then the agreed finish line.
5. [context-sidebar-attention-queue](../../product-specs/context-sidebar-attention-queue.md) (P1, L). Needs a design pass first. It will also host the workflow GUI and plan review.
6. [cross-agent-orchestration-parity](../../product-specs/cross-agent-orchestration-parity.md) (P2, M). Goes with 4, since the engine is the proposed cross-agent orchestrator.
7. [terminal-output-perf](../../product-specs/terminal-output-perf.md) (P2, M). Measure first. It must not violate the attach-replays-scrollback rule without a design note and a reproducer.
8. [worktree-review-lane](../../product-specs/worktree-review-lane.md) (P2, L). After 1, which sets the wire shape, and 5, which sets the surface.
9. [registry-entry-decomposition](../../product-specs/registry-entry-decomposition.md) (P3, L). Last and highest risk.
10. [repo-local-git-exec-keys](../../product-specs/repo-local-git-exec-keys.md) (P2, M). Follows #593 and 3 (folder trust). Option 3, trust-gated: exec plan [repo-local-git-exec-keys](repo-local-git-exec-keys.md).

Already specced elsewhere and still relevant: **554**, the agent control credential. This is the accepted risk behind the top security finding: any agent with a shell can use the full control protocol.

## Explicitly not doing (from the reviews)

- Freezing dictation. The user uses it.
- Hardening Laya. It stays disabled instead.
- Plan review on by default.
- Changing ⌘K or any other default.
- Keeping PTYs alive across a daemon crash with a per-PTY holder process. This is an open architecture question, revisit after crash-safety lands and crash logs exist.

## Decision log

- 2026-12-01: roadmap created from the expert reviews; user decisions above.

## Progress

- [ ] Round 1 PRs open
- [ ] Round 1 merged
- [ ] Round 2 item 1 planned
