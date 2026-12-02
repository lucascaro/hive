// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Package archtest enforces the layer rules DESIGN.md states in prose.
// A rule that only holds for direct imports is not a rule: these tests
// walk the full transitive dependency set (`go list -deps`), per GOOS.
package archtest

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/lucascaro/hive/internal/proc"
)

const mod = "github.com/lucascaro/hive/"

// moduleRoot is the repo root: two levels above this package.
func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// trackSources opens every Go file under cmd/, internal/ and plugins/ so `go test`
// records them as inputs. The import graph comes from a `go list` child
// the test cache cannot see; without this, adding a forbidden import
// would replay a cached pass.
func trackSources(t *testing.T) {
	t.Helper()
	root := moduleRoot(t)
	for _, dir := range []string{"cmd", "internal", "plugins"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") {
				if f, err := os.Open(p); err == nil {
					f.Close()
				}
			}
			return nil
		})
	}
}

var (
	depsMu    sync.Mutex
	depsCache = map[string]map[string]bool{}
)

// deps returns the transitive, non-test dependencies of pkg (a path
// relative to the module, e.g. "cmd/hivegui") when built for goos.
// -e keeps going past packages that do not build on this host (cgo,
// missing frontend/dist); only the import graph matters here.
func deps(t *testing.T, goos, pkg string) map[string]bool {
	t.Helper()
	key := goos + " " + pkg
	depsMu.Lock()
	defer depsMu.Unlock()
	if m, ok := depsCache[key]; ok {
		return m
	}
	trackSources(t)
	cmd := proc.Command("go", "list", "-e", "-deps", "-f", "{{.ImportPath}}", "./"+pkg)
	cmd.Dir = moduleRoot(t)
	cmd.Env = append(os.Environ(), "GOOS="+goos, "CGO_ENABLED=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps %s (GOOS=%s): %v", pkg, goos, err)
	}
	m := map[string]bool{}
	for _, l := range strings.Fields(string(out)) {
		m[l] = true
	}
	if !m[mod+pkg] {
		t.Fatalf("go list -deps %s (GOOS=%s) did not list the package itself", pkg, goos)
	}
	depsCache[key] = m
	return m
}

var goosList = []string{"darwin", "linux", "windows"}

// The GUI and hivebar are pure wire clients: no PTY, no session, no
// registry, no ACP client — even transitively. They find the state dir
// and socket through internal/statedir, a leaf.
func TestClientsLinkNoDaemonInternals(t *testing.T) {
	forbidden := []string{
		"github.com/creack/pty",
		mod + "internal/session",
		mod + "internal/registry",
		mod + "internal/acp",
		mod + "internal/daemon",
	}
	for _, goos := range goosList {
		for _, bin := range []string{"cmd/hivegui", "cmd/hivebar"} {
			t.Run(goos+"/"+bin, func(t *testing.T) {
				d := deps(t, goos, bin)
				for _, f := range forbidden {
					if d[f] {
						t.Errorf("%s (GOOS=%s) depends on %s; clients must reach the daemon over the wire only", bin, goos, f)
					}
				}
			})
		}
	}
}

// internal/activity is cgo on darwin, and hived must cross-compile for
// darwin without it (AGENTS.md).
func TestHivedDoesNotImportActivity(t *testing.T) {
	for _, goos := range goosList {
		t.Run(goos, func(t *testing.T) {
			if deps(t, goos, "cmd/hived")[mod+"internal/activity"] {
				t.Errorf("cmd/hived (GOOS=%s) depends on internal/activity", goos)
			}
		})
	}
}

// DESIGN.md: wire -> session/agent/worktree/... -> registry -> daemon.
// A package may not reach up the stack, directly or transitively.
func TestLayerDirection(t *testing.T) {
	cases := []struct {
		pkg       string
		forbidden []string
	}{
		{"internal/wire", []string{""}}, // "" = any Hive package (self excluded below)
		{"internal/statedir", []string{""}},
		{"internal/session", []string{"internal/registry", "internal/daemon"}},
		{"internal/agent", []string{"internal/registry", "internal/daemon"}},
		{"internal/worktree", []string{"internal/registry", "internal/daemon"}},
		{"internal/agentstate", []string{"internal/registry", "internal/daemon"}},
		{"internal/acp", []string{"internal/registry", "internal/daemon"}},
		{"internal/registry", []string{"internal/daemon"}},
	}
	for _, c := range cases {
		t.Run(c.pkg, func(t *testing.T) {
			// Linux covers the shared graph; per-OS files add only
			// OS-specific leaves, so one host GOOS is enough here.
			d := deps(t, runtime.GOOS, c.pkg)
			for dep := range d {
				if dep == mod+c.pkg {
					continue
				}
				for _, f := range c.forbidden {
					if dep == mod+f || ((f == "" || strings.HasSuffix(f, "/")) && strings.HasPrefix(dep, mod+f)) {
						t.Errorf("%s must not depend on %s", c.pkg, strings.TrimPrefix(dep, mod))
					}
				}
			}
		})
	}
}
