// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"errors"
	"fmt"
	"log"
	"sync"
)

// Seams so the state machine below can be tested without downloading a
// release or replacing an app bundle. Production values are the
// platform implementations in update_apply_{darwin,other}.go.
var (
	stageUpdateFn       = stageUpdate
	applyStagedBundleFn = applyStagedBundle
	// restartDaemonFn is seamed for the same reason the two above are,
	// and more urgently: RestartDaemon dials the real hived socket,
	// can SIGTERM whatever answers, and ends in spawnNewGUI — which in
	// a test binary re-execs the *test binary* as a detached child,
	// where it runs the whole suite again. A test that reached it once
	// spawned a daemon against the developer's real state directory.
	restartDaemonFn = (*App).RestartDaemon
	// requestReloadAllGUIsFn is the cheap counterpart, seamed for the
	// same reason: it writes to the real control connection.
	requestReloadAllGUIsFn = (*App).RequestReloadAllGUIs
)

// updateState is everything the Update/Restart button needs to know,
// shared between the check, the staging goroutine, and the apply call.
//
// It hangs off App rather than living at package scope so the tests can
// drive a fresh one per case, and so a second GUI window (a separate
// process) can never see half of this one's staging.
type updateState struct {
	mu sync.Mutex
	// last is the most recent check result, with Stage/Message kept
	// current by the staging goroutine. It is what UpdateStatus returns
	// and what the button renders from.
	last UpdateInfo
	// busy is true from StartUpdate until the staging goroutine exits.
	// Guarded by mu rather than an atomic because every transition also
	// touches last, and two locks around one state machine is how the
	// button ends up disagreeing with reality.
	busy bool
	// bundle is the staged hivegui.app, and stagedFor the Latest it was
	// staged for. Keeping the identity lets a later check throw away a
	// staging that a newer release has already obsoleted.
	bundle    string
	stagedFor string
	// restartKind is what applying `bundle` will cost, computed once
	// when the bundle is published rather than at click time: the probe
	// runs a binary, and the Restart button must not stall on it.
	restartKind string
	// buildLog is the full output of the last failed build, for the log
	// viewer. Kept here rather than on UpdateInfo: it can be thousands of
	// lines, and UpdateInfo rides every progress event.
	buildLog string
	// gen increments whenever the settings a staging run was started
	// under stop being current. The staging goroutine captures it and
	// refuses to publish a bundle staged under superseded settings —
	// the identity check on Latest cannot see a channel or source-repo
	// change, because those can leave Latest looking untouched.
	gen int
	// settings is what `last` and `bundle` belong to, nil until first
	// read. Another window can change update.json, so it is compared with
	// the file; see syncUpdateSettings.
	settings *UpdateSettings
}

// rememberCheck records a check result and returns the effective state
// — what UpdateStatus would now report. Callers must hand the frontend
// that, not the raw check: a check that lands mid-staging or after a
// staging finished would otherwise re-render the button as "Update",
// whose click StartUpdate then refuses or no-ops.
//
// A staged bundle that no longer matches the newest available version
// is dropped: the button must not offer "Restart" into a build that is
// already behind again.
func (a *App) rememberCheck(info UpdateInfo) UpdateInfo {
	info = withUpdateCapability(info)
	a.update.mu.Lock()
	defer a.update.mu.Unlock()
	return a.rememberCheckLocked(info)
}

// rememberCheckLocked is rememberCheck for a caller holding update.mu.
func (a *App) rememberCheckLocked(info UpdateInfo) UpdateInfo {
	if a.update.busy {
		// A check that lands mid-staging must not rewind the button
		// from "Updating…" back to "Update".
		a.update.last.Available = info.Available
		a.update.last.Latest = info.Latest
		return a.update.last
	}
	if a.update.bundle != "" {
		if a.update.stagedFor == info.Latest {
			// Already staged for exactly this version — keep the ready
			// state instead of overwriting it with a fresh "available".
			info.Stage = StageReady
			info.Message = a.update.last.Message
			info.RestartKind = a.update.restartKind
			a.update.last = info
			return info
		}
		a.update.bundle = ""
		a.update.stagedFor = ""
		a.update.restartKind = ""
	}
	a.update.last = info
	return info
}

// forgetUpdateState discards the last check and any staged bundle. Used
// when something invalidates them wholesale — today, any change to the
// update settings.
//
// A staging goroutine already in flight cannot be cancelled, but the
// generation bump below means whatever it produces is discarded rather
// than published.
func (a *App) forgetUpdateState() {
	a.update.mu.Lock()
	defer a.update.mu.Unlock()
	a.forgetUpdateStateLocked()
}

// forgetUpdateStateLocked is forgetUpdateState for a caller holding
// update.mu.
func (a *App) forgetUpdateStateLocked() {
	a.update.last = UpdateInfo{}
	a.update.bundle = ""
	a.update.stagedFor = ""
	a.update.restartKind = ""
	a.update.buildLog = ""
	// Anything staging right now was started under settings that no
	// longer apply; bumping gen is what stops it publishing.
	a.update.gen++
}

// UpdateStatus returns the current state of the update action, so the
// frontend can render the button without re-running a check (and so a
// second window's Settings modal shows the same thing the banner does).
func (a *App) UpdateStatus() UpdateInfo {
	a.update.mu.Lock()
	defer a.update.mu.Unlock()
	return a.update.last
}

// setStage updates the button state and pushes it to the frontend.
// Every transition in the staging goroutine goes through here so the
// event and the polled status can never diverge.
func (a *App) setStage(stage, message string) {
	a.update.mu.Lock()
	a.update.last.Stage = stage
	a.update.last.Message = message
	snapshot := a.update.last
	a.update.mu.Unlock()
	if a.ctx != nil {
		emitFn(a, "update:progress", snapshot)
	}
}

// StartUpdate stages the available update in the background: download +
// verify on the release channel, pull + build on the latest channel.
// It returns as soon as the goroutine is running; progress arrives as
// "update:progress" events and the button becomes Restart on success.
//
// Nothing is downloaded or built until this is called — the periodic
// check only ever reports.
func (a *App) StartUpdate() error {
	a.syncUpdateSettings()
	a.update.mu.Lock()
	if a.update.busy {
		a.update.mu.Unlock()
		return fmt.Errorf("an update is already in progress")
	}
	info := a.update.last
	if a.update.bundle != "" && a.update.stagedFor == info.Latest {
		a.update.mu.Unlock()
		// Already staged. The caller's button may be showing a stale
		// "Update" and has disabled itself waiting for an event;
		// re-publish the ready state so it becomes Reload/Restart.
		if a.ctx != nil {
			emitFn(a, "update:progress", info)
		}
		return nil
	}
	if !info.Available {
		a.update.mu.Unlock()
		return fmt.Errorf("no update available")
	}
	a.update.busy = true
	a.update.last.Stage = StageStaging
	a.update.last.Message = "Starting…"
	a.update.last.HasBuildLog = false
	a.update.buildLog = ""
	gen := a.update.gen
	a.update.mu.Unlock()

	go func() {
		bundle, err := stageUpdateFn(info, func(msg string) { a.setStage(StageStaging, msg) })

		// Ask the staged daemon what it is before promising the user
		// anything. This is what lets the button say "Reload GUI —
		// your sessions keep running" instead of the blanket restart
		// warning every update used to carry. It runs while busy is
		// still set, so a check landing during the probe reports
		// staging rather than a ready state with no kind.
		var kind string
		if err == nil {
			a.mu.Lock()
			running := a.daemonContract
			a.mu.Unlock()
			kind = restartKindFor(bundle, running)
		}

		a.update.mu.Lock()
		a.update.busy = false
		if err != nil {
			var be *buildError
			if errors.As(err, &be) {
				a.update.buildLog = be.log
				a.update.last.HasBuildLog = true
			}
			a.update.mu.Unlock()
			log.Printf("hivegui: staging update failed: %v", err)
			a.setStage(StageError, err.Error())
			return
		}
		if a.update.gen != gen {
			// The channel or source repo changed while this was
			// staging. Whatever we just produced came from settings the
			// user has since replaced — publishing it would offer
			// Restart into a build from the checkout, or the channel,
			// they moved away from.
			a.update.mu.Unlock()
			log.Printf("hivegui: discarding update staged under superseded settings")
			a.setStage(StageIdle, "")
			return
		}
		if a.update.last.Latest != info.Latest {
			// A newer version landed while we were staging. rememberCheck
			// could not drop this bundle — it did not exist yet — so drop
			// it here: offering Restart would install the build we staged
			// while the UI is already reporting the newer one.
			a.update.mu.Unlock()
			a.setStage(StageAvailable, "")
			return
		}
		a.update.bundle = bundle
		a.update.stagedFor = info.Latest
		a.update.restartKind = kind
		a.update.last.RestartKind = kind
		a.update.mu.Unlock()

		if kind == RestartGUI {
			a.setStage(StageReady, "Update ready — reload to apply")
		} else {
			a.setStage(StageReady, "Update ready — restart to apply")
		}
	}()
	return nil
}

// UpdateBuildLog returns the full output of the last failed build, or ""
// when there is none. The banner offers it when UpdateInfo.HasBuildLog.
func (a *App) UpdateBuildLog() string {
	a.update.mu.Lock()
	defer a.update.mu.Unlock()
	return a.update.buildLog
}

// buildError is a build.sh run that exited non-zero. Error() stays one
// line for the banner; log is everything the build printed, ANSI-stripped.
type buildError struct {
	err     error
	summary string // last line that says something about the build
	log     string
}

func (e *buildError) Error() string {
	if e.summary == "" {
		return fmt.Sprintf("build.sh failed: %v", e.err)
	}
	// Keep the exit status: the last line of a failed build is often
	// unrelated trailing noise.
	return fmt.Sprintf("build.sh failed (%v): %s", e.err, e.summary)
}

func (e *buildError) Unwrap() error { return e.err }

// ApplyUpdateAndRestart swaps the staged bundle over the installed one
// and relaunches.
//
// Order matters: the swap happens first and the restart second, so a
// swap that fails leaves the user looking at a working window running
// the old build rather than a half-replaced app.
func (a *App) ApplyUpdateAndRestart() error {
	a.syncUpdateSettings()
	a.update.mu.Lock()
	bundle := a.update.bundle
	busy := a.update.busy
	kind := a.update.restartKind
	a.update.mu.Unlock()
	if busy {
		return fmt.Errorf("an update is still being prepared")
	}
	if bundle == "" {
		return fmt.Errorf("no staged update to apply")
	}
	if err := applyStagedBundleFn(bundle); err != nil {
		a.setStage(StageError, err.Error())
		return err
	}
	// The staged copy has served its purpose and is ~150MB. Pruning here
	// rather than on a timer keeps <stateDir>/updates from accumulating
	// one directory per version the user ever installed.
	//
	// Dropping the recorded state matters on exactly one path: normally
	// RestartDaemon quits this process a moment later, but it is built
	// to refuse and leave a working window when the daemon will not
	// die. Without this the button would still read "Restart" and a
	// second click would try to install from the directory just pruned,
	// failing with a path error instead of saying the update is done.
	pruneStagingDirs()
	a.forgetUpdateState()

	// The staged daemon is contract-compatible with the one already
	// running, so the swapped-in hived does not have to replace it —
	// relaunching the windows is enough, and every shell and agent
	// survives the update. The new hived on disk is simply what the
	// NEXT daemon start will use.
	if kind == RestartGUI {
		return requestReloadAllGUIsFn(a)
	}
	// RestartDaemon owns the whole teardown: in-band shutdown frame,
	// socket-liveness probe, signal escalation, refuse-if-still-alive,
	// relaunch, quit. Reusing it is also what picks up the *new* hived,
	// which ships inside the bundle we just swapped.
	return restartDaemonFn(a)
}
