// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package statedir

import "testing"

func TestStateDirHIVEStateDirOverride(t *testing.T) {
	t.Setenv("HIVE_STATE_DIR", "/tmp/hive-iso/state")
	if got := Path(); got != "/tmp/hive-iso/state" {
		t.Errorf("HIVE_STATE_DIR ignored: got %q", got)
	}
}

func TestStateDirDefaultsWithoutOverride(t *testing.T) {
	t.Setenv("HIVE_STATE_DIR", "")
	got := Path()
	if got == "" {
		t.Error("default StateDir returned empty string")
	}
	if got == "/tmp/hive-iso/state" {
		t.Errorf("default leaked test override: %q", got)
	}
}

func TestStateDirOverridden(t *testing.T) {
	t.Setenv("HIVE_STATE_DIR", "")
	if Overridden() {
		t.Error("Overridden() = true with empty HIVE_STATE_DIR; want false")
	}
	t.Setenv("HIVE_STATE_DIR", "/tmp/hive-iso/state")
	if !Overridden() {
		t.Error("Overridden() = false with HIVE_STATE_DIR set; want true")
	}
}
