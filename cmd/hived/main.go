// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// hived is the Hive session daemon. It owns the PTY-backed sessions
// and accepts client connections over a Unix socket. See DESIGN.md for
// the role of this binary in the architecture.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/daemon"
	"github.com/lucascaro/hive/internal/menubar"
	"github.com/lucascaro/hive/internal/qos"
	"github.com/lucascaro/hive/internal/session"
	"github.com/lucascaro/hive/internal/statedir"
)

// installCrashOutput sends what the Go runtime writes as the process dies
// (an unrecovered panic, a fatal error such as a concurrent map write, a
// SIGQUIT goroutine dump) to f. Without it all three go to stderr, which
// is /dev/null for a GUI-spawned daemon, and one panic kills every agent
// with no trace. Best-effort: failure only costs the trace.
func installCrashOutput(f *os.File) {
	if err := debug.SetCrashOutput(f, debug.CrashOptions{}); err != nil {
		log.Printf("hived: crash output: %v", err)
	}
}

// crashLogName is the file crash traces go to. It is not hived.log:
// SetCrashOutput keeps its own duplicate of the descriptor for the life
// of the process, and on Windows that open handle stops hived.log from
// being renamed, which would silently end its rotation. Crashes are rare,
// so this file is append-only and never rotated.
const crashLogName = "hived-crash.log"

// openCrashOutput points crash output at crashLogName under dir.
// SetCrashOutput dups the descriptor, so ours is closed straight away.
func openCrashOutput(dir string) {
	f, err := os.OpenFile(filepath.Join(dir, crashLogName), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Printf("hived: crash output: %v", err)
		return
	}
	installCrashOutput(f)
	_ = f.Close()
}

func main() {
	// `hived hook` is a first positional subcommand, dispatched before
	// flag.Parse so it never has to agree with the daemon's flag set
	// (and so a future daemon flag can't collide with it). Every other
	// invocation — including plain `hived` with no args — falls through
	// to the daemon below untouched.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		runHook(os.Stdin)
		os.Exit(0)
	}
	// `hived idea` is the same shape, but user-facing: it prints and
	// its exit code means something.
	if len(os.Args) > 1 && os.Args[1] == "idea" {
		os.Exit(runIdea(os.Args[2:], os.Stdout, os.Stderr))
	}
	// `hived msg` types a note into another session (spec 338).
	if len(os.Args) > 1 && os.Args[1] == "msg" {
		os.Exit(runMsg(os.Args[2:], os.Stdout, os.Stderr))
	}
	// `hived session list` and `hived wait` observe sibling sessions
	// from inside a session (spec 390).
	if len(os.Args) > 1 && os.Args[1] == "session" {
		os.Exit(runSession(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "wait" {
		os.Exit(runWait(os.Args[2:], os.Stdout, os.Stderr))
	}
	// `hived mcp-submit` is an ACP session's submit_result MCP server,
	// started by the agent's adapter over stdio (spec 496).
	if len(os.Args) > 1 && os.Args[1] == "mcp-submit" {
		os.Exit(runMCPSubmitMain())
	}
	// `hived mcp-pin` is Claude's pin MCP server (spec 566), started by
	// Claude itself (--mcp-config) or by an ACP adapter.
	if len(os.Args) > 1 && os.Args[1] == "mcp-pin" {
		os.Exit(runMCPPinMain())
	}

	var (
		sock  = flag.String("socket", "", "Unix socket path (empty = platform default)")
		shell = flag.String("shell", "", "shell to run (empty = $SHELL or platform default)")
		cwd   = flag.String("cwd", "", "default working directory for new sessions")
		cols  = flag.Int("cols", 80, "initial PTY width in columns")
		rows  = flag.Int("rows", 24, "initial PTY height in rows")

		showVersion = flag.Bool("version", false, "print build identity and exit")
		asJSON      = flag.Bool("json", false, "with --version, print machine-readable JSON")
	)
	flag.Parse()

	if *showVersion {
		printIdentity(os.Stdout, *asJSON)
		return
	}

	// Chdir to the user-supplied launch directory so session.Start's
	// os.Getwd() fallback picks it up for any session created without
	// an explicit Cwd.
	if *cwd != "" {
		if err := os.Chdir(*cwd); err != nil {
			log.Printf("hived: chdir %s: %v", *cwd, err)
		}
	}

	// Tee logs to a file under the state dir so the GUI's auto-spawned
	// daemon (whose stdout/stderr are /dev/null) leaves a paper trail.
	stateDir := statedir.Path()

	// Point the agent catalog at the user's agents.json. The daemon
	// needs this as much as the GUI does: registry entries persist
	// only the agent ID, so every Revive/Restart re-resolves the
	// command through agent.Get.
	agent.SetCustomDir(stateDir)

	// Start the menu-bar agent, if this platform and this install have
	// one. hived owns this rather than only the GUI because the menu
	// bar reports on the daemon: it should exist exactly as long as
	// there is a daemon to report on, including when every window is
	// closed. Best-effort and non-blocking; hivebar's own lock sorts
	// out the race with hivegui doing the same thing.
	menubar.Spawn()

	if f, err := statedir.OpenLog("hived.log"); err == nil {
		log.SetOutput(io.MultiWriter(os.Stderr, f))
		log.Printf("hived: log tee to %s", filepath.Join(stateDir, "hived.log"))
	}
	openCrashOutput(stateDir)

	// Opt out of OS execution-speed throttling. The daemon needs this more
	// than the GUI does: it is spawned detached with no window, so Windows
	// never sees it as foreground and is free to park it on the efficiency
	// cores under EcoQoS — and the PTY read → VT parse → broadcast path that
	// carries every byte of agent output is single-threaded, so that lands
	// straight on keystroke-to-paint latency. Best-effort, and placed after
	// the log tee above so a failure to opt out is explicable rather than
	// silent: this daemon's stdout and stderr are /dev/null when the GUI
	// spawned it.
	qos.DisableThrottling()

	// Drop the embedded Pi reporter extension into the state dir. Pi
	// sessions are spawned with `-e <stateDir>/pi/hive.ts` so they
	// report their own state instead of being guessed at from the PTY.
	// A failure is not fatal — agent.piSpawnArgs stats the file and
	// falls back to the heuristic tier — but it must be written after
	// the log tee above: the GUI-spawned daemon has stdout and stderr
	// on /dev/null, and this line is the only explanation a user gets
	// for Pi sessions staying on the heuristic tier.
	if err := agent.EnsurePiExtension(stateDir); err != nil {
		log.Printf("hived: write pi extension: %v; pi sessions run on the heuristic state tier only", err)
	}

	d, err := daemon.New(daemon.Config{
		SocketPath: *sock,
		BootstrapSession: session.Options{
			Shell: *shell,
			Cwd:   *cwd,
			Cols:  *cols,
			Rows:  *rows,
		},
	})
	if err != nil {
		log.Fatalf("hived: %v", err)
	}
	defer d.Close()

	// Write a pidfile NEXT TO the socket so the GUI's Restart action
	// can scope its SIGTERM to the daemon owning the socket it just
	// dialed. (Earlier the pidfile lived at $STATE/hived.pid — global,
	// which broke if the user had a second hived running with a custom
	// --socket: the GUI could end up signaling the wrong instance.)
	// Done AFTER daemon.New so a second hived that loses the bind
	// race doesn't clobber the running daemon's pidfile and then leave
	// it stale (log.Fatalf below skips defers).
	pidPath := d.SocketPath() + ".pid"
	if err := os.WriteFile(pidPath, fmt.Appendf(nil, "%d", os.Getpid()), 0o600); err != nil {
		log.Printf("hived: write pidfile: %v", err)
	}
	defer removePidfile(pidPath)

	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		log.Printf("hived: shutting down")
		cancel()
	}()

	if err := d.Run(ctx); err != nil {
		log.Fatalf("hived: run: %v", err)
	}
}

// removePidfile deletes the pidfile, but only when it still names
// this process. A daemon that exits slowly (or is killed after its
// replacement is already up) would otherwise delete the *live*
// daemon's pidfile on the way out, leaving the GUI's Restart action
// with no handle on the running daemon at all.
//
// Logs any failure other than "already gone" — a stale pidfile makes
// the GUI's Restart action signal the wrong process, so a failed
// cleanup must be diagnosable from hived.log.
func removePidfile(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Printf("hived: read pidfile %s before removal: %v", path, err)
		}
		return
	}
	if owner := strings.TrimSpace(string(raw)); owner != strconv.Itoa(os.Getpid()) {
		log.Printf("hived: pidfile %s now owned by pid %s, leaving it alone", path, owner)
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("hived: remove pidfile %s: %v", path, err)
	}
}
