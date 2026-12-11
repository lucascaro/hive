// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package daemon is the hived process: a multi-session PTY host that
// accepts client connections over a Unix socket and speaks the wire
// protocol from internal/wire.
//
// A connection chooses its mode in HELLO:
//   - control: session-management (LIST/CREATE/KILL/UPDATE), no DATA
//   - attach:  attach to an existing session by ID
//   - create:  create a new session, then attach to it
//   - event:   report one agent state observation, then close
//   - session: a control connection narrowed to the idea verbs, for a
//     program running INSIDE a session (see wire.ModeSession)
//
// There are two listeners. The control socket serves all five modes and
// is reachable only by this user (see CheckSocketDir). The events socket
// next to it (SocketPath()+".events") serves `event` and `session`
// alone, and is what spawned sessions inherit as HIVE_SOCKET — so an
// agent's subprocess can report state and capture ideas, but cannot
// create, attach to or kill anything.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/lucascaro/hive/internal/acp"
	"github.com/lucascaro/hive/internal/buildinfo"
	"github.com/lucascaro/hive/internal/plugin"
	"github.com/lucascaro/hive/internal/registry"
	"github.com/lucascaro/hive/internal/session"
	"github.com/lucascaro/hive/internal/statedir"
	"github.com/lucascaro/hive/internal/transcript"
	"github.com/lucascaro/hive/internal/wire"
)

// Config configures a Daemon.
type Config struct {
	SocketPath string // empty → SocketPath()
	StateDir   string // empty → statedir.Path()
	// BootstrapSession, if non-zero, makes the daemon create a default
	// session at startup so a fresh GUI has something to attach to.
	BootstrapSession session.Options
	// Builtin is the set of bundled plugins (one top-level directory per
	// id) the daemon materializes at start. Nil means the ones that ship
	// with Hive (plugins.Builtin); tests inject their own.
	Builtin fs.FS
}

// Daemon owns the listener and the registry.
type Daemon struct {
	cfg  Config
	sock string
	reg  *registry.Registry
	ln   net.Listener

	// listWorktreesHook, when set, replaces reg.ListWorktrees for the
	// inventory every worktree mutation ends with. Tests only.
	listWorktreesHook func(projectID string) (wire.WorktreesResp, error)

	// frameHook, when set, runs at the top of handleControlFrame. Tests
	// use it to panic inside a handler; production leaves it nil.
	frameHook atomic.Pointer[func(wire.FrameType)]
	// onWedged replaces the fatal re-panic when a recovered panic left a
	// lock held. Tests only.
	onWedged func(string)

	// createFn, when set, replaces reg.Create for ModeCreate. Tests use
	// it to make a create slow; production leaves it nil.
	createFn func(context.Context, wire.CreateSpec) (*registry.Entry, error)

	// evsock/lnEvents are the events-only listener handed to spawned
	// sessions as HIVE_SOCKET. Separate socket rather than a flag on
	// the control one: the capability an agent child inherits has to
	// be narrowed by the file it can reach, not by a check the child
	// could be talking past.
	evsock   string
	lnEvents net.Listener

	// lock is the flock on the state directory that makes this daemon
	// the only writer of it. Held open for the process's lifetime;
	// closing it releases the lock. nil on Windows.
	lock *os.File

	mu      sync.Mutex
	clients map[net.Conn]struct{}

	// controlClients counts live ModeControl connections that can
	// show the user a dialog (hivebar cannot, see canAnswer). Mirrored
	// into the registry by addAnswerer on every change: the registry
	// fails a worktree-setup park outright when it is zero rather than
	// falling back to a stale base ref nobody agreed to (#451), and a
	// plan review falls back to the agent's own terminal prompt (#457).
	controlClients int
	// reviewClients counts the control connections whose latest
	// SET_CLIENT_UI names the plan-review plugin: the only clients that
	// can show a plan review. Mirrored into the registry by
	// addReviewAnswerer.
	reviewClients int

	// commands relays client-to-client verbs (see commands.go). Not
	// state, so it is not in the registry.
	commands *commandHub
	// dictation tells every control client the capture HUD's settings
	// changed (DICTATION, spec 573); the value itself is the registry's.
	dictation *dictationHub
	// pluginMsgs relays PLUGIN_MESSAGE between plugins and UI clients
	// (pluginmsg.go). Not state either.
	pluginMsgs *pluginMsgHub

	// transcripts caches the projection of exactly one session's agent
	// transcript — the most recently searched. One, not many, because
	// cross-session search is a non-goal, and holding a single
	// projection bounds memory without an eviction policy to get wrong.
	//
	// The known cost, accepted deliberately (spec 431, review of PR 432):
	// alternating searches between two sessions re-parses each one's file
	// on every switch. That is one full read per switch — well under a
	// second for the largest transcripts seen — against holding several
	// multi-MB projections for a pattern the feature does not target. It
	// is released after IdleDrop without use.
	// It is a read-through cache over files other programs own, not
	// state, so it is not in the registry either.
	transcripts transcript.Cache

	// shutdown is closed by Shutdown to stop Run the same way a
	// cancelled context does. A client asking to exit in-band (the
	// GUI's Restart action) has no handle on the daemon's context,
	// and signalling by pid is exactly the fragile path this exists
	// to avoid.
	shutdown     chan struct{}
	shutdownOnce sync.Once

	// stop is closed by Shutdown and by Close to tell the background
	// boot chores (reviveAll, reclaimWorktrees) to give up. They are
	// owned by d.ops, but a WaitGroup only joins — without a signal a
	// SIGTERM two seconds into boot would sit in Close waiting for
	// eight more login shells to fork, only to kill them all
	// immediately after (golden principle 5: the owner signals, it
	// does not merely wait).
	stop     chan struct{}
	stopOnce sync.Once

	// sockInfo identifies the socket file this daemon bound, so Close
	// only unlinks its own. Teardown now spans the boot chores, which
	// is long enough for the GUI's Restart to have relaunched and a
	// NEW hived to have bound a fresh socket at the same path — and
	// an unconditional os.Remove here would delete that one. See
	// docs/exec-plans/completed/243-restart-hive-doesnt-reliably-restart-daemon.md,
	// which judged this window unreachable back when teardown was
	// ~100ms.
	sockInfo os.FileInfo

	// orphanCandidates is the worktree-directory snapshot taken on the
	// boot path, before any client could connect. The background sweep
	// consumes it; see New.
	orphanCandidates []registry.OrphanWorktreeCandidate

	// restored is the ids of the sessions loaded from disk on this boot,
	// taken before any client could connect. reviveAll revives these and
	// nothing else; see New.
	restored []string

	// ops tracks the goroutines that run session lifecycle work
	// (create/kill/restart) off the control read loop. Close waits on
	// it so a shutting-down daemon doesn't abandon a `git worktree
	// add` halfway. Deliberately NOT waited in Shutdown: Shutdown is
	// called from the control read loop itself (FrameShutdown) and is
	// sync.Once-guarded, so waiting there would both block a GUI
	// restart behind a slow git and fail to be a barrier for the
	// second caller.
	ops sync.WaitGroup
	// opsMu orders every ops.Add against Close's ops.Wait. A control
	// read loop can still be dispatching a request while Close runs,
	// and a WaitGroup Add racing a Wait is a misuse (and a -race
	// report). Once opsClosed is set, runOp refuses new work.
	opsMu     sync.Mutex
	opsClosed bool

	// pendingCancels counts CANCEL_ACP handlers still waiting on a prompt
	// write; they are untracked by ops (see the CANCEL_ACP arm), so this
	// is what bounds them.
	pendingCancels atomic.Int32

	// plugins supervises user-installed plugin processes (see
	// internal/plugin). nil when plugins.json could not be read: the
	// daemon still runs, and the plugin verbs answer plugins_unavailable.
	plugins *plugin.Manager
	// pluginFanout is the one broadcast slot every plugin connection
	// shares (pluginTag.gate).
	pluginFanout chan struct{}
	// runCtx is the context connections accepted on plugin sockets are
	// served under: it lives as long as the daemon and ends at shutdown.
	// Created in New, so no accept goroutine can race its write.
	runCtx    context.Context
	runCancel context.CancelFunc
}

// maxPendingCancels bounds the CANCEL_ACP handlers waiting on a prompt write.
const maxPendingCancels = 64

// runOp runs one session lifecycle operation off the control read
// loop. Create/Kill/Restart shell out to git, which used to block
// every other client request for the duration (golden principle 5:
// the goroutine has an explicit owner — d.ops, drained by Close).
//
// Once Close has started draining, runOp drops fn: the daemon is going
// away and the client that asked has already been hung up on.
func (d *Daemon) runOp(fn func()) {
	d.opsMu.Lock()
	if d.opsClosed {
		d.opsMu.Unlock()
		return
	}
	d.ops.Add(1)
	d.opsMu.Unlock()
	go func() {
		defer d.ops.Done()
		fn()
	}()
}

// stopOps closes d.stop once. Safe from any goroutine and callable
// more than once: both Shutdown (in-band client request) and Close
// (process teardown) signal here, and either may arrive first.
func (d *Daemon) stopOps() {
	d.stopOnce.Do(func() { close(d.stop) })
}

// stopping reports whether the daemon has begun shutting down. The
// boot chores poll it between units of work.
func (d *Daemon) stopping() bool {
	select {
	case <-d.stop:
		return true
	default:
		return false
	}
}

// New binds the socket, opens the registry, and (if configured)
// creates the bootstrap session. Call Run to start accepting clients.
func New(cfg Config) (*Daemon, error) {
	sock := cfg.SocketPath
	if sock == "" {
		sock = statedir.SocketPath()
	}
	if err := statedir.EnsureSocketDir(sock); err != nil {
		return nil, fmt.Errorf("daemon: socket dir: %w", err)
	}
	evsock := statedir.EventSocketPath(sock)
	// The lock comes before the socket probe below, not after: that
	// probe unlinks what it decides is stale, and a start that goes on
	// to lose the lock would first have deleted a live daemon's socket
	// files, leaving it bound to an inode nobody can dial.
	// A daemon built before the socket moved takes no state lock and
	// binds a path this one does not look at, so the lock below cannot
	// see it. The GUI handles this case by connecting to the old daemon
	// and letting the usual stale-daemon banner drive the restart; this
	// is the backstop for a hand-started hived, which has no banner.
	if legacy, alive := legacyDaemonBlocking(cfg.SocketPath); alive {
		return nil, fmt.Errorf("daemon: an older hived is still running at %s; quit Hive (or kill that process) and start again", legacy)
	}
	stateDir := cfg.StateDir
	if stateDir == "" {
		stateDir = statedir.Path()
	}
	lock, err := acquireStateLock(stateDir)
	if err != nil {
		return nil, fmt.Errorf("daemon: %w", err)
	}
	if _, err := os.Stat(sock); err == nil {
		if c, derr := net.Dial("unix", sock); derr == nil {
			_ = c.Close()
			closeStateLock(lock)
			return nil, fmt.Errorf("daemon: another hived appears to be running at %s", sock)
		}
		_ = os.Remove(sock)
	}
	// The events socket has no independent liveness meaning — the
	// control socket above is the one every client probes — so a
	// leftover here is always stale by the time we get past that check.
	_ = os.Remove(evsock)
	// Same for per-run plugin sockets a killed daemon left behind: their
	// random names are never reused, so they are always stale here.
	if stale, _ := filepath.Glob(sock + pluginSockInfix + "*"); len(stale) > 0 {
		for _, p := range stale {
			_ = os.Remove(p)
		}
	}
	reg, err := registry.Open(cfg.StateDir)
	if err != nil {
		closeStateLock(lock)
		return nil, err
	}
	// Children report on the events socket, never the control one.
	reg.SetSocketPath(evsock)
	reg.SetHivedPath(resolveHivedPath())
	// Spec 458. Off unless the user switched it on; read live.
	reg.SetClassifier(layaClassifier())

	// Ensure a default project exists, then migrate any orphan
	// sessions to it. This is idempotent: existing installs (Phase
	// 1-3) get a "default" project created on the first Phase 4 boot
	// with their pre-existing sessions reassigned.
	if _, err := reg.EnsureDefaultProject(cfg.BootstrapSession.Cwd); err != nil {
		log.Printf("hived: ensure default project: %v", err)
	}
	reg.MigrateOrphanSessions()

	// Every entry loaded from disk has no PTY yet — reviveAll forks
	// them below, in the background, one at a time. Mark them spawning
	// BEFORE the bind so no client can ever observe the alive:false +
	// ready combination it is entitled to read as "this session died".
	//
	// The ids it marks are the boot revive's whole scope. Without that
	// bound the pass revived any dead entry it listed, so a session a
	// client created mid-boot got forked over: its PTY replaced (and
	// leaked) and its state reset, or one that had already exited was
	// silently started again.
	restored := reg.MarkPendingRevive()

	// Orphan-worktree reclaim and session revive deliberately do NOT
	// run here: both are slow (a handful of git subprocesses per
	// worktree, one PTY fork per session) and neither is needed
	// before the daemon can answer a LIST. They run as background
	// ops instead — see the tail of this function.

	// Bootstrap session only if the registry is empty (i.e. truly
	// first run on this machine).
	if len(reg.List()) == 0 && bootstrapWanted(cfg.BootstrapSession) {
		// Pre-Run: no daemon context exists yet, so this one-shot
		// bootstrap create is rooted at Background.
		_, err := reg.Create(context.Background(), wire.CreateSpec{
			Name:  "main",
			Cols:  cfg.BootstrapSession.Cols,
			Rows:  cfg.BootstrapSession.Rows,
			Shell: cfg.BootstrapSession.Shell,
		})
		if err != nil {
			log.Printf("hived: bootstrap session: %v", err)
		}
	}

	// Bind LAST. A bound socket is the readiness signal every client
	// relies on — dialOrSpawn's retry loop, the GUI's restart probe,
	// the e2e waitForSocket — and all of them only stat/dial it. With
	// the bind first, a client dialing during a slow boot landed in
	// the kernel backlog with nobody accepting, and its HELLO timed
	// out against wire.handshakeTimeout while the daemon was still
	// starting up. Nothing above needs the listener.
	ln, err := listenUnix(sock)
	if err != nil {
		_ = reg.Close()
		closeStateLock(lock)
		return nil, fmt.Errorf("daemon: listen %s: %w", sock, err)
	}
	lnEvents, err := listenUnix(evsock)
	if err != nil {
		_ = ln.Close()
		_ = os.Remove(sock)
		_ = reg.Close()
		closeStateLock(lock)
		return nil, fmt.Errorf("daemon: listen %s: %w", evsock, err)
	}

	// Collect the orphan-worktree candidates HERE, on the boot path,
	// while no client can have created anything: the sweep itself is
	// slow (git status per candidate) and runs in the background, but
	// it must only ever be able to delete a directory that predates
	// this daemon. A worktree that appears afterwards is live work.
	//
	// Only the canonical daemon owns the on-disk <project>/.worktrees/
	// namespace; an isolated dev daemon (HIVE_STATE_DIR set) shares
	// that directory with prod and would otherwise reap prod's
	// worktrees as orphans.
	var orphanCandidates []registry.OrphanWorktreeCandidate
	if statedir.Overridden() {
		log.Printf("hived: HIVE_STATE_DIR set; skipping orphan-worktree reclaim to protect foreign worktrees")
	} else {
		orphanCandidates = reg.ScanOrphanWorktrees()
	}

	// Identify the file we just bound, for Close's guarded unlink.
	// A stat failure is not fatal — Close falls back to leaving the
	// path alone, which is the safe direction.
	sockInfo, serr := os.Stat(sock)
	if serr != nil {
		log.Printf("hived: stat own socket %s: %v", sock, serr)
	}

	d := &Daemon{
		cfg:      cfg,
		sock:     sock,
		evsock:   evsock,
		reg:      reg,
		ln:       ln,
		lnEvents: lnEvents,
		lock:     lock,
		sockInfo: sockInfo,

		orphanCandidates: orphanCandidates,
		restored:         restored,
		clients:          make(map[net.Conn]struct{}),
		commands:         newCommandHub(),
		dictation:        newDictationHub(),
		pluginMsgs:       newPluginMsgHub(),
		pluginFanout:     make(chan struct{}, 1),
		shutdown:         make(chan struct{}),
		stop:             make(chan struct{}),
	}

	// The registry cannot see connections, so the daemon tells it how
	// many clients could answer a question put to the user. Zero until
	// the first GUI connects: a worktree-setup failure or a plan review
	// with nobody to ask fails fast instead of parking.
	reg.SetAnswerers(0)
	reg.SetReviewAnswerers(0)

	d.runCtx, d.runCancel = d.stopCtx(context.Background())
	// Plugins load now (a file read) and start in Run, once clients can
	// connect: a plugin that dials before the listener accepts would
	// count its refused connect as a crash.
	mgr, err := plugin.New(plugin.Config{StateDir: stateDir, Listen: d.listenPlugin, Builtin: d.builtin()})
	if err != nil {
		log.Printf("hived: plugins disabled: %v", err)
	} else {
		d.plugins = mgr
	}
	reg.SetPlanReviewSource(d.planReviewState)

	// The two slow boot chores run in the background, off the caller's
	// path: reviving persisted sessions forks one PTY each, and the
	// orphan-worktree reclaim shells out to git. Started here rather
	// than in Run so they cannot be skipped by a Close that beats Run
	// to the scheduler; d.ops is what Close waits on, d.stop is what
	// cuts them short.
	d.runOp(d.reviveAll)
	d.runOp(d.reclaimWorktrees)
	d.runOp(d.reg.MigrateFolderTrust)
	return d, nil
}

// legacyDaemonBlocking reports a pre-move daemon that would collide
// with the daemon about to start. Only the canonical path is checked:
// an explicit socket that is NOT the platform default is a test or an
// isolated dev daemon (scripts/dev-iso.sh), which has its own state
// dir and no business refusing to start because the user's real Hive
// is up.
func legacyDaemonBlocking(cfgSocket string) (string, bool) {
	if cfgSocket != "" && cfgSocket != statedir.SocketPath() {
		return "", false
	}
	return statedir.LegacyDaemonAlive()
}

// resolveHivedPath resolves the absolute path of the running hived
// binary once, at daemon start — what the Claude adapter's SpawnArgs
// shells out to via `hived hook`. Symlinks are followed
// (filepath.EvalSymlinks) so a Homebrew/npm shim or a dev symlink
// resolves to the real binary. Returns "" on any failure; callers must
// treat that as "unavailable, skip your surface", never as an error.
func resolveHivedPath() string {
	exe, err := os.Executable()
	if err != nil {
		log.Printf("hived: resolve own path: %v", err)
		return ""
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		log.Printf("hived: resolve own path %s: %v", exe, err)
		return ""
	}
	return resolved
}

// Run accepts clients until ctx is cancelled or the listener is closed.
func (d *Daemon) Run(ctx context.Context) error {
	log.Printf("hived: listening on %s, %d session(s)", d.sock, len(d.reg.List()))
	go func() {
		select {
		case <-ctx.Done():
		case <-d.shutdown:
		}
		d.closeListeners()
	}()
	go func() {
		for {
			conn, err := d.lnEvents.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
					return
				}
				log.Printf("hived: events accept: %v", err)
				continue
			}
			go d.serveEventsOnly(ctx, conn)
		}
	}()
	if d.plugins != nil {
		d.plugins.Start()
	}
	for {
		conn, err := d.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return nil
			}
			log.Printf("hived: accept: %v", err)
			continue
		}
		go d.serve(ctx, conn)
	}
}

// reviveAll starts a fresh PTY for every persisted session that has
// none — i.e. every entry loaded from disk on this run. Metadata is
// preserved; the shell is fresh.
//
// Sequential on purpose: a user with ten sessions would otherwise fork
// ten login shells at once on a machine that is already busy booting.
// Each session is bracketed in wire.PhaseSpawning, so a client
// attaching before its turn gets the "still starting" answer that
// serveAttach already speaks (and the GUI's phase spinner) instead of
// "session_dead".
func (d *Daemon) reviveAll() {
	// Two passes: ReviveWithPhase declines an entry whose lifecycle
	// something else owns right now (a client create/kill/restart
	// landing mid-boot), and a session skipped on the only pass would
	// stay dead until the next daemon start. Bounded at two — a
	// second decline means the other owner is still working, and its
	// own path will leave the session in a sane state.
	skipped := d.revivePass(d.restored)
	if len(skipped) > 0 && !d.stopping() {
		log.Printf("hived: retrying revive for %d session(s) busy on the first pass", len(skipped))
		if still := d.revivePass(skipped); len(still) > 0 {
			log.Printf("hived: %d session(s) left unrevived; another lifecycle op owns them", len(still))
		}
	}
}

// revivePass revives every non-alive session among ids. Returns the
// ids it declined to touch because another lifecycle op owned them.
func (d *Daemon) revivePass(ids []string) []string {
	var skipped []string
	for _, info := range d.reg.List() {
		if d.stopping() {
			return nil
		}
		if info.Alive || !slices.Contains(ids, info.ID) {
			continue
		}
		revived, err := d.reg.ReviveWithPhase(info.ID, d.cfg.BootstrapSession)
		switch {
		case errors.Is(err, registry.ErrNeverSpawn):
			// Parked on a worktree decision when the last daemon
			// exited. Dead on purpose — reviving it would start the
			// plain session the user was never asked about. Not
			// retried, and not an error.
			log.Printf("hived: revive %s skipped: worktree setup never completed", info.ID)
		case err != nil:
			log.Printf("hived: revive %s: %v", info.ID, err)
		case !revived:
			log.Printf("hived: revive %s deferred: another lifecycle op owns it", info.ID)
			skipped = append(skipped, info.ID)
		}
	}
	return skipped
}

// reclaimWorktrees removes worktree directories whose owning session
// no longer exists (e.g. the previous daemon was SIGKILL'd mid-Kill).
// Only the canonical daemon owns the on-disk <project>/.worktrees/
// namespace; an isolated dev daemon (HIVE_STATE_DIR set) shares that
// directory with prod and would otherwise reap prod's worktrees as
// orphans.
func (d *Daemon) reclaimWorktrees() {
	if len(d.orphanCandidates) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-d.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	d.reg.ReclaimOrphanWorktrees(ctx, d.orphanCandidates)
}

// Shutdown asks Run to stop accepting and return, exactly as a
// cancelled context would. Safe to call more than once and from any
// goroutine — a client can send FrameShutdown twice, and the pidfile
// removal + registry flush that follow Run must happen once.
func (d *Daemon) Shutdown() {
	d.stopOps()
	d.shutdownOnce.Do(func() {
		log.Printf("hived: shutdown requested by client")
		close(d.shutdown)
	})
}

// SocketPath returns the control-socket path the daemon is bound to.
func (d *Daemon) SocketPath() string { return d.sock }

// EventSocketPath returns the events-only socket path — the one
// spawned sessions get as HIVE_SOCKET.
func (d *Daemon) EventSocketPath() string { return d.evsock }

// Registry exposes the registry for tests; production code should
// not bypass the wire protocol.
func (d *Daemon) Registry() *registry.Registry { return d.reg }

// Plugins is the plugin manager, or nil when plugins failed to load.
func (d *Daemon) Plugins() *plugin.Manager { return d.plugins }

// Close terminates every session, closes listeners, removes the socket.
func (d *Daemon) Close() error {
	// Signal first, then wait: in-flight create/kill work still gets
	// to finish (a half-created worktree with no session entry is an
	// orphan the next boot has to reclaim), but the boot chores stop
	// starting new work instead of forking shells for a daemon that
	// is going away.
	d.stopOps()
	// Plugins stop before anything else is torn down, and for good:
	// Stop is terminal, so no enable or install that is still in flight
	// can spawn a process nobody will kill.
	if d.plugins != nil {
		d.plugins.Stop()
	}
	// Hang up on every client BEFORE waiting on ops. An op replying to a
	// client that stopped reading is blocked in a write on that client's
	// conn; closing the conn is what unblocks it, so waiting first would
	// hang shutdown on that one client. The ops still finish their work;
	// they only lose a reply no one could receive. A nil d.clients also
	// makes serve and serveEventsOnly refuse any client that dials in
	// during the drain, while the listeners stay open until after it
	// (see the state-lock note at the bottom).
	d.mu.Lock()
	for c := range d.clients {
		_ = c.Close()
	}
	d.clients = nil
	d.mu.Unlock()
	d.opsMu.Lock()
	d.opsClosed = true
	d.opsMu.Unlock()
	d.ops.Wait()
	if d.commands != nil {
		d.commands.Close()
	}
	if d.dictation != nil {
		d.dictation.Close()
	}
	if d.pluginMsgs != nil {
		d.pluginMsgs.Close()
	}
	d.closeListeners()
	if d.reg != nil {
		_ = d.reg.Close()
	}
	d.removeOwnSocket()
	// Last: while this is held, a replacement daemon cannot open the
	// registry, and the GUI's Restart spawns one the moment the socket
	// goes quiet.
	if d.runCancel != nil {
		d.runCancel()
	}
	closeStateLock(d.lock)
	return nil
}

// closeStateLock releases the state-directory lock. nil-safe, because
// acquireStateLock is a no-op on Windows and because Close runs on
// paths where New never got that far.
func closeStateLock(f *os.File) {
	if f != nil {
		_ = f.Close()
	}
}

// closeListeners closes the events listener BEFORE the control one.
// Go's UnixListener.Close unlinks its path unconditionally, and the
// control socket going quiet is what lets a replacement daemon bind
// both paths; an events close landing after that would unlink the
// replacement's .events. Idempotent: Run's teardown and Close both
// call it, and a listener unlinks only on its first Close.
func (d *Daemon) closeListeners() {
	if d.lnEvents != nil {
		_ = d.lnEvents.Close()
	}
	if d.ln != nil {
		_ = d.ln.Close()
	}
}

// removeOwnSocket unlinks the socket only while it is still the file
// this daemon bound. Teardown can now span the boot chores, which is
// long enough for the GUI's Restart action to have relaunched and a
// replacement hived to have bound a fresh socket at the same path —
// an unconditional unlink here would delete the live daemon's socket
// and leave it serving an inode nobody can dial. Same shape as
// removePidfile in cmd/hived.
// socketOwnerProbeTimeout bounds the "is somebody else serving this
// path?" dial in removeOwnSocket. A live local daemon accepts a unix
// connection immediately; anything slower is not worth blocking
// teardown for.
const socketOwnerProbeTimeout = 250 * time.Millisecond

func (d *Daemon) removeOwnSocket() {
	if d.sockInfo == nil {
		return
	}
	cur, err := os.Stat(d.sock)
	if err != nil {
		return
	}
	if !os.SameFile(cur, d.sockInfo) {
		log.Printf("hived: socket %s now belongs to another daemon; leaving it alone", d.sock)
		return
	}
	// SameFile is dev+inode, and inode numbers get reused: a
	// replacement daemon's brand-new socket at this path can compare
	// equal to the one we bound (measured on Linux /tmp — same ino,
	// mtimes a millisecond apart). So ask the socket rather than the
	// filesystem. Our own listener is closed by the time we get here,
	// so anything that still accepts a connection is somebody else's
	// live daemon.
	if c, err := net.DialTimeout("unix", d.sock, socketOwnerProbeTimeout); err == nil {
		_ = c.Close()
		log.Printf("hived: socket %s is being served by another daemon; leaving it alone", d.sock)
		return
	}
	if err := os.Remove(d.sock); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("hived: remove socket %s: %v", d.sock, err)
	}
	// The events socket rides on the control socket's verdict: the two
	// are bound and unbound together, so if that one was still ours,
	// this one is too.
	if d.evsock != "" {
		if err := os.Remove(d.evsock); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("hived: remove events socket %s: %v", d.evsock, err)
		}
	}
}

// recoverConn is the one recover in the connection-serving path. It is
// deferred first in each per-connection goroutine, so it runs last: a
// panic while serving one client is logged with its stack, that client's
// connection is closed, and the daemon (and every PTY it hosts) lives on.
//
// Deliberately NOT placed in any region that holds r.mu, Session.mu or
// d.mu, nor around code that runs under them. A panic there may leave
// the lock held or state half-mutated, and recovering would trade a
// loud crash (which the crash-output file records) for a silent
// deadlock. This boundary sits above those regions, so it only catches
// panics whose unwinding already released every `defer`-guarded lock.
// A lock released by a plain Unlock() that the panic skipped would stay
// held and hang every later request, which is worse than the crash. So
// after recovering, the daemon and registry mutexes are probed; if either
// stays unavailable for lockProbeTimeout the panic is made fatal again
// (d.wedged), and the crash output keeps the trace.
//
// It is also deferred in serveControl, whose frame loop is where handlers
// run: deferred there it runs BEFORE serveConn's own d.mu cleanup, which
// would otherwise block on a wedged d.mu and hide the failure as a hang.
func (d *Daemon) recoverConn(where string, conn net.Conn) {
	r := recover()
	if r == nil {
		return
	}
	log.Printf("hived: panic in %s, closing connection: %v\n%s", where, r, debug.Stack())
	_ = conn.Close()
	if !d.locksHealthy() {
		msg := fmt.Sprintf("lock left held by panic in %s: %v", where, r)
		log.Printf("hived: FATAL: %s", msg)
		d.wedged(msg)
	}
}

// lockProbeTimeout bounds the post-recovery lock probe. Var so tests can
// shrink it.
var lockProbeTimeout = newDurVar(2 * time.Second)

// locksHealthy reports whether d.mu and the registry's mutex can be
// taken. Both are probed within one shared budget.
func (d *Daemon) locksHealthy() bool {
	deadline := time.Now().Add(lockProbeTimeout.Load())
	for {
		if d.mu.TryLock() {
			d.mu.Unlock()
			break
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return d.reg.LockHealthy(time.Until(deadline))
}

// wedged ends the process loudly. A var-free seam: tests set onWedged.
func (d *Daemon) wedged(msg string) {
	if d.onWedged != nil {
		d.onWedged(msg)
		return
	}
	panic("hived: " + msg)
}

// serve dispatches on the HELLO mode. ctx is the daemon's Run context
// (not a per-connection one): registry work it reaches — the post-spawn
// agent-session-id capture in particular — outlives this connection.
func (d *Daemon) serve(ctx context.Context, conn net.Conn) { d.serveConn(ctx, conn, nil) }

// serveConn is serve for a connection that may have arrived on a
// plugin's socket (tag non-nil). See pluginTag.
func (d *Daemon) serveConn(ctx context.Context, conn net.Conn, tag *pluginTag) {
	defer d.recoverConn("serveConn", conn)
	d.mu.Lock()
	if d.clients == nil {
		d.mu.Unlock()
		_ = conn.Close()
		return
	}
	d.clients[conn] = struct{}{}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.clients, conn)
		d.mu.Unlock()
		_ = conn.Close()
	}()

	var hello wire.Hello
	ft, err := wire.ReadJSON(conn, &hello)
	if err != nil {
		// A connect-then-hang-up with no HELLO is a liveness probe,
		// not an error — the GUI's restart path dials this socket
		// repeatedly to find out whether the daemon is still up.
		// Logging those buries real handshake failures in noise.
		if !errors.Is(err, io.EOF) {
			log.Printf("hived: read hello: %v", err)
		}
		return
	}
	if ft != wire.FrameHello {
		log.Printf("hived: expected HELLO, got %s", ft)
		return
	}
	if hello.Version != wire.PROTOCOL_VERSION {
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    wire.ErrCodeProtocolVersionMismatch,
			Message: fmt.Sprintf("server speaks v%d; client speaks v%d", wire.PROTOCOL_VERSION, hello.Version),
		})
		return
	}

	if tag != nil && !pluginModeAllowed(hello.Mode) {
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    wire.ErrCodeModeNotAllowed,
			Message: fmt.Sprintf("mode %q is not served on a plugin socket; want control, attach or create", hello.Mode),
		})
		return
	}
	switch hello.Mode {
	case wire.ModeControl, wire.ModeSession:
		// Count only ModeControl clients that can render a question:
		// this is what the registry asks before parking a session on a
		// worktree-setup dialog or a plan review. A ModeSession
		// connection is an agent's own events socket, and hivebar has
		// no dialog for either — counting it would let a review park
		// with nothing able to answer it (#457).
		// A plugin is headless by definition, whatever it calls itself.
		if hello.Mode == wire.ModeControl && tag == nil && canAnswer(hello) {
			d.addAnswerer(1)
			defer d.addAnswerer(-1)
		}
		d.serveControl(ctx, conn, hello, tag)
	case wire.ModeAttach:
		d.serveAttach(conn, hello.SessionID, tag)
	case wire.ModeCreate:
		// A create HELLO spawns a session exactly as CREATE_SESSION
		// does, so a plugin pays the same for it. The broadcast slot is
		// released at once: a create announces one session, and holding
		// the slot across a worktree setup would stall every plugin.
		release, err := tag.wait(plugin.CostCreateMode)
		if err != nil {
			return
		}
		release()
		spec := wire.CreateSpec{}
		if hello.Create != nil {
			spec = *hello.Create
		}
		// A create HELLO turns into an attach, and an ACP session has no
		// terminal to attach to; CREATE_SESSION is how one is made.
		if spec.Kind == wire.KindACP {
			_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
				Code:    wire.ErrCodeACPSession,
				Message: "an ACP session has no terminal; create it with CREATE_SESSION",
			})
			return
		}
		label, code, msg := composePrincipal(principalOf(tag), spec.WorkflowRunID)
		if code != "" {
			_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{Code: code, Message: msg})
			return
		}
		spec.SpawnedBy = label
		if tag != nil {
			spec.Orchestrator = false // the grant is the user's alone (spec 389)
		}
		e, err := d.createSession(ctx, spec)
		if err != nil {
			_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{Code: createErrCode(err), Message: err.Error()})
			return
		}
		d.serveAttach(conn, e.ID, tag)
	case wire.ModeEvent:
		d.serveEvent(conn, hello)
	default:
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    "unknown_mode",
			Message: fmt.Sprintf("mode %q; want control|attach|create|event|session", hello.Mode),
		})
	}
}

// createSession is ModeCreate's create step: reg.Create unless a test
// installed createFn.
func (d *Daemon) createSession(ctx context.Context, spec wire.CreateSpec) (*registry.Entry, error) {
	if d.createFn != nil {
		return d.createFn(ctx, spec)
	}
	return d.reg.Create(ctx, spec)
}

// eventReadDeadline bounds each read on a ModeEvent connection, and is
// refreshed per frame in serveEvent. A hook process dials, writes its
// frames and closes; a client that connects and then stalls (or never
// sends a frame at all) must not pin a goroutine forever.
const eventReadDeadline = 2 * time.Second

// sessionModeIdleDeadline bounds each read on a ModeSession connection.
// It is refreshed per frame in serveControl, so a client working
// steadily is never cut off; one that goes quiet is. Generous enough to
// cover a slow `hive idea` round-trip and short enough that a session
// child cannot park a goroutine for the daemon's lifetime.
// Var, not const, so the tests can shrink it.
var sessionModeIdleDeadline = func() *atomic.Int64 {
	v := new(atomic.Int64)
	v.Store(int64(30 * time.Second))
	return v
}()

// serveEventsOnly is serve for the events socket: the HELLO must be
// ModeEvent (one state report) or ModeSession (the narrowed idea
// connection `hive idea` opens from inside a session). Anything else
// gets mode_not_allowed and a closed connection. Both handlers are the
// ones the control socket uses, so the two sockets cannot drift apart.
//
// A ModeEvent connection is deliberately NOT registered in d.clients:
// that set is what Close hangs up on, and it lives for one frame under
// the deadline below, so tracking it would only add contention on d.mu
// on the hottest short-lived path the daemon has. ModeSession is
// long-lived and does join it.
func (d *Daemon) serveEventsOnly(ctx context.Context, conn net.Conn) {
	defer d.recoverConn("serveEventsOnly", conn)
	defer conn.Close()
	// The HELLO read needs its own deadline: serveEvent only sets one
	// for the frame after it, so a dialer that connects and then stalls
	// would otherwise pin this goroutine forever.
	_ = conn.SetReadDeadline(time.Now().Add(eventReadDeadline))
	var hello wire.Hello
	ft, err := wire.ReadJSON(conn, &hello)
	if err != nil {
		// Same reasoning as serve: a connect-then-hang-up is a liveness
		// probe, not an error worth logging.
		if !errors.Is(err, io.EOF) {
			log.Printf("hived: events: read hello: %v", err)
		}
		return
	}
	if ft != wire.FrameHello {
		log.Printf("hived: events: expected HELLO, got %s", ft)
		return
	}
	if hello.Version != wire.PROTOCOL_VERSION {
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    wire.ErrCodeProtocolVersionMismatch,
			Message: fmt.Sprintf("server speaks v%d; client speaks v%d", wire.PROTOCOL_VERSION, hello.Version),
		})
		return
	}
	switch hello.Mode {
	case wire.ModeEvent:
		d.serveEvent(conn, hello)
	case wire.ModePlanReview:
		d.servePlanReview(ctx, conn, hello)
	case wire.ModeSession:
		// Long-lived relative to ModeEvent, but not unbounded: this is
		// the one connection kind a subprocess of an agent can open, so
		// it gets an idle deadline rather than the control socket's
		// none. `hive idea` writes its verb immediately and exits;
		// anything that connects and sits there is not doing that.
		_ = conn.SetReadDeadline(time.Now().Add(time.Duration(sessionModeIdleDeadline.Load())))
		d.mu.Lock()
		if d.clients == nil {
			d.mu.Unlock()
			return
		}
		d.clients[conn] = struct{}{}
		d.mu.Unlock()
		defer func() {
			d.mu.Lock()
			delete(d.clients, conn)
			d.mu.Unlock()
		}()
		d.serveControl(ctx, conn, hello, nil)
	default:
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    wire.ErrCodeModeNotAllowed,
			Message: fmt.Sprintf("mode %q is not served on the events socket; want event, session or plan_review", hello.Mode),
		})
	}
}

// eventMaxFrames bounds one ModeEvent connection. A reporter sends one
// or two frames (a TodoWrite PostToolUse is both a tool_end and a
// plan); the cap is what stops a wedged or hostile dialer streaming
// events forever on a connection that has no other backstop.
const eventMaxFrames = 8

// serveEvent handles a ModeEvent connection: read AGENT_EVENT frames
// until the peer closes, validating and applying each, then close. No
// Welcome, no reply of any kind — the hook that dialed has nothing
// useful to do with one and never waits for one (see
// cmd/hived/hook.go).
//
// This drains rather than reading exactly one frame because a single
// hook payload can be two observations. Both ride ONE connection:
// dialing twice would double the handshake cost on the hottest path
// the daemon has. The read deadline is refreshed per frame, so a
// reporter that stalls mid-stream is still cut off.
//
// The HELLO must prove its session (verifySession), and every event
// must be about that session: a reporter speaks for its own session
// and no other.
func (d *Daemon) serveEvent(conn net.Conn, hello wire.Hello) {
	if !d.verifySession(conn, hello) {
		return
	}
	for n := 0; n < eventMaxFrames; n++ {
		_ = conn.SetReadDeadline(time.Now().Add(eventReadDeadline))
		ft, payload, err := wire.ReadFrame(conn)
		if err != nil {
			// EOF is the ordinary end of every reporter connection: it
			// wrote its frames and closed. Only a genuine read error
			// is worth a line.
			if !errors.Is(err, io.EOF) && n == 0 {
				log.Printf("hived: event mode: read frame: %v", err)
			}
			return
		}
		if ft != wire.FrameAgentEvent {
			log.Printf("hived: event mode: expected AGENT_EVENT, got %s", ft)
			return
		}
		// An invalid frame drops the whole connection, exactly as it
		// did when this arm read a single frame. A reporter that sent
		// one bad event is not a reporter whose next event should be
		// trusted, and keeping the connection open after refusing
		// input would be a new and weaker contract.
		if !d.applyEventFrame(payload, hello.SessionID) {
			return
		}
	}
	log.Printf("hived: event mode: dropping connection after %d frames", eventMaxFrames)
}

// verifySession checks a ModeSession or ModeEvent HELLO's session_token
// against the token the named session was spawned with. On failure it
// answers ErrCodeSessionAuthFailed — the same code and message for an
// unknown id, a missing token and a wrong one — and the caller closes.
// The token itself is never logged.
func (d *Daemon) verifySession(conn net.Conn, hello wire.Hello) bool {
	if d.reg.VerifySessionToken(hello.SessionID, hello.SessionToken) {
		return true
	}
	log.Printf("hived: %s connection refused: session token did not verify", hello.Mode)
	_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
		Code:    wire.ErrCodeSessionAuthFailed,
		Message: "session identity could not be verified (HIVE_SESSION_TOKEN missing or wrong)",
	})
	return false
}

// applyEventFrame validates one AGENT_EVENT payload and applies it.
// It reports whether the frame was valid; an invalid one closes the
// connection at the caller. self is the session the connection's HELLO
// proved; an event naming any other session is refused.
func (d *Daemon) applyEventFrame(payload []byte, self string) bool {
	var ev wire.AgentEvent
	if err := jsonUnmarshal(payload, &ev); err != nil {
		log.Printf("hived: event mode: malformed AGENT_EVENT: %v", err)
		return false
	}
	if ev.SessionID != self {
		log.Printf("hived: event mode: %s reported an event for another session; dropping the connection", self)
		return false
	}
	if !wire.AgentEventKinds[ev.Kind] {
		log.Printf("hived: event mode: unknown kind %q", ev.Kind)
		return false
	}
	if ev.Source != wire.StateSourceHook && ev.Source != wire.StateSourceExtension {
		log.Printf("hived: event mode: unknown source %q", ev.Source)
		return false
	}
	// A key is half the ordering contract or none of it, and only the
	// extension's main thread speaks it: a keyed hook or subagent event
	// never records its key (Apply's subagent branch skips it), so it
	// would never be recognised as a replay and would re-apply on every
	// heartbeat.
	if (ev.Instance == "") != (ev.Seq == 0) ||
		(ev.Instance != "" && (ev.Source != wire.StateSourceExtension || ev.AgentID != "")) {
		log.Printf("hived: event mode: malformed ordering key (source %q)", ev.Source)
		return false
	}
	ev.Instance = capBytes(ev.Instance, wire.MaxActivityIDLen)
	ev.Text = capBytes(ev.Text, wire.MaxSummaryLen)
	// The derived label is bounded here too. The reporter caps it, but
	// the daemon is the trust boundary: hive.ts is a file on disk that
	// a user can edit, and this value is rebroadcast to every client.
	ev.Target = capBytes(ev.Target, wire.MaxTargetLen)
	// Tool, CallID and every plan item's ID are bounded for the same
	// reason: without a cap, anything that can write to the events socket
	// could store a frame's worth (up to wire.MaxPayload) per field in
	// each of ActivityRingCap ring entries, and have every connected
	// client receive it again. Rune-safe, since these are rebroadcast as
	// JSON.
	ev.Tool = capBytes(ev.Tool, wire.MaxToolNameLen)
	ev.CallID = capBytes(ev.CallID, wire.MaxActivityIDLen)
	for i := range ev.Items {
		ev.Items[i].ID = capBytes(ev.Items[i].ID, wire.MaxActivityIDLen)
	}
	ev.AgentID = capBytes(ev.AgentID, wire.MaxActivityIDLen)
	ev.AgentType = capBytes(ev.AgentType, wire.MaxToolNameLen)
	ev.RunningAgents = capRunningAgents(ev.RunningAgents)
	if err := d.reg.ApplyAgentEvent(ev.SessionID, ev); err != nil {
		// Unknown session id: the agent's hook fired after the session
		// was already killed, or against a stale HIVE_SESSION_ID from a
		// copied env. Ordinary, not worth more than a quiet log line —
		// the hook itself never sees this, it already closed.
		log.Printf("hived: event mode: %s: %v", ev.SessionID, err)
	}
	return true
}

// capRunningAgents bounds a turn_end's running-subagent list: at most
// wire.MaxRunningAgents ids, each capped like any other activity id.
// nil stays nil — "not reported" must not become "none running".
func capRunningAgents(ids *[]string) *[]string {
	if ids == nil {
		return nil
	}
	src := *ids
	if len(src) > wire.MaxRunningAgents {
		src = src[:wire.MaxRunningAgents]
	}
	out := make([]string, len(src))
	for i, id := range src {
		out[i] = capBytes(id, wire.MaxActivityIDLen)
	}
	return &out
}

// capBytes truncates s to at most n bytes without splitting a UTF-8
// rune.
func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// serveControl handles a session-management connection.
func (d *Daemon) serveControl(ctx context.Context, conn net.Conn, hello wire.Hello, tag *pluginTag) {
	defer d.recoverConn("serveControl", conn)
	// A ModeSession connection comes from a program running inside a
	// session, over the events socket. It gets the idea verbs and
	// nothing else — see wire.ModeSession.
	//
	// Resolve the caller's project ONCE, here, from the session id it
	// named in HELLO. Every idea verb below is bound to it: allowlisting
	// the verbs without also scoping the data would leave a session
	// child able to read and write every project's ideas, which is the
	// same capability in a different shape. An id the registry does not
	// know (a stale HIVE_SESSION_ID from a copied environment) resolves
	// to "", and every idea verb is then refused.
	//
	// The id is only trusted once the HELLO's session_token proves it:
	// ownSessionID is the identity SEND_TO_SESSION's orchestrator grant,
	// WAIT_SESSION and SUBMIT_RESULT all act on.
	restricted := hello.Mode == wire.ModeSession
	if restricted && !d.verifySession(conn, hello) {
		return
	}
	ownProjectID := ""
	if restricted {
		ownProjectID = projectOfSession(d.reg.List(), hello.SessionID)
	}
	// Subscribe BEFORE the client can learn it is connected. A client
	// that reads WELCOME and immediately causes an event (the hook
	// integration test does exactly that; a GUI reload racing a hook
	// does it in the wild) would otherwise have that event broadcast to
	// nobody. The initial snapshot below is taken after subscribing, so
	// the remaining window produces a duplicate event rather than a
	// lost one, and every event kind here is idempotent.
	listener, unsub := d.reg.Subscribe()
	defer unsub()
	pListener, pUnsub := d.reg.SubscribeProjects()
	defer pUnsub()
	iListener, iUnsub := d.reg.SubscribeIdeas()
	defer iUnsub()
	aListener, aUnsub := d.reg.SubscribeActivity()
	defer aUnsub()
	acpListener, acpUnsub := d.reg.SubscribeACP()
	defer acpUnsub()
	pinsListener, pinsUnsub := d.reg.SubscribePins()
	defer pinsUnsub()
	cmdListener, cmdUnsub := d.commands.Subscribe()
	defer cmdUnsub()
	dictListener, dictUnsub := d.dictation.Subscribe()
	defer dictUnsub()
	// A nil channel blocks forever in the select below, which is what
	// "plugin support did not load" should look like to the fan-out.
	var plListener chan wire.PluginEvent
	if d.plugins != nil && !restricted {
		var plUnsub func()
		plListener, plUnsub = d.plugins.Subscribe()
		defer plUnsub()
	}

	// PLUGIN_MESSAGE queues (pluginmsg.go): a UI-capable client receives
	// every plugin's messages, a plugin its own UI's. Nil otherwise,
	// which blocks forever in the select below. Subscribed before
	// WELCOME like the rest, so a message sent the moment the client
	// learns it is connected is not lost.
	isUI := hello.Mode == wire.ModeControl && tag == nil && canAnswer(hello)
	var uiMsgs, plMsgs chan wire.PluginMessage
	pluginID := ""
	switch {
	case isUI:
		var unsub func()
		uiMsgs, unsub = d.pluginMsgs.subscribeUI()
		defer unsub()
	case tag != nil && hello.Mode == wire.ModeControl:
		var unsub func()
		plMsgs, unsub = d.pluginMsgs.subscribePlugin(tag.id)
		defer unsub()
		pluginID = tag.id
	}

	// Captured once, so a test shrinking the var cannot race this
	// connection's writers.
	connTimeout := writeTimeout()
	if err := writeBounded(conn, connTimeout, wire.FrameWelcome, wire.Welcome{
		Version:        wire.PROTOCOL_VERSION,
		BuildID:        buildinfo.BuildID(),
		Release:        buildinfo.Version(),
		DaemonContract: buildinfo.DaemonContract,
		BootID:         bootID(),
		Mode:           hello.Mode,
	}); err != nil {
		return
	}

	// Per-conn write mutex so the snapshot/event goroutines don't
	// interleave bytes with each other or with the response writes
	// from the request loop below. Every write is deadline-bounded and
	// a failed one closes the conn, so a client that stops reading
	// holds connMu for at most connTimeout, and every writer queued
	// behind it then fails fast instead of pinning a runOp (and, through
	// d.ops, Daemon.Close).
	var connMu sync.Mutex
	writeJSON := func(t wire.FrameType, v any) error {
		connMu.Lock()
		defer connMu.Unlock()
		return writeBounded(conn, connTimeout, t, v)
	}

	stop := make(chan struct{})
	go func() {
		// However the fan-out ends, the conn ends with it. The common
		// case is a subscription the registry dropped because this
		// client fell behind (its channel closes): leaving the conn up
		// would keep answering requests while delivering no events, a
		// client silently desynced forever. Hanging up sends it through
		// the reconnect path every client already has, which starts with
		// a fresh snapshot. On the normal path (stop) the conn is being
		// torn down anyway, and a second Close is harmless.
		defer d.recoverConn("serveControl fan-out", conn)
		defer conn.Close()
		// Initial snapshot — projects first so the client can resolve
		// session.project_id without a roundtrip. A restricted client
		// gets neither the project list nor anybody else's sessions:
		// `hive idea list` needs its OWN session's project id and
		// nothing more, so the snapshot is narrowed to that one entry.
		if restricted {
			_ = writeJSON(wire.FrameSessions, wire.SessionsResp{Sessions: ownSessionOnly(d.reg.List(), hello.SessionID)})
		} else {
			_ = writeJSON(wire.FrameProjects, wire.ProjectsResp{Projects: d.reg.ListProjects()})
			_ = writeJSON(wire.FrameSessions, wire.SessionsResp{Sessions: d.reg.List()})
			_ = writeJSON(wire.FrameDictation, d.reg.Dictation())
		}
		for {
			select {
			case ev, ok := <-listener:
				if !ok {
					return
				}
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameSessionEvent, ev); err != nil {
					return
				}
			case ev, ok := <-pListener:
				if !ok {
					return
				}
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameProjectEvent, ev); err != nil {
					return
				}
			case ev, ok := <-iListener:
				if !ok {
					return
				}
				// A restricted client sees only its own project's
				// ideas. Without this it could sit on the connection
				// and passively harvest every idea filed anywhere,
				// which is the read it is refused when it asks.
				if restricted && ev.Idea.ProjectID != ownProjectID {
					continue
				}
				if err := writeJSON(wire.FrameIdeaEvent, ev); err != nil {
					return
				}
			case act, ok := <-aListener:
				if !ok {
					return
				}
				// A ModeSession connection gets no activity at all —
				// not even its own. GET_ACTIVITY is refused for the
				// same reason (see sessionModeFrames): the only
				// in-session client today is `hive idea`, nothing
				// there consumes activity, and the derived labels are
				// the most sensitive thing this feature carries.
				// Opening this up later is one map entry; withdrawing
				// it after something depends on it is a breaking
				// change.
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameActivity, act); err != nil {
					return
				}
			case msg, ok := <-pinsListener:
				if !ok {
					return
				}
				// Not to a session connection: an agent may add pins to
				// its own session, and that is all it may do with them.
				if restricted {
					continue
				}
				if err := writeJSON(wire.FramePinsChanged, msg); err != nil {
					return
				}
			case msg, ok := <-acpListener:
				if !ok {
					return
				}
				// Not to a session connection, for the same reason as
				// activity: an agent reading other sessions' transcripts
				// is a decision of its own.
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameAcpTranscript, msg); err != nil {
					return
				}
			case cmd, ok := <-cmdListener:
				if !ok {
					return
				}
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameClientBroadcast, cmd); err != nil {
					return
				}
			case dict, ok := <-dictListener:
				if !ok {
					return
				}
				if restricted {
					continue
				}
				if err := writeJSON(wire.FrameDictation, dict); err != nil {
					return
				}
			case ev, ok := <-plListener:
				if !ok {
					return
				}
				if err := writeJSON(wire.FramePluginEvent, ev); err != nil {
					return
				}
			case m, ok := <-uiMsgs:
				if !ok {
					return
				}
				if err := writeJSON(wire.FramePluginMessage, m); err != nil {
					return
				}
			case m, ok := <-plMsgs:
				if !ok {
					return
				}
				if err := writeJSON(wire.FramePluginMessage, m); err != nil {
					return
				}
			case <-stop:
				return
			}
		}
	}()
	defer close(stop)

	sendError := func(code, msg string) {
		_ = writeJSON(wire.FrameError, wire.Error{Code: code, Message: msg})
	}
	// Only a client that can show UI may announce plugin UIs: a plugin
	// socket, hivebar and a session's own events socket are read and
	// ignored.
	var announceUI func([]string)
	if hello.Mode == wire.ModeControl && tag == nil && canAnswer(hello) {
		var done func()
		announceUI, done = d.reviewAnnouncer()
		defer done()
	}
	sendWorktrees, finishMutation := d.worktreeHelpers(writeJSON, sendError, sendError)
	ops := controlOps{
		bindWorktree:   d.worktreeHelpers,
		announceUI:     announceUI,
		restricted:     restricted,
		ownSessionID:   hello.SessionID,
		ownProjectID:   ownProjectID,
		principal:      principalOf(tag),
		uiCapable:      isUI,
		pluginID:       pluginID,
		acpListener:    acpListener,
		writeJSON:      writeJSON,
		sendError:      sendError,
		sendWorktrees:  sendWorktrees,
		finishMutation: finishMutation,
	}
	for {
		if restricted {
			// Refreshed per frame, so a client that keeps working is
			// never cut off and one that goes quiet is. Only restricted
			// connections are bounded: a GUI control connection is idle
			// by design between user actions.
			_ = conn.SetReadDeadline(time.Now().Add(time.Duration(sessionModeIdleDeadline.Load())))
		}
		ft, payload, err := wire.ReadFrame(conn)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("hived: control read: %v", err)
			}
			return
		}
		// Throttle before dispatch, never under connMu: a plugin over
		// budget is slowed on its own socket and blocks nobody else.
		// release is held across the dispatch so the broadcast it
		// makes is the one the pressure check admitted (plugins.go).
		release, err := tag.wait(plugin.FrameCost(ft))
		if err != nil {
			return
		}
		stop := d.handleControlFrame(ctx, ops, ft, payload)
		release()
		if stop {
			return
		}
	}
}

// sessionModeFrames is everything a ModeSession connection may ask
// for: capture an idea, read the ideas back, — for an ACP session's
// own submit server — submit its typed result, and pin a response to
// its own session (spec 566). See wire.ModeSession.
var sessionModeFrames = map[wire.FrameType]bool{
	wire.FrameAddIdea:      true,
	wire.FrameListIdeas:    true,
	wire.FrameSubmitResult: true,
	// For the caller's own session only; it cannot read, list or remove
	// pins, which are the user's to curate.
	wire.FrameAddPin: true,
	// Served only to a session the user granted (spec 389); the check
	// lives in the FrameSendToSession arm.
	wire.FrameSendToSession: true,
	// Read-only observation of the caller's own project (spec 390):
	// LIST_SESSIONS answers a narrowed list, WAIT_SESSION blocks until a
	// sibling reaches a state. Neither needs the grant.
	wire.FrameListSessions: true,
	wire.FrameWaitSession:  true,
}

// pluginRefusedFrames are the control verbs a plugin connection
// (non-empty principal) is refused, each with the reason sent back.
// They are the user's own decisions: what an agent may do, whether a
// plan runs, and which plugins run with what trust. SEND_TO_SESSION and
// the capture-HUD verbs are refused in their own arms; terminal input
// on a plugin's attach connection is refused in serveAttach.
// docs/plugins.md lists the full set; spec 555 is how a plugin could
// one day be granted one.
var pluginRefusedFrames = map[wire.FrameType]string{
	wire.FrameAnswerPermission:      "a permission request is answered by the user",
	wire.FrameResolvePlanReview:     "a plan review is decided by the user",
	wire.FrameInstallPlugin:         "installing a plugin skips the app's trust prompt",
	wire.FrameSetPluginEnabled:      "enabling a plugin skips the app's trust prompt",
	wire.FrameRemovePlugin:          "which plugins are installed is the user's choice",
	wire.FrameResolveWorktreeChoice: "a worktree-setup question is answered by the user",
	wire.FrameShutdown:              "stopping Hive ends every session",
	wire.FrameUnpin:                 "which pins to keep is the user's choice",
	wire.FrameUnpinAll:              "which pins to keep is the user's choice",
	wire.FrameTrustWorktree:         trustWhy,
}

// trustWhy is why a plugin may not grant folder trust: trust lets a
// folder's own agent config run, and only the user decides that.
const trustWhy = "trusting a folder's agent config is the user's choice"

// pluginRefusal is why principal (a plugin) may not send ft with this
// payload, or "" when it may. Beyond pluginRefusedFrames, three verbs
// depend on the payload: RESOLVE_PROMPT may only dismiss (a paste types
// into the session), SET_PLUGIN_CONFIG may only touch the caller's own
// plugin, and PROMPT_ACP may only reach a session that plugin spawned.
// A payload that does not decode is left to the arm, which reports it.
func (d *Daemon) pluginRefusal(principal string, ft wire.FrameType, payload []byte) string {
	if why, ok := pluginRefusedFrames[ft]; ok {
		return why
	}
	own, _ := wire.ParsePrincipal(principal)
	const hooksWhy = "running repo hooks outside the sandbox is the user's choice"
	const untrustedWhy = "running an untrusted folder's agent config is the user's choice"
	switch ft {
	case wire.FrameCreateProject:
		var req wire.CreateProjectReq
		if jsonUnmarshal(payload, &req) == nil && req.RunWorktreeHooks {
			return hooksWhy
		}
		if jsonUnmarshal(payload, &req) == nil && req.FolderTrusted {
			return trustWhy
		}
	case wire.FrameUpdateProject:
		var req wire.UpdateProjectReq
		if jsonUnmarshal(payload, &req) == nil && req.RunWorktreeHooks != nil && *req.RunWorktreeHooks {
			return hooksWhy
		}
		if jsonUnmarshal(payload, &req) == nil && req.FolderTrusted != nil && *req.FolderTrusted {
			return trustWhy
		}
	case wire.FrameCreateSession:
		var req wire.CreateSpec
		if jsonUnmarshal(payload, &req) == nil && req.AllowUntrustedConfig {
			return untrustedWhy
		}
	case wire.FrameSetSessionKind:
		var req wire.SetSessionKindReq
		if jsonUnmarshal(payload, &req) == nil && req.AllowUntrustedConfig {
			return untrustedWhy
		}
	case wire.FrameResolvePrompt:
		var req wire.ResolvePromptReq
		if jsonUnmarshal(payload, &req) == nil && req.Paste {
			return "pasting a prompt types into the session; a plugin may only dismiss it"
		}
	case wire.FrameSetPluginConfig:
		var req wire.SetPluginConfigReq
		if jsonUnmarshal(payload, &req) == nil && req.ID != own {
			return "a plugin may only change its own config"
		}
	case wire.FramePromptAcp:
		var req wire.PromptAcpReq
		if jsonUnmarshal(payload, &req) != nil {
			return ""
		}
		// SpawnedBy is stamped once at create and never rewritten.
		if e := d.reg.Get(req.SessionID); e == nil || !spawnedByPlugin(e.SpawnedBy, own) {
			return "a plugin may only prompt sessions it created"
		}
	}
	return ""
}

// spawnedByPlugin reports whether spawnedBy names plugin id, with or
// without a workflow run.
func spawnedByPlugin(spawnedBy, id string) bool {
	p, _ := wire.ParsePrincipal(spawnedBy)
	return id != "" && p == id
}

// projectOfSession resolves the project a session belongs to, or "" if
// the id names no live session.
func projectOfSession(all []wire.SessionInfo, id string) string {
	for _, s := range all {
		if s.ID == id {
			return s.ProjectID
		}
	}
	return ""
}

// ownSessionOnly narrows a session list to the one entry a restricted
// client is allowed to see — its own. An id that matches nothing (a
// stale HIVE_SESSION_ID from a copied environment) yields an empty
// snapshot, which the client reads as "not in a session".
func ownSessionOnly(all []wire.SessionInfo, id string) []wire.SessionInfo {
	for _, s := range all {
		if s.ID == id {
			// Id and project only. `hive idea list` needs the project
			// to scope its listing and nothing else, and the rest of
			// SessionInfo — worktree path and branch, window title,
			// last prompt — is not something to hand a subprocess
			// merely because it runs in the session.
			return []wire.SessionInfo{{ID: s.ID, ProjectID: s.ProjectID}}
		}
	}
	return nil
}

// ownProjectOnly narrows a session list to the caller's project, and
// each entry to the four fields `hived session list` shows. The rest of
// SessionInfo — worktree path and branch, window title, last prompt —
// stays withheld for the reason ownSessionOnly gives. An empty project
// (a stale HIVE_SESSION_ID) yields nothing rather than every unassigned
// session.
func ownProjectOnly(all []wire.SessionInfo, projectID string) []wire.SessionBrief {
	out := []wire.SessionBrief{}
	if projectID == "" {
		return out
	}
	for _, s := range all {
		if s.ProjectID == projectID {
			out = append(out, wire.SessionBrief{ID: s.ID, Name: s.Name, Agent: s.Agent, State: s.State})
		}
	}
	return out
}

// worktreeHelpers builds the two helpers every worktree frame ends in,
// over a connection's writeJSON and sendError. controlOps.bindWorktree
// rebuilds them over the per-frame copies withReqID makes, so their ERRORs
// echo the request's req_id like every other.
//
// secondaryError reports an error that is not the answer to the request:
// the failed inventory refresh after a mutation that succeeded. A
// req_id-bearing request gets exactly one terminal frame echoing its id
// (ACK on success, ERROR on failure), and the SDK settles on the first, so
// this one must not carry the id or it would reject a request that worked.
func (d *Daemon) worktreeHelpers(writeJSON func(wire.FrameType, any) error, sendError, secondaryError func(code, msg string)) (
	sendWorktrees func(projectID, failCode string),
	finishMutation func(projectID string, err error, failCode string),
) {
	// sendWorktrees answers with the project's current inventory. Every
	// worktree mutation ends here — including the ones that failed, and
	// the ones that half succeeded (the local branch went, the remote
	// push did not). A refusal alone would leave the browser rendering
	// rows the mutation already invalidated, so the error goes first
	// and the truth follows it.
	// An empty failCode means "stay quiet if the listing fails" — used
	// after a refusal, where the client already has one error and a
	// second would just be a second toast for the same action.
	list := func(projectID, failCode string, report func(code, msg string)) {
		listFn := d.reg.ListWorktrees
		if d.listWorktreesHook != nil {
			listFn = d.listWorktreesHook
		}
		resp, err := listFn(projectID)
		if err != nil {
			if failCode != "" {
				report(failCode, err.Error())
			}
			return
		}
		_ = writeJSON(wire.FrameWorktrees, resp)
	}
	sendWorktrees = func(projectID, failCode string) { list(projectID, failCode, sendError) }
	// sendWorktreeError maps the registry's refusal sentinels onto
	// wire codes the GUI knows how to confirm against, the same way
	// KILL_SESSION maps ErrWorktreeDirty. Anything unrecognised falls
	// through to the generic code.
	sendWorktreeError := func(err error, genericCode string) {
		switch {
		case errors.Is(err, registry.ErrWorktreeInUse):
			sendError(wire.ErrCodeWorktreeInUse, err.Error())
		case errors.Is(err, registry.ErrWorktreeDirty):
			sendError(wire.ErrCodeWorktreeDirty, err.Error())
		case errors.Is(err, registry.ErrWorktreeUnpushed):
			sendError(wire.ErrCodeWorktreeUnpushed, err.Error())
		case errors.Is(err, registry.ErrBranchUnmerged):
			sendError(wire.ErrCodeBranchUnmerged, err.Error())
		case errors.Is(err, registry.ErrBranchHasWorktree):
			sendError(wire.ErrCodeWorktreeInUse, err.Error())
		default:
			sendError(genericCode, err.Error())
		}
	}
	// finishMutation is how every worktree mutation ends: the refusal,
	// if any, and then the inventory it left behind. The two go
	// together because a mutation can half succeed — the local branch
	// deleted, the remote push refused — and an error alone would leave
	// the browser rendering a row that is already gone.
	finishMutation = func(projectID string, err error, failCode string) {
		if err != nil {
			sendWorktreeError(err, failCode)
			sendWorktrees(projectID, "")
			return
		}
		list(projectID, "list_worktrees_failed", secondaryError)
	}
	return sendWorktrees, finishMutation
}

// controlOps bundles the per-connection reply helpers serveControl
// builds over the socket's write mutex. Passing them as one value is
// what lets the frame handlers live outside serveControl, which was
// 274 lines of closure soup with a 14-case switch buried at the
// bottom — untestable without a live socket, and the file's longest
// function by a factor of two.
type controlOps struct {
	// restricted marks a ModeSession connection: handleControlFrame
	// refuses every verb outside sessionModeFrames on one, and binds
	// the ones it does serve to ownSessionID / ownProjectID.
	restricted bool
	// ownSessionID / ownProjectID are the caller's session and the
	// project it belongs to, resolved once at handshake. Meaningful
	// only when restricted. An empty ownProjectID means the session id
	// resolved to nothing, and every idea verb is refused.
	ownSessionID string
	ownProjectID string
	// principal is who this connection acts as, for provenance:
	// "plugin:<id>" on a plugin's socket, "" (the user) otherwise. The
	// daemon derives it; nothing a client sends can set it.
	principal string
	// reqID is the req_id of the frame being handled (0 = none); set on
	// the per-frame copy withReqID returns.
	reqID int
	// acpListener is this connection's ACP_TRANSCRIPT fan-out, which
	// GET_ACP_TRANSCRIPT answers through.
	acpListener registry.AcpListener
	// pluginID is the plugin this control connection belongs to ("" for
	// everyone else); uiCapable marks a user control client that shows
	// UI (the GUI, the ws-bridge). Together they decide who a
	// PLUGIN_MESSAGE comes from and where it goes.
	pluginID       string
	uiCapable      bool
	writeJSON      func(wire.FrameType, any) error
	sendError      func(code, msg string)
	sendWorktrees  func(projectID, failCode string)
	finishMutation func(projectID string, err error, failCode string)
	// bindWorktree rebuilds sendWorktrees and finishMutation over another
	// writeJSON / sendError pair (see withReqID). Nil in tests that stub
	// the two directly.
	bindWorktree func(writeJSON func(wire.FrameType, any) error, sendError, secondaryError func(code, msg string)) (
		func(projectID, failCode string), func(projectID string, err error, failCode string))
	// announceUI records this client's SET_CLIENT_UI. Nil for clients
	// that show no UI, whose announcements are dropped.
	announceUI func(pluginIDs []string)
}

// decodeReq parses one request payload, answering `bad_payload` on the
// connection and reporting false when it cannot. Twelve of the
// fourteen control frames opened with this exact four-line prologue.
func decodeReq[T any](payload []byte, sendError func(code, msg string)) (T, bool) {
	var v T
	if err := jsonUnmarshal(payload, &v); err != nil {
		sendError("bad_payload", err.Error())
		return v, false
	}
	return v, true
}

// closeGuardError maps the registry's refuse-then-force sentinels onto
// the ControlError the client confirms against, and reports false for
// anything else.
//
// One helper, not a branch per code: worktree_dirty and
// project_has_ideas are the same shape — the daemon refuses work that
// would silently lose something, the client confirms, and it retries
// with a force flag — and the second hand-rolled copy is how the third
// one gets written differently. The id fields are what let a single
// client-side branch serve both scopes.
func closeGuardError(err error, sessionID, projectID string) (wire.Error, bool) {
	switch {
	case errors.Is(err, registry.ErrWorktreeDirty):
		return wire.Error{
			Code:      wire.ErrCodeWorktreeDirty,
			Message:   "worktree has uncommitted changes",
			SessionID: sessionID,
		}, true
	case errors.Is(err, registry.ErrProjectHasIdeas):
		return wire.Error{
			Code:      wire.ErrCodeProjectHasIdeas,
			Message:   err.Error(),
			ProjectID: projectID,
		}, true
	}
	return wire.Error{}, false
}

// ideaErrorCode names the refusals a client can act on (shorten the
// text, pick a real project) and falls back to the caller's generic
// code for everything else.
func ideaErrorCode(err error, generic string) string {
	switch {
	case errors.Is(err, registry.ErrIdeaTooLong):
		return wire.ErrCodeIdeaTooLong
	case errors.Is(err, registry.ErrIdeaNotFound):
		return "no_such_idea"
	case errors.Is(err, registry.ErrProjectNotFound):
		return "no_such_project"
	}
	return generic
}

// handleControlFrame dispatches one control frame. It reports true
// when the connection is finished (the client asked the daemon to shut
// down), false to keep reading.
// resolvePromptErrorCode picks the wire code for a RESOLVE_PROMPT
// failure. Extracted so the choice is testable without a session whose
// process has died — reaching that state over the wire needs registry
// internals this package cannot touch, and the choice is the part that
// matters: the client tells "the note is safe, try again" from "the
// note is gone" by this code alone.
func resolvePromptErrorCode(err error) string {
	if errors.Is(err, registry.ErrNoLiveSession) {
		return wire.ErrCodeNoLiveSession
	}
	return "resolve_prompt_failed"
}

func (d *Daemon) handleControlFrame(ctx context.Context, ops controlOps, ft wire.FrameType, payload []byte) bool {
	// A request that carries a req_id has every ERROR it raises echo it
	// and may be answered with an ACK; see withReqID.
	ops = ops.withReqID(peekReqID(payload))
	if h := d.frameHook.Load(); h != nil {
		(*h)(ft)
	}
	// One gate for the whole verb set rather than a check per case: a
	// verb added later is refused for a restricted client by default,
	// which is the direction a mistake here should fail in.
	if ops.restricted && !sessionModeFrames[ft] {
		ops.sendError(wire.ErrCodeModeNotAllowed,
			fmt.Sprintf("%s is not served on a session connection; want ADD_IDEA, LIST_IDEAS, SUBMIT_RESULT, ADD_PIN, SEND_TO_SESSION, LIST_SESSIONS or WAIT_SESSION", ft))
		return false
	}
	// The same shape for plugins: a fixed set of verbs a plugin socket
	// is refused, checked before any arm runs (so before the async ones
	// start) and before handlePluginFrame's plugins_unavailable.
	if ops.principal != "" {
		if why := d.pluginRefusal(ops.principal, ft, payload); why != "" {
			ops.sendError(wire.ErrCodeModeNotAllowed, ft.String()+" is not available to plugins: "+why)
			return false
		}
	}
	switch ft {
	case wire.FrameShutdown:
		// Return afterwards: the listener is about to close and
		// this conn is going away with it. Nothing is written
		// back — the client's proof of shutdown is the socket
		// going quiet, not an ack it would have to trust.
		d.Shutdown()
		return true
	case wire.FrameListSessions:
		if ops.restricted {
			_ = ops.writeJSON(wire.FrameSessions, wire.SessionBriefsResp{Sessions: ownProjectOnly(d.reg.List(), ops.ownProjectID)})
			return false
		}
		_ = ops.writeJSON(wire.FrameSessions, wire.SessionsResp{Sessions: d.reg.List()})
	case wire.FrameWaitSession:
		// Not served on the control socket: a control client already
		// has the event stream and can watch state itself.
		if !ops.restricted {
			ops.sendError(wire.ErrCodeModeNotAllowed, "WAIT_SESSION is served to a session connection only")
			return false
		}
		req, ok := decodeReq[wire.WaitSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.waitSession(ctx, ops, req)
	case wire.FrameCreateSession:
		spec, ok := decodeReq[wire.CreateSpec](payload, ops.sendError)
		if !ok {
			return false
		}
		label, code, msg := composePrincipal(ops.principal, spec.WorkflowRunID)
		if code != "" {
			ops.sendError(code, msg)
			return false
		}
		spec.SpawnedBy = label
		// The grant is the user's alone (spec 389): a session a plugin
		// starts must not be able to arrive already empowered.
		if ops.principal != "" {
			spec.Orchestrator = false
		}
		d.runOp(func() {
			e, plan, err := d.reg.BeginCreate(spec)
			if err != nil {
				ops.sendError(createErrCode(err), err.Error())
				return
			}
			// The entry exists and `added` is out: tell the requester its
			// id now, before the worktree and adapter start.
			ops.ack(wire.AckMsg{SessionID: e.ID})
			err = d.reg.FinishCreate(ctx, e, spec, plan)
			// session_id on a late failure is for a requester that asked
			// for an ACK and so knows the session; the GUI's own creates
			// get the error exactly as before.
			sid := ""
			if ops.reqID != 0 {
				sid = e.ID
			}
			switch {
			case err == nil:
			case errors.Is(err, registry.ErrNotFound):
				// The user killed the session while it was still being
				// created — an ordinary outcome, nothing to flash at
				// them. A requester waiting on an ACK hears about it.
				if ops.reqID != 0 {
					_ = ops.writeJSON(wire.FrameError, wire.Error{
						Code: "no_such_session", Message: "the session was closed while it was being created", SessionID: sid})
				}
			default:
				_ = ops.writeJSON(wire.FrameError, wire.Error{Code: createErrCode(err), Message: err.Error(), SessionID: sid})
			}
		})
	case wire.FrameKillSession:
		req, ok := decodeReq[wire.KillSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			kill := d.reg.Kill
			if req.RemoveWorktree {
				kill = d.reg.KillAndRemoveWorktree
			}
			if err := kill(req.SessionID, req.Force); err != nil {
				if ce, ok := closeGuardError(err, req.SessionID, ""); ok {
					_ = ops.writeJSON(wire.FrameError, ce)
				} else {
					ops.sendError("kill_failed", err.Error())
				}
				return
			}
			ops.ack(wire.AckMsg{SessionID: req.SessionID})
		})
	case wire.FrameListClosed:
		_ = ops.writeJSON(wire.FrameClosed, wire.ClosedResp{Closed: d.reg.ListClosed()})
	case wire.FrameListArchived:
		_ = ops.writeJSON(wire.FrameArchived, wire.ArchivedResp{Archived: d.reg.ListArchived()})
	case wire.FrameArchiveSession:
		req, ok := decodeReq[wire.ArchiveSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		switch req.ExpectedKind {
		case "", wire.KindACP, wire.KindPTY:
		default:
			ops.sendError("bad_request", "expected_kind must be acp or pty")
			return false
		}
		d.runOp(func() {
			if err := d.reg.Archive(req.SessionID, registry.ArchiveGuard{Kind: req.ExpectedKind, Gen: req.ExpectedKindGen}); err != nil {
				switch {
				case errors.Is(err, registry.ErrNotFound):
					ops.sendError("no_such_session", "that session no longer exists")
				case errors.Is(err, registry.ErrArchiveBusy):
					ops.sendError("archive_busy", err.Error())
				case errors.Is(err, registry.ErrKindMismatch):
					ops.sendError("kind_mismatch", err.Error())
				default:
					ops.sendError("archive_failed", err.Error())
				}
				return
			}
			// The removal reaches every client as a SESSION_EVENT; this
			// refreshes the requester's archived list.
			_ = ops.writeJSON(wire.FrameArchived, wire.ArchivedResp{Archived: d.reg.ListArchived()})
			ops.ack(wire.AckMsg{SessionID: req.SessionID})
		})
	case wire.FrameUnarchiveSession:
		req, ok := decodeReq[wire.UnarchiveSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Unlike RESTORE_SESSION there is no "latest" shorthand: an empty
		// id is a malformed request, not "the last archived session".
		if req.SessionID == "" {
			ops.sendError("bad_payload", "session_id is required")
			return false
		}
		d.runOp(func() {
			_, res, err := d.reg.Unarchive(req.SessionID, d.cfg.BootstrapSession)
			if err != nil {
				switch {
				case errors.Is(err, registry.ErrNotFound):
					ops.sendError("no_such_archived_session", "that session is no longer archived")
				case errors.Is(err, registry.ErrExists):
					ops.sendError("session_already_open", "that session is already open")
				case errors.Is(err, registry.ErrClosing):
					ops.sendError("session_closing", "that session is still closing; try again in a moment")
				default:
					ops.sendError("unarchive_failed", err.Error())
				}
				_ = ops.writeJSON(wire.FrameArchived, wire.ArchivedResp{Archived: d.reg.ListArchived()})
				return
			}
			_ = ops.writeJSON(wire.FrameSessionRestored, wire.RestoredResp{
				SessionID:         req.SessionID,
				ProjectReassigned: res.ProjectReassigned,
				WorktreeRecreated: res.WorktreeRecreated,
				WorktreeLost:      res.WorktreeLost,
				ConversationLost:  res.ConversationLost,
				AgentFellBack:     res.AgentFellBack,
			})
			_ = ops.writeJSON(wire.FrameArchived, wire.ArchivedResp{Archived: d.reg.ListArchived()})
		})
	case wire.FrameDeleteArchived:
		req, ok := decodeReq[wire.DeleteArchivedReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			_, err := d.reg.DeleteArchived(req.SessionID, req.RemoveWorktree, req.Force)
			if err != nil {
				switch {
				case errors.Is(err, registry.ErrNotFound):
					ops.sendError("no_such_archived_session", "that session is no longer archived")
				case errors.Is(err, registry.ErrWorktreeDirty):
					// Its own code, not worktree_dirty: that one belongs
					// to the close flow, whose handler would answer by
					// asking to close a session that is not open.
					_ = ops.writeJSON(wire.FrameError, wire.Error{
						Code:      "archived_worktree_dirty",
						Message:   "worktree has uncommitted changes",
						SessionID: req.SessionID,
					})
				default:
					ops.sendError("delete_archived_failed", err.Error())
				}
			}
			_ = ops.writeJSON(wire.FrameArchived, wire.ArchivedResp{Archived: d.reg.ListArchived()})
		})
	case wire.FrameGetActivity:
		// Not in sessionModeFrames, so a ModeSession connection never
		// reaches this arm — the restricted check at the top of
		// handleControlFrame refuses it with ErrCodeModeNotAllowed.
		req, ok := decodeReq[wire.GetActivityReq](payload, ops.sendError)
		if !ok {
			return false
		}
		msg, err := d.reg.ActivitySnapshot(req.SessionID)
		if err != nil {
			ops.sendError("no_such_session", "that session is not open")
			return false
		}
		_ = ops.writeJSON(wire.FrameActivity, msg)
	case wire.FrameGetAcpTranscript:
		req, ok := decodeReq[wire.GetAcpTranscriptReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Queued on this connection's own fan-out listener, not written
		// here, so the snapshot is ordered with the deltas around it
		// (see Registry.SendAcpTranscript).
		if err := d.reg.SendAcpTranscript(req.SessionID, ops.acpListener); err != nil {
			sendACPError(ops, err, req.SessionID)
			return false
		}
	case wire.FramePromptAcp:
		req, ok := decodeReq[wire.PromptAcpReq](payload, ops.sendError)
		if !ok {
			return false
		}
		origin, code, msg := composePrincipal(ops.principal, req.WorkflowRunID)
		if code != "" {
			ops.sendError(code, msg)
			return false
		}
		if origin == "" {
			origin = wire.OriginUser
		}
		// Returns once the turn has started; the turn itself reports
		// through ACP_TRANSCRIPT and the session's state.
		promptID, epoch, err := d.reg.PromptACPTurn(req.SessionID, req.Text, origin)
		if err != nil {
			sendACPError(ops, err, req.SessionID)
			return false
		}
		ops.ack(wire.AckMsg{SessionID: req.SessionID, PromptID: promptID, Epoch: epoch})
	case wire.FrameCancelAcp:
		// Unrestricted like PROMPT_ACP, and absent from sessionModeFrames
		// so a session's own connection cannot stop its siblings.
		req, ok := decodeReq[wire.CancelAcpReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop: CancelACP waits for the prompt to be sent and
		// for the adapter's stdin, so a stalled adapter must not freeze
		// this connection's other requests. Deliberately not d.runOp: Close
		// waits for ops before it closes the registry, and closing the
		// registry (killing the adapter) is the only thing that unblocks a
		// wedged stdin write, so a tracked cancel would block shutdown.
		// CancelACP returns once the registry closes; the reply then goes
		// to a connection Close has already shut, which is harmless.
		if d.pendingCancels.Add(1) > maxPendingCancels {
			d.pendingCancels.Add(-1)
			ops.sendError(wire.ErrCodeACPBusy, "too many cancels are waiting on their prompts; retry shortly")
			return false
		}
		go func() {
			defer d.pendingCancels.Add(-1)
			wasBusy, err := d.reg.CancelACP(req.SessionID, req.PromptID, req.Epoch)
			if err != nil {
				sendACPError(ops, err, req.SessionID)
				return
			}
			ops.ack(wire.AckMsg{SessionID: req.SessionID, WasBusy: wasBusy})
		}()
	case wire.FramePluginMessage:
		d.relayPluginMessage(ops, payload)
	case wire.FramePrepareWorktree:
		d.prepareWorktree(ctx, ops, payload)
	case wire.FrameCommitWorktree:
		d.commitWorktree(ctx, ops, payload)
	case wire.FrameListAcpAgents:
		// Off the read loop: availability probes the login shell's PATH.
		d.runOp(func() {
			_ = ops.writeJSON(wire.FrameAcpAgents, wire.AcpAgentsMsg{ReqID: ops.reqID, Agents: acpAgents()})
		})
	case wire.FrameAnswerPermission:
		req, ok := decodeReq[wire.AnswerPermissionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := d.reg.AnswerPermission(req.SessionID, req.RequestID, req.OptionID); err != nil {
			sendACPError(ops, err, req.SessionID)
			return false
		}
		ops.ack(wire.AckMsg{SessionID: req.SessionID})
	case wire.FrameSubmitResult:
		// Only from a session connection, and only for the session its
		// HELLO named: the payload names no session, so a submit server
		// can reach no other. The nonce then proves it is that session's
		// own server (Registry.SubmitResult).
		if !ops.restricted {
			ops.sendError(wire.ErrCodeModeNotAllowed, "SUBMIT_RESULT is sent on a session connection by a session's own submit server")
			return false
		}
		req, ok := decodeReq[wire.SubmitResultReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := d.reg.SubmitResult(ops.ownSessionID, req.Nonce, req.Result); err != nil {
			if errors.Is(err, registry.ErrSubmitRejected) {
				ops.sendError(wire.ErrCodeSubmitRejected, err.Error())
			} else {
				sendACPError(ops, err, ops.ownSessionID)
			}
			return false
		}
		_ = ops.writeJSON(wire.FrameSubmitResultOK, struct{}{})
	case wire.FrameAddPin:
		// Like SUBMIT_RESULT: only on a session connection, and only for
		// the session its HELLO named — the payload names no session.
		if !ops.restricted {
			ops.sendError(wire.ErrCodeModeNotAllowed, "ADD_PIN is sent on a session connection by the session's own agent")
			return false
		}
		req, ok := decodeReq[wire.AddPinReq](payload, ops.sendError)
		if !ok {
			return false
		}
		pin, err := d.reg.AddPin(ops.ownSessionID, req.Title, req.Body)
		if err != nil {
			sendPinError(ops, err)
			return false
		}
		_ = ops.writeJSON(wire.FrameAddPinOK, wire.AddPinOK{ID: pin.ID})
	case wire.FrameGetPins:
		req, ok := decodeReq[wire.GetPinsReq](payload, ops.sendError)
		if !ok {
			return false
		}
		pins, err := d.reg.Pins(req.SessionID)
		if err != nil {
			sendPinError(ops, err)
			return false
		}
		for _, page := range pinPages(req.SessionID, pins) {
			if err := ops.writeJSON(wire.FramePins, page); err != nil {
				return false
			}
		}
	case wire.FrameGetPinBody:
		req, ok := decodeReq[wire.GetPinBodyReq](payload, ops.sendError)
		if !ok {
			return false
		}
		body, err := d.reg.PinBody(req.SessionID, req.ID)
		if err != nil {
			sendPinError(ops, err)
			return false
		}
		_ = ops.writeJSON(wire.FramePinBody, wire.PinBodyMsg{SessionID: req.SessionID, ID: req.ID, Body: body})
	case wire.FrameUnpin:
		req, ok := decodeReq[wire.UnpinReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := d.reg.Unpin(req.SessionID, req.ID); err != nil {
			sendPinError(ops, err)
			return false
		}
	case wire.FrameUnpinAll:
		req, ok := decodeReq[wire.UnpinAllReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := d.reg.UnpinAll(req.SessionID); err != nil {
			sendPinError(ops, err)
			return false
		}
	case wire.FrameSetSessionKind:
		req, ok := decodeReq[wire.SetSessionKindReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop: it restarts the session, and a hand-back
		// waits for the adapter's session/load.
		d.runOp(func() {
			if err := d.reg.SetKind(req.SessionID, req.Kind, req.AllowUntrustedConfig); err != nil {
				sendACPError(ops, err, req.SessionID)
			}
		})
	case wire.FrameSearchTranscript:
		// Not in sessionModeFrames, like GET_ACTIVITY: an agent running
		// inside a session reading its own transcript is a separate
		// decision with its own privacy question.
		req, ok := decodeReq[wire.SearchTranscriptReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop, like every slow op: a first search reads and
		// projects up to MaxFileBytes from disk, which would otherwise
		// hold up every other frame on this connection. Replies can now
		// arrive out of order; each carries the request's id and query,
		// which the client uses to discard stale ones.
		d.runOp(func() {
			_ = ops.writeJSON(wire.FrameTranscriptMatches, d.searchTranscript(req))
		})
	case wire.FrameGetTranscriptLines:
		req, ok := decodeReq[wire.GetTranscriptLinesReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			_ = ops.writeJSON(wire.FrameTranscriptLines, d.transcriptLines(req))
		})
	case wire.FrameRestoreSession:
		req, ok := decodeReq[wire.RestoreSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop like every other lifecycle op: a restore
		// can recreate a worktree, which shells out to git and takes
		// seconds on a large repo.
		d.runOp(func() {
			id := req.SessionID
			if id == "" {
				// "Reopen the last one." Resolved daemon-side so the
				// client cannot race a prune between LIST_CLOSED and
				// the restore it based on that list.
				closed := d.reg.ListClosed()
				if len(closed) == 0 {
					ops.sendError("no_closed_sessions", "no recently closed session to reopen")
					return
				}
				id = closed[0].SessionID
			}
			_, res, err := d.reg.Restore(id, d.cfg.BootstrapSession)
			if err != nil {
				switch {
				case errors.Is(err, registry.ErrNotFound):
					ops.sendError("no_such_closed_session", "that session is no longer restorable")
				case errors.Is(err, registry.ErrExists):
					ops.sendError("session_already_open", "that session is already open")
				case errors.Is(err, registry.ErrClosing):
					ops.sendError("session_closing", "that session is still closing; try again in a moment")
				default:
					ops.sendError("restore_failed", err.Error())
				}
				// The reopen list is stale either way — a pruned or
				// already-restored tombstone is exactly why this
				// failed, so send it before the client acts again.
				_ = ops.writeJSON(wire.FrameClosed, wire.ClosedResp{Closed: d.reg.ListClosed()})
				return
			}
			// The entry's own "added" event has already gone out to
			// every listener via the registry broadcast. This reports
			// only what the restore could not bring back.
			_ = ops.writeJSON(wire.FrameSessionRestored, wire.RestoredResp{
				SessionID:         id,
				ProjectReassigned: res.ProjectReassigned,
				WorktreeRecreated: res.WorktreeRecreated,
				WorktreeLost:      res.WorktreeLost,
				ConversationLost:  res.ConversationLost,
				AgentFellBack:     res.AgentFellBack,
				PatchPath:         res.PatchPath,
				PatchSkipped:      res.PatchSkipped,
			})
			_ = ops.writeJSON(wire.FrameClosed, wire.ClosedResp{Closed: d.reg.ListClosed()})
		})
	case wire.FrameRestartSession:
		req, ok := decodeReq[wire.RestartSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			if err := d.reg.Restart(req.SessionID); err != nil {
				ops.sendError("restart_failed", err.Error())
				return
			}
			ops.ack(wire.AckMsg{SessionID: req.SessionID})
		})
	case wire.FrameSendToSession:
		req, ok := decodeReq[wire.SendToSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Typing into another session's terminal is the confused-deputy
		// case (docs/design-docs/agent-orchestration.md): a plugin does
		// not get it until it can be granted explicitly.
		if ops.principal != "" {
			ops.sendError(wire.ErrCodeModeNotAllowed, "SEND_TO_SESSION is not available to plugins")
			return false
		}
		// Off the read loop: the PTY write can block on a full pipe and
		// must not stall this client's other requests.
		d.runOp(func() {
			caller, from, to := "control", wire.OriginUser, req.SessionID
			var delivery string
			var err error
			if ops.restricted {
				// A session connection: the registry checks the grant and
				// the sender's project on this very frame, resolves the
				// target inside that project, and stamps the provenance.
				// Nothing the client sent can name the sender or widen the
				// scope.
				caller, from = "session", ops.ownSessionID
				to, delivery, err = d.reg.SendFromSession(ops.ownSessionID, req.SessionID, req.Text)
				if to == "" {
					to = req.SessionID
				}
			} else {
				delivery, err = d.reg.SendToSession(req.SessionID, req.Text, req.Queue, wire.OriginUser)
			}
			outcome := delivery
			if err != nil {
				outcome = sendErrCode(err)
			}
			// One greppable line per send: the evidence that gates the
			// orchestration phases (agent-orchestration.md).
			log.Printf("daemon: send_to_session caller=%s from=%s to=%q delivery=%s",
				caller, from, to, outcome)
			if err != nil {
				_ = ops.writeJSON(wire.FrameError, wire.Error{
					Code: sendErrCode(err), Message: sendErrMessage(err), SessionID: req.SessionID})
				return
			}
			_ = ops.writeJSON(wire.FrameSent, wire.SentResp{SessionID: to, Delivery: delivery})
		})
	case wire.FrameUpdateSession:
		req, ok := decodeReq[wire.UpdateSessionReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if req.Orchestrator != nil && ops.principal != "" {
			ops.sendError(wire.ErrCodeModeNotAllowed, "granting orchestration is not available to plugins")
			return false
		}
		// The attention flag is handled apart from the rest of the
		// update. Everything else in this request is persisted state
		// and broadcast as "updated"; attention is neither — it is
		// in-memory only and has its own event kind, so that clients
		// re-rendering on "updated" are not made to do so every time
		// someone focuses a session.
		if req.NeedsAttention != nil {
			if err := d.reg.SetAttention(req.SessionID, *req.NeedsAttention); err != nil {
				ops.sendError("update_failed", err.Error())
				return false
			}
		}
		if !updatesPersistedFields(req) {
			return false
		}
		if _, err := d.reg.Update(req); err != nil {
			ops.sendError("update_failed", err.Error())
		}
	case wire.FrameListProjects:
		_ = ops.writeJSON(wire.FrameProjects, wire.ProjectsResp{Projects: d.reg.ListProjects()})
	case wire.FrameCreateProject:
		req, ok := decodeReq[wire.CreateProjectReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if _, err := d.reg.CreateProject(req); err != nil {
			ops.sendError(projectErrCode(err, "create_project_failed"), err.Error())
		}
	case wire.FrameKillProject:
		req, ok := decodeReq[wire.KillProjectReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			if err := d.reg.KillProject(req.ProjectID, req.KillSessions, req.DeleteIdeas); err != nil {
				if ce, ok := closeGuardError(err, "", req.ProjectID); ok {
					_ = ops.writeJSON(wire.FrameError, ce)
				} else {
					ops.sendError("kill_project_failed", err.Error())
				}
			}
		})
	case wire.FrameUpdateProject:
		req, ok := decodeReq[wire.UpdateProjectReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if _, err := d.reg.UpdateProject(req); err != nil {
			ops.sendError(projectErrCode(err, "update_project_failed"), err.Error())
		}
	case wire.FrameTrustWorktree:
		req, ok := decodeReq[wire.TrustWorktreeReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop: a grant runs git. No reply;
		// TrustWorktree broadcasts PROJECT_EVENT.
		d.runOp(func() {
			if err := d.reg.TrustWorktree(req); err != nil {
				ops.sendError("trust_worktree_failed", err.Error())
			}
		})
	case wire.FrameSetWorktreeLabel:
		req, ok := decodeReq[wire.SetWorktreeLabelReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Inline, not via runOp: a label is one temp+rename with no git
		// and no subprocess behind it — same reasoning as AddIdea below.
		// No reply either; SetWorktreeLabel broadcasts PROJECT_EVENT,
		// which is what repaints every open sidebar rather than only the
		// connection that asked.
		if err := d.reg.SetWorktreeLabel(req.ProjectID, req.Path, req.Label); err != nil {
			code := "set_worktree_label_failed"
			if errors.Is(err, registry.ErrWorktreeLabelTooLong) {
				// Named, not generic: "shorten it" is something the
				// client can actually act on.
				code = wire.ErrCodeWorktreeLabelTooLong
			}
			ops.sendError(code, err.Error())
		}
	case wire.FrameListWorktrees:
		req, ok := decodeReq[wire.ListWorktreesReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Off the read loop: the inventory shells out to git once
		// per worktree, which on a big repo is slow enough to
		// stall every other control request.
		d.runOp(func() { ops.sendWorktrees(req.ProjectID, "list_worktrees_failed") })
	case wire.FrameRemoveWorktree:
		req, ok := decodeReq[wire.RemoveWorktreeReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			// The unpushed exemption is a plugin's alone (B-25): the
			// user has no workflow run, so their run id is ignored.
			run := ""
			if ops.principal != "" {
				run = req.WorkflowRunID
			}
			err := d.reg.RemoveWorktreeForRun(req.ProjectID, req.Path,
				req.Force, req.DeleteBranch, req.DeleteRemote, run)
			ops.finishMutation(req.ProjectID, err, "remove_worktree_failed")
			if err == nil {
				ops.ack(wire.AckMsg{})
			}
		})
	case wire.FrameCreateWorktree:
		req, ok := decodeReq[wire.CreateWorktreeReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			_, err := d.reg.CreateWorktreeForBranch(ctx, req.ProjectID, req.Branch)
			ops.finishMutation(req.ProjectID, err, "create_worktree_failed")
		})
	case wire.FrameDeleteBranch:
		req, ok := decodeReq[wire.DeleteBranchReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			err := d.reg.DeleteBranch(req.ProjectID, req.Branch,
				req.Force, req.DeleteRemote)
			ops.finishMutation(req.ProjectID, err, "delete_branch_failed")
		})
	case wire.FrameRenameWorktree:
		req, ok := decodeReq[wire.RenameWorktreeReq](payload, ops.sendError)
		if !ok {
			return false
		}
		d.runOp(func() {
			err := d.reg.RenameWorktree(req.ProjectID, req.Path, req.NewBranch)
			ops.finishMutation(req.ProjectID, err, "rename_worktree_failed")
		})
	case wire.FrameListIdeas:
		req, ok := decodeReq[wire.ListIdeasReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if ops.restricted {
			// An empty ProjectID means "every project" to the registry,
			// which is what `hive idea list --all` sends — refused from
			// inside a session rather than silently narrowed, so the
			// user sees why the answer is not the one they asked for.
			if ops.ownProjectID == "" || req.ProjectID != ops.ownProjectID {
				ops.sendError(wire.ErrCodeModeNotAllowed,
					"a session connection can only list its own project's ideas")
				return false
			}
		}
		_ = ops.writeJSON(wire.FrameIdeas, wire.IdeasResp{Ideas: d.reg.ListIdeas(req.ProjectID)})
	case wire.FrameAddIdea:
		req, ok := decodeReq[wire.AddIdeaReq](payload, ops.sendError)
		if !ok {
			return false
		}
		spec := registry.IdeaSpec{
			ProjectID: req.ProjectID,
			SessionID: req.SessionID,
			Kind:      req.Kind,
			Text:      req.Text,
		}
		if ops.restricted {
			if ops.ownProjectID == "" {
				ops.sendError(wire.ErrCodeModeNotAllowed,
					"a session connection can only file ideas against its own session")
				return false
			}
			// Taken from the handshake, not from the payload: the
			// client is inside the session it is filing for, and a
			// forged session id would both file into another project
			// and misattribute the idea's source.
			spec.SessionID = ops.ownSessionID
			spec.ProjectID = ops.ownProjectID
		}
		// Inline, not via runOp: an idea write is one temp+rename with
		// no git and no subprocess behind it.
		if _, err := d.reg.AddIdea(spec); err != nil {
			ops.sendError(ideaErrorCode(err, "add_idea_failed"), err.Error())
		}
	case wire.FrameUpdateIdea:
		req, ok := decodeReq[wire.UpdateIdeaReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if _, err := d.reg.UpdateIdea(req); err != nil {
			ops.sendError(ideaErrorCode(err, "update_idea_failed"), err.Error())
		}
	case wire.FrameRemoveIdea:
		req, ok := decodeReq[wire.RemoveIdeaReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := d.reg.RemoveIdea(req.ID); err != nil {
			ops.sendError(ideaErrorCode(err, "remove_idea_failed"), err.Error())
		}
	case wire.FrameResolvePrompt:
		req, ok := decodeReq[wire.ResolvePromptReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// ErrNotFound alone is swallowed: an unknown id here is a
		// benign race with a close. ErrNoLiveSession is NOT — the
		// session is real and the note is still pending, so the user
		// has to be told why nothing was pasted, or it looks exactly
		// like a successful paste that vanished.
		if err := d.reg.ResolvePrompt(req.SessionID, req.Paste); err != nil &&
			!errors.Is(err, registry.ErrNotFound) {
			// Two outcomes, and the client must tell them apart. With
			// no live process the offer is STILL STANDING and the note
			// is safe, so "try again" is true. Any other failure has
			// already cleared the prompt, so the note is gone and
			// telling the user to retry would point at an affordance
			// that no longer exists.
			ops.sendError(resolvePromptErrorCode(err), err.Error())
		}
	case wire.FrameGetPlanReview:
		// Control-mode only, like GET_ACTIVITY: an agent must not read
		// another session's plan through its events socket.
		req, ok := decodeReq[wire.GetPlanReviewReq](payload, ops.sendError)
		if !ok {
			return false
		}
		source, plan, found := d.reg.PlanReviewText(req.SessionID, req.ReviewID)
		if !found {
			_ = ops.writeJSON(wire.FrameError, wire.Error{
				Code: wire.ErrCodePlanReviewStale, Message: "that plan review is no longer pending", SessionID: req.SessionID,
			})
			return false
		}
		_ = ops.writeJSON(wire.FramePlanReview, wire.PlanReviewMsg{
			SessionID: req.SessionID, ReviewID: req.ReviewID, Source: source, Plan: plan,
		})
	case wire.FrameResolvePlanReview:
		req, ok := decodeReq[wire.ResolvePlanReviewReq](payload, ops.sendError)
		if !ok {
			return false
		}
		if err := req.Validate(); err != nil {
			ops.sendError("bad_request", err.Error())
			return false
		}
		// A stale or already-decided review is a silent no-op: two
		// windows racing to answer produce exactly one decision.
		d.reg.ResolvePlanReview(req)
	case wire.FrameResolveWorktreeChoice:
		req, ok := decodeReq[wire.ResolveWorktreeChoiceReq](payload, ops.sendError)
		if !ok {
			return false
		}
		// Resuming re-runs git and forks the PTY, so it goes off the
		// read loop like CREATE_SESSION itself — a slow retry fetch
		// must not stall every other client request.
		//
		// ErrNotFound is swallowed: the session was killed while the
		// dialog was open, which is a benign race. Resolving a session
		// that is not parked is a no-op inside the registry, so two
		// GUI windows racing to answer produce one action and no error.
		d.runOp(func() {
			if err := d.reg.ResolveWorktreeChoice(ctx, req.SessionID, req.Choice, req.ParkID); err != nil &&
				!errors.Is(err, registry.ErrNotFound) {
				ops.sendError("resolve_worktree_choice_failed", err.Error())
			}
		})
	case wire.FrameClientCommand:
		cmd, ok := decodeReq[wire.ClientCommand](payload, ops.sendError)
		if !ok {
			return false
		}
		// Validate, don't interpret. The daemon is the only thing every
		// client holds a connection to, so it is the relay — but the
		// verbs are about client-side UI state and mean nothing here.
		// The allowlist exists so a typo is refused to its sender
		// rather than fanned out as a frame every window has to guess
		// at.
		if !wire.ClientCommands[cmd.Cmd] {
			ops.sendError("unknown_client_command",
				fmt.Sprintf("client command %q is not recognised", cmd.Cmd))
			return false
		}
		d.commands.Publish(cmd)
	case wire.FrameListPlugins, wire.FrameInstallPlugin, wire.FrameSetPluginEnabled, wire.FrameRemovePlugin,
		wire.FrameSetPluginConfig:
		d.handlePluginFrame(ctx, ops, ft, payload)
	case wire.FrameSetFocusedSession, wire.FrameSetDictation:
		d.handleHUDFrame(ops, ft, payload)
	case wire.FrameSetClientUI:
		req, ok := decodeReq[wire.SetClientUIReq](payload, ops.sendError)
		if ok && ops.announceUI != nil {
			ops.announceUI(req.PluginUIs)
		}
	default:
		log.Printf("hived: unexpected control frame: %s", ft)
	}
	return false
}

// serveAttach handles a session-attached connection.
func (d *Daemon) serveAttach(conn net.Conn, sessionID string, tag *pluginTag) {
	entry := d.reg.Get(sessionID)
	if entry == nil {
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    "no_such_session",
			Message: sessionID,
		})
		return
	}
	if d.reg.IsACP(sessionID) {
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:      wire.ErrCodeACPSession,
			Message:   "an ACP session has no terminal; read its transcript with GET_ACP_TRANSCRIPT",
			SessionID: sessionID,
		})
		return
	}
	if entry.Session() == nil {
		// Distinguish "not spawned yet" from "dead". SESSION_EVENT
		// (added) now fires before the PTY exists, so an eager attach
		// is a normal race, not a failure: the client should wait for
		// the event that moves the session to wire.PhaseReady.
		if d.reg.Phase(sessionID) != wire.PhaseReady {
			_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
				Code:      wire.ErrCodeSessionStarting,
				Message:   "session is still starting",
				SessionID: sessionID,
			})
			return
		}
		_ = writeBounded(conn, writeTimeout(), wire.FrameError, wire.Error{
			Code:    "session_dead",
			Message: "session has no live PTY (daemon-restart resume not implemented yet)",
		})
		return
	}
	sess := entry.Session()

	// Resolve current PTY size for WELCOME. session has no getter; we
	// reuse cfg defaults if the bootstrap matches, else 80x24 as a
	// reasonable default — the client usually issues a Resize next.
	cols := d.cfg.BootstrapSession.Cols
	if cols == 0 {
		cols = 80
	}
	rows := d.cfg.BootstrapSession.Rows
	if rows == 0 {
		rows = 24
	}
	if err := writeBounded(conn, writeTimeout(), wire.FrameWelcome, wire.Welcome{
		Version:        wire.PROTOCOL_VERSION,
		BuildID:        buildinfo.BuildID(),
		Release:        buildinfo.Version(),
		DaemonContract: buildinfo.DaemonContract,
		BootID:         bootID(),
		Mode:           wire.ModeAttach,
		SessionID:      entry.ID,
		Cols:           cols,
		Rows:           rows,
	}); err != nil {
		return
	}

	sink := newFrameSink(conn)
	defer sink.stop()
	// SubscribeWithAtomicReplay holds s.mu across both the snapshot
	// capture and the writeReplay call, so deliver cannot fanout to
	// any sink (including this one before it's registered) while the
	// Begin/replay/Done sequence is being queued. The sink is
	// registered for live fanout only after writeReplay returns
	// successfully, so live bytes are queued strictly after Done.
	unsub, err := sess.SubscribeWithAtomicReplay(sink, func(replay []byte) error {
		return sink.writeReplay(replay, 16<<10)
	})
	if err != nil {
		return
	}
	defer unsub()

	refused := false
	for {
		ft, payload, err := wire.ReadFrame(conn)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				log.Printf("hived: attach read: %v", err)
			}
			return
		}
		// Attach frames cost 1 and broadcast nothing: release is a no-op.
		release, err := tag.wait(plugin.FrameCost(ft))
		if err != nil {
			return
		}
		release()
		// A plugin's attach is read-only: no keystrokes, and no resize
		// (that reflows every viewer's terminal and signals the
		// agent). Refused once with an ERROR through the sink, the
		// conn's only writer; later attempts are dropped so a write
		// loop cannot flood the connection with errors.
		if tag != nil && (ft == wire.FrameData || ft == wire.FrameResize) {
			if !refused {
				refused = true
				_ = sink.writeError(wire.Error{Code: wire.ErrCodeModeNotAllowed,
					Message: ft.String() + " is not available to plugins: a plugin's attach is read-only", SessionID: sessionID})
			}
			continue
		}
		switch ft {
		case wire.FrameData:
			if _, werr := sess.Write(payload); werr != nil {
				return
			}
		case wire.FrameResize:
			var rz wire.Resize
			if err := jsonUnmarshal(payload, &rz); err != nil {
				continue
			}
			_ = sess.Resize(rz.Cols, rz.Rows)
		case wire.FrameRequestReplay:
			// Client (typically the GUI after a width-changing resize)
			// asks us to re-stream the scrollback. The sink is already
			// registered for live fanout, so EmitAtomicReplay's hold of
			// s.mu keeps deliver out until the whole Begin/replay/Done
			// sequence is queued. Live data queued after it follows in
			// order.
			if err := sess.EmitAtomicReplay(func(replay []byte) error {
				return sink.writeReplay(replay, 16<<10)
			}); err != nil {
				return
			}
		default:
			log.Printf("hived: unexpected attach frame: %s", ft)
		}
	}
}

// bootstrapWanted reports whether opts has any non-default field set.
// Can't use struct equality because session.Options has a slice field.
func bootstrapWanted(opts session.Options) bool {
	return opts.Shell != "" || opts.Cols != 0 || opts.Rows != 0 || len(opts.Env) > 0
}

// principalOf names who a connection acts as, for provenance
// (SpawnedBy, prompt origin): "plugin:<id>" on a plugin's own socket,
// "" — the user — on the main socket.
func principalOf(tag *pluginTag) string {
	if tag == nil {
		return ""
	}
	return "plugin:" + tag.id
}

// sendErrCode maps a SendToSession failure onto its ERROR code.
func sendErrCode(err error) string {
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return "no_such_session"
	case errors.Is(err, registry.ErrNotOrchestrator):
		return wire.ErrCodeNotOrchestrator
	case errors.Is(err, registry.ErrMessageInvalid), errors.Is(err, registry.ErrSelfMessage),
		errors.Is(err, registry.ErrAmbiguousTarget), errors.Is(err, registry.ErrTargetNotAgent):
		return "bad_payload"
	case errors.Is(err, registry.ErrSessionBusy):
		return wire.ErrCodeSessionBusy
	case errors.Is(err, registry.ErrNoLiveSession):
		return wire.ErrCodeSessionDead
	}
	return wire.ErrCodeDeliveryFailed
}

func sendErrMessage(err error) string {
	switch {
	case errors.Is(err, registry.ErrNotFound):
		return "that session is not open"
	case errors.Is(err, registry.ErrNotOrchestrator):
		return "this session may not direct other sessions"
	case errors.Is(err, registry.ErrSelfMessage):
		return "a session cannot message itself"
	case errors.Is(err, registry.ErrTargetNotAgent):
		return "that session is a plain shell, not an agent"
	case errors.Is(err, registry.ErrSessionBusy):
		return "the session is busy"
	case errors.Is(err, registry.ErrNoLiveSession):
		return "the session's agent is not running"
	}
	return err.Error()
}

// projectErrCode is the ERROR code for a failed project create or
// update: trust_refused when the folder cannot be trusted, else
// fallback.
func projectErrCode(err error, fallback string) string {
	if errors.Is(err, registry.ErrTrustRefused) {
		return wire.ErrCodeTrustRefused
	}
	return fallback
}

// createErrCode is the ERROR code for a failed create: the general
// create_failed, or one a client can act on.
func createErrCode(err error) string {
	switch {
	case errors.Is(err, registry.ErrUntrustedFolder):
		return wire.ErrCodeUntrustedFolder
	case errors.Is(err, registry.ErrACPModeAboveCeiling):
		return wire.ErrCodeACPModeAboveCeiling
	case errors.Is(err, acp.ErrResultSchema):
		return wire.ErrCodeInvalidResultSchema
	case errors.Is(err, registry.ErrNotACP):
		return wire.ErrCodeNotACP
	}
	return "create_failed"
}

// sendACPError answers a failed ACP operation with a code a client can
// act on.
func sendACPError(ops controlOps, err error, sessionID string) {
	code, msg := "acp_failed", err.Error()
	switch {
	case errors.Is(err, registry.ErrNotFound):
		code, msg = "no_such_session", "that session is not open"
	case errors.Is(err, registry.ErrNotACP):
		code = wire.ErrCodeNotACP
	case errors.Is(err, registry.ErrACPBusy):
		code = wire.ErrCodeACPBusy
	case errors.Is(err, registry.ErrPermissionStale):
		code = wire.ErrCodePermissionStale
	case errors.Is(err, registry.ErrNoLiveSession):
		code, msg = "session_dead", "the session's agent is not running"
	case errors.Is(err, registry.ErrTakeoverRefused):
		code = wire.ErrCodeTakeoverRefused
	case errors.Is(err, registry.ErrACPWriterLocked):
		code = wire.ErrCodeACPWriterLocked
	case errors.Is(err, registry.ErrUntrustedFolder):
		code = wire.ErrCodeUntrustedFolder
	}
	// SessionID names the session the refused request was for, so a
	// client can act on its own copy: give a refused prompt back to the
	// box it was typed in, stop showing a refused snapshot as loading.
	_ = ops.writeJSON(wire.FrameError, wire.Error{Code: code, Message: msg, SessionID: sessionID})
}
