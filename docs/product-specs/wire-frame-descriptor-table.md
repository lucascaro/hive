---
issue: null
title: "Wire frame descriptor table: one source for dispatch, policy, capabilities and clients"
type: enhancement
complexity: L
priority: P1
stage: PLAN
---

# Wire frame descriptor table: one source for dispatch, policy, capabilities and clients

- **Issue:** —
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P1
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
The wire protocol has 98 frame types (`internal/wire/frame.go`) and no per-frame descriptor. Three problems follow from that.

**Policy is split across three mechanisms.**
- `sessionModeFrames` (`internal/daemon/daemon.go` ~:1434) is an allowlist.
- `pluginRefusedFrames` (~:1459) is a **denylist**, so every new frame is open to plugins by default.
- Some frames are refused ad hoc inside switch arms.
- The comment near `handleControlFrame` (~:1753) claims new verbs default to refused. That holds for session sockets only.

**Clients are hand-mirrored.**
- `cmd/hivegui/app_calls.go` has 56 frame cases.
- `cmd/hived-ws-bridge/main.go` has 58 method arms.
- `internal/wire/testclient/client.go` has 82 methods.
- The TS types in `cmd/hivegui/frontend/src/app/state.ts` are typed by hand.
- Every frame change is a lock-step edit in 4–5 places.

**Compatibility is one integer.**
- `DaemonContract` (`internal/buildinfo/contract.go`) is the only compatibility signal.
- Any mismatch makes the GUI restart `hived`, which kills every running agent.
- Purely additive daemon changes cost users their sessions.

## Desired behavior
1. `internal/wire` owns a frame table with one entry per frame:
   - type and name
   - direction
   - allowed HELLO modes
   - allowed principals (control GUI, session, plugin, headless): an **allowlist**
   - request and reply payload types
   - async (runs off the read loop) or inline
   - `pluginAPI` (part of the documented plugin surface)
2. The daemon dispatches through the table. `sessionModeFrames` and `pluginRefusedFrames` are derived from it, and the ad-hoc refusals move into it where they are pure policy. A frame missing from the table is refused for every principal.
3. `WELCOME` carries `capabilities []string`, derived from the table plus named behaviours. The GUI restarts the daemon only when it *requires* a capability the running daemon lacks. Otherwise it degrades that feature, with a visible hint. `DaemonContract` stays as the hard floor for genuine breaks.
4. `go generate` produces:
   - the ws-bridge dispatch
   - the testclient methods
   - the TS wire types (snake_case only)

   Hand-written Wails methods remain only where they add GUI logic.
5. `docs/plugins.md` lists exactly the `pluginAPI: true` frames, and a test pins that list.

## Success criteria
1. A new frame added without a table entry is refused for plugins. A test proves this.
2. A table-driven test asserts every frame's mode and principal policy, replacing the scattered per-frame tests, or proven equivalent to them.
3. An additive daemon change does not change the restart decision. Tested in `update_restart_kind`.
4. Generated clients compile, and CI fails when generation is stale.
5. Each of the three clients ends up with less hand-written dispatch than today. Measure the line delta.

## Open questions (decide in the plan)
- Phasing: table plus policy first (security win, small), then capabilities, then codegen.
- tygo or a hand-rolled generator for TS.
- Whether to drop the `snake_case ?? camelCase` hard rule once the TS types are generated. That needs proof the camelCase path is dead.

## Non-goals
Changing the framing format. Bumping `PROTOCOL_VERSION`.
