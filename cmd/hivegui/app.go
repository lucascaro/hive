// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/atotto/clipboard"
	"github.com/lucascaro/hive/internal/activity"
	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/notify"
	"github.com/lucascaro/hive/internal/qos"
	"github.com/lucascaro/hive/internal/statedir"
	"github.com/lucascaro/hive/internal/wire"
	"github.com/wailsapp/wails/v2/pkg/menu"
	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is the Wails-bound type. Multi-session model:
//   - one control connection (ConnectControl)
//   - one attach connection per session the user has opened
//     (OpenSession), keyed by session ID
type App struct {
	ctx       context.Context
	launchDir string // captured at process start; passed to hived as --cwd

	// Restored window geometry. Set by main() before Wails starts.
	// Position can't be applied until we have the runtime ctx, so it
	// happens in startup().
	initialX, initialY int
	haveInitialPos     bool

	mu       sync.Mutex
	control  *wire.Client            // control connection (or nil)
	attaches map[string]*wire.Client // session id → attach connection

	// daemonContract is the contract the running hived advertised in
	// WELCOME (0 = it predates the field). The updater compares the
	// STAGED daemon against this, not against this GUI's own constant:
	// after the swap it is the staged GUI driving the running daemon.
	// Guarded by mu.
	daemonContract int
	// clientUI is the last SetClientUI value, re-sent on reconnect. Nil
	// until the frontend first announces.
	clientUI []string

	// activeSocket is the socket this GUI talks to, resolved once on
	// the first dial and reused by the restart path. Normally it is
	// statedir.SocketPath(); across the 2026-09 socket move it can be the
	// OLD path, when a pre-move daemon is still serving it. Connecting
	// to that daemon rather than starting a second one beside it is what
	// makes the migration ride the existing stale-daemon banner: it
	// reports the older contract, the banner offers Restart, and the
	// restart shuts down the daemon the GUI is actually connected to.
	// Guarded by mu; see App.socketPath.
	activeSocket string

	// reloading latches once this process has committed to relaunching
	// itself. The reload broadcast reaches every window including the
	// one that asked, and a user can click the menu item twice, so
	// without the latch a single reload could spawn two replacements.
	// Guarded by mu; see App.beginReload.
	reloading bool

	// openMu serializes OpenSession calls. Without it, two concurrent
	// OpenSession(id) calls both observe an empty attaches[id], both
	// dial the daemon, and both register attach subscribers — the
	// session then fan-outs every byte (and the scrollback snapshot)
	// twice, producing visibly duplicated output in xterm.
	openMu sync.Mutex

	// update carries the update-check result and any staged build, so
	// the Update/Restart button renders the same state in the banner
	// and in Settings. See update_action.go.
	update updateState

	// menuMu guards the two fields the native menu is built from. Wails
	// runs every bound call on its own goroutine (not the main thread), and
	// SetDebugTrace and SetMenuAccelerators both fire at boot, so each one
	// writes its field and rebuilds and installs the menu under this lock
	// (rebuildMenu). buildAppMenu itself never takes it: callers hold it, or
	// build before Wails starts (window_options.go), or are tests.
	menuMu sync.Mutex

	// debugTrace mirrors the frontend's `hive.debug` localStorage flag so
	// the Debug menu can say which state it will move to. Written only by
	// SetDebugTrace, read only by buildAppMenu. Guarded by menuMu.
	debugTrace bool

	// menuAccel overrides native-menu accelerators by command id, from the
	// user's keymap (spec 477): "" means no accelerator. An id not in the
	// map keeps the default buildAppMenu hard-codes. Written only by
	// SetMenuAccelerators. Guarded by menuMu.
	menuAccel map[string]string

	// menuSuspended strips every accelerator this app sets, while a
	// Settings › Shortcuts capture field has focus: AppKit hands a menu's
	// key equivalent to the menu before the webview sees it, so ⌘T could
	// not be captured otherwise. Written only by SuspendMenuAccelerators
	// and SetMenuAccelerators. Guarded by menuMu.
	menuSuspended bool

	// menuInstaller replaces the Wails install in tests. Nil in production.
	menuInstaller func(*menu.Menu)
}

// SetDebugTrace records whether the frontend's scroll/replay tracer is
// currently armed and relabels the Debug menu accordingly.
//
// The flag lives in the webview's localStorage, which Go cannot read, so the
// frontend pushes it up at startup — and the toggle reloads the page, so the
// new value arrives the same way. Without this the item read "Toggle Debug
// Trace" forever with no way to tell whether tracing was already on; the
// tracer is deliberately invisible when armed, so the menu is the only
// indicator there is.
func (a *App) SetDebugTrace(on bool) {
	a.rebuildMenu(func() { a.debugTrace = on })
}

// SetMenuAccelerators puts the user's shortcuts on the native menu (spec
// 477). AppKit hands a menu accelerator to the menu before the webview
// ever sees the keydown, so a rebound command whose item kept its default
// would still fire on the old chord. The frontend sends only the items its
// keymap changes, by command id; "" removes an item's accelerator. The map
// replaces the previous one, so {} restores every default.
func (a *App) SetMenuAccelerators(accel map[string]string) {
	cp := make(map[string]string, len(accel))
	for k, v := range accel {
		cp[k] = v
	}
	// A new set also ends any capture suspension: the page that asked for
	// it may have been reloaded before it could lift it, and this is the
	// first call a fresh page makes (keymap-sync.ts loadKeymap).
	a.rebuildMenu(func() {
		a.menuAccel = cp
		a.menuSuspended = false
	})
}

// SuspendMenuAccelerators removes (on) or restores (off) the accelerators
// of every item Hive builds, so a key-capture field in Settings ›
// Shortcuts sees ⌘ chords as keydowns. The Wails role menus (Quit, Hide,
// Edit) keep theirs; their chords are OS-reserved and refused anyway.
func (a *App) SuspendMenuAccelerators(on bool) {
	a.rebuildMenu(func() { a.menuSuspended = on })
}

// rebuildMenu applies a change to the menu's fields, then builds and
// installs the menu, all under menuMu: two concurrent rebuilds must not
// install in the opposite order to the one they built in, or a stale menu
// wins. Holding the lock through the install cannot deadlock — Wails
// installs with dispatch_async onto the main queue (WailsContext.h
// ON_MAIN_THREAD), so it never waits on the main thread, and nothing on
// the main thread takes menuMu.
func (a *App) rebuildMenu(change func()) {
	a.menuMu.Lock()
	defer a.menuMu.Unlock()
	change()
	a.installMenu(buildAppMenu(a))
}

// installMenu hands a built menu to Wails. A no-op before startup (no
// Wails context yet: the initial menu comes from window_options.go) and on
// platforms without a menu. Tests replace it through menuInstaller.
func (a *App) installMenu(m *menu.Menu) {
	if a.menuInstaller != nil {
		a.menuInstaller(m)
		return
	}
	if a.ctx == nil || m == nil {
		return
	}
	wruntime.MenuSetApplicationMenu(a.ctx, m)
	wruntime.MenuUpdateApplicationMenu(a.ctx)
}

// Notify fires a native OS notification. Wails' webview lacks the HTML5
// Notification API on macOS (WKWebView), so the frontend calls into Go
// instead. tag round-trips back to the frontend via the "bell-click"
// Wails event when the user clicks the notification (not on Linux).
// Errors are logged but not surfaced — notifications are best-effort UX.
// SetClipboardText writes text to the system clipboard.
//
// Replaces wails runtime.ClipboardSetText, which is broken on Windows:
// the JS-bridged call runs on a non-STA goroutine, so OpenClipboard
// silently fails and nothing reaches the clipboard. Reads go through
// ReadClipboard (clipboard.go), not ClipboardGetText, which on Windows
// fails whenever the clipboard holds no text. atotto/clipboard shells out to clip.exe on Windows, sidestepping the
// threading constraint entirely.
func (a *App) SetClipboardText(s string) error {
	if err := clipboard.WriteAll(s); err != nil {
		log.Printf("hivegui: clipboard write failed: %v", err)
		return err
	}
	return nil
}

func (a *App) Notify(title, subtitle, body, tag string) error {
	if err := notify.Notify(title, subtitle, body, tag); err != nil {
		log.Printf("hivegui: notify failed: %v", err)
		return err
	}
	return nil
}

// LogFrontend tees a frontend diagnostic line to hivegui.log. The webview's
// own console goes to /dev/null under LaunchServices, so freeze/renderer
// hypotheses (WebGL context-loss storms, reconnect loops) have nowhere to
// land otherwise. Kept dead simple: one prefixed line per call.
func (a *App) LogFrontend(msg string) {
	log.Printf("hivegui[fe]: %s", msg)
}

func NewApp(launchDir string) *App {
	// Point the agent catalog at the user's agents.json. hived does
	// the same with the same directory; each process reloads on mtime
	// change, so the GUI writing the file is all the daemon needs to
	// see a new custom agent.
	agent.SetCustomDir(statedir.Path())
	return &App{
		launchDir: launchDir,
		attaches:  make(map[string]*wire.Client),
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	// Here, not in main: Wails' own SIGTERM/SIGINT handler is live only
	// once wails.Run has started. See installSignalDiag.
	installSignalDiag()
	// Opt out of macOS App Nap / activity-based timer throttling. Defensive
	// hygiene so a backgrounded webview keeps streaming PTY output and
	// repainting — NOT the fix for the reported freeze (that was a synchronous
	// full-ring scrollback replay; see session-term.ts). See internal/activity.
	activity.DisableThrottling()
	// The Windows half of the same idea: EcoQoS parks non-foreground processes
	// on the efficiency cores, and a terminal window is behind whatever the
	// user is typing into by definition. Separate package because the daemon
	// needs it too and cannot import internal/activity (cgo). See internal/qos.
	qos.DisableThrottling()
	if a.haveInitialPos {
		wruntime.WindowSetPosition(ctx, a.initialX, a.initialY)
	}
	// Click on a notification → ObjC delegate has already called
	// [NSApp activateIgnoringOtherApps:YES] to bring Hive forward.
	// Windows does not raise the window for us, so raiseWindow does.
	// Then tell the frontend which session to switch to.
	// Do it from a goroutine so the cgo or COM callback returns
	// immediately and we don't risk reentering Wails on that thread.
	notify.SetActivationHandler(func(tag string) {
		go func() {
			raiseWindow(ctx)
			wruntime.EventsEmit(ctx, "bell-click", tag)
		}()
	})
	go a.persistGeometryLoop(ctx)
	// Sweep the images a previous in-place update had to leave behind.
	// This is the first moment they are deletable: on Windows a mapped
	// executable cannot be removed, so the update renames it aside and
	// the process that owned it has to exit before it will go. Off
	// Windows this is a no-op. In a goroutine because it touches the
	// filesystem and nothing downstream waits on it.
	go pruneRenamedAside()
	a.startUpdateCheckLoop(ctx)
	// The dictation box (spec 575); a no-op where the GUI does not host one.
	a.startDictation()
}

// beforeClose logs that a quit reached Wails' close path (menu Quit,
// Cmd+Q, dock "Quit", OS session logout) before anything else runs.
// Always returns false so the close proceeds unchanged on every
// platform — see Quit() in the darwin/windows/linux frontends, which
// all treat false as "let it close" and true as "veto it". This is a
// diagnostic tap, not a confirmation dialog.
func (a *App) beforeClose(ctx context.Context) bool {
	log.Printf("hivegui: quit requested (OnBeforeClose)")
	return false
}

func (a *App) shutdown(ctx context.Context) {
	log.Printf("hivegui: shutdown")
	// First: it cancels a Handy recording the box started, which must not
	// outlive the window and paste into another app.
	a.stopDictation()
	a.saveGeometry()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.control != nil {
		_ = a.control.Close()
	}
	for _, c := range a.attaches {
		_ = c.Close()
	}
}

// persistGeometryLoop polls window position + size every 2s and
// writes a fresh window.json whenever they change. Cheap, and means
// a SIGKILL'd GUI still keeps most of its geometry next launch
// (worst case the last 2s of moves are lost).
func (a *App) persistGeometryLoop(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var last windowGeometry
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			x, y := wruntime.WindowGetPosition(ctx)
			w, h := wruntime.WindowGetSize(ctx)
			cur := windowGeometry{X: x, Y: y, W: w, H: h}
			if cur != last && cur.W >= 320 && cur.H >= 240 {
				if err := saveWindowGeometry(cur); err == nil {
					last = cur
				}
			}
		}
	}
}

// saveGeometry writes the current window geometry once. Called at
// shutdown so the very last position survives a clean quit.
func (a *App) saveGeometry() {
	if a.ctx == nil {
		return
	}
	x, y := wruntime.WindowGetPosition(a.ctx)
	w, h := wruntime.WindowGetSize(a.ctx)
	if w < 320 || h < 240 {
		return
	}
	_ = saveWindowGeometry(windowGeometry{X: x, Y: y, W: w, H: h})
}
