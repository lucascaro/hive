---
issue: null
title: "Daemon crash safety: capture crashes and contain per-connection panics"
type: bug
complexity: S
priority: P1
stage: IMPLEMENT
---

# Daemon crash safety

- **Exec plan:** [docs/exec-plans/active/daemon-crash-safety.md](../exec-plans/active/daemon-crash-safety.md)

## Problem
`hived` hosts every agent's PTY. A panic anywhere in the daemon kills the process, and every running agent dies with it.
- There is no `recover()` anywhere in the daemon, registry, session or ACP goroutines. The only two are in `cmd/hived/hook.go:51` and the ws-bridge.
- The trace is lost too. `cmd/hived/main.go:114` routes only the `log` package to `hived.log`, and a GUI-spawned hived has stderr on /dev/null. Nothing calls `debug.SetCrashOutput`, so panics, fatal errors (a concurrent map write) and SIGQUIT goroutine dumps vanish.
- Agent output is parsed by `hinshun/vt10x`, unmaintained since 2022, while holding `Session.mu` (`internal/session/vt.go:171` `VT.Write`). One malformed escape sequence from any agent is therefore a structural risk to all sessions.

## Desired behavior
1. `hived` writes every crash trace to a file under the state dir: unrecovered panics, runtime fatal errors, and SIGQUIT dumps. Use `debug.SetCrashOutput` (Go ≥1.23), set right after the log file opens. The file is either `hived.log` or a dedicated `hived-crash.log`; pick one and justify it in the plan.
2. A panic while serving one client connection (`serveConn`, `serveEventsOnly`, the per-connection handler goroutines) is recovered at the connection boundary. It is logged with a stack trace, that connection is closed, and the daemon and all sessions keep running.
   - Do NOT add `recover` in code that runs while holding `r.mu` or `Session.mu`. A panic there must stay fatal, because a lock may be held and state may be half-mutated.
   - Document that reasoning in a code comment at the boundary.
3. A panic inside the VT emulator (`VT.Write`, and any other vt10x entry point called on PTY bytes: resize, snapshot render) does not kill the daemon:
   - it is recovered inside the VT wrapper
   - the emulator is reset to a blank terminal of the same size
   - the event is logged once per session, rate-limited
   - the PTY child keeps running, and the raw byte stream to attached clients is unaffected

   Make sure the lock held around the call is released correctly. Use `defer`, or recover inside the locked section before unlock.
4. A fuzz target `FuzzVTWrite` (in `internal/session`) feeds arbitrary bytes into VT Write/Resize/Render. Seed it with a few real escape-heavy fixtures if the repo already has them.

## Success criteria
1. A test that panics inside a control-frame handler leaves the daemon serving other connections. Inject the panic through a test hook or test-only frame; don't add a production frame for it.
2. A test that makes the VT wrapper panic (inject via a test seam) shows the session still alive and still delivering output.
3. A test or manual proof that a forced crash writes its trace to the crash file. A subprocess test running a tiny helper that sets crash output and panics is acceptable.
4. `go test -run X -fuzz FuzzVTWrite -fuzztime 30s ./internal/session` runs clean. Report the result. If it finds a real vt10x panic, keep the corpus entry and describe it.
5. No recover in any locked region. State in the PR how you checked.

## Non-goals
Replacing vt10x (that's the in-house VT plan). Keeping PTYs alive across a daemon crash (a separate design question).
