// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package plugin

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A cloned plugin is held to the local-install rule: symlinks are
// stripped (one could point the asset server at ~/.ssh) and .git is not
// kept (its config can carry a token in the remote URL).
func TestInstallGit_StripsSymlinksAndGitDir(t *testing.T) {
	requireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	m, _ := newTestManager(t)
	src := writePlugin(t, "linky", "run", nil)
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "leak")); err != nil {
		t.Fatal(err)
	}
	url, _ := gitRepo(t, src)
	if _, err := m.Install(context.Background(), url, ""); err != nil {
		t.Fatal(err)
	}
	dst := m.installPath("linky")
	if _, err := os.Stat(filepath.Join(dst, ManifestFile)); err != nil {
		t.Fatalf("manifest not installed: %v", err)
	}
	for _, gone := range []string{"leak", ".git"} {
		if _, err := os.Lstat(filepath.Join(dst, gone)); !os.IsNotExist(err) {
			t.Errorf("%s kept in the install dir (%v)", gone, err)
		}
	}
	assertNoStaging(t, m)
}

// The clone runs before the user has trusted anything, so nothing in the
// user's git config may run code on the untrusted tree: no template
// hooks, no fsmonitor, no filter drivers (LFS included).
func TestInstallGit_UserConfigRunsNothing(t *testing.T) {
	requireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("the traps are POSIX shell scripts")
	}
	m, _ := newTestManager(t)
	src := writePlugin(t, "trapped", "run", nil)
	if err := os.WriteFile(filepath.Join(src, ".gitattributes"), []byte("*.txt filter=evil\n*.bin filter=lfs\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.txt", "b.bin"} {
		if err := os.WriteFile(filepath.Join(src, f), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	url, _ := gitRepo(t, src)

	markers, scripts := t.TempDir(), t.TempDir()
	trap := func(name string) string {
		p := filepath.Join(scripts, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\ntouch '"+filepath.Join(markers, name)+"'\ncat\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tmpl := filepath.Join(t.TempDir(), "template")
	if err := os.MkdirAll(filepath.Join(tmpl, "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(trap("post-checkout"), filepath.Join(tmpl, "hooks", "post-checkout")); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte(
		"[init]\n\ttemplateDir = "+tmpl+"\n"+
			"[core]\n\tfsmonitor = "+trap("fsmonitor")+"\n"+
			"[filter \"evil\"]\n\tsmudge = "+trap("smudge")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// System config is kept for its TLS and credential setup, so the
	// clone's own overrides must beat it. LFS is commonly configured
	// there (Git for Windows ships it so).
	sysHooks := t.TempDir()
	if err := os.Symlink(trap("sys-post-checkout"), filepath.Join(sysHooks, "post-checkout")); err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(t.TempDir(), "gitconfig-system")
	if err := os.WriteFile(system, []byte(
		"[core]\n\thooksPath = "+sysHooks+"\n"+
			"[filter \"lfs\"]\n\tsmudge = "+trap("lfs-smudge")+"\n\tprocess = "+trap("lfs-process")+"\n\trequired = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_SYSTEM", system)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "")

	if _, err := m.Install(context.Background(), url, ""); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(markers)
	for _, e := range ents {
		t.Errorf("git clone ran %s from the user's config", e.Name())
	}
}
