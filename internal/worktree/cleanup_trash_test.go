package worktree

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// stubRemoveAll replaces the background delete with one that blocks
// until release closes, and reports each path it was asked to delete.
func stubRemoveAll(t *testing.T) (release chan struct{}, asked chan string) {
	t.Helper()
	release, asked = make(chan struct{}), make(chan string, 4)
	old := removeAll
	removeAll = func(p string) error {
		asked <- p
		<-release
		return os.RemoveAll(p)
	}
	t.Cleanup(func() { removeAll = old })
	return release, asked
}

func worktreeList(t *testing.T, repo string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").CombinedOutput()
	if err != nil {
		t.Fatalf("worktree list: %v\n%s", err, out)
	}
	return string(out)
}

// A slow delete must not hold the path: Cleanup returns with the path
// free and git's entry pruned, the branch can go, and a create at the
// same path (Retry) survives the delete that is still running.
func TestCleanupFreesPathWhileTrashDeleteIsSlow(t *testing.T) {
	skipNoGit(t)
	repo := initRepo(t)
	wt := filepath.Join(repo, ".worktrees", "wt")
	if err := CreateWorktree(context.Background(), repo, "wt", wt); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	release, asked := stubRemoveAll(t)

	if err := Cleanup(repo, wt); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	var trash string
	select {
	case trash = <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("background delete never started")
	}
	if filepath.Dir(trash) != filepath.Dir(wt) || !IsTrash(filepath.Base(trash)) {
		t.Fatalf("background delete of %s, want a trash sibling of %s", trash, wt)
	}
	if _, err := os.Lstat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("path not freed: %v", err)
	}
	if l := worktreeList(t, repo); strings.Contains(l, "/.worktrees/wt\n") {
		t.Fatalf("entry not pruned:\n%s", l)
	}
	if err := DeleteBranch(repo, "wt", true); err != nil {
		t.Fatalf("DeleteBranch while trash delete runs: %v", err)
	}

	// Retry: same path, new worktree, while the old delete still runs.
	if err := CreateWorktree(context.Background(), repo, "wt", wt); err != nil {
		t.Fatalf("re-create at the same path: %v", err)
	}
	close(release)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Lstat(trash); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("trash never deleted")
		}
	}
	if _, err := os.Stat(filepath.Join(wt, ".git")); err != nil {
		t.Fatalf("the re-created worktree was damaged: %v", err)
	}
}

// When the rename fails, Cleanup deletes the path itself, synchronously,
// and never hands the live path to the background delete.
func TestCleanupFallsBackWhenRenameFails(t *testing.T) {
	skipNoGit(t)
	repo := initRepo(t)
	wt := filepath.Join(repo, ".worktrees", "wt")
	if err := CreateWorktree(context.Background(), repo, "wt", wt); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	_, asked := stubRemoveAll(t)
	old := rename
	rename = func(string, string) error { return errors.New("EBUSY") }
	t.Cleanup(func() { rename = old })

	if err := Cleanup(repo, wt); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if _, err := os.Lstat(wt); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fallback left the path: %v", err)
	}
	if l := worktreeList(t, repo); strings.Contains(l, "/.worktrees/wt\n") {
		t.Fatalf("entry not pruned:\n%s", l)
	}
	select {
	case p := <-asked:
		t.Fatalf("background delete ran on %s after a failed rename", p)
	default:
	}
}

func TestRemoveTrashRefusesOtherNames(t *testing.T) {
	dir := t.TempDir()
	keep := filepath.Join(dir, "wt")
	trash := filepath.Join(dir, TrashPrefix+"wt-0000abcd")
	for _, p := range []string{keep, trash} {
		if err := os.MkdirAll(filepath.Join(p, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	RemoveTrash(keep)
	RemoveTrash(trash)
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("non-trash dir removed: %v", err)
	}
	if _, err := os.Stat(trash); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("trash dir survived: %v", err)
	}
}

// waitNoTrash waits for every background delete under dir to finish.
func waitNoTrash(t *testing.T, dir string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		ents, _ := os.ReadDir(dir)
		busy := false
		for _, e := range ents {
			busy = busy || IsTrash(e.Name())
		}
		if !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("trash under %s never deleted", dir)
		}
	}
}

// A fallback that cannot delete the directory must say so, not report
// success with the path still there.
func TestCleanupFallbackReportsASurvivingDir(t *testing.T) {
	skipNoGit(t)
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	repo := initRepo(t)
	wt := filepath.Join(repo, ".worktrees", "wt")
	if err := CreateWorktree(context.Background(), repo, "wt", wt); err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	locked := filepath.Join(wt, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	old := rename
	rename = func(string, string) error { return errors.New("EBUSY") }
	t.Cleanup(func() { rename = old })

	if err := Cleanup(repo, wt); err == nil {
		t.Fatal("Cleanup reported success with the directory still on disk")
	}
	if _, err := os.Stat(locked); err != nil {
		t.Fatalf("precondition: the locked dir should have survived: %v", err)
	}
}

// Only a linked worktree is moved aside. A directory git does not know
// as one keeps the old flow, whose `git worktree remove` reports it.
func TestCleanupDoesNotTrashAStrayDir(t *testing.T) {
	skipNoGit(t)
	repo := initRepo(t)
	stray := filepath.Join(repo, ".worktrees", "stray")
	if err := os.MkdirAll(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	_, asked := stubRemoveAll(t)
	if err := Cleanup(repo, stray); err == nil {
		t.Error("Cleanup of a path git does not know as a worktree returned nil")
	}
	select {
	case p := <-asked:
		t.Fatalf("stray dir was moved aside to %s", p)
	default:
	}
}
