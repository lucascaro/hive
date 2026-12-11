# Workflow engine review, 2026-12

Independent design-vs-code review for
[workflow-engine-review-and-completion](../product-specs/workflow-engine-review-and-completion.md),
step 1. Reviewed at `origin/main` `f82c5286` and PR #543 (`feature/530-gui-impl`)
as of 2026-12-09. Inputs: [workflow-engine.md](workflow-engine.md), specs 527–530,
the B exec plan, and the merged code. The conclusions come from the code, not
from the plans. **Exposure today is none for every finding:** `plugins/embed.go`
bundles only `plan-review`, so the engine reaches no user until B5 embeds it.

## 1. What works end to end today

What I ran, on macOS with Node 24.16 and Go pinned to the `go.mod` toolchain:
- `node --test 'plugins/workflows/**/*.test.ts'`: 387 pass, 0 fail. I did not
  run CI's second pass (`HIVE_SIM_REPLY_MS=30`).
- `go test ./internal/workflowe2e/ ./internal/worktree/ ./internal/plugin/ ./internal/acp/...`:
  all ok, 273 top-level passes, no skips. The harness installs the plugin with
  its Node 26 floor removed, because the local Node is 24, and runs it against
  an in-process `hived` on temp `HIVE_SOCKET` and `HIVE_STATE_DIR`.

What is proven in code and tests:
- The IR validator (shape, semantics, catalog).
- The interpreter over loops, maps, groups and conditional edges.
- The `runs.db` checkpoint log: one transaction per transition, `seq`
  consistent with the node rows.
- Check nodes (argv, no shell, group kill), human nodes, and agent nodes over
  ACP (the fake adapter): `submit_result`, the F3 re-prompt, permissions
  surfaced as waits, timeouts, cancel.
- Run worktrees (`PREPARE_WORKTREE` / `COMMIT_WORKTREE`, merges, conflicts).
- Crash, restart and reconnect recovery (B3c), and the GUI read topics
  (`runs.list`, `run.get`, `run.nodes`, `node.get`, `run.events`, `run.cancel`,
  `run.retry`, `human.answer`, the `run.event` push).

What is missing:
- **No one can start a run.** Only the test seam `test.start-run` can, and
  `workflows.list`, `workflow.trust.*`, `workflow.build` and `run.start` do not
  exist (B4).
- **No build ships the plugin** (B5).
- **Runs never clean up after themselves.** Their ACP sessions and worktrees
  stay when a run ends (B3d).

## 2. Critical path to the minimal finish line

Finish line: a user picks a bundled workflow in the GUI, starts it on a
project, answers its prompts, watches it run, and gets a result or a branch,
with any ACP agent.

**Main finding: "bundled workflow" is not in the design.** Today every workflow
is a user-authored `<project>/.hive/workflows/*.ts`, and to run one needs all
of B4: snapshot, trust, a tsgo download and a sandboxed Node build.
`planImplementVerify` is a library *function*: its agents, modes and check
argv are fixed at authoring time (`sdk/dsl.ts:180-200`). A bundled workflow
can instead ship as **pre-emitted IR**, which `tools/emit.ts` already
produces. IR is data: `shape`, `validate` and `catalog` already gate it, and
no user code runs. That takes B4 off the critical path entirely (decision 1).

Cross-agent blocker, whichever way decision 1 goes:
- An agent node with no `mode` runs in the agent's *least* permissive mode
  (`engine/agent.ts:144`; `ir/catalog.ts:41-46`).
- That is `plan` for Claude and `read-only` for Codex, so an implementer node
  with no mode cannot edit files.
- Mode ids differ per agent, so one IR cannot name a write mode that works on
  every agent.
- The daemon already reads `""` as "the user's ceiling" (`catalog.ts:42`), so
  an IR token for "run at the ceiling" is a small fix (decision 2).

Remaining items, one by one (✅ on path · ✂️ cut or defer · ➖ not needed):

| Item | Verdict | Why |
|---|---|---|
| B3a `lstart` TZ fix + boot identity | ✅ (small) | Finding F4. Cheap, and it removes the bug that kills a stranger or orphans a check. |
| B3a `#refuse` reaps first | ✅ (small) | Finding F5. |
| B3a verify before every signal, recorded members, strict survivors (B-23) | ✂️ | Hardening for a grandchild that outlives a crash. A real edge case, not on the path. |
| B3a start gate (B-22) | ✂️ | Closes the spawn-to-commit crash gap: an engine death within milliseconds. Worth doing later. |
| B3a Windows job helper (B-24) | ✂️ | A new `hived` subcommand, and it needs a real Windows gate. Mark checks as unsupported on Windows for v1 (decision 6). |
| B3d.1 archive sessions + remove clean worktrees at run end | ✅ | Without it, every run leaves N sessions in the sidebar and N worktrees. The branch the user gets survives either way. |
| B3d.2 cancel stale turns after a disconnect-time run end | ✅ (narrow) | Otherwise an agent turn keeps running (and spending tokens) after its run has ended. Keep the pinned cancel; the orphan-by-principal sweep can wait. |
| B3d.3 fan-out bench, `acptest.FlagChatty` | ✂️ | Measurement. B3c's reconnect is already unit-tested. |
| B4 snapshot + trust + `workflow.trust.*` | ➖ if decision 1 = bundled IR; otherwise ✅ | |
| B4 sandboxed build child | ➖ / ✅ as above | Node's own docs: the permission model "does not provide security guarantees in the presence of malicious code" (v26.15.0, `permissions.html`). The plan's "no … network (Node ≥ 25)" overclaims. The trust prompt and the hash pin are the real boundary. |
| B4 tsgo download + type check | ✂️ even with user `.ts` | A pinned ~10 MB download plus a tar reader, for diagnostics only. `shape`/`validate`/`catalog` already reject bad IR, and the build reports TS syntax errors. |
| B4 `workflows.list`, `run.start` | ✅ | In bundled form: list the shipped IRs and start one with an input. |
| B4 git filter/merge driver review (B-10b) | ➖ here | Finding F3. Fix once, for every daemon git call, in `repo-local-git-exec-keys.md`. |
| B5 embed + DaemonContract bump + docs + changeset | ✅ | |
| B5 strip `HIVE_WF_*` from the plugin env | ✅ blocker | Finding F1. |
| B5 `seq` contract test | ✅ (cheap) | #543's overlay depends on it. |
| B5 push coalescing | ✂️ | `batchForPush` already caps every push at 48 KiB. |
| B5 `agent.usage` wiring | ✂️ | Not needed to run a workflow. |
| e2e-real: bundled workflow against `acptest` | ✅ | Success criterion 2. |

## 3. Speculative or cuttable

- **tsgo.** It is a supply-chain surface, a download path and a platform
  table, in exchange for nicer error messages.
- **The Windows job helper and B-22/B-23 depth.** These are correct designs
  for rare crash windows. Ship them after a real workflow has run.
- **`agent.usage`, coalescing, the fan-out bench.** Observability and scale
  work for a feature that has no users yet.
- **B-10a agent-config linking.** Already deferred. Keep it deferred.
- **The B plan itself.** At 3,136 lines, with gate rounds measured in the
  double digits, process cost is now the main schedule risk. One PR per phase
  below, each gated against *this* report's scope rather than the full plan.

## 4. Correctness and security findings (merged code)

Each finding was verified as stated. Severity assumes the plugin is embedded
(B5).

| # | Where | Failure scenario | Severity |
|---|---|---|---|
| F1 | `internal/plugin/manager.go:782-797` (`pluginEnv`), `plugins/workflows/main.mjs:21`, `engine/topics.ts:155` | `pluginEnv` passes the daemon's whole environment through and strips only `HIVE_SOCKET`, `HIVE_SESSION_*` and `HIVE_PLUGIN_*`. If `hived` starts with `HIVE_WF_TEST_SEAM=1` (a stray dev shell, a launchd plist), the embedded plugin answers `test.start-run`. Any UI client can then run arbitrary IR, including check argv, with no trust step. `HIVE_WF_TEST_PAUSE` and `HIVE_WF_CANCEL_GRACE_MS` leak the same way. | **High at B5** (blocker); none today |
| F2 | `engine/agent.ts:144`, `ir/catalog.ts:41-46` | An omitted mode is the agent's first (least permissive) mode: Claude `plan`, Codex `read-only`. An implementer node with no `mode` cannot write. It ends without edits, or it raises permission waits on every write. A named mode is agent-specific, so a shared workflow cannot work across agents. | **Medium** (correctness; blocks "every ACP agent") |
| F3 | `internal/worktree/workflow.go:508` (`safeGit`), used by `CommitAll:456` and `MergeBranches:401` | Repo-local `filter.<x>.clean/smudge` and `merge.<x>.driver` still run. **Reproduced:** with `filter.x.clean` in `.git/config` and `* filter=x` in `.gitattributes`, `git add -A` under `safeGit`'s flags ran the command. An agent that can write `<root>/.git/config` (`../../.git` from its worktree) but cannot otherwise execute code turns that into execution by the daemon, outside the agent's sandbox, at the next `COMMIT_WORKTREE`. An agent that can already execute code (Pi, any auto mode) gains nothing. | **Medium**. Same class as `repo-local-git-exec-keys.md`; **partially mitigated** in `repo-local-git-exec-keys.md`: an untrusted project or worktree's filter and merge drivers no longer run. In a trusted project with a trusted worktree they still do, because edits to `.git/config` and `.gitattributes` do not change worktree provenance |
| F4 | `engine/killtree.ts:68` (`procStart`, macOS) | `ps -o lstart=` prints local time in the inherited TZ. **Reproduced:** the same pid reads `23:40:52` under `TZ=UTC` and `18:40:52` under `America/New_York`. Suppose the zone changes between record and reap (macOS automatic time zone rewrites `/etc/localtime`) while the engine restarts mid-check. Then the live check reads as `stranger`: it is not killed, and the node is retried beside it in the same worktree. Linux uses `/proc` ticks and has no boot id, so after a reboot a reused pid with equal ticks is in theory signalled. | Low |
| F5 | `engine/engine.ts:224-235` (`#refuse`) | A run whose stored IR fails validation after an engine upgrade is failed with its pids cleared and *nothing killed*. A live check is orphaned, and an agent node's ACP turn keeps running. | Low (upgrade path only) |
| F6 | `engine/redact.ts:15-28` | **Verified gaps:** an unquoted `KEY=value` (`API_KEY=abcd1234…`, `password=…`, `AWS_SECRET_ACCESS_KEY=…`), `sk_live_…`, `AIza…` and JWTs all pass unredacted. Only quoted assignments and the listed prefixes are caught. An agent or a check that prints `env` sends secrets to the GUI and the events table. The file disclaims completeness, and agent transcripts are viewable raw anyway. | Low–Medium |
| F7 | `engine/store.ts` (no `DELETE` anywhere) | No retention: runs, nodes and events (up to 24 KiB each) accumulate forever in `runs.db`, and nothing in the GUI can delete a run. | Low (operational) |

Checked and found sound:
- **`runs.db` 0600.** Verified on a scratch dir with a pre-existing 0644 file:
  the db, WAL and shm are all 0600, and `store.test.ts:63` pins it.
- **Data dir.** Created 0700 by the Manager.
- **Raw outputs are never served.** `output_raw` is excluded in `getNode` and
  `nodePage`.
- **Checkpoint log.** One `BEGIN IMMEDIATE` per transition, and buffered
  events take their `seq` inside the same commit.
- **`PREPARE`/`COMMIT_WORKTREE` input validation.** Branch grammar,
  SHA-pinning, `--`/`--end-of-options`, `verifyWorktreeLink` against a forged
  gitfile, and refusing a symlinked `.worktrees`.
- **`PLUGIN_MESSAGE` routing.** A plugin can only publish to the UI, under its
  forced id, so no other plugin can answer the engine's human prompts.
- **The trust sandbox.** It is **not merged code**. Reviewed as a plan in §2:
  treat it as a seatbelt, not a boundary.

## 5. Phase sequence (decided 2026-12-10)

One PR per phase, each gated with `/hs-merge-gate`. This sequence replaces the
one first proposed in this report; §7 lists the decisions behind it.

0. **#543, merged dark now.**
   - It removes its five visible entry points:
     - the `shipped` `site/features.json` entry;
     - the `bump: minor` changeset;
     - the README keybind row;
     - the File-menu item;
     - ⇧⌘R.
   - Gating the command also means updating `menu-default-accelerators.json`
     and the every-shortcut sweep.
   - P3 reworks its start flow, and P4 turns its entry points back on.
1. **P1 engine hardening (no daemon change).**
   - F2: an IR mode token `"ceiling"`, sent to the daemon as `""`.
   - F4: `ps` with its TZ and locale pinned, plus boot identity.
   - F5.
   - F6: `KEY=value` env-style patterns, `sk_`, `AIza`, JWT.
   - From B3a, only F4 and F5.
2. **P2 run end (B3d, narrowed).**
   - Archive the run's sessions and remove its clean worktrees.
   - Send a pinned cancel for turns still running after a run ended while
     the connection was down.
   - The fan-out bench and `FlagChatty` are cut.
3. **P3 bundled IR, start, and the GUI start flow.**
   - `plugins/workflows/bundled/*.json`, emitted from `sdk/library.ts` and
     drift-checked in CI like `ir.schema.json`.
   - The topics `workflows.list` (bundled workflows) and
     `run.start {project_id, workflow, input, agents}`.
   - The agent for each role comes from a picker and is validated against the
     catalog. Write mode uses `"ceiling"`. The check command comes from a
     start-form input that is shown verbatim before the run starts.
   - Check nodes are refused on Windows in v1.
   - The #543 start flow is reworked to match: a bundled list, a per-role
     agent picker, the check-command field.
4. **Prerequisites before embedding, each with its own spec and PR.**
   1. [explicit-folder-trust](../product-specs/explicit-folder-trust.md).
   2. [repo-local-git-exec-keys](../product-specs/repo-local-git-exec-keys.md),
      option 3 (trust-gated). This absorbs B-10b and F3.
5. **P4 embed (the core of B5).**
   - `embed.go`, with the plugin off by default.
   - Strip `HIVE_WF_*` from the plugin's environment (F1), pinned by a Go
     test.
   - The DaemonContract bump.
   - The `seq` contract test.
   - Docs: `docs/plugins.md` "Workflows" and the `DESIGN.md` lines.
   - The changeset.
   - The e2e-real bundled run against `acptest` (spec criterion 2).
   - The GUI entry points are turned back on.
6. **P5 user `.ts` workflows (B4 minus tsgo).**
   - Snapshot, trust, the sandboxed build child, `workflow.trust.*` and
     `workflow.build`.
   - Its own `/security-review`.
   - The Node 26 floor stays.

Later, outside this milestone:
- the B3a depth: B-22, B-23 and the Windows job helper (B-24);
- `agent.usage` and push coalescing;
- run retention (F7), with at most a `run.delete` topic in a GUI phase.

## 6. Decisions put to the user (answered in §7)

1. **What the finish line runs.**
   - (a) Bundled pre-emitted IR only; B4 deferred.
   - (b) Project `.ts` files with full B4.
   - (c) Both now.

   **Recommend (a):** no user code is executed, and B4 drops off the path.
2. **How agent, mode and check argv are chosen for a bundled workflow.**
   - Agent: a per-role picker in the start form, validated against the catalog.
   - Mode: the new `"ceiling"` token, meaning the user's Settings ceiling for
     that agent.
   - Check argv, options:
     - (i) a start-form input, shown verbatim before start;
     - (ii) no check node in v1;
     - (iii) read from a project setting.

   **Recommend** picker + ceiling + (i).
3. **Node floor.**
   - (a) Keep 26.
   - (b) Drop to 24 LTS while B4 is out. The engine and the Go e2e pass on
     24.16 here. I infer, but did not confirm, that only B4's permission
     flags need 26.

   **Recommend (b).** Verify on CI's Node 24 leg first.
4. **tsgo** (only if B4 happens).
   - (a) As planned.
   - (b) Cut; rely on the build plus the validators.

   **Recommend (b).**
5. **Git filter/merge drivers (B-10b).**
   - (a) Fix in B4.
   - (b) Fold into `repo-local-git-exec-keys.md` for every daemon git call.

   **Recommend (b),** and raise that spec's priority before B5 ships.
6. **Windows.**
   - (a) Build the B3a job helper now.
   - (b) v1 refuses check nodes on Windows with a clear error; agent and human
     nodes work.

   **Recommend (b).**
7. **#543 timing.**
   - (a) Merge dark now (strip the five entry points).
   - (b) Merge dark after decision 1, adapting the start flow.
   - (c) Hold until P4.

   **Recommend (b).**
8. **Run retention (F7).**
   - (a) Later.
   - (b) P1 adds a "delete run" topic plus an age cap.

   **Recommend (a),** with a `run.delete` topic in P5 at most.
9. **GUI placement.**
   - (a) Keep #543's modal.
   - (b) Move it to a context-sidebar tab now.

   **Recommend (a)** for v1. The sidebar redesign can host it later, because
   #543 isolates the views.
10. **Scope of the B3a items kept in P1.**
    - (a) Only F4 + F5.
    - (b) All of B3a.

    **Recommend (a).** The rest goes to "Later".

## 7. Decisions (2026-12-10)

The user's answers to §6:

1. **What the finish line runs: both, in one milestone.** Bundled pre-built
   IR comes first (P3) and needs no B4. User `.ts` workflows with full B4
   follow (P5): trust and a sandboxed build, with their own
   `/security-review`.
2. **Bundled workflow config: as recommended.** The agent for each role comes
   from a picker. Write mode uses a new `"ceiling"` token. The check command
   comes from a start-form input, shown verbatim.
3. **Node floor: keep 26,** because B4 needs it.
4. **tsgo: cut.**
5. **Git drivers (B-10b, F3): folded into `repo-local-git-exec-keys.md`,**
   using its option 3 (trust-gated). That depends on
   `explicit-folder-trust.md`. Both must land before P4.
6. **Windows: v1 refuses check nodes.**
7. **#543: merge dark now,** with its five visible entry points removed. P3
   reworks its start flow and P4 turns it back on.
8. **Run retention: later.** At most, a `run.delete` topic in a GUI phase.
9. **GUI placement: keep #543's modal.**
10. **B3a in P1: only F4 and F5.**
