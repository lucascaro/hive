// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// spawnAllowed lists the files that may construct a child process, and
// why. Everything else in this package runs git through gitCmd.
var spawnAllowed = map[string]string{
	"gitcmd.go":     "the hardened git builder itself",
	"gitversion.go": "`git version` probe: no -C, reads no repository",
}

// TestGitOnlyThroughGitCmd: a direct spawn compiles and works, and runs
// with whatever hooks, fsmonitor and diff drivers the repo's config
// names. Nothing but this test stops one coming back.
func TestGitOnlyThroughGitCmd(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	scanned := 0
	var violations []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		if _, ok := spawnAllowed[f]; ok {
			continue
		}
		scanned++
		violations = append(violations, spawnCalls(t, f)...)
	}
	if scanned < 5 {
		t.Fatalf("scanned only %d files; the scan no longer covers the package", scanned)
	}
	for _, v := range violations {
		t.Errorf("child process built outside gitCmd (route it through gitCmd): %s", v)
	}
}

// The scan must catch the shapes it exists for, aliases included.
func TestSpawnCalls_Fixture(t *testing.T) {
	src := `package x
import (
	"os/exec"
	p "github.com/lucascaro/hive/internal/proc"
)
func f() {
	exec.Command("git")
	p.CommandContext(nil, "sh")
	exec.LookPath("git")
}`
	path := filepath.Join(t.TempDir(), "x.go")
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := spawnCalls(t, path); len(got) != 2 {
		t.Fatalf("got %d violations, want 2: %v", len(got), got)
	}
}

// spawnCalls returns every Command/CommandContext call made through an
// os/exec or internal/proc import in file.
func spawnCalls(t *testing.T, file string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := map[string]bool{}
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if path != "os/exec" && path != "github.com/lucascaro/hive/internal/proc" {
			continue
		}
		name := filepath.Base(path)
		if imp.Name != nil {
			name = imp.Name.Name
		}
		pkgs[name] = true
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || !pkgs[id.Name] {
			return true
		}
		if sel.Sel.Name == "Command" || sel.Sel.Name == "CommandContext" {
			out = append(out, fset.Position(call.Pos()).String())
		}
		return true
	})
	return out
}
