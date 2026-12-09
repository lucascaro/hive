---
issue: null
title: "Decompose the registry Entry and unify closed and archived sessions"
type: enhancement
complexity: L
priority: P3
stage: PLAN
---

# Decompose the registry Entry and unify closed and archived sessions

- **Issue:** —
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P3
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
`registry.Entry` (`internal/registry/registry.go` ~:101-170) is a bag of about 45 fields. It mixes:
- persisted metadata
- PTY runtime (`sess`) and ACP runtime (`acp`, `acpTx`, `acpRes`)
- lifecycle (`Phase`, `switching`, `pendingChoice`, `awaitingChoice`, `neverSpawn`)
- feature state (`pins`, `planReview`, `laya`, `ideaID`, `pendingInputs`, `drainTimer`, `notifyWhenIdle`)

There are 62 non-test sites that branch on `e.sess` vs `e.acp`. `registry.go` (2,393 lines) and `create.go` (1,462 lines) are god files. The load-path duplication bug (fixed in registry-state-durability) came from exactly this.

Closed sessions (tombstones, `closed.go`: pruned at 20 entries or 7 days) and archived sessions (`archive.go`: durable) are one concept with two storage stacks and two frame sets.

## Desired behavior
1. A `Runtime` interface (Start, Stop, Input, Snapshot, …), implemented by `ptyRuntime` and `acpRuntime`. `Entry` = `Meta` (persisted) + `Lifecycle` + `Runtime`.
2. Pins, ideas and dormant sessions move into their own packages. Each owns its storage subdirectory; the registry keeps only the write gate and lock.
3. One dormant-session store with `retention: auto | kept`, replacing the closed and archive stacks, with an on-disk migration. Frames are unified behind the frame table, which lands first.
4. No behaviour change. Existing tests pass unchanged except for moved package paths, under `-race`.

## Success criteria
1. The `e.sess`/`e.acp` branch count drops to the `Runtime` implementations.
2. Migration tests cover existing `closed/` and `archived/` layouts, including pins beside them.
3. The lock-order rule (never take `gitMu` while holding `r.mu`) is unchanged, plus a debug-build assertion.

## Sequencing
After wire-frame-descriptor-table, so the frame churn happens once. Highest risk on this roadmap, so it goes last.
