# Daemon crash safety

- **Spec:** [docs/product-specs/daemon-crash-safety.md](../../product-specs/daemon-crash-safety.md)
- **Issue:** none
- **Stage:** IMPLEMENT
- **Status:** active

## Summary

Make a `hived` panic leave a trace, and stop one client's or one agent's bad input from killing every session.

## Decisions

- **Superseded (2026-12-02, at the #594 rebase): the crash file is `hived-crash.log`.** Sharing `hived.log` broke rotation on Windows, because the dup'd handle blocks the rename. Elsewhere, sharing sent traces to `.1`, then to an unlinked file. The original reasoning follows.
- **Crash file is `hived.log`**, not a new `hived-crash.log`. One place to look; the trace lands after the log lines that led to it; `SetCrashOutput` dups the fd and the file is `O_APPEND`, so writes do not interleave destructively. Rotation already exists for it. `installCrashOutput` is a local helper in `cmd/hived/main.go` so the later move of log opening out of `internal/registry` only changes the call site.
- **Connection boundary recover** (`recoverConn` in `internal/daemon`) is deferred first in `serveConn`, `serveEventsOnly` and the `serveControl` fan-out goroutine. Those frames hold no lock. Known limit: a panic deeper in a `r.mu`/`d.mu` region that released with a plain `Unlock` leaves the lock held. Recovering above it cannot tell the difference; documented at the helper.
- **VT recover** (`VT.guard`) runs inside the VT's own mutex region, deferred after `defer v.mu.Unlock()`, so it runs before unlock and the method returns normally. `Session.deliver` (which holds `Session.mu`) therefore unwinds normally and its own `defer` releases `Session.mu`; no recover exists in Session or registry. The only state the panic can corrupt is `v.term`, which `guard` replaces with a blank emulator of the same size. Ring, history and decModes are plain slices written before the emulator is entered and stay valid. Log: first occurrence, then at most once a minute per VT (one VT per session).
- **No DaemonContract bump**: no wire or client-observable change; apply `daemon-contract-override`.

## Steps

1. `VT.guard` + `testPanic` seam; tests (`vt_panic_test.go`).
2. `FuzzVTWrite`; run 30s.
3. `recoverConn` + `frameHook` seam; test (`panic_recover_test.go`).
4. `installCrashOutput` in `cmd/hived/main.go`; subprocess test.

## Files

`internal/session/vt.go`, `internal/session/vt_panic_test.go`, `internal/daemon/daemon.go`, `internal/daemon/panic_recover_test.go`, `cmd/hived/main.go`, `cmd/hived/crash_output_test.go`.

## Test strategy

Injected panics at each boundary; lock release asserted with `TryLock`; subprocess panic with stderr on /dev/null; fuzz.

## Risks

The boundary recover can leave a manually-unlocked mutex held (above). `RenderSnapshot` returns nil on a recovered panic, so that one reattach repaints blank.

## PR convergence ledger
