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

	"github.com/lucascaro/hive/internal/statedir"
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

const crashRotateHelperEnv = "HIVED_CRASH_ROTATE_HELPER"

// TestCrashOutputLeavesLogRotating: with crash output installed, hived.log
// must still rotate (on Windows a handle held on it blocks the rename),
// and a later panic's trace must land in hived-crash.log.
func TestCrashOutputLeavesLogRotating(t *testing.T) {
	if dir := os.Getenv(crashRotateHelperEnv); dir != "" {
		l, err := statedir.OpenLog("hived.log")
		if err != nil {
			os.Exit(3)
		}
		openCrashOutput(dir)
		chunk := []byte(strings.Repeat("x", 1<<20-1) + "\n")
		for i := 0; i < 20; i++ { // 20 MiB: past the 8 MiB cap twice
			if _, err := l.Write(chunk); err != nil {
				os.Exit(4)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, "hived.log.1")); err != nil {
			os.Exit(5)
		}
		panic("hived-rotate-crash-marker")
	}

	dir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashOutputLeavesLogRotating$")
	cmd.Env = append(os.Environ(), crashRotateHelperEnv+"="+dir, "HIVE_STATE_DIR="+dir, "HIVE_SOCKET="+filepath.Join(dir, "s.sock"))
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 5 {
		t.Fatal("hived.log did not rotate with crash output installed")
	}
	if err == nil {
		t.Fatal("helper exited cleanly; expected a panic")
	}
	b, err := os.ReadFile(filepath.Join(dir, crashLogName))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "hived-rotate-crash-marker") {
		t.Fatalf("panic trace missing from %s", crashLogName)
	}
}
