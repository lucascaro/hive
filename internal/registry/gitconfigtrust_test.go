// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lucascaro/hive/internal/wire"
	"github.com/lucascaro/hive/internal/worktree"
)

// Repo-local git config trust (spec repo-local-git-exec-keys): the
// registry answers, per git call, whether a dir's own exec keys may run.

func setProjectTrust(t *testing.T, r *Registry, id string, on bool) {
	t.Helper()
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: id, FolderTrusted: &on}); err != nil {
		t.Fatal(err)
	}
}

func TestRepoConfigTrust_FollowsProjectAndWorktreeTrust(t *testing.T) {
	skipNonPosix(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	repo := repoWithOrigin(t)
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: repo, FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	good := shellIn(t, r, p.ID, trustedWorktree(t, repo, "good"))
	bad := shellIn(t, r, p.ID, foreignWorktree(t, repo, "bad"))
	t.Cleanup(func() { _ = r.Kill(good.ID, true); _ = r.Kill(bad.ID, true) })

	want := func(dir string, trusted bool, why string) {
		t.Helper()
		if got := r.repoConfigTrusted(dir); got != trusted {
			t.Errorf("repoConfigTrusted(%s) = %v, want %v: %s", dir, got, trusted, why)
		}
	}
	want(repo, true, "main checkout of a trusted project")
	want(good.WorktreePath, true, "worktree cut from the trusted default ref")
	want(bad.WorktreePath, false, "worktree at a foreign commit, in a trusted project")
	want(t.TempDir(), false, "a folder no project owns")
	want("", false, "no folder")

	setProjectTrust(t, r, p.ID, false)
	want(repo, false, "project untrusted")
	want(good.WorktreePath, false, "project untrusted")
	setProjectTrust(t, r, p.ID, true)
	want(repo, true, "project trusted again, no restart")
}

// End to end through the real git calls: a planted filter driver runs for
// a trusted project and stops the moment trust is withdrawn.
func TestRepoConfigTrust_GatesRealGitCalls(t *testing.T) {
	skipNonPosix(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	repo := repoWithOrigin(t)
	marker := filepath.Join(t.TempDir(), "ran")
	trap := filepath.Join(t.TempDir(), "trap.sh")
	if err := os.WriteFile(trap, []byte("#!/bin/sh\ntouch '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", "-A")
	runGit(t, repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "attrs")
	runGit(t, repo, "config", "filter.x.clean", trap)
	// Same size, so status has to run the clean filter to compare.
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: repo, FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	ran := func() bool {
		t.Helper()
		_ = os.Remove(marker)
		if _, err := worktree.HasUncommitted(repo); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(marker)
		return err == nil
	}
	if !ran() {
		t.Fatal("a trusted project's own filter driver did not run")
	}
	setProjectTrust(t, r, p.ID, false)
	if ran() {
		t.Fatal("an untrusted project's filter driver ran")
	}
	setProjectTrust(t, r, p.ID, true)
	if !ran() {
		t.Fatal("trust was granted again but the driver still does not run")
	}
}
