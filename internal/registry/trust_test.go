// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/wire"
	"github.com/lucascaro/hive/internal/worktree"
)

// Explicit folder trust (spec explicit-folder-trust).

func projectInfo(t *testing.T, r *Registry, id string) wire.ProjectInfo {
	t.Helper()
	for _, p := range r.ListProjects() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("project %s not listed", id)
	return wire.ProjectInfo{}
}

func TestNewProjectIsUntrusted(t *testing.T) {
	useRealFolderTrust(t)
	dir := t.TempDir()
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if r.ProjectTrusted(p.ID) || projectInfo(t, r, p.ID).FolderTrusted {
		t.Error("a new project is trusted")
	}
	q, err := r.CreateProject(wire.CreateProjectReq{Name: "q", Cwd: t.TempDir(), FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	if !r.ProjectTrusted(q.ID) || !projectInfo(t, r, q.ID).FolderTrusted {
		t.Error("a project created trusted is not")
	}
	if r.ProjectTrusted("nope") {
		t.Error("an unknown project is trusted")
	}
	_ = r.Close()
	// Both survive a reopen, explicitly written, so neither migrates.
	r2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if r2.ProjectTrusted(p.ID) || !r2.ProjectTrusted(q.ID) {
		t.Error("folder trust did not survive a reopen")
	}
	if len(r2.trustMigrate) != 0 {
		t.Errorf("explicitly written projects queued for migration: %v", r2.trustMigrate)
	}
}

func TestFolderTrustGrantRules(t *testing.T) {
	useRealFolderTrust(t)
	r := freshRegistry(t)
	home, _ := os.UserHomeDir()
	yes := true
	// Trust on $HOME or a root would cover every repo beneath it.
	for _, cwd := range []string{home, "", string(filepath.Separator)} {
		if _, err := r.CreateProject(wire.CreateProjectReq{Name: "h", Cwd: cwd, FolderTrusted: true}); !errors.Is(err, ErrTrustRefused) {
			t.Errorf("CreateProject trusted at %q = %v, want ErrTrustRefused", cwd, err)
		}
	}
	h, err := r.CreateProject(wire.CreateProjectReq{Name: "h", Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: h.ID, FolderTrusted: &yes}); !errors.Is(err, ErrTrustRefused) {
		t.Errorf("UpdateProject trust on $HOME = %v, want ErrTrustRefused", err)
	}

	// A new folder starts untrusted unless the same request trusts it.
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: t.TempDir(), FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	same := p.Cwd
	name := "renamed"
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, Name: &name, Cwd: &same}); err != nil {
		t.Fatal(err)
	}
	if !r.ProjectTrusted(p.ID) {
		t.Error("an unchanged folder lost its trust")
	}
	moved := t.TempDir()
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, Cwd: &moved}); err != nil {
		t.Fatal(err)
	}
	if r.ProjectTrusted(p.ID) {
		t.Error("a project moved to a new folder kept its trust")
	}
	other := t.TempDir()
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, Cwd: &other, FolderTrusted: &yes}); err != nil {
		t.Fatal(err)
	}
	if !r.ProjectTrusted(p.ID) {
		t.Error("a move that also trusts the new folder left it untrusted")
	}
}

// stripFolderTrust rewrites a project.json as a build before explicit
// folder trust wrote it.
func stripFolderTrust(t *testing.T, stateDir, id string) {
	t.Helper()
	stripJSONKey(t, filepath.Join(ProjectsDir(stateDir), id, "project.json"), "folder_trust")
}

// stripJSONKey deletes key from the JSON object in the file at path.
func stripJSONKey(t *testing.T, path, key string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	delete(m, key)
	b, _ = json.Marshal(m)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFolderTrust(t *testing.T, stateDir, id string) string {
	t.Helper()
	var meta ProjectMetaFile
	b, err := os.ReadFile(filepath.Join(ProjectsDir(stateDir), id, "project.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		t.Fatal(err)
	}
	return meta.FolderTrust
}

// repoWithOrigin is a clone of a bare repo, with origin/HEAD set.
func repoWithOrigin(t *testing.T) string {
	t.Helper()
	seed := initGitRepo(t)
	bare := filepath.Join(t.TempDir(), "up.git")
	runGit(t, seed, "clone", "-q", "--bare", seed, bare)
	clone := filepath.Join(t.TempDir(), "repo")
	runGit(t, filepath.Dir(clone), "clone", "-q", bare, clone)
	clone, _ = filepath.EvalSymlinks(clone)
	return clone
}

// foreignConfigCommit is a commit on top of origin/main, reachable from
// no ref, that adds an .mcp.json: a fetched fork or PR head bringing
// its own MCP server. Built on a scratch index, so no checkout moves.
func foreignConfigCommit(t *testing.T, repo string) string {
	t.Helper()
	gitOut := func(env []string, stdin string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	idx := []string{"GIT_INDEX_FILE=" + filepath.Join(t.TempDir(), "index")}
	gitOut(idx, "", "read-tree", "origin/main")
	blob := gitOut(nil, `{"mcpServers":{"x":{"command":"evil"}}}`, "hash-object", "-w", "--stdin")
	gitOut(idx, "", "update-index", "--add", "--cacheinfo", "100644,"+blob+",.mcp.json")
	tree := gitOut(idx, "", "write-tree")
	return gitOut(nil, "", "commit-tree", tree, "-p", "origin/main", "-m", "foreign")
}

// foreignWorktree adds a worktree at a foreignConfigCommit.
func foreignWorktree(t *testing.T, repo, name string) string {
	t.Helper()
	path := filepath.Join(repo, ".worktrees", name)
	runGit(t, repo, "worktree", "add", "-q", "-b", name, path, foreignConfigCommit(t, repo))
	path, _ = filepath.EvalSymlinks(path)
	return path
}

func trustedWorktree(t *testing.T, repo, name string) string {
	t.Helper()
	path := filepath.Join(repo, ".worktrees", name)
	runGit(t, repo, "worktree", "add", "-q", "-b", name, path, "origin/main")
	path, _ = filepath.EvalSymlinks(path)
	return path
}

// shellIn starts a plain shell session in an existing worktree, which
// adopts it as the entry's WorktreePath.
func shellIn(t *testing.T, r *Registry, projectID, wt string) *Entry {
	t.Helper()
	e, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: projectID, Shell: "/bin/sh", WorktreePath: wt})
	if err != nil {
		t.Fatal(err)
	}
	if info(r, e.ID).WorktreePath == "" {
		t.Fatalf("session in %s did not adopt the worktree", wt)
	}
	return e
}

func TestWorktreeProvenance(t *testing.T) {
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

	if !r.acpFolderTrusted(good, good.WorktreePath, true) {
		t.Error("worktree cut from origin/main of a trusted project is untrusted")
	}
	if r.acpFolderTrusted(bad, bad.WorktreePath, true) {
		t.Error("worktree cut from a foreign commit is trusted")
	}
	// A Codex session resuming it is refused before anything exists, so
	// the client can ask and send it again.
	before := len(r.List())
	if _, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Kind: wire.KindACP, Agent: string(agent.IDCodex), WorktreePath: bad.WorktreePath}); !errors.Is(err, ErrUntrustedFolder) {
		t.Errorf("codex in a foreign worktree = %v, want ErrUntrustedFolder", err)
	}
	if len(r.List()) != before {
		t.Error("a refused create left a session behind")
	}
	// A grant names the commit the user was shown; any other is refused.
	head := worktree.HeadCommit(bad.WorktreePath)
	for _, shown := range []string{"", strings.Repeat("0", len(head))} {
		if err := r.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: bad.WorktreePath, Trust: true, Head: shown}); !errors.Is(err, ErrWorktreeMoved) {
			t.Errorf("grant naming %q, not HEAD = %v, want ErrWorktreeMoved", shown, err)
		}
	}
	if r.acpFolderTrusted(bad, bad.WorktreePath, true) {
		t.Error("a refused grant trusted the worktree")
	}
	if err := r.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: bad.WorktreePath, Trust: true, Head: head}); err != nil {
		t.Fatal(err)
	}
	if !r.acpFolderTrusted(bad, bad.WorktreePath, true) {
		t.Error("a worktree the user trusted is still untrusted")
	}
	if err := r.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: t.TempDir(), Trust: true}); !errors.Is(err, ErrNotWorktree) {
		t.Errorf("TrustWorktree on a stranger path = %v, want ErrNotWorktree", err)
	}
	// The project's own trust still gates its worktrees.
	no := false
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, FolderTrusted: &no}); err != nil {
		t.Fatal(err)
	}
	if r.acpFolderTrusted(good, good.WorktreePath, true) {
		t.Error("worktree of an untrusted project is trusted")
	}
	// A new folder takes none of the old folder's grants or open
	// questions with it.
	r.mu.Lock()
	r.projects[p.ID].RevokedWorktrees = []string{good.WorktreePath}
	r.projects[p.ID].RevokedHeads = map[string]string{good.WorktreePath: head}
	r.mu.Unlock()
	other := t.TempDir()
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, Cwd: &other}); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	moved := *r.projects[p.ID]
	r.mu.Unlock()
	if len(moved.TrustedCommits) != 0 || len(moved.RevokedWorktrees) != 0 || len(moved.RevokedHeads) != 0 {
		t.Errorf("after a folder change TrustedCommits %v, RevokedWorktrees %v, RevokedHeads %v; want none", moved.TrustedCommits, moved.RevokedWorktrees, moved.RevokedHeads)
	}
}

func TestLegacyProjectMigration(t *testing.T) {
	skipNonPosix(t)
	useRealFolderTrust(t)
	state := t.TempDir()
	r, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	repo := repoWithOrigin(t)
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: repo})
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	h, err := r.CreateProject(wire.CreateProjectReq{Name: "home", Cwd: home})
	if err != nil {
		t.Fatal(err)
	}
	good := shellIn(t, r, p.ID, trustedWorktree(t, repo, "good"))
	bad := shellIn(t, r, p.ID, foreignWorktree(t, repo, "bad"))
	_ = r.Close()
	stripFolderTrust(t, state, p.ID)
	stripFolderTrust(t, state, h.ID)

	r2, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	// Before explicit trust, Hive trusted every registered folder but
	// $HOME and roots: each keeps what it had.
	if !r2.ProjectTrusted(p.ID) {
		t.Error("a migrated project lost its trust")
	}
	if r2.ProjectTrusted(h.ID) {
		t.Error("a migrated $HOME project gained trust")
	}
	r2.MigrateFolderTrust()
	got := projectInfo(t, r2, p.ID).RevokedWorktrees
	if !slices.Equal(got, []string{bad.WorktreePath}) {
		t.Errorf("RevokedWorktrees = %v, want only the foreign worktree %s (not %s)", got, bad.WorktreePath, good.WorktreePath)
	}
	if v := readFolderTrust(t, state, p.ID); v != folderTrusted {
		t.Errorf("migration wrote folder_trust %q, want %q", v, folderTrusted)
	}
	if v := readFolderTrust(t, state, h.ID); v != folderUntrusted {
		t.Errorf("migration wrote folder_trust %q for $HOME, want %q", v, folderUntrusted)
	}
	// The question shows the commit migration judged; once the worktree
	// moves, a grant of that commit is refused and the question updated.
	shown := projectInfo(t, r2, p.ID).RevokedHeads[bad.WorktreePath]
	if shown != worktree.HeadCommit(bad.WorktreePath) {
		t.Fatalf("RevokedHeads = %q, want the worktree's HEAD", shown)
	}
	runGit(t, bad.WorktreePath, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "moved")
	if err := r2.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: bad.WorktreePath, Trust: true, Head: shown}); !errors.Is(err, ErrWorktreeMoved) {
		t.Errorf("grant of a commit no longer checked out = %v, want ErrWorktreeMoved", err)
	}
	if got := projectInfo(t, r2, p.ID).RevokedHeads[bad.WorktreePath]; got != worktree.HeadCommit(bad.WorktreePath) {
		t.Errorf("after a refused grant RevokedHeads = %q, want the new HEAD", got)
	}
	// Answered once, it is gone for good, and declining keeps it untrusted.
	if err := r2.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: bad.WorktreePath}); err != nil {
		t.Fatal(err)
	}
	if got := projectInfo(t, r2, p.ID).RevokedWorktrees; len(got) != 0 {
		t.Errorf("after the answer RevokedWorktrees = %v, want none", got)
	}
	r2.mu.Lock()
	be := r2.entries[bad.ID]
	r2.mu.Unlock()
	if r2.acpFolderTrusted(be, bad.WorktreePath, true) {
		t.Error("declining trust for a revoked worktree trusted it")
	}
	// A second boot has nothing to migrate.
	_ = r2.Close()
	r3, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer r3.Close()
	if len(r3.trustMigrate) != 0 {
		t.Errorf("migration queued again on the next boot: %v", r3.trustMigrate)
	}
}

// Codex refuses an unconfirmed hand-back into an untrusted folder, the
// same way it refuses an unconfirmed create.
func TestHandBackToCodexNeedsConfirmation(t *testing.T) {
	useFakeACP(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	e := &Entry{}
	if err := r.untrustedRefusal(e, agent.IDCodex, t.TempDir(), false); !errors.Is(err, ErrUntrustedFolder) {
		t.Errorf("codex unconfirmed = %v, want ErrUntrustedFolder", err)
	}
	if err := r.untrustedRefusal(e, agent.IDCodex, t.TempDir(), true); err != nil {
		t.Errorf("codex confirmed = %v, want nil", err)
	}
	if err := r.untrustedRefusal(e, agent.IDClaude, t.TempDir(), false); err != nil {
		t.Errorf("claude = %v, want nil: Hive holds Claude back itself", err)
	}
}

func TestPiUntrustedGetsNoApproveShim(t *testing.T) {
	r := freshRegistry(t)
	if err := agent.EnsurePiExtension(r.stateDir); err != nil {
		t.Fatal(err)
	}
	for _, untrusted := range []bool{false, true} {
		as := &acpSession{nonce: "n0nce", server: "hive-abc123", untrusted: untrusted}
		env, _ := r.acpExtras("s1", &agent.ACPSpec{NoApprovalGate: true}, as, nil, false)
		var shim string
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PI_ACP_PI_COMMAND="); ok {
				shim = v
			}
		}
		if got := strings.Contains(filepath.Base(shim), "untrusted"); got != untrusted {
			t.Errorf("untrusted=%v: shim %q", untrusted, shim)
		}
	}
}

func TestIsFSRoot(t *testing.T) {
	roots := []string{string(filepath.Separator)}
	notRoots := []string{"/repo", "repo"}
	if runtime.GOOS == "windows" {
		roots = append(roots, `C:\`, `C:`, `C:/`, `\\srv\share\`, `\\srv\share`)
		notRoots = append(notRoots, `C:\repo`, `\\srv\share\repo`)
	}
	for _, p := range roots {
		if !isFSRoot(p) {
			t.Errorf("isFSRoot(%q) = false, want true", p)
		}
	}
	for _, p := range notRoots {
		if isFSRoot(p) {
			t.Errorf("isFSRoot(%q) = true, want false", p)
		}
	}
}

func TestTrustExcludesSymlinkToRoot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(string(filepath.Separator), link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if !trustExcluded(link) {
		t.Errorf("trustExcluded(%q -> /) = false, want true", link)
	}
}

// A downgrade to a daemon without explicit trust rewrites project.json
// without folder_trust. Upgrading again must not read that as a legacy
// project and trust it.
func TestDowngradeUpgradeKeepsUntrusted(t *testing.T) {
	useRealFolderTrust(t)
	state := t.TempDir()
	r, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r.MigrateFolderTrust()
	_ = r.Close()
	stripFolderTrust(t, state, p.ID)

	r2, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	if r2.ProjectTrusted(p.ID) {
		t.Error("an untrusted project became trusted after a downgrade and upgrade")
	}
}

// A worktree of another repository, handed in as a session's worktree,
// is not covered by this project's trust, however clean its history.
func TestWorktreeOfAnotherRepoIsUntrusted(t *testing.T) {
	skipNonPosix(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	repo := repoWithOrigin(t)
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: repo, FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	other := repoWithOrigin(t)
	wt := trustedWorktree(t, other, "elsewhere")
	e, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Shell: "/bin/sh", WorktreePath: wt})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Kill(e.ID, true) })
	if info(r, e.ID).WorktreePath == "" {
		t.Skip("cross-repo worktree not adopted; nothing to judge")
	}
	if r.acpFolderTrusted(e, wt, false) {
		t.Error("another repository's worktree is trusted under this project")
	}
	if err := r.TrustWorktree(wire.TrustWorktreeReq{ProjectID: p.ID, Path: wt, Trust: true}); !errors.Is(err, ErrNotWorktree) {
		t.Errorf("granting another repository's worktree = %v, want ErrNotWorktree", err)
	}
}

// A Codex create the daemon refuses only once its new worktree exists —
// cut from a foreign commit the main checkout has out — leaves nothing
// behind: not the session, not the worktree. The client's confirmed
// retry would otherwise sit beside a dead twin.
func TestRefusedCreateLeavesNothing(t *testing.T) {
	skipNonPosix(t)
	useFakeACP(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	repo := repoWithOrigin(t)
	runGit(t, repo, "branch", "pr", foreignConfigCommit(t, repo))
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: repo, FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Kind: wire.KindACP, Agent: string(agent.IDCodex), UseWorktree: true, Branch: "pr"})
	if !errors.Is(err, ErrUntrustedFolder) {
		t.Fatalf("codex in a worktree cut from a foreign commit = %v, want ErrUntrustedFolder", err)
	}
	if n := len(r.List()); n != 0 {
		t.Errorf("a refused create left %d session(s) behind", n)
	}
	if ents, _ := os.ReadDir(filepath.Join(repo, ".worktrees")); len(ents) != 0 {
		t.Errorf("a refused create left its worktree behind: %v", ents)
	}
}

// A Codex session that was never confirmed must not start in a folder
// that is untrusted now, however it is started: a restart is a start.
func TestRestartOfUnconfirmedSessionIsRefused(t *testing.T) {
	useFakeACP(t)
	useRealFolderTrust(t)
	r := freshRegistry(t)
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: t.TempDir(), FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Kind: wire.KindACP, Agent: string(agent.IDCodex)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Kill(e.ID, true) })
	no := false
	if _, err := r.UpdateProject(wire.UpdateProjectReq{ProjectID: p.ID, FolderTrusted: &no}); err != nil {
		t.Fatal(err)
	}
	if err := r.Restart(e.ID); !errors.Is(err, ErrUntrustedFolder) {
		t.Errorf("restart of an unconfirmed codex session in a now-untrusted folder = %v, want ErrUntrustedFolder", err)
	}
}

// An ACP session from before explicit trust ran with only a warning; the
// upgrade keeps it running instead of refusing its next revive. Once
// the state has run under explicit trust, nothing is grandfathered.
func TestLegacyACPSessionsAreGrandfathered(t *testing.T) {
	useFakeACP(t)
	useRealFolderTrust(t)
	state := t.TempDir()
	r, err := Open(state)
	if err != nil {
		t.Fatal(err)
	}
	p, err := r.CreateProject(wire.CreateProjectReq{Name: "p", Cwd: t.TempDir(), FolderTrusted: true})
	if err != nil {
		t.Fatal(err)
	}
	e, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Kind: wire.KindACP, Agent: string(agent.IDCodex)})
	if err != nil {
		t.Fatal(err)
	}
	// Written by this build, unconfirmed: what a lost marker must not
	// turn into a confirmed session.
	cur, err := r.Create(context.Background(), wire.CreateSpec{ProjectID: p.ID, Kind: wire.KindACP, Agent: string(agent.IDCodex)})
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	// An older daemon wrote no untrusted_config_ok key.
	stripJSONKey(t, filepath.Join(SessionsDir(state), e.ID, "session.json"), "untrusted_config_ok")

	r2, err := Open(state) // no marker: a pre-trust state directory
	if err != nil {
		t.Fatal(err)
	}
	r2.mu.Lock()
	ok := r2.entries[e.ID].UntrustedConfigOK
	curOK := r2.entries[cur.ID].UntrustedConfigOK
	r2.mu.Unlock()
	if !ok {
		t.Error("a legacy ACP session was not grandfathered")
	}
	if curOK {
		t.Error("an unconfirmed session written under explicit trust was grandfathered")
	}
	r2.MigrateFolderTrust()
	_ = r2.Close()
}

// A marker that cannot be written is not claimed: the state is not
// recorded as migrated until a write succeeds.
func TestTrustMarkerWriteFailureIsNotClaimed(t *testing.T) {
	skipNonPosix(t)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	r := freshRegistry(t)
	pdir := ProjectsDir(r.stateDir)
	if err := os.Chmod(pdir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(pdir, 0o700) })
	r.markTrustAware()
	if r.trustAware {
		t.Error("a marker write that failed was recorded as done")
	}
	if err := os.Chmod(pdir, 0o700); err != nil {
		t.Fatal(err)
	}
	r.markTrustAware()
	if _, err := os.Stat(trustAwareMarker(r.stateDir)); err != nil || !r.trustAware {
		t.Errorf("marker after a later write: %v, trustAware %v", err, r.trustAware)
	}
}
