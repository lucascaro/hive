// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

// trappedRepo is a repo whose own config plants every code-running key a
// sandboxed agent could write into .git/config: fsmonitor, an external
// diff, a textconv driver (selected by .gitattributes) and a
// post-checkout hook. Each trap touches markers/<name> when it runs.
//
// It carries a branch one commit ahead of main (the squash-merge probe
// diffs it), a tracked file modified in the working tree (status and
// diff-index see it) and an untracked file (DumpPatch's diff --no-index).
func trappedRepo(t *testing.T) (repo, markers string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the traps are POSIX shell scripts")
	}
	repo = workflowRepo(t)
	markers = t.TempDir()
	scripts := t.TempDir()
	trap := func(name string) string {
		p := filepath.Join(scripts, name+".sh")
		body := "#!/bin/sh\ntouch '" + filepath.Join(markers, name) + "'\n"
		if name == "fsmonitor" {
			// A failing fsmonitor makes git fall back to a full scan. One
			// that "succeeds" with no answer hides untracked files, and the
			// extdiff trap behind DumpPatch's untracked path never fires.
			body += "exit 1\n"
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	mustWrite(t, filepath.Join(repo, ".gitattributes"), "*.txt diff=evil\n")
	mustWrite(t, filepath.Join(repo, "a.txt"), "one\n")
	mustGit(t, repo, "add", "-A")
	mustGit(t, repo, "commit", "-q", "-m", "base")
	mustGit(t, repo, "branch", "feature")
	wt := filepath.Join(t.TempDir(), "feature")
	mustGit(t, repo, "worktree", "add", "-q", wt, "feature")
	mustWrite(t, filepath.Join(wt, "a.txt"), "two\n")
	mustGit(t, wt, "commit", "-q", "-am", "ahead")

	// Planted last, so the setup above ran none of them.
	mustGit(t, repo, "config", "core.fsmonitor", trap("fsmonitor"))
	mustGit(t, repo, "config", "diff.external", trap("extdiff"))
	mustGit(t, repo, "config", "diff.evil.textconv", trap("textconv"))
	hook := filepath.Join(repo, ".git", "hooks", "post-checkout")
	if err := os.Symlink(trap("post-checkout"), hook); err != nil {
		t.Fatal(err)
	}

	// Dirty the main checkout: a modified tracked file and an untracked one.
	mustWrite(t, filepath.Join(repo, "a.txt"), "dirty\n")
	mustWrite(t, filepath.Join(repo, "new.txt"), "untracked\n")
	return repo, markers
}

func firedTraps(t *testing.T, markers string) []string {
	t.Helper()
	ents, err := os.ReadDir(markers)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// The control: plain git, on the same repo, runs every trap. Without it
// a trap that never fires would let the test below pass for nothing.
func TestTrappedRepo_TrapsAreLive(t *testing.T) {
	repo, markers := trappedRepo(t)
	plain := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		_ = cmd.Run() // only the markers matter
	}
	plain("status", "--porcelain")
	plain("diff", "--no-index", "--", os.DevNull, "new.txt")
	plain("log", "-p", "-1", "feature")
	plain("worktree", "add", "-q", "-b", "ctl", filepath.Join(t.TempDir(), "ctl"), "main")
	got := map[string]bool{}
	for _, m := range firedTraps(t, markers) {
		got[m] = true
	}
	for _, want := range []string{"fsmonitor", "extdiff", "textconv", "post-checkout"} {
		if !got[want] {
			t.Errorf("plain git never ran the %s trap; the scenario does not exercise it", want)
		}
	}
}

// TestDaemonGit_RepoConfigRunsNothing: every daemon-facing operation in
// this package, run on a repo whose config plants code, runs none of it.
func TestDaemonGit_RepoConfigRunsNothing(t *testing.T) {
	ops := []struct {
		name string
		run  func(t *testing.T, repo string)
	}{
		{"List", func(t *testing.T, repo string) {
			if _, err := List(repo); err != nil {
				t.Fatal(err)
			}
		}},
		{"ListBranches", func(t *testing.T, repo string) {
			if _, err := ListBranches(repo); err != nil {
				t.Fatal(err)
			}
		}},
		{"Inspect", func(t *testing.T, repo string) {
			if _, err := Inspect(repo, repo); err != nil {
				t.Fatal(err)
			}
		}},
		{"UncommittedStatus", func(t *testing.T, repo string) {
			if _, _, err := UncommittedStatus(repo); err != nil {
				t.Fatal(err)
			}
		}},
		{"DumpPatch", func(t *testing.T, repo string) {
			out := filepath.Join(t.TempDir(), "p.patch")
			if err := DumpPatch(repo, out, 1<<20); err != nil {
				t.Fatal(err)
			}
		}},
		{"CreateWorktreeAt", func(t *testing.T, repo string) {
			wt := filepath.Join(t.TempDir(), "new")
			if err := CreateWorktreeAt(context.Background(), repo, "fresh", wt, "main"); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			repo, markers := trappedRepo(t)
			op.run(t, repo)
			if got := firedTraps(t, markers); len(got) != 0 {
				t.Errorf("%s ran repo-planted code: %v", op.name, got)
			}
		})
	}
}
