// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/lucascaro/hive/internal/statedir"
)

// Update channels. "release" tracks tagged GitHub releases; "latest"
// tracks the tip of the source checkout's upstream branch.
const (
	ChannelRelease = "release"
	ChannelLatest  = "latest"
)

// UpdateSettings is the on-disk shape of <stateDir>/update.json and the
// payload of the GetUpdateSettings/SaveUpdateSettings bindings.
//
// It lives in a GUI-owned file rather than the registry: the registry
// is the daemon's state, and a GUI preference routed through the wire
// protocol would have to be added to all three wire clients for no
// benefit. window.json (window_state.go) is the same shape of thing.
type UpdateSettings struct {
	Channel string `json:"channel"`
	// SourceRepo overrides the auto-detected hive checkout for the
	// "latest" channel. Empty means "auto-detect"; see source_repo.go.
	SourceRepo string `json:"source_repo"`
}

func updateSettingsPath() string {
	return filepath.Join(statedir.Path(), "update.json")
}

// normalizeChannel maps anything unrecognised — including the empty
// string from a fresh install or a hand-edited typo — onto the release
// channel. The latest channel shells out to git and build.sh, so it is
// never the value we guess into.
func normalizeChannel(c string) string {
	if c == ChannelLatest {
		return ChannelLatest
	}
	return ChannelRelease
}

// loadUpdateSettings reads update.json. A missing file is the default
// settings, not an error. A file that exists but will not parse *is* an
// error: silently defaulting would let a save overwrite a config the
// user hand-edited and mistyped, which is how agents.json corruption
// used to eat custom agents (see ListCustomAgents).
func loadUpdateSettings() (UpdateSettings, error) {
	b, err := os.ReadFile(updateSettingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return UpdateSettings{Channel: ChannelRelease}, nil
		}
		return UpdateSettings{Channel: ChannelRelease}, fmt.Errorf("read update.json: %w", err)
	}
	// PowerShell and Notepad write UTF-8 with a BOM, and encoding/json will
	// not skip one. It is an encoding marker rather than content, so drop it
	// instead of failing the load and leaving the user no way back.
	b = bytes.TrimPrefix(b, []byte("\ufeff"))

	var s UpdateSettings
	if err := json.Unmarshal(b, &s); err != nil {
		return UpdateSettings{Channel: ChannelRelease}, fmt.Errorf("parse %s: %w", updateSettingsPath(), err)
	}
	s.Channel = normalizeChannel(s.Channel)
	return s, nil
}

// saveUpdateSettings writes update.json atomically (temp + rename), the
// same way the registry and window.json do, so a crash mid-write can
// never leave a half-written file that the next load refuses to parse.
func saveUpdateSettings(s UpdateSettings) error {
	s.Channel = normalizeChannel(s.Channel)
	dir := statedir.Path()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create state dir: %w", err)
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, "update-*.json")
	if err != nil {
		return fmt.Errorf("create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once the rename below succeeds
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp: %w", err)
	}
	if err := os.Rename(tmpName, updateSettingsPath()); err != nil {
		return fmt.Errorf("rename update.json: %w", err)
	}
	return nil
}

// GetUpdateSettings is the Wails binding behind the Settings modal's
// update section.
func (a *App) GetUpdateSettings() (UpdateSettings, error) {
	return loadUpdateSettings()
}

// SaveUpdateSettings persists the channel and source-repo override.
//
// A latest-channel selection is refused unless a source repo actually
// resolves, so the setting can never be saved into a state where the
// update check has nothing to check against. The error text names the
// reason; the modal shows it verbatim.
func (a *App) SaveUpdateSettings(s UpdateSettings) error {
	s.Channel = normalizeChannel(s.Channel)
	if s.Channel == ChannelLatest {
		if _, err := resolveSourceRepo(s.SourceRepo); err != nil {
			return err
		}
	}
	prev, prevErr := loadUpdateSettings()
	if err := saveUpdateSettings(s); err != nil {
		return err
	}
	// ANY settings change invalidates what the last check produced —
	// not just the channel. Comparing whole structs rather than named
	// fields is deliberate: the first cut of this compared Channel
	// only, which left a latest-channel bundle built from the *old*
	// source repo still on offer after the user pointed Hive at a
	// different checkout. A field added later inherits the invalidation
	// for free instead of quietly reopening the hole.
	//
	// An unreadable prior file means we cannot know what changed, so
	// invalidate rather than compare against the defaults it stood in
	// for — otherwise saving settings that happen to equal the defaults
	// would silently keep a bundle staged under something else.
	//
	// Then say so. This window may be showing an "update available" dot
	// on its Check for updates button from the check just forgotten;
	// without an event it would keep it until the next 6h poll, pointing
	// at an update nothing backs any more. Idle with an empty UpdateInfo
	// clears the dot and raises no banner. Other windows are separate
	// processes; each does the same when it sees the file change
	// (startUpdateSettingsWatch).
	a.adoptUpdateSettings(s, prevErr != nil || prev != s)
	return nil
}

// adoptUpdateSettings records s as the settings this window's update
// state belongs to, and forgets that state if it came from different ones
// (or if force is set). It returns the resulting generation.
func (a *App) adoptUpdateSettings(s UpdateSettings, force bool) int {
	a.update.mu.Lock()
	changed := force || (a.update.settings != nil && *a.update.settings != s)
	a.update.settings = &s
	if changed {
		a.forgetUpdateStateLocked()
	}
	gen := a.update.gen
	a.update.mu.Unlock()
	if changed {
		a.setStage(StageIdle, "")
	}
	return gen
}

// syncUpdateSettings picks up a change another window made to update.json.
// It reports false when the file could not be read; the state is then left
// alone, since a bad file does not say what the user wants.
func (a *App) syncUpdateSettings() bool {
	s, err := loadUpdateSettings()
	if err != nil {
		return false
	}
	a.adoptUpdateSettings(s, false)
	return true
}

// updateSettingsPollInterval is how soon a window notices that another one
// changed the update settings. StartUpdate and ApplyUpdateAndRestart check
// for themselves, so this only bounds how long a stale dot stays visible.
const updateSettingsPollInterval = 5 * time.Second

// updateSettingsStamp identifies a version of update.json without opening
// it. A missing file is the zero stamp.
type updateSettingsStamp struct {
	mod  time.Time
	size int64
}

func statUpdateSettings() updateSettingsStamp {
	fi, err := os.Stat(updateSettingsPath())
	if err != nil {
		return updateSettingsStamp{}
	}
	return updateSettingsStamp{mod: fi.ModTime(), size: fi.Size()}
}

// startUpdateSettingsWatch keeps this window in step with update settings
// saved in another window (#438).
//
// It watches the shared file rather than relaying a command through hived:
// a new command would need a DaemonContract bump, which costs every user
// their running sessions. It polls the file's stamp and reads it only
// after a change, because on Windows an open reader can make another
// window's rename over the file fail.
func (a *App) startUpdateSettingsWatch(ctx context.Context) {
	seen := statUpdateSettings()
	a.syncUpdateSettings()
	go func() {
		t := time.NewTicker(updateSettingsPollInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				seen = a.pollUpdateSettings(seen)
			}
		}
	}()
}

// pollUpdateSettings syncs if update.json is no longer the version seen,
// and returns the version now seen. An unreadable file is retried on the
// next poll.
func (a *App) pollUpdateSettings(seen updateSettingsStamp) updateSettingsStamp {
	now := statUpdateSettings()
	if now == seen || !a.syncUpdateSettings() {
		return seen
	}
	return now
}
