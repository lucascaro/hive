# Show commit and edit age on every row in the Worktrees panel

- **Spec:** [docs/product-specs/586-show-commit-and-edit-age-on-every-row-in-the-workt.md](../../product-specs/586-show-commit-and-edit-age-on-every-row-in-the-workt.md)
- **Issue:** #586
- **Status:** completed
- **PR:** #587
- **Branch:** feature/586-worktree-ages

## Summary

The ⌘E Worktrees panel shows branch, status and tip subject per row, but no age. This plan adds a commit age to every worktree and orphan-branch row, an edit age to dirty worktrees, and newest-first ordering within each group, without slowing the panel's open.

## Research

### Relevant code

- `internal/worktree/inventory.go:54` `Info` — `git worktree list --porcelain` already yields each worktree's `Head` sha (main, linked, detached alike).
- `internal/worktree/inventory.go:277` `forEachBranch` — one `for-each-ref` over `refs/heads` with a NUL-separated format; `%(subject)` rides on it for free (#285). `%(committerdate:unix)` can ride the same way for orphan branches.
- `internal/worktree/inventory.go:600` `Inspect` — per-worktree probe: `HasUncommitted` then branch/upstream/merged/ahead. Returns early for detached HEAD (after the dirty check).
- `internal/worktree/worktree.go:452` `HasUncommitted` — `git status --porcelain -uall -- . <agent-config excludes>`, bounded by `readTimeout`, `GIT_OPTIONAL_LOCKS=0`. `-uall` already expands untracked dirs to files, and ignored files are never listed. So the list of dirty paths is already in hand; edit age is max mtime over those paths (one `lstat` each, no extra spawn). Shared with orphan-scan / Kill paths, so it must keep its signature.
- `internal/registry/worktrees.go:92` `ListWorktrees` — builds `wire.WorktreesResp`; main checkout is deliberately **not** inspected (line 166, "listed for context only"); worktree subjects are mapped from the branch listing by branch name (line 211).
- `internal/wire/control.go:1598` `WorktreeInfo`, `:1631` `BranchInfo` — snake_case, `omitempty`.
- `cmd/hivegui/frontend/src/lib/worktrees.ts` — pure logic: `statusLabel` (line 202), `sortWorktrees` (line 236, kind rank then branch then path), `sortBranches` (line 249).
- `cmd/hivegui/frontend/src/components/modals/Worktrees.tsx` — `WorktreeRow` / `BranchRow` render `statusLabel` and `Subject`.
- `cmd/hivegui/frontend/src/lib/ideas.ts:16` `relativeAge(iso, now)` — existing coarse relative-time helper ("just now", "5m ago", "3h ago", "12d ago"), used by IdeaInbox and ArchivedSessions. No week/month/year units.
- Tests: `internal/worktree/inventory_test.go`, `internal/registry/worktrees_test.go`, frontend `test/unit/worktrees.test.ts`, `test/dom/worktrees.test.tsx`, `test/e2e/worktrees.spec.ts`, `test/e2e-real/worktrees.spec.ts`.

### Constraints / dependencies

- Async second push is **not needed**: edit age costs one `lstat` per path `git status` already listed, inside the probe that already runs concurrently per worktree. Commit age costs one extra field on an existing `for-each-ref` plus one batched `git log --no-walk` over all worktree HEADs (single spawn). Criterion 6 is met by not adding per-row spawns.
- Deleted files have no mtime; their parent directory's mtime moves on delete, so a deleted path contributes its nearest existing parent's mtime.
- A path that fails `lstat` for another reason is skipped; if no dirty path yields a time, edit time is omitted (unknown), never zero-as-epoch.
- Main checkout is not inspected today (no dirty flag on it). Edit age on main would add a `git status` over the full main checkout to every open.
- Wire change is additive `omitempty`: a new GUI on an old daemon simply shows no ages. Whether that warrants a `DaemonContract` bump is an operator call (see Decision log).
- Hard rules: `proc.Command` only; registry is the only state writer (not touched); snake_case wire + `?? camelCase` readers.

### Prior lessons

- No prior lessons matched (brain searches "worktree inventory", "daemon contract" returned unrelated entries).
- Decision records: none apply (`hs-decision list` returned nothing relevant).

### Conventions card

- Build: `./build.sh` (macOS .app)
- Tests: `scripts/test.sh [go|unit|dom|e2e]`; `e2e-real` via `npm run test:e2e:real`, isolated `HIVE_SOCKET`/`HIVE_STATE_DIR`.
- Verify Go under CI toolchain: `GOTOOLCHAIN=go$(sed -n 's/^go //p' go.mod)`; staticcheck + vet per GOOS (darwin/linux/windows).
- Frontend: `biome ci .`, `npm run typecheck` (needs `./scripts/ci-bootstrap.sh` in a fresh worktree); Playwright with `CI=1`.
- TDD: every behavior change ships with its test. Changeset in `.changesets/<slug>.md` (user-visible, `bump: minor`) + `site/features.json` entry with `since: "Unreleased"`. Never edit `CHANGELOG.md` or `docs/product-specs/index.md`.
- Daemon-side change under `internal/{wire,registry}` needs a `DaemonContract` bump or the `daemon-contract-override` label.

## Approach

Compute both ages inside the existing inventory with no new per-row git spawn, and send them as additive RFC 3339 wire fields. No second async push.

- **Commit age, worktrees:** `CommitTimes(repoRoot, shas)` reads every worktree's `Head` sha from `git worktree list` (main, linked, detached alike), which is exactly "the worktree's HEAD" (criterion 1). It drops empty shas and shas made only of `0` characters (any length, so SHA-256 repos too). It dedupes the rest and lowercases them as map keys. Then it hands them to a single `git cat-file --batch` as `cmd.Stdin = strings.NewReader(...)`: `os/exec` copies stdin on its own goroutine while stdout is read, so a large input can't deadlock on the pipe buffer, and the `readTimeout` context kills the process rather than hanging. Stdout is read with `bufio.Reader` plus `io.ReadFull`, never `bufio.Scanner`, which has a 64K token limit. (`git log --stdin --ignore-missing` was tried first and rejected: it still dies with `fatal: bad object` on a well-formed but absent sha, so one gc'd HEAD would blank every row.) That avoids ARG_MAX and the Windows ~32K command-line limit. A missing object prints `<sha> missing` and git carries on, so one bad sha never costs the other rows their ages. The parser reads the `<sha> <type> <size>` line, then exactly `<size>` bytes plus the trailing LF, so message content, blank lines included, can never desync it. Within those bytes, and only in the header block (before the first blank line), it takes the `committer ` line and parses its last two space-separated fields as `<unix> <tz>`. Names may contain `>` and spaces. A non-commit object is skipped. Bounded by `readTimeout` with `GIT_OPTIONAL_LOCKS=0`, like every other read. It runs on its own goroutine next to the branch listing. If the whole command fails, the map is empty, the rows show no commit age, and the failure is logged, never fatal.
- **Commit age, orphan branches:** add `%(committerdate:unix)` to the `for-each-ref` that `forEachBranch` already runs (the #285 pattern: no extra spawn). Committer date to match `%cr`.
- **Edit age:** `HasUncommitted` already runs `git status --porcelain -uall` (untracked dirs expanded, ignored files never listed, agent-config excludes applied). A new `UncommittedStatus(path) (dirty bool, lastEdit time.Time, err error)` runs the same command with `-z` and takes the max `lstat` mtime over the listed paths.
  - **Renames and copies:** porcelain v1 `-z` emits `XY <to>\0<from>\0`. For an `R` or `C` in either X or Y, the `<from>` field is consumed and **ignored**. Only `<to>` is stat'd, because `<from>` no longer exists and would otherwise fall into the deleted-path rule with the wrong time.
  - **Deleted path:** walks up to its nearest existing ancestor and uses that directory's mtime. The walk is computed on the path relative to the worktree, so it stops at the worktree root (root's mtime at most) and never leaves it.
  - **Errors:** a path whose `lstat` fails for any other reason is skipped. Edit-time trouble never becomes an error: `UncommittedStatus` returns an error only where `HasUncommitted` does today (`git status` failed or timed out, or the worktree is unstatable). So the only bound is git's existing `readTimeout`, plus non-blocking local `lstat`s over a list git already produced.
  - **Wrapper:** `HasUncommitted` becomes a wrapper and keeps its semantics: same `GIT_OPTIONAL_LOCKS=0` env, same `-- . <agentConfigExcludes>` pathspec, same `readTimeout`, same missing-dir `(false, nil)` and unstatable-dir error. The orphan-scan, Kill and dirty-gating callers are untouched.
  - **Inspect:** uses `UncommittedStatus` and sets `Status.LastEdit`. `Uncommitted`, `Unknown` and the error path are byte-for-byte what they were, so a row can never flip to Unknown or be blocked from deletion because of the edit time.
- **Wire:** `WorktreeInfo.CommitTime`, `WorktreeInfo.EditTime`, `BranchInfo.CommitTime` as `string` RFC 3339 `omitempty`, matching the RFC 3339 timestamps the idea inbox already consumes through `relativeAge`. The registry sets `EditTime` only when `Uncommitted && !LastEdit.IsZero()`.
- **Frontend:** read `commit_time ?? commitTime`. `ageParts(w)` returns the labelled ages; the row renders `committed 3w ago` and, when present, `· edited 2h ago`, each in a span whose `title` is the absolute local timestamp. `sortWorktrees` becomes kind rank, then `lastActivity` descending (max of commit and edit; rows with no time sort last in their group), then branch, then path. `sortBranches` becomes unmerged first, then commit time descending, then name.
- **Why not async/second push:** the added cost is `lstat` calls over paths git already listed, plus one batched spawn. A second push would need a new frame or a state machine in the modal for no measurable gain. The spec's "may appear late" is a permission, not a requirement.

### Files to change

1. `internal/worktree/worktree.go` — add `UncommittedStatus` (status `-z` parsing, max mtime, deleted-path ancestor fallback); `HasUncommitted` wraps it.
2. `internal/worktree/inventory.go` — `Status.LastEdit`; `Inspect` uses `UncommittedStatus`; `BranchInfo.CommitTime` via `%(committerdate:unix)` in `forEachBranch` (both the batched and the fallback formats, with `ahead-behind` index shifted); new `CommitTimes(repoRoot string, shas []string) map[string]time.Time`.
3. `internal/registry/worktrees.go` — `ListWorktrees`: a `CommitTimes` goroutine over the tree heads; set `CommitTime`/`EditTime` on worktree rows and `CommitTime` on orphan branches (RFC 3339 UTC).
4. `internal/wire/control.go` — the three fields, documented.
5. `cmd/hivegui/frontend/src/lib/ideas.ts` — `relativeAge`: `<14d` → `Nd`, `<60d` → `Nw`, `<365d` → `Nmo`, else `Ny`.
6. `cmd/hivegui/frontend/src/lib/worktrees.ts` — types, `readCommitTime`/`readEditTime`/`readBranchCommitTime`, `lastActivity`, `ageParts`, new sort keys.
7. `cmd/hivegui/frontend/src/components/modals/Worktrees.tsx` — a `RowAge` component in `WorktreeRow` and `BranchRow`, under the status line.
8. `cmd/hivegui/frontend/src/theme/components/worktrees.css` — `.worktree-age` (tokens only; `scripts/ui-lint.sh`).
9. `cmd/hivegui/frontend/test/e2e/wails-mock.ts` — give the mock main row and the fixture worktrees/branches `commit_time` (and `edit_time` on a dirty one).
10. `site/features.json` — shipped entry, `since: "Unreleased"`.
11. `docs/exec-plans/active/586-…md` — Decision log and Progress.

### New files

- `.changesets/worktree-ages.md` — `type: added`, `bump: minor`, `issue: 586`. The body also notes that the idea inbox and archived sessions now say `3w`/`5mo`/`2y` instead of day counts.

### Also

- In `forEachBranch`, a comment documents the field order (`refname, upstream, worktreepath, subject, committerdate[, ahead-behind]`).
- Before changing the sort, grep the existing `worktrees.spec.ts`, `worktrees.test.tsx` and `worktrees.test.ts` fixtures for order assumptions. Fixtures with no times keep their current order (missing times compare equal), so existing order assertions should hold. Any that break are updated deliberately, not loosened.

### Tests

Go:
- `internal/worktree/worktree_test.go` `TestUncommittedStatusLastEdit` — table cases on a temp repo, with every mtime pinned via `os.Chtimes`:
  - a clean worktree gives zero time and false;
  - a modified tracked file gives its mtime;
  - an untracked file in a new subdirectory gives its mtime (the `-uall` path);
  - a newer ignored file does not count;
  - a deleted tracked file gives its parent directory's mtime;
  - a whole deleted directory (`a/b/c.txt` with `a/b` removed) gives `a`'s mtime;
  - a deleted top-level file gives the worktree root's mtime and no ancestor outside it (the root's parent is pinned to a far-future mtime, so escaping would show);
  - the newest of several wins.
- `TestUncommittedStatusRenameIgnoresSource` — `git mv old/x.txt new/x.txt` staged, with `new/x.txt` pinned old and the `old/` directory pinned newer. The test asserts the edit time equals `new/x.txt`'s mtime, which fails if `<from>` were stat'd through the deleted-path rule. A path containing a space and a newline is checked the same way (the reason for `-z`).
- `TestUncommittedStatusSkipsUnstatablePath` — a dirty path that vanishes between status and stat (simulated via the parser on a canned `-z` buffer plus a missing file) is skipped: dirty stays true and there's no error.
- The existing `TestHasUncommitted*` (`worktree_test.go:330,351,380,586,656`) and `TestOptionalLocks*` (`optional_locks_test.go`) run unchanged. This proves wrapper parity and that `GIT_OPTIONAL_LOCKS=0` reaches the command.
- `internal/worktree/inventory_test.go` `TestInspectLastEditNeverChangesVerdict` — a dirty worktree whose only dirty path cannot be stat'd: `Uncommitted` stays true, `Unknown` false, no error, `LastEdit` zero.
- `internal/worktree/inventory_test.go` `TestListBranchesCommitTime` — commits with fixed `GIT_COMMITTER_DATE`; each branch's `CommitTime` equals it, on both the batched and the fallback format paths (the fallback is forced by a `base` that makes ahead-behind fail, or tested through the parser).
- `internal/worktree/inventory_test.go` `TestCommitTimes` — several shas including a detached HEAD, each equal to its fixed `GIT_COMMITTER_DATE`. A bogus sha and an all-zero sha **mixed among valid ones** leave the valid ones resolved and the bogus ones absent. This fails on a single all-or-nothing `git log`. Empty input gives an empty map and spawns no git. A tree object's sha is skipped. A 64-character all-zero sha is filtered. An **earlier** commit with a multi-paragraph body, which has blank lines and a body line starting with `committer 0 +0000`, is followed by a later sha that still resolves to its own date (this pins the size framing). A committer name containing `>` and spaces still parses.
- `TestParseCatFileBatch` — the parser on canned buffers: `missing` lines interleaved with commits, a non-commit type, and a body over 64 KiB.
- `TestCommitTimesManyShas` — 2,000 copies of the valid shas (deduped, sent via stdin) still resolve. This guards the argv-length regression.
- `internal/registry/worktrees_test.go` `TestListWorktreesAges` — main row has `commit_time` and no `edit_time`; a dirty linked worktree has both; a clean one has only `commit_time`; an orphan branch has `commit_time`; the values parse as RFC 3339 and equal the fixed committer dates.
Unit (vitest):
- `test/unit/ideas.test.ts` — `relativeAge` boundaries: 13d gives `13d ago`, 14d gives `2w ago`, 59d gives `8w ago`, 60d gives `2mo ago`, 364d gives `12mo ago`, 365d gives `1y ago`; existing cases unchanged.
- `test/unit/worktrees.test.ts` — `sortWorktrees` within a group orders by `lastActivity` descending regardless of branch name, an edit newer than an older commit lifts the row, rows missing times sort last, group rank still dominates; `sortBranches` orders unmerged by commit time; `ageParts` for clean (commit only), dirty (both), no times (empty), camelCase fallback.
DOM:
- `test/dom/worktrees.test.tsx` — a row renders `committed … ago`, a dirty row also renders `edited … ago`, each span's `title` is non-empty and equals `new Date(iso).toLocaleString()`, a branch row renders its commit age, and a row with no times renders no age element.
E2E (mock):
- `test/e2e/worktrees.spec.ts` `shows commit and edit ages` — open ⌘E, assert the age text on a fixture row and the in-group order.
E2E-real:
- `test/e2e-real/worktrees.spec.ts` — extend an existing inventory test: the real daemon's row carries a `committed` age (proves the wire path end to end).

### Verification

- `GOTOOLCHAIN=go$(sed -n 's/^go //p' go.mod) go test ./internal/worktree/ ./internal/registry/ -run 'UncommittedStatus|HasUncommitted|OptionalLocks|CommitTime|CommitTimes|InspectLastEdit|ListWorktreesAges' -count=1`. This fails today because the symbols don't exist. Then run `go test ./internal/worktree/ ./internal/registry/ -count=1` in full.
- Criterion 6 is bounded by construction and asserted by `TestCommitTimes` (one spawn, partial failure tolerated), `TestUncommittedStatusSkipsUnstatablePath` and `TestInspectLastEditNeverChangesVerdict`: no new spawn per row, no new error path. The log comparison below is the human-readable check on top.
- `for os in darwin linux windows; do GOOS=$os go vet ./... && GOOS=$os staticcheck ./...; done`
- `scripts/test.sh go unit dom` then `cd cmd/hivegui/frontend && CI=1 npx playwright test test/e2e/worktrees.spec.ts test/e2e/every-shortcut.spec.ts`
- `cd cmd/hivegui/frontend && npx biome ci . && npm run typecheck`; `scripts/ui-lint.sh`
- `npm run test:e2e:real -- worktrees`
- Timing check (criterion 6): `ListWorktrees` already logs `inspect=`/`branches=` durations. Compare the logged total on this repo (≥10 worktrees) between `main` and the branch daemon, using an isolated `HIVE_STATE_DIR` against a copy of this repo.

### Risks

- A big dirty untracked tree (a build output that is not ignored) makes the `-uall` list long. That cost exists today (the same command); the added `lstat` per entry is small next to git's own walk. Risk accepted.
- Clock skew between daemon and webview: `relativeAge` already clamps negatives to "just now".
- `-z` changes the output format for `HasUncommitted`'s emptiness check. Still "non-empty means dirty", covered by the parity test.
- Mtime can be older than the commit (an untracked file copied in with preserved mtime). The row shows both ages, so that is visible, not wrong.
- Old daemon + new GUI: no ages render, and sorting falls back to branch/path (missing times compare equal). Covered by the "no times" unit case.

## Second opinion

Independent reviewer (hs-reviewer), 2 rounds.
- **Round 1: revise (7/10), 7 must-fix items, all applied.**
  - Partial-failure-tolerant commit-time lookup instead of all-or-nothing `git log`.
  - Shas passed on stdin, not argv.
  - `-z` rename `<from>` consumed and ignored.
  - Ancestor walk bounded at the worktree root.
  - `HasUncommitted` wrapper keeps its semantics, and `optional_locks_test` is in the verification run.
  - `Inspect` never fails or flips to Unknown because of the edit time.
  - An assertable bound for criterion 6.
- **Round 2: revise (8/10), 4 must-fix items, all applied.**
  - `cat-file --batch` size framing (`io.ReadFull`, no Scanner) with a multi-paragraph-body test.
  - Stdin via `cmd.Stdin` (no pipe deadlock).
  - All-zero filter that also covers SHA-256.
  - `committer` taken from the header only, last two fields, with a test for a name containing `>`.

Per the loop's rules, no third round was run. I also tested `git log --stdin --ignore-missing` as a simpler alternative and rejected it: it still exits 128 on a well-formed but absent sha.

## Decision log

- **2026-11-29** — Edit age derives from the `git status -uall` path list already run in `Inspect`, not a filesystem walk. Why: no extra spawn, ignored files excluded for free, matches the existing "uncommitted" definition exactly.
- **2026-11-29** — No async second push. Why: the added cost is lstat calls plus one batched git spawn; the spec's "may appear late" is permission, not a requirement.

- **2026-11-29** — Main checkout: commit age only, stays uninspected. Why: no added cost; main is never deletable, so the cleanup problem does not apply.
- **2026-11-29** — Wording: extend `relativeAge` (lib/ideas.ts) with weeks/months/years; idea inbox and archived sessions inherit it.
- **2026-11-29** — No DaemonContract bump; PR uses `daemon-contract-override`. Why: additive omitempty fields; a new GUI on an old daemon shows no ages and drives it correctly; a bump would kill every user's sessions.
- **2026-11-29** — Orphan branches sort newest first inside the existing unmerged/merged split.
- **2026-11-29** — Plan approved by operator (native plan mode). proposed records: none — no direction-setting decision.
- **2026-11-29** — Metrics note: round-1 second_opinion duration_s was recorded as 420; the actual reviewer wall time was ~38s.

- **2026-11-29** — `UncommittedStatus` reads git status stdout only (stderr captured separately). Why: with `-z`, a warning printed on a successful run would otherwise parse as a dirty path; it also fixes the latent case where such a warning made a clean worktree read as dirty.
- **2026-11-29** — The new Go tests live in `internal/worktree/ages_test.go` rather than being spread over `worktree_test.go` and `inventory_test.go`. Why: one file for the feature, using the same package helpers.
- **2026-11-29** — `TestInspectLastEditNeverChangesVerdict` became `TestInspectReportsLastEditWithoutChangingTheVerdict`. It asserts every field except `LastEdit`/`Uncommitted` is identical between the clean and dirty Inspect results. The "unstatable path" half moved to `TestUncommittedStatusSkipsUnstatablePath` (newestEdit on a chmod-0 directory): `git status` itself refuses an unreadable directory, so that state cannot be produced through Inspect.
- **2026-11-29** — Criterion 6 measured on the hive repo (11 worktrees, warm cache): `CommitTimes` took 7.8 ms for all HEADs. `UncommittedStatus` over all worktrees took 157 ms against 276 ms for the old status command (noise; no regression).

- **2026-11-30** — Review iter 1 escalated the unbounded per-path lstat in `newestEdit`. The operator chose a path-count cap: `maxEditStats = 10_000`, after which the edit time comes from the paths already read. A deadline was rejected as timing-dependent and harder to test.

## Progress

- **2026-11-29** — Research complete; stage → PLAN.
- **2026-11-29** — Plan approved; stage → IMPLEMENT.
- **2026-11-29** — Implemented. Checks run: go test (worktree, registry, wire) on the CI toolchain; vet + staticcheck for darwin, linux and windows; vitest unit/dom; biome ci; typecheck; ui-lint; mock e2e (116 passed); e2e-real worktrees (8 passed).

## Open questions

None.

## PR convergence ledger

- **2026-11-30 iter 1** — verdict: COMMENT; mergeable: MERGEABLE; findings_hash: cd998cd1896422b04f498e9851f1a5ac0b1b5d6ae1a5c0ef1070bc9a7b3a7996; threads_open: 0; action: escalated:risky-fix-needs-human-decision; head_sha: 9c1b395.
- **2026-11-30 iter 1 (resumed run)** — verdict: APPROVE; mergeable: MERGEABLE; findings_hash: empty; threads_open: 0; action: stop; head_sha: 4e4cd9f.
- **2026-11-30 iter 2 (inline)** — verdict: APPROVE; mergeable: MERGEABLE; findings_hash: empty; threads_open: 0; action: stop; head_sha: (this commit). Reviewed only the follow-up commit, which applies iter-1 MINOR #1: `UncommittedStatus` pins `LC_ALL=C`/`LANG=C` like the package's other git calls, and the stdout-only test passes under `LC_ALL=de_DE.UTF-8`. MINOR #2 (exact time only in a hover title) was left as is, because making every age span focusable would add tab stops to every row. Inline review, not isolated.

## Gate verdict

- **2026-11-30** — verdict: PASS; phase: —; checks: 13 passed / 0 failed / 0 followups; followups: none; one-line: all 7 success criteria and all 6 non-goals hold; docs and changeset are accurate; no decision records apply; CI is green on 59bc928.
  - 2026-11-30 dimensions:
    - acceptance — PASS — criteria 1–5 and 7 are proven by tests (`TestListWorktrees_Ages` against git's `%ct`, dom/unit/e2e). The independent validator first marked criterion 6 NEEDS_FOLLOWUP for thin timing evidence. It was closed in-gate with a main-vs-branch `ListWorktrees` benchmark on the real hive repo (11 worktrees, gh stubbed, 2 interleaved rounds × 9 runs): main medians were 617/561 ms and the branch medians 574/585 ms, a difference within noise.
    - non-goals — PASS — no sidebar file touched; no filter, hide, badge or threshold; no session-activity time; dirty flag unchanged; no bulk action.
    - doc accuracy — PASS — `.changesets/586-worktree-ages.md` (`type: added`, so no regression declaration applies) and a `site/features.json` entry with `since: "Unreleased"`. The README ⌘E row, DESIGN.md and docs/plugins.md name only frames and are still accurate.
    - decision records — PASS — `hs-decision check`: 0 rules ok; no accepted records.
  - 2026-11-30 proposed records: none — verdict set no direction
