// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const crashHelperEnv = "HIVED_CRASH_OUTPUT_HELPER"

// TestInstallCrashOutputCapturesPanic re-executes the test binary as a
// process that installs crash output on a file and then panics with
// stderr discarded (as for a GUI-spawned daemon). The trace must still
// land in the file.
func TestInstallCrashOutputCapturesPanic(t *testing.T) {
	if path := os.Getenv(crashHelperEnv); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			os.Exit(3)
		}
		installCrashOutput(f)
		panic("hived-crash-marker")
	}

	path := filepath.Join(t.TempDir(), "hived.log")
	cmd := exec.Command(os.Args[0], "-test.run=^TestInstallCrashOutputCapturesPanic$")
	cmd.Env = append(os.Environ(), crashHelperEnv+"="+path)
	// stdout/stderr left nil: /dev/null.
	if err := cmd.Run(); err == nil {
		t.Fatal("helper exited cleanly; expected a panic")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "hived-crash-marker") || !strings.Contains(string(b), "goroutine ") {
		t.Fatalf("crash file missing panic trace:\n%s", b)
	}
}
