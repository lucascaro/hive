// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Fixed instants. Every mtime a case depends on is pinned with
// os.Chtimes, so nothing here reads the wall clock.
var (
	tOld    = time.Unix(1_600_000_000, 0)
	tEdit   = time.Unix(1_700_000_000, 0)
	tNewer  = time.Unix(1_710_000_000, 0)
	tFuture = time.Unix(4_000_000_000, 0)
)

func pin(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitAt commits everything in repo with a fixed committer date.
func commitAt(t *testing.T, repo, msg string, at time.Time) string {
	t.Helper()
	for _, args := range [][]string{
		{"add", "-A"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", msg},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(), fmt.Sprintf("GIT_COMMITTER_DATE=@%d +0000", at.Unix()))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return revParse(t, repo, "HEAD")
}

// seededRepo is a repo whose tree has nested, top-level and ignored
// paths, committed, with every file and directory pinned to tOld.
func seededRepo(t *testing.T) string {
	t.Helper()
	repo := initRepo(t)
	writeFile(t, filepath.Join(repo, "a", "b", "c.txt"), "c")
	writeFile(t, filepath.Join(repo, "keep", "k.txt"), "k")
	writeFile(t, filepath.Join(repo, "top.txt"), "top")
	writeFile(t, filepath.Join(repo, ".gitignore"), "ign.txt\n")
	commitAt(t, repo, "seed", tOld)
	_ = filepath.Walk(repo, func(p string, _ os.FileInfo, _ error) error {
		if !strings.Contains(p, string(filepath.Separator)+".git") {
			_ = os.Chtimes(p, tOld, tOld)
		}
		return nil
	})
	return repo
}

func TestUncommittedStatusLastEdit(t *testing.T) {
	skipNoGit(t)
	cases := []struct {
		name  string
		setup func(t *testing.T, repo string)
		dirty bool
		want  time.Time
	}{
		{"clean", func(*testing.T, string) {}, false, time.Time{}},
		{"modified tracked file", func(t *testing.T, repo string) {
			writeFile(t, filepath.Join(repo, "top.txt"), "changed")
			pin(t, filepath.Join(repo, "top.txt"), tEdit)
		}, true, tEdit},
		{"untracked file in a new subdirectory", func(t *testing.T, repo string) {
			p := filepath.Join(repo, "new", "dir", "u.txt")
			writeFile(t, p, "u")
			pin(t, p, tEdit)
			pin(t, filepath.Dir(p), tOld)
		}, true, tEdit},
		{"newer ignored file does not count", func(t *testing.T, repo string) {
			writeFile(t, filepath.Join(repo, "top.txt"), "changed")
			pin(t, filepath.Join(repo, "top.txt"), tEdit)
			writeFile(t, filepath.Join(repo, "ign.txt"), "i")
			pin(t, filepath.Join(repo, "ign.txt"), tFuture)
		}, true, tEdit},
		{"deleted file uses its parent directory", func(t *testing.T, repo string) {
			if err := os.Remove(filepath.Join(repo, "a", "b", "c.txt")); err != nil {
				t.Fatal(err)
			}
			pin(t, filepath.Join(repo, "a", "b"), tEdit)
		}, true, tEdit},
		{"deleted directory uses the nearest existing ancestor", func(t *testing.T, repo string) {
			if err := os.RemoveAll(filepath.Join(repo, "a", "b")); err != nil {
				t.Fatal(err)
			}
			pin(t, filepath.Join(repo, "a"), tEdit)
		}, true, tEdit},
		{"deleted top-level file stops at the worktree root", func(t *testing.T, repo string) {
			if err := os.Remove(filepath.Join(repo, "top.txt")); err != nil {
				t.Fatal(err)
			}
			pin(t, repo, tEdit)
			// Escaping the root would read this instead.
			pin(t, filepath.Dir(repo), tFuture)
		}, true, tEdit},
		{"newest of several wins", func(t *testing.T, repo string) {
			writeFile(t, filepath.Join(repo, "top.txt"), "changed")
			pin(t, filepath.Join(repo, "top.txt"), tEdit)
			writeFile(t, filepath.Join(repo, "keep", "k.txt"), "changed")
			pin(t, filepath.Join(repo, "keep", "k.txt"), tNewer)
		}, true, tNewer},
		{"path with a space and a newline", func(t *testing.T, repo string) {
			if runtime.GOOS == "windows" {
				t.Skip("newline in a file name")
			}
			p := filepath.Join(repo, "we ird\nname.txt")
			writeFile(t, p, "x")
			pin(t, p, tEdit)
		}, true, tEdit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := seededRepo(t)
			tc.setup(t, repo)
			dirty, got, err := UncommittedStatus(repo)
			if err != nil {
				t.Fatalf("UncommittedStatus: %v", err)
			}
			if dirty != tc.dirty || !got.Equal(tc.want) {
				t.Fatalf("got (%v, %v), want (%v, %v)", dirty, got, tc.dirty, tc.want)
			}
		})
	}
}

// A rename lists the source path after the destination. The source no
// longer exists, so if it were timed it would fall through to its
// parent directory — pinned newer here, so that mistake shows.
func TestUncommittedStatusRenameIgnoresSource(t *testing.T) {
	repo := seededRepo(t)
	if err := os.Mkdir(filepath.Join(repo, "moved"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "mv", "keep/k.txt", "moved/k.txt")
	writeFile(t, filepath.Join(repo, "keep", "stay.txt"), "s") // keeps keep/ alive
	mustGit(t, repo, "add", "keep/stay.txt")
	pin(t, filepath.Join(repo, "keep", "stay.txt"), tOld)
	pin(t, filepath.Join(repo, "moved", "k.txt"), tEdit)
	pin(t, filepath.Join(repo, "moved"), tOld)
	pin(t, filepath.Join(repo, "keep"), tFuture)

	dirty, got, err := UncommittedStatus(repo)
	if err != nil || !dirty || !got.Equal(tEdit) {
		t.Fatalf("got (%v, %v, %v), want (true, %v, nil)", dirty, got, err, tEdit)
	}
}

func TestParseStatusZ(t *testing.T) {
	out := "R  new/x.txt\x00old/x.txt\x00 M a b.txt\x00?? c\nd.txt\x00C  copy.txt\x00src.txt\x00 D gone.txt\x00"
	got := parseStatusZ(out)
	want := []string{"new/x.txt", "a b.txt", "c\nd.txt", "copy.txt", "gone.txt"}
	if !slices.Equal(got, want) {
		t.Fatalf("parseStatusZ = %q, want %q", got, want)
	}
	if got := parseStatusZ(""); len(got) != 0 {
		t.Fatalf("empty output = %q", got)
	}
}

// A path that cannot be stat'd (not merely gone) is skipped: the edit
// time is display-only and must never surface as an error or hide the
// paths that could be read.
func TestUncommittedStatusSkipsUnstatablePath(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "locked", "x.txt"), "x")
	writeFile(t, filepath.Join(root, "ok.txt"), "ok")
	pin(t, filepath.Join(root, "ok.txt"), tEdit)
	if err := os.Chmod(filepath.Join(root, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "locked"), 0o755) })

	if got := newestEdit(root, []string{"locked/x.txt"}); !got.IsZero() {
		t.Fatalf("unstatable only = %v, want zero", got)
	}
	if got := newestEdit(root, []string{"locked/x.txt", "ok.txt"}); !got.Equal(tEdit) {
		t.Fatalf("with a readable path = %v, want %v", got, tEdit)
	}
	// Paths that try to leave the worktree are never followed.
	if got := newestEdit(root, []string{"../outside", "/etc/passwd"}); !got.IsZero() {
		t.Fatalf("escaping paths = %v, want zero", got)
	}
}

func TestInspectReportsLastEditWithoutChangingTheVerdict(t *testing.T) {
	repo := seededRepo(t)
	wt := WorktreePath(repo, "wip")
	if err := CreateWorktree(t.Context(), repo, "wip", wt); err != nil {
		t.Fatal(err)
	}
	defer Cleanup(repo, wt)

	clean, err := Inspect(repo, wt)
	if err != nil {
		t.Fatal(err)
	}
	if clean.Uncommitted || !clean.LastEdit.IsZero() {
		t.Fatalf("clean worktree: %+v", clean)
	}

	writeFile(t, filepath.Join(wt, "top.txt"), "changed")
	pin(t, filepath.Join(wt, "top.txt"), tEdit)
	dirty, err := Inspect(repo, wt)
	if err != nil {
		t.Fatal(err)
	}
	if !dirty.Uncommitted || !dirty.LastEdit.Equal(tEdit) {
		t.Fatalf("dirty worktree: %+v", dirty)
	}
	// Everything but the edit time is what it was before the field existed.
	dirty.LastEdit, dirty.Uncommitted = time.Time{}, false
	if dirty != clean {
		t.Fatalf("verdict changed: %+v vs %+v", dirty, clean)
	}
}

func TestCommitTimes(t *testing.T) {
	repo := initRepo(t)
	// The first commit's message has blank lines and a body line that
	// looks like a committer header: a parser that splits on lines, or
	// stops at the first blank line, desyncs and misreads the next one.
	writeFile(t, filepath.Join(repo, "one.txt"), "1")
	cmd := exec.Command("git", "-C", repo, "add", "-A")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmd = exec.Command("git", "-C", repo, "-c", "user.email=t@t", "-c", "user.name=t",
		"commit", "-q", "-m", "first\n\nbody paragraph\n\ncommitter x <y> 1 +0000\n\nmore")
	cmd.Env = append(os.Environ(), fmt.Sprintf("GIT_COMMITTER_DATE=@%d +0000", tEdit.Unix()))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	first := revParse(t, repo, "HEAD")
	writeFile(t, filepath.Join(repo, "two.txt"), "2")
	second := commitAt(t, repo, "second", tNewer)
	tree := revParse(t, repo, "HEAD^{tree}")

	got := CommitTimes(repo, []string{
		"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", // absent
		strings.Repeat("0", 40),                    // unborn HEAD
		strings.Repeat("0", 64),                    // unborn HEAD, SHA-256
		"",
		first,
		tree, // not a commit
		strings.ToUpper(second),
		second, // duplicate
	})
	if len(got) != 2 || !got[first].Equal(tEdit) || !got[second].Equal(tNewer) {
		t.Fatalf("CommitTimes = %v, want %s=%v and %s=%v only", got, first, tEdit, second, tNewer)
	}
	if got := CommitTimes(filepath.Join(t.TempDir(), "no-repo"), []string{"", "000"}); len(got) != 0 {
		t.Fatalf("nothing to ask = %v", got)
	}
}

// Thousands of shas go on stdin and the answer is larger than a pipe
// buffer: argv-length and stdin/stdout deadlock regressions both fail
// here (the latter by timing out the bounded git call, not hanging).
func TestCommitTimesManyShas(t *testing.T) {
	repo := initRepo(t)
	want := commitAt(t, repo, "c", tEdit)
	shas := []string{want}
	for i := range 3000 {
		shas = append(shas, fmt.Sprintf("%040x", i+1))
	}
	got := CommitTimes(repo, shas)
	if len(got) != 1 || !got[want].Equal(tEdit) {
		t.Fatalf("CommitTimes over %d shas = %v", len(shas), got)
	}
}

func TestParseCatFileBatch(t *testing.T) {
	commit := func(committer, msg string) string {
		return "tree 4b825dc642cb6eb9a060e54bf8d69288fbee4904\n" +
			"author a <a@a> 1 +0000\n" +
			"committer " + committer + "\n\n" + msg + "\n"
	}
	obj := func(sha, typ, body string) string {
		return fmt.Sprintf("%s %s %d\n%s\n", sha, typ, len(body), body)
	}
	huge := strings.Repeat("x", 70<<10) // over bufio.Scanner's 64K token
	in := "aaaa missing\n" +
		obj("1111", "commit", commit("A > B c <x@y> 1700000000 +0100", "msg\n\ncommitter z <z> 5 +0000")) +
		obj("2222", "tree", "binaryish\x00stuff") +
		obj("3333", "commit", commit("q <q> 1710000000 -0700", huge)) +
		"bbbb missing\n" +
		obj("4444", "commit", commit("r <r> 1600000000 +0000", ""))
	out := map[string]time.Time{}
	parseCatFileBatch(bufio.NewReader(strings.NewReader(in)), out)
	want := map[string]time.Time{"1111": tEdit, "3333": tNewer, "4444": tOld}
	if len(out) != len(want) {
		t.Fatalf("got %v, want %v", out, want)
	}
	for k, v := range want {
		if !out[k].Equal(v) {
			t.Fatalf("%s = %v, want %v (all: %v)", k, out[k], v, out)
		}
	}
}

func TestListBranchesCommitTime(t *testing.T) {
	repo := initRepo(t)
	mustGit(t, repo, "branch", "orphan")
	mustGit(t, repo, "checkout", "-q", "orphan")
	writeFile(t, filepath.Join(repo, "o.txt"), "o")
	commitAt(t, repo, "orphan work", tEdit)
	mustGit(t, repo, "checkout", "-q", "main")

	list, err := ListBranches(repo)
	if err != nil {
		t.Fatal(err)
	}
	if b := findBranch(list, "orphan"); b == nil || !b.CommitTime.Equal(tEdit) {
		t.Fatalf("batched path: %+v", b)
	}
	// No base: the un-batched format, which must carry the same field.
	list, err = forEachBranch(repo, "")
	if err != nil {
		t.Fatal(err)
	}
	if b := findBranch(list, "orphan"); b == nil || !b.CommitTime.Equal(tEdit) {
		t.Fatalf("fallback path: %+v", b)
	}
}

// A warning git prints on stderr during a successful status is not a
// dirty path: only stdout carries the answer. A failing status still
// reports git's own stderr in the error.
func TestUncommittedStatusReadsStdoutOnly(t *testing.T) {
	skipNoGit(t)
	repo := initRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'warning: noisy but successful' >&2\nexec '" + realGit + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dirty, last, err := UncommittedStatus(repo)
	if err != nil || dirty || !last.IsZero() {
		t.Fatalf("clean worktree with stderr warning: got (%v, %v, %v), want (false, zero, nil)", dirty, last, err)
	}

	notRepo := t.TempDir()
	if _, _, err := UncommittedStatus(notRepo); err == nil || !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("failing status: err = %v, want git's stderr in it", err)
	}
}

// Past the cap, only the first maxEditStats paths are read: a newer
// path beyond it is not seen.
func TestNewestEditCapsStatCalls(t *testing.T) {
	root := t.TempDir()
	for name, at := range map[string]time.Time{"a": tOld, "b": tEdit, "c": tFuture} {
		writeFile(t, filepath.Join(root, name), name)
		pin(t, filepath.Join(root, name), at)
	}
	prev := maxEditStats
	maxEditStats = 2
	t.Cleanup(func() { maxEditStats = prev })
	if got := newestEdit(root, []string{"a", "b", "c"}); !got.Equal(tEdit) {
		t.Fatalf("capped newestEdit = %v, want %v", got, tEdit)
	}
	maxEditStats = 3
	if got := newestEdit(root, []string{"a", "b", "c"}); !got.Equal(tFuture) {
		t.Fatalf("uncapped newestEdit = %v, want %v", got, tFuture)
	}
}
