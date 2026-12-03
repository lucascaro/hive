---
issue: null
title: "Terminal output performance: measure first, then fix the hot paths"
type: enhancement
complexity: M
priority: P2
stage: PLAN
---

# Terminal output performance: measure first, then fix the hot paths

- **Issue:** —
- **Type:** enhancement
- **Complexity:** M
- **Priority:** P2
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
The expert review found five likely hot paths. All are **unmeasured**. The repo has one Go benchmark (`BenchmarkAppendRing`) and no frontend perf tests.
1. **Hidden tiles never detach** (verified): `CloseAttach` is called only from `destroy()` (`src/app/session-term.ts` ~:1656). Every session ever viewed keeps streaming through the Wails bridge and xterm.
2. **One Wails event per PTY read** (`cmd/hivegui/app_attach.go` ~:131). Each event goes through base64, JSON, `evaluateJavaScript`, JSON.parse, atob and TextDecoder: about 8 copies per chunk.
3. **The VT mirror copies the full grid on every chunk** while holding `Session.mu` (`internal/session/vt.go` `writeChunk`, `captureEvictions`).
4. **The 500 ms state ticker hashes every session's screen while holding `r.mu`** (`internal/registry/registry.go` ~:1300, `ScreenDigest`). This includes idle sessions.
5. **Attaches are serialized by a global `openMu`** (`app_attach.go` ~:38), and the WebGL budget of 8 is not prioritized by visibility.

## Desired behavior
**Phase 0, measurement only:**
- `BenchmarkVTWrite` (Claude-style redraws, plus a firehose, at 80×24 and 200×60)
- `BenchmarkScreenDigest`
- a mutex profile of `hived` under N firehose agents (an e2e-real harness, isolated state)
- an e2e scenario recording webview long tasks and frames per second with N busy sessions and one visible tile

Record the baselines in the plan.

**Phase 1, fixes ranked by measured cost.** Expected candidates:
- digest skip via a VT write-generation counter, computed outside `r.mu`
- coalesce attach output (about 8 ms or 64 KiB per session)
- per-id attach lock
- WebGL slots go to visible tiles

**Constraint:** DESIGN's hard rule says attach replays scrollback, not just the visible screen. Any change that detaches hidden tiles or caps the resize replay touches that rule and the past freeze and scroll-jump bugs (full-buffer repro: flood more than 5000 lines). It needs its own design note and a reproducer before shipping, never a guess-patch.

## Success criteria
1. Benchmarks are committed and CI runs them without perf gates. Baselines are written down.
2. Each fix shows a measured before/after on the same benchmark.
3. No regression in the scroll and replay e2e-real tests.

## Non-goals
Replacing vt10x. That is the in-house VT emulator plan, which this spec feeds with data.
