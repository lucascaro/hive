---
issue: null
title: "Architecture guardrails: exec plan"
type: enhancement
complexity: S
priority: P2
stage: IMPLEMENT
---

# Architecture guardrails: exec plan

Spec: [architecture-guardrails](../../product-specs/architecture-guardrails.md)

## Summary
1. New leaf `internal/statedir` owns state-dir resolution (`Path`, `Overridden`),
   the socket-path helpers the GUI and hivebar used from `internal/daemon`
   (the only thing still linking `daemon -> registry -> session/pty/acp` into
   them), and the diagnostic log opener, now rotating at runtime.
2. `internal/archtest` asserts the layer rules over `go list -deps`, per GOOS.
3. CI Linux leg runs `go test -race ./internal/... ./cmd/hived/...`.

## Steps
- Move `StateDir`/`StateDirOverridden` to `statedir.Path`/`Overridden`; callers moved, no alias.
- Move `OpenLogFile` to `statedir.OpenLog` returning `*Log` (an io.Writer); rotate on write past the cap.
- Move the socket path and dir-check helpers from `internal/daemon/socket.go` to `internal/statedir/socket.go`; `listenUnix` stays in daemon.
- Add archtest; prove by mutation (import session from hivegui, registry from hivebar).
- CI step, DESIGN.md and AGENTS.md updates.

## Files
`internal/statedir/*`, `internal/archtest/arch_test.go`, `internal/registry/{paths,registry,projects}.go`, `internal/daemon/{socket,daemon}.go`, `cmd/*` callers, CI workflow, `DESIGN.md`, `AGENTS.md`.

## Test strategy
statedir tests move with the code, plus new rotation tests (at runtime and at open); archtest mutation; `go test -race` over the target packages; vet on three GOOS.

## Risks
- Crash output and rotation conflict if they share `hived.log`. `SetCrashOutput` holds a duplicate handle for the process lifetime. On Windows that handle blocks the rename, so rotation silently stops. Elsewhere, traces follow the old file into `.1` and then into an unlinked inode. Resolved: crash traces go to a separate, never-rotated `hived-crash.log` (see the daemon-crash-safety decision log). `TestCrashOutputLeavesLogRotating` pins this on all three CI OSes.
- A second capped-log implementation now sits beside `internal/plugin/log.go` (left untouched to avoid colliding with the concurrent plugin hardening PR). Follow-up: have plugin use `statedir`.

## PR convergence ledger
