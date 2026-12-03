// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lucascaro/hive/internal/wire"
)

func hooksOf(t *testing.T, r *Registry, id string) bool {
	t.Helper()
	for _, pi := range r.ListProjects() {
		if pi.ID == id {
			return pi.RunWorktreeHooks
		}
	}
	t.Fatalf("project %s not found", id)
	return false
}

// RunWorktreeHooks defaults to false, survives update and a reopen, and a
// project.json written before the field existed loads as false.
func TestProject_RunWorktreeHooks_RoundTrip(t *testing.T) {
	dir := t.TempDir()
	r := openAt(t, dir)
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if hooksOf(t, r, p.ID) {
		t.Fatal("default must be off")
	}
	on := true
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, RunWorktreeHooks: &on}); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	r2 := openAt(t, dir)
	if !hooksOf(t, r2, p.ID) {
		t.Fatal("flag lost across reopen")
	}
	_ = r2.Close()

	legacy := `{"id":"` + p.ID + `","name":"a","color":"#fff","order":0,"created":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(ProjectsDir(dir), p.ID, "project.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	if hooksOf(t, openAt(t, dir), p.ID) {
		t.Fatal("legacy project.json must load as false")
	}
}

// The project's opt-in reaches the worktree add: post-checkout runs only
// when the project says so.
func TestCreateWorktreeForBranch_RunsPostCheckoutOnlyWhenOptedIn(t *testing.T) {
	skipNonPosix(t)
	for _, on := range []bool{false, true} {
		r, p := freshRegistryWithProject(t)
		marker := filepath.Join(t.TempDir(), "ran")
		hook := filepath.Join(p.Cwd, ".git", "hooks", "post-checkout")
		mustWriteFile(t, hook, "#!/bin/sh\ntouch '"+marker+"'\n")
		if err := os.Chmod(hook, 0o755); err != nil {
			t.Fatal(err)
		}
		if on {
			if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, RunWorktreeHooks: &on}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.CreateWorktreeForBranch(context.Background(), p.ID, "feat"); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(marker)
		if (err == nil) != on {
			t.Errorf("opt-in=%v: hook ran=%v", on, err == nil)
		}
	}
}
