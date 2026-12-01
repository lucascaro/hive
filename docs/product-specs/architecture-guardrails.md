---
issue: null
title: "Enforce layer rules in tests; race detector in CI; runtime log rotation"
type: enhancement
complexity: S
priority: P2
stage: IMPLEMENT
---

# Architecture guardrails

## Problem
1. DESIGN.md says the GUI never opens a PTY and hivebar "may not import `internal/session`". Both rules hold only for direct imports.
   - `go list -deps ./cmd/hivegui` and `./cmd/hivebar` both include `creack/pty`, `internal/session`, `internal/acp` and `internal/registry`.
   - The GUI uses `registry` only for `StateDir`, `OpenLogFile` and maybe one or two other symbols. Find them all.
   - No test enforces any layer rule.
2. CI never runs the Go race detector. The daemon has three interacting locks (`r.mu`, `gitMu`, `Session.mu`) and many goroutines. A map race is a fatal error that `recover` cannot catch.
3. `hived.log` is size-checked only on open (`internal/registry/logfile.go`). A daemon up for weeks grows it without limit. `internal/plugin/log.go` already has a capped log.

## Desired behavior
1. A new leaf package (suggested name `internal/statedir`) owns the state-dir path resolution and log-file opening currently in `internal/registry/paths.go` and `logfile.go`. It imports nothing from Hive.
   - `registry`, `daemon`, `cmd/*` and the GUI use it.
   - Keep `registry.StateDir` only if removing it would churn too much; prefer moving callers.
   - Update DESIGN.md's package list and AGENTS.md's package table.
2. An `arch_test.go`, in a sensible package such as `internal/archtest`, that shells `go list -deps` through `proc`, or uses `golang.org/x/tools/go/packages` if it is already a dependency. It asserts:
   - `cmd/hivegui` and `cmd/hivebar` deps exclude `creack/pty`, `internal/session`, `internal/registry` and `internal/acp`, for GOOS darwin, linux and windows as applicable
   - the layer direction from DESIGN.md: `internal/wire` imports no Hive package; `session`/`agent`/`worktree`/`agentstate`/`acp` don't import `registry` or `daemon`; `registry` doesn't import `daemon`
   - `hived` does not import `internal/activity`, which is cgo, per AGENTS.md
3. CI: the Linux Go test leg runs `go test -race` over `./internal/...` and `./cmd/hived/...`. Use a separate job or step if runtime matters; check `.github/workflows/ci.yml`. If `-race` exposes real races, fix them in this PR if small. If not, list them and mark the specific tests with a tracking note.
4. `hived.log` (and the GUI log, if it uses the same opener) rotates at runtime when it exceeds its cap, reusing or generalising the plugin `cappedLog`. Keep one previous generation, as today.

## Success criteria
1. `arch_test` passes. Temporarily importing `internal/session` from a GUI file makes it fail; prove this by mutation.
2. The `-race` CI step exists and is green, or it lists the pre-existing races found, with a decision recorded.
3. A test writes past the cap and shows rotation happened without restarting the logger.
4. All three OS `go vet` runs are clean, and the hivegui build still compiles (`go build ./cmd/hivegui/...` on darwin).
5. No changeset, unless log rotation is user-visible. Use the `no-changeset` label if `check-changeset` demands one.

## Sequencing
This PR touches `cmd/hived/main.go` and log opening. It runs AFTER the daemon-crash-safety PR. Rebase on top of it, and keep its `SetCrashOutput` call working with the new package.
