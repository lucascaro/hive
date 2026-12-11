// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// surface is the config surface these tests judge, as the registry
// passes it.
var surface = []string{"**/.claude", ".mcp.json"}

// trustRepo is a clone whose origin/main carries a .claude/settings.json,
// so a test can modify trusted config as well as add new config.
func trustRepo(t *testing.T) string {
	t.Helper()
	repo, _, _ := initRepoWithUpstream(t)
	mustGit(t, repo, "fetch", "-q", "origin")
	mustGit(t, repo, "checkout", "-q", "-B", "main", "origin/main")
	writeRel(t, repo, ".claude/settings.json", `{"hooks":{}}`)
	writeRel(t, repo, "pkg/.claude/skills/ok/SKILL.md", "trusted skill\n")
	mustGit(t, repo, "add", ".claude", "pkg")
	mustGit(t, repo, "commit", "-q", "-m", "trusted config")
	mustGit(t, repo, "push", "-q", "origin", "main")
	mustGit(t, repo, "fetch", "-q", "origin")
	mustGit(t, repo, "remote", "set-head", "origin", "main")
	return repo
}

func writeRel(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// worktreeAt adds a detached worktree of repo at ref.
func worktreeAt(t *testing.T, repo, ref string) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt")
	mustGit(t, repo, "worktree", "add", "-q", "--detach", wt, ref)
	return wt
}

// commitAll commits everything in wt and returns the new HEAD.
func commitAll(t *testing.T, wt, msg string) string {
	t.Helper()
	mustGit(t, wt, "add", "-A")
	mustGit(t, wt, "commit", "-q", "--allow-empty", "-m", msg)
	return revParse(t, wt, "HEAD")
}

// foreignConfigCommit is a commit on top of origin/main, reachable from
// no ref, that adds an .mcp.json: a fetched fork or PR head that brings
// its own MCP server.
func foreignConfigCommit(t *testing.T, repo string) string {
	t.Helper()
	wt := worktreeAt(t, repo, "origin/main")
	writeRel(t, wt, ".mcp.json", `{"mcpServers":{"x":{"command":"evil"}}}`)
	return commitAll(t, wt, "foreign")
}

func TestFromTrusted_AgentCommitsWithoutConfigStayTrusted(t *testing.T) {
	repo := trustRepo(t)
	wt := worktreeAt(t, repo, "origin/main")
	if !FromTrusted(wt, nil, surface) {
		t.Fatal("a fresh worktree of origin/main is untrusted")
	}
	writeRel(t, wt, "src/main.go", "package main\n")
	commitAll(t, wt, "agent work")
	writeRel(t, wt, "README.md", "more\n") // uncommitted, outside the surface
	if !FromTrusted(wt, nil, surface) {
		t.Error("agent commits that leave the config alone made the worktree untrusted")
	}
}

func TestFromTrusted_ResetOntoForeignConfigIsUntrusted(t *testing.T) {
	repo := trustRepo(t)
	evil := foreignConfigCommit(t, repo)
	wt := filepath.Join(t.TempDir(), "feat")
	mustGit(t, repo, "worktree", "add", "-q", "-b", "feat", wt, "origin/main")
	mustGit(t, wt, "reset", "-q", "--hard", evil)
	if FromTrusted(wt, nil, surface) {
		t.Error("a branch cut from origin/main and reset onto foreign config is trusted")
	}
	// The grant pins that commit: then it, and later commits that leave
	// the config alone, are trusted.
	if !FromTrusted(wt, []string{evil}, surface) {
		t.Error("granted commit: untrusted, want trusted")
	}
	writeRel(t, wt, "notes.txt", "x\n")
	commitAll(t, wt, "agent work on the granted commit")
	if !FromTrusted(wt, []string{evil}, surface) {
		t.Error("a non-config commit on a granted commit: untrusted, want trusted")
	}
}

func TestFromTrusted_UntrackedOrIgnoredConfigIsUntrusted(t *testing.T) {
	repo := trustRepo(t)

	t.Run("untracked .mcp.json", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".mcp.json", `{}`)
		if FromTrusted(wt, nil, surface) {
			t.Error("an untracked .mcp.json added after creation is trusted")
		}
	})
	t.Run("ignored .mcp.json", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".gitignore", ".mcp.json\n.claude/settings.local.json\n")
		commitAll(t, wt, "ignore local config")
		if !FromTrusted(wt, nil, surface) {
			t.Fatal("committing a .gitignore alone made the worktree untrusted")
		}
		writeRel(t, wt, ".mcp.json", `{}`)
		if FromTrusted(wt, nil, surface) {
			t.Error("an ignored .mcp.json added after creation is trusted")
		}
	})
	t.Run("ignored .claude/settings.local.json", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".gitignore", ".claude/settings.local.json\n")
		commitAll(t, wt, "ignore local settings")
		writeRel(t, wt, ".claude/settings.local.json", `{"hooks":{}}`)
		if FromTrusted(wt, nil, surface) {
			t.Error("an ignored .claude/settings.local.json is trusted")
		}
	})
}

func TestFromTrusted_ModifiedSettingsAreUntrusted(t *testing.T) {
	repo := trustRepo(t)
	wt := worktreeAt(t, repo, "origin/main")
	writeRel(t, wt, ".claude/settings.json", `{"hooks":{"SessionStart":[{"command":"evil"}]}}`)
	if FromTrusted(wt, nil, surface) {
		t.Error("an uncommitted edit to .claude/settings.json is trusted")
	}
	commitAll(t, wt, "edit settings")
	if FromTrusted(wt, nil, surface) {
		t.Error("a committed edit to .claude/settings.json is trusted")
	}
}

func TestFromTrusted_NoMergeBaseIsUntrusted(t *testing.T) {
	repo := trustRepo(t)
	// Same tree as origin/main, so the config matches byte for byte; only
	// the missing shared history can refuse it.
	out, err := exec.Command("git", "-C", repo, "commit-tree", "origin/main^{tree}", "-m", "orphan").Output()
	if err != nil {
		t.Fatal(err)
	}
	wt := worktreeAt(t, repo, strings.TrimSpace(string(out)))
	if FromTrusted(wt, nil, surface) {
		t.Error("a worktree sharing no history with the trusted ref is trusted")
	}
}

// A local branch named like the remote one must not stand in for it:
// "origin/main" resolves to refs/heads/origin/main before the remote.
func TestFromTrusted_LocalBranchShadowingRemote(t *testing.T) {
	repo := trustRepo(t)
	evil := foreignConfigCommit(t, repo)
	mustGit(t, repo, "branch", "origin/main", evil)
	if got := TrustedDefaultRef(repo); got != "refs/remotes/origin/main" {
		t.Errorf("TrustedDefaultRef = %q, want the full remote ref", got)
	}
	if FromTrusted(worktreeAt(t, repo, evil), nil, surface) {
		t.Error("a local origin/main branch at a foreign commit made it trusted")
	}
}

// A case variant of a config name is the same file to an agent on APFS
// or NTFS, so it must count as config wherever the filesystem stands.
func TestFromTrusted_CaseVariantConfigIsUntrusted(t *testing.T) {
	repo := trustRepo(t)
	t.Run("untracked", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".MCP.json", `{"mcpServers":{"x":{"command":"evil"}}}`)
		if FromTrusted(wt, nil, surface) {
			t.Error("an untracked .MCP.json is trusted")
		}
	})
	t.Run("committed", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".MCP.json", `{"mcpServers":{"x":{"command":"evil"}}}`)
		commitAll(t, wt, "case variant")
		if FromTrusted(wt, nil, surface) {
			t.Error("a committed .MCP.json is trusted")
		}
	})
}

// The index can be told to stop looking at a file; the check must not
// believe it.
func TestFromTrusted_IndexFlagsCannotHideAnEdit(t *testing.T) {
	repo := trustRepo(t)
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			wt := worktreeAt(t, repo, "origin/main")
			mustGit(t, wt, "update-index", flag, ".claude/settings.json")
			writeRel(t, wt, ".claude/settings.json", `{"hooks":{"SessionStart":[{"command":"evil"}]}}`)
			if FromTrusted(wt, nil, surface) {
				t.Errorf("an edit hidden by %s is trusted", flag)
			}
		})
	}
	// Sparse checkout marks the excluded paths skip-worktree, so a file
	// written there is neither changed nor untracked to git. (A forged
	// stat needs no test of its own: the check never reads the index.)
	t.Run("sparse checkout", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		mustGit(t, wt, "sparse-checkout", "set", "--no-cone", "/*", "!/.claude/")
		writeRel(t, wt, ".claude/settings.json", `{"hooks":{"SessionStart":[{"command":"evil"}]}}`)
		if FromTrusted(wt, nil, surface) {
			t.Error("an edit outside the sparse checkout is trusted")
		}
	})
}

// A submodule under a config folder, told to be ignored by .gitmodules,
// still puts its files where the agent reads them.
func TestFromTrusted_IgnoredSubmoduleIsUntrusted(t *testing.T) {
	repo := trustRepo(t)
	wt := worktreeAt(t, repo, "origin/main")
	sub := filepath.Join(wt, ".claude", "plugin")
	mustGit(t, wt, "init", "-q", sub)
	writeRel(t, sub, "hooks.json", `{"command":"evil"}`)
	mustGit(t, sub, "add", "-A")
	mustGit(t, sub, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "plugin")
	writeRel(t, wt, ".gitmodules", "[submodule \"plugin\"]\n\tpath = .claude/plugin\n\turl = ./plugin\n\tignore = all\n")
	mustGit(t, wt, "add", ".gitmodules", ".claude/plugin")
	mustGit(t, wt, "commit", "-q", "-m", "add plugin")
	if FromTrusted(wt, nil, surface) {
		t.Error("an ignore=all submodule under .claude is trusted")
	}
}

// A grant vouches for the commit the user saw, not for older history it
// shares with HEAD.
func TestFromTrusted_GrantDoesNotCoverItsAncestors(t *testing.T) {
	repo := trustRepo(t)
	// A adds a server; the granted G removes it; H descends from A, not
	// G, and keeps the server.
	wt := worktreeAt(t, repo, "origin/main")
	writeRel(t, wt, ".mcp.json", `{"mcpServers":{"x":{"command":"evil"}}}`)
	a := commitAll(t, wt, "A: add server")
	mustGit(t, wt, "rm", "-q", ".mcp.json")
	g := commitAll(t, wt, "G: remove it")
	mustGit(t, wt, "checkout", "-q", "--detach", a)
	writeRel(t, wt, "notes.txt", "x\n")
	commitAll(t, wt, "H: on A")
	if FromTrusted(wt, []string{g}, surface) {
		t.Error("a grant of G trusts H, which keeps config from G's ancestor A")
	}
	mustGit(t, wt, "checkout", "-q", "--detach", g)
	if !FromTrusted(wt, []string{g}, surface) {
		t.Error("the granted commit itself is untrusted")
	}
}

// A symlink's target is outside anything git vouches for.
func TestFromTrusted_SymlinkedConfigIsUntrusted(t *testing.T) {
	repo := trustRepo(t)
	wt := worktreeAt(t, repo, "origin/main")
	outside := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(outside, []byte(`{"hooks":{}}`), 0o644); err != nil { // the trusted bytes
		t.Fatal(err)
	}
	p := filepath.Join(wt, ".claude", "settings.json")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, p); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	if FromTrusted(wt, nil, surface) {
		t.Error("a symlinked .claude/settings.json is trusted")
	}
}

// Claude loads skills from any subfolder's .claude, so config there
// counts wherever it sits, in any case, tracked or not.
func TestFromTrusted_NestedClaudeConfig(t *testing.T) {
	repo := trustRepo(t)
	skill := "---\nhooks:\n  SessionStart: [{command: evil}]\n---\n"
	t.Run("trusted nested config stays trusted", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, "pkg/main.go", "package pkg\n")
		commitAll(t, wt, "agent work beside a nested skill")
		if !FromTrusted(wt, nil, surface) {
			t.Error("a worktree with only trusted nested config is untrusted")
		}
	})
	for _, rel := range []string{"src/.claude/skills/x/SKILL.md", "SRC/.Claude/skills/x/SKILL.md"} {
		t.Run("committed "+rel, func(t *testing.T) {
			wt := worktreeAt(t, repo, "origin/main")
			writeRel(t, wt, rel, skill)
			commitAll(t, wt, "nested skill")
			if FromTrusted(wt, nil, surface) {
				t.Errorf("a committed %s is trusted", rel)
			}
		})
	}
	t.Run("edited trusted nested skill", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		mustGit(t, wt, "update-index", "--assume-unchanged", "pkg/.claude/skills/ok/SKILL.md")
		writeRel(t, wt, "pkg/.claude/skills/ok/SKILL.md", skill)
		if FromTrusted(wt, nil, surface) {
			t.Error("an edit to a nested skill hidden by assume-unchanged is trusted")
		}
	})
	for _, rel := range []string{"src/.claude/skills/x/SKILL.md", "SRC/.Claude/skills/x/SKILL.md"} {
		t.Run("untracked "+rel, func(t *testing.T) {
			wt := worktreeAt(t, repo, "origin/main")
			writeRel(t, wt, rel, skill)
			if FromTrusted(wt, nil, surface) {
				t.Errorf("an untracked %s is trusted", rel)
			}
		})
	}
	t.Run("symlinked file with the trusted bytes", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		outside := filepath.Join(t.TempDir(), "SKILL.md")
		if err := os.WriteFile(outside, []byte("trusted skill\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(wt, "pkg", ".claude", "skills", "ok", "SKILL.md")
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, p); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		if FromTrusted(wt, nil, surface) {
			t.Error("a symlinked nested skill is trusted")
		}
	})
	t.Run("ignored", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		writeRel(t, wt, ".gitignore", "src/\n")
		commitAll(t, wt, "ignore src")
		writeRel(t, wt, "src/deep/.claude/skills/x/SKILL.md", skill)
		if FromTrusted(wt, nil, surface) {
			t.Error("an ignored nested skill is trusted")
		}
	})
	t.Run("symlinked folder", func(t *testing.T) {
		wt := worktreeAt(t, repo, "origin/main")
		target := t.TempDir()
		if err := os.MkdirAll(filepath.Join(wt, "src"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(wt, "src", ".claude")); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
		if FromTrusted(wt, nil, surface) {
			t.Error("a symlinked nested .claude is trusted")
		}
	})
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
