---
issue: null
title: "Workflow engine: review the design against reality, then finish it"
type: enhancement
complexity: L
priority: P1
stage: IMPLEMENT
---

# Workflow engine: review the design against reality, then finish it

- **Issue:** —
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P1
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
The workflow engine (issue #527 umbrella; A #528, B #529, C #530) runs typed TS workflows over ACP sessions as a bundled plugin (`plugins/workflows`, `docs/design-docs/workflow-engine.md`). It is partly built.
- **Done:** B1 (validator), B2 (store and interpreter), B3b (agent nodes), B3-R7 (daemon acks), B3c (durability, #570).
- **Remaining:** B3a, B3d, B4, B5, and the whole GUI phase C.
- The B plan (`docs/exec-plans/active/529-workflow-engine-b-headless-engine-core.md`) is over 2,000 lines, with a long decision log.

The user wants the engine reviewed and finished. The review comes first, because the scope may no longer match what is needed.

## Desired behavior
1. **Review pass.** One independent reviewer, then the user decides. It produces a short design-vs-code report:
   - what works end to end today
   - which remaining phases are on the critical path to a user running one real workflow from the GUI
   - which planned features are speculative and can be cut or deferred
   - correctness and security issues in the merged code (trust sandbox, checkpoint log, `runs.db` 0600, `PREPARE_WORKTREE`/`COMMIT_WORKTREE`)
2. A **minimal finish line**, agreed with the user: a user picks a bundled workflow (e.g. `planImplementVerify`) in the GUI, starts it on a project, answers its human prompts, watches progress, and gets a result or a branch. Cross-agent: it works with every ACP-capable agent, not just Claude.
3. Implement the remaining phases to that finish line, one PR per phase, following the existing plan where it still holds.

## Success criteria
1. The review report is committed under `docs/design-docs/` with a decision log entry.
2. An e2e-real test runs a bundled workflow end to end against the ACP fake (`acp/acptest`).
3. Each phase PR is green and gated (`/hs-merge-gate`).

## Open questions
Which of the remaining B3a, B3d, B4 and B5 items survive the review. How phase C's GUI fits the context sidebar redesign; probably a tab there.

## Decision log
- **2026-12-09:** The review pass (Desired behavior, step 1) is done. The report is [workflow-engine-review-2026-12](../design-docs/workflow-engine-review-2026-12.md). It finds that "bundled workflow" is not in the design: every workflow is a user `.ts` file, which needs all of B4. It proposes shipping pre-emitted IR instead, which takes B4 off the critical path. It also lists seven verified findings, among them an unstripped `HIVE_WF_TEST_SEAM`, which blocks B5, and a default agent mode that cannot write files. It ends with ten decisions. **All ten decisions are pending the user.** No phase starts until they are made.
- **2026-12-10, P4 embed built (PR pending merge).** The plugin ships in `hived`, off by default; `HIVE_WF_*` is stripped from plugin environments; `ARCHIVE_SESSION` takes `expected_kind`; the five GUI entry points are back; one e2e test runs a bundled workflow against `acptest` (criterion 2). Merge waits on the two prerequisites of decision 5.
- **2026-12-10:** The user made all ten decisions; they are recorded in §7 of the report. The stage moves from PLAN to IMPLEMENT. The plan of record is the report's §5 phase sequence. The B exec plan supplies detail where it still holds.

  The decisions:
  1. **Finish line: both, in one milestone.** Bundled pre-built IR comes first and needs no B4. User `.ts` workflows with full B4 follow: trust and a sandboxed build, with their own `/security-review`.
  2. **Bundled workflow config.** The agent for each role comes from a picker. Write mode uses a new `"ceiling"` token. The check command comes from a start-form input, shown verbatim.
  3. **Node floor: stays at 26,** because B4 needs it.
  4. **tsgo: cut.**
  5. **Git drivers (B-10b, F3): folded into `repo-local-git-exec-keys.md`,** using its option 3 (trust-gated). That depends on `explicit-folder-trust.md`. Both land before the embed phase.
  6. **Windows: v1 refuses check nodes.**
  7. **#543: merges dark now,** with its five visible entry points removed. P3 reworks its start flow and P4 turns it back on.
  8. **Run retention: later.** At most, a `run.delete` topic in a GUI phase.
  9. **GUI placement: #543's modal stays.**
  10. **B3a in P1: only F4 and F5.**

  The phase sequence, one PR each:
  1. **P1 hardening:** F2, F4, F5, F6.
  2. **P2 run end:** B3d, narrowed.
  3. **P3 bundled IR:** `workflows.list` and `run.start`, plus the GUI start flow.
  4. **`explicit-folder-trust`.**
  5. **`repo-local-git-exec-keys`,** trust-gated.
  6. **P4 embed:** F1, the DaemonContract bump, docs, e2e-real, and the GUI entry points back on.
  7. **P5 user `.ts` workflows:** B4 minus tsgo.
