// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// foreignCommit makes a commit on top of origin/main that no ref
// reaches: what a fetched fork or PR head looks like locally.
func foreignCommit(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "-c", "user.email=t@t", "-c", "user.name=t",
		"commit-tree", "origin/main^{tree}", "-p", "origin/main", "-m", "foreign").Output()
	if err != nil {
		t.Fatalf("commit-tree: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func TestFromTrusted(t *testing.T) {
	repo, _, _ := initRepoWithUpstream(t)
	mustGit(t, repo, "fetch", "-q", "origin")
	ctx := context.Background()
	wts := t.TempDir()

	// Cut from origin/main, then the agent commits on top: still trusted,
	// because the base is what is judged, not the tip.
	ok := filepath.Join(wts, "ok")
	if err := CreateWorktreeAt(ctx, repo, "ok", ok, "origin/main"); err != nil {
		t.Fatal(err)
	}
	mustGit(t, ok, "commit", "--allow-empty", "-q", "-m", "agent work")
	if _, trusted := FromTrusted(ok, nil); !trusted {
		t.Error("worktree cut from origin/main: untrusted, want trusted")
	}

	// Cut from a foreign commit: untrusted, until that commit is granted.
	evil := foreignCommit(t, repo)
	pr := filepath.Join(wts, "pr")
	if err := CreateWorktreeAt(ctx, repo, "pr", pr, evil); err != nil {
		t.Fatal(err)
	}
	base, trusted := FromTrusted(pr, nil)
	if trusted {
		t.Error("worktree cut from a foreign commit: trusted, want untrusted")
	}
	if base != evil {
		t.Errorf("base = %s, want the foreign commit %s", base, evil)
	}
	if _, trusted := FromTrusted(pr, []string{evil}); !trusted {
		t.Error("granted foreign commit: untrusted, want trusted")
	}

	// A local branch pointed at the foreign commit, then checked out as
	// an existing branch: the name proves nothing.
	mustGit(t, repo, "branch", "looks-fine", evil)
	named := filepath.Join(wts, "named")
	if err := CreateWorktreeAt(ctx, repo, "looks-fine", named, ""); err != nil {
		t.Fatal(err)
	}
	if _, trusted := FromTrusted(named, nil); trusted {
		t.Error("existing local branch at a foreign commit: trusted, want untrusted")
	}

	// Detached at origin/main: HEAD is the base.
	det := filepath.Join(wts, "det")
	mustGit(t, repo, "worktree", "add", "-q", "--detach", det, "origin/main")
	if _, trusted := FromTrusted(det, nil); !trusted {
		t.Error("detached at origin/main: untrusted, want trusted")
	}
}

// A local branch named like the remote one must not stand in for it:
// "origin/main" resolves to refs/heads/origin/main before the remote.
func TestFromTrusted_LocalBranchShadowingRemote(t *testing.T) {
	repo, _, _ := initRepoWithUpstream(t)
	mustGit(t, repo, "fetch", "-q", "origin")
	mustGit(t, repo, "remote", "set-head", "origin", "main")
	evil := foreignCommit(t, repo)
	mustGit(t, repo, "branch", "origin/main", evil)
	if got := TrustedDefaultRef(repo); got != "refs/remotes/origin/main" {
		t.Errorf("TrustedDefaultRef = %q, want the full remote ref", got)
	}
	det := filepath.Join(t.TempDir(), "det")
	mustGit(t, repo, "worktree", "add", "-q", "--detach", det, evil)
	if _, trusted := FromTrusted(det, nil); trusted {
		t.Error("a local origin/main branch at a foreign commit made it trusted")
	}
}

func TestTrustedDefaultRef_LocalOnlyWithoutOrigin(t *testing.T) {
	repo := initRepo(t)
	if got := TrustedDefaultRef(repo); got != "refs/heads/main" {
		t.Errorf("no origin: got %q, want refs/heads/main", got)
	}
	up, _, _ := initRepoWithUpstream(t)
	mustGit(t, up, "remote", "set-head", "origin", "-d")
	if got := TrustedDefaultRef(up); got != "refs/remotes/origin/main" {
		t.Errorf("origin without HEAD: got %q, want refs/remotes/origin/main", got)
	}
}
