// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"context"
	"path/filepath"
	"testing"
)

// #438: each window is its own process, so these use one App per window
// over the same state directory.

func countUpdateEvents(t *testing.T) *int {
	t.Helper()
	n := 0
	prev := emitFn
	emitFn = func(_ *App, name string, _ ...any) {
		if name == "update:progress" {
			n++
		}
	}
	t.Cleanup(func() { emitFn = prev })
	return &n
}

// staleWindow is a window showing an available release-channel update.
func staleWindow(t *testing.T) *App {
	t.Helper()
	a := &App{ctx: context.Background()}
	if !a.syncUpdateSettings() {
		t.Fatal("could not read the initial update settings")
	}
	a.rememberCheck(UpdateInfo{
		Available: true, Latest: "2.5.0", Channel: ChannelRelease, Stage: StageAvailable,
	})
	return a
}

func saveFromAnotherWindow(t *testing.T, s UpdateSettings) {
	t.Helper()
	if err := (&App{}).SaveUpdateSettings(s); err != nil {
		t.Fatalf("SaveUpdateSettings: %v", err)
	}
}

func TestPollForgetsUpdateWhenAnotherWindowChangesSettings(t *testing.T) {
	isolateStateDir(t)
	repo := fakeHiveCheckout(t)
	events := countUpdateEvents(t)
	a := staleWindow(t)
	seen := statUpdateSettings()

	// Nothing changed: the update stays and nothing is announced.
	seen = a.pollUpdateSettings(seen)
	if !a.UpdateStatus().Available || *events != 0 {
		t.Fatalf("unchanged file: status %+v, %d events; want the update kept, 0 events", a.UpdateStatus(), *events)
	}

	saveFromAnotherWindow(t, UpdateSettings{Channel: ChannelLatest, SourceRepo: repo})
	seen = a.pollUpdateSettings(seen)
	if got := a.UpdateStatus(); got.Available || got.Stage != StageIdle {
		t.Errorf("status = %+v after another window changed channel, want idle", got)
	}
	if *events != 1 {
		t.Errorf("%d update:progress events, want 1", *events)
	}
	a.pollUpdateSettings(seen)
	if *events != 1 {
		t.Errorf("a second poll announced the same change again")
	}
}

// The button must be safe before the poll has run, too.
func TestStaleUpdateIsRefusedBeforeThePollRuns(t *testing.T) {
	isolateStateDir(t)
	repo := fakeHiveCheckout(t)
	countUpdateEvents(t)
	prevStage, prevApply, prevRestart := stageUpdateFn, applyStagedBundleFn, restartDaemonFn
	t.Cleanup(func() {
		stageUpdateFn, applyStagedBundleFn, restartDaemonFn = prevStage, prevApply, prevRestart
	})
	// Only reached if the refusal breaks; the real one stops a daemon.
	restartDaemonFn = func(*App) error { return nil }
	stageUpdateFn = func(UpdateInfo, func(string)) (string, error) {
		t.Error("staged an update from the old channel")
		return "", nil
	}
	applyStagedBundleFn = func(string) error {
		t.Error("installed a bundle from the old channel")
		return nil
	}
	start, apply := staleWindow(t), staleWindow(t)
	apply.update.bundle, apply.update.stagedFor = "old-bundle", "2.5.0"

	saveFromAnotherWindow(t, UpdateSettings{Channel: ChannelLatest, SourceRepo: repo})
	if err := start.StartUpdate(); err == nil {
		t.Error("StartUpdate = nil error, want a refusal")
	}
	if err := apply.ApplyUpdateAndRestart(); err == nil {
		t.Error("ApplyUpdateAndRestart = nil error, want a refusal")
	}
}

// Saving the value another window already saved is no change to the file,
// but it is one for this window.
func TestSaveMatchingAnotherWindowStillForgets(t *testing.T) {
	isolateStateDir(t)
	s := UpdateSettings{Channel: ChannelLatest, SourceRepo: fakeHiveCheckout(t)}
	countUpdateEvents(t)
	a := staleWindow(t)
	saveFromAnotherWindow(t, s)
	if err := a.SaveUpdateSettings(s); err != nil {
		t.Fatal(err)
	}
	if got := a.UpdateStatus(); got.Available {
		t.Errorf("status = %+v, want the old channel's update forgotten", got)
	}
}

func TestCheckIsDroppedWhenSettingsChangeWhileItRuns(t *testing.T) {
	isolateStateDir(t)
	repo := fakeHiveCheckout(t)
	countUpdateEvents(t)
	a := &App{ctx: context.Background()}
	gen := a.adoptUpdateSettings(UpdateSettings{Channel: ChannelRelease}, false)
	saveFromAnotherWindow(t, UpdateSettings{Channel: ChannelLatest, SourceRepo: repo})

	got := a.finishCheck(UpdateInfo{Available: true, Latest: "2.5.0", Channel: ChannelRelease}, gen)
	if got.Available || !got.Skipped || got.Channel != ChannelLatest {
		t.Errorf("finishCheck = %+v, want a skipped result for the new channel", got)
	}
	if a.UpdateStatus().Available {
		t.Error("the old channel's result was remembered")
	}
}

func TestPollRetriesAnUnreadableSettingsFile(t *testing.T) {
	dir := isolateStateDir(t)
	repo := fakeHiveCheckout(t)
	countUpdateEvents(t)
	a := staleWindow(t)
	seen := statUpdateSettings()
	writeFile(t, filepath.Join(dir, "update.json"), "{not json")

	if got := a.pollUpdateSettings(seen); got != seen {
		t.Error("an unreadable file was marked as seen, so it would not be retried")
	}
	if !a.UpdateStatus().Available {
		t.Error("an unreadable file must not discard the update")
	}
	saveFromAnotherWindow(t, UpdateSettings{Channel: ChannelLatest, SourceRepo: repo})
	a.pollUpdateSettings(seen)
	if a.UpdateStatus().Available {
		t.Error("the update survived a readable change of channel")
	}
}
