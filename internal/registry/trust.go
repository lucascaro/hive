// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"errors"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/wire"
	"github.com/lucascaro/hive/internal/worktree"
)

// Folder trust (spec explicit-folder-trust). Whether a folder's own
// agent config may run — Claude's .claude hooks, .mcp.json servers and
// apiKeyHelper, Codex's and Pi's folder config — is a per-project
// setting the user chooses, off by default. A worktree inherits it only
// when its agent config on disk equals a trusted commit's: its
// merge-base with the project's default ref, or a commit the user
// granted that HEAD descends from (worktree.FromTrusted, over
// configSurface).
//
// This guards against untrusted repository content (a fetched fork, a
// PR head, a branch reset onto foreign history), not against a local
// actor with a shell, who could as easily git update-ref the remote ref
// or edit ~/.claude. It is judged when an agent starts; a write between
// the check and the adapter reading its config is not seen.
//
// ACP sessions are why this exists: Claude's PTY asks before it trusts
// a folder, an ACP session never does, so the daemon decides. The same
// setting gates repo-local git config the daemon would otherwise run
// (spec repo-local-git-exec-keys), through ProjectTrusted.

const (
	folderTrusted   = "trusted"
	folderUntrusted = "untrusted"
	// maxTrustedCommits bounds Project.TrustedCommits; the oldest grant
	// is dropped first. ponytail: a cap, not a policy — a user granting
	// hundreds of worktrees has outgrown per-commit grants.
	maxTrustedCommits = 256
)

var (
	// ErrTrustRefused: a grant on a folder Hive will not trust (empty,
	// $HOME, a filesystem root), where trust would cover every repo
	// beneath it.
	ErrTrustRefused = errors.New("registry: Hive does not trust a home or root folder; give the project its own repository folder")
	// ErrUntrustedFolder: a Codex or Pi ACP start in an untrusted folder
	// without the user's confirmation. Their adapters run the folder's
	// config whatever Hive decides.
	ErrUntrustedFolder = errors.New("registry: this folder isn't trusted, and this agent runs its config anyway; confirm to start it")
	// ErrNotWorktree: TRUST_WORKTREE named a path that is not one of
	// the project's worktrees.
	ErrNotWorktree = errors.New("registry: not a worktree of this project")
	// ErrWorktreeMoved: a TRUST_WORKTREE grant named a commit that is
	// no longer checked out, so the user was shown something else.
	ErrWorktreeMoved = errors.New("registry: the worktree has moved to another commit since you were asked; review it again")
)

func folderTrustOf(on bool) string {
	if on {
		return folderTrusted
	}
	return folderUntrusted
}

// trustExcluded reports a project folder trust can never cover: none,
// $HOME (where the default project is usually rooted) or a filesystem
// root. Trusting one would trust every clone beneath it under the
// worktree rule, and an ACP session's exact-match rule would make it
// look narrower than it is.
func trustExcluded(cwd string) bool {
	if cwd == "" || isFSRoot(cwd) {
		return true
	}
	// A symlink to a root is a root ("/Volumes/Macintosh HD" is "/").
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil && isFSRoot(resolved) {
		return true
	}
	home, _ := os.UserHomeDir()
	return home != "" && agent.SamePath(cwd, home)
}

// isFSRoot reports a filesystem root on the host OS: "/", and on
// Windows also "C:\\", a bare drive ("C:"), the current drive's root
// ("\\") and a UNC share root.
func isFSRoot(p string) bool {
	c := filepath.Clean(p)
	return filepath.Dir(c) == c || filepath.VolumeName(c) == c
}

// trusted reports whether the project's folder is trusted. Caller
// holds r.mu.
func (p *Project) trusted() bool {
	return p.FolderTrust == folderTrusted && !trustExcluded(p.Cwd)
}

// projectFromMeta builds a loaded project. A project.json without
// folder_trust predates the setting: it keeps the trust it had (Hive
// trusted every registered folder but the excluded ones), and is
// queued for MigrateFolderTrust, which checks its worktrees and writes
// the field back.
func (r *Registry) projectFromMeta(meta ProjectMetaFile, order int) *Project {
	p := &Project{
		ID: meta.ID, Name: meta.Name, Color: meta.Color, Cwd: meta.Cwd,
		Order: order, Created: meta.Created,
		WorktreeLabels: meta.WorktreeLabels, RunWorktreeHooks: meta.RunWorktreeHooks,
		FolderTrust: meta.FolderTrust, TrustedCommits: meta.TrustedCommits,
		RevokedWorktrees: meta.RevokedWorktrees, RevokedHeads: meta.RevokedHeads,
	}
	switch p.FolderTrust {
	case folderTrusted, folderUntrusted:
	case "":
		if r.trustAware {
			// This state has run under explicit trust, so the field was
			// dropped by an older daemon (a downgrade) or never written
			// by one: not a legacy project, and not trusted.
			p.FolderTrust = folderUntrusted
			break
		}
		p.FolderTrust = folderTrustOf(!trustExcluded(p.Cwd))
		r.trustMigrate = append(r.trustMigrate, p.ID)
	default:
		// A value this build does not know: the safe reading.
		p.FolderTrust = folderUntrusted
	}
	return p
}

// ProjectTrusted reports whether the user trusts project id's folder.
// It reads persisted state only and runs no git, so it is cheap enough
// to ask before every daemon git call. Git config is shared by a
// repo's main checkout and all its worktrees, so this — not a
// worktree's provenance — is the gate for repo-local git config.
// Unknown ids are untrusted. Must not be called with r.mu held.
func (r *Registry) ProjectTrusted(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.projects[id]
	return ok && p.trusted()
}

// hiveFolderTrust decides cwd for entry e from Hive's own state. owned
// is true when cwd is a folder Hive answers for — exactly a project's
// folder (the entry's own project first), or the entry's own worktree —
// and then trusted is the user's setting, with the worktree also
// passing the provenance rule. Anything else is not owned, and the
// caller may fall back to the agent's own trust store. Exact matches
// only: an ancestor match would trust every clone under a project
// rooted high up. Runs git for a worktree; must not hold r.mu.
func (r *Registry) hiveFolderTrust(e *Entry, cwd string) (owned, trusted bool) {
	r.mu.Lock()
	own := r.projects[e.ProjectID]
	candidates := make([]*Project, 0, len(r.projects))
	if own != nil {
		candidates = append(candidates, own)
	}
	for _, p := range r.projects {
		if p != own {
			candidates = append(candidates, p)
		}
	}
	for _, p := range candidates {
		if !trustExcluded(p.Cwd) && agent.SamePath(p.Cwd, cwd) {
			t := p.trusted()
			r.mu.Unlock()
			return true, t
		}
	}
	if own == nil || e.WorktreePath == "" || !agent.SamePath(e.WorktreePath, cwd) {
		r.mu.Unlock()
		return false, false
	}
	if !own.trusted() {
		r.mu.Unlock()
		return true, false
	}
	granted := slices.Clone(own.TrustedCommits)
	projectCwd := own.Cwd
	r.mu.Unlock()
	return true, worktreeTrusted(projectCwd, cwd, granted)
}

// worktreeTrusted applies the provenance rule to the worktree at wtPath
// of the project rooted at projectCwd. The worktree must belong to the
// project's own repository: a client can hand any path as a session's
// worktree, and another repo's history proves nothing about this one.
// Runs git; must not hold r.mu.
func worktreeTrusted(projectCwd, wtPath string, granted []string) bool {
	if !sameRepo(projectCwd, wtPath) {
		return false
	}
	return worktree.FromTrusted(wtPath, granted, configSurface())
}

// agentConfigSurface is, per agent, the repo-root files and folders
// whose content runs as that agent's project config: hooks, MCP
// servers, extensions, settings that execute commands. A worktree is
// trusted only while these match trusted history (worktree.FromTrusted).
// CLAUDE.md and AGENTS.md are deliberately absent: they are prompt text,
// which cannot run anything without the agent's own permission flow,
// and agents edit them routinely. Repo git config and git hooks are the
// git-exec-keys follow-up's (ProjectTrusted), not this table's.
// .claude counts at any depth (worktree.AnyDepth): Claude loads skills,
// which can declare hooks, from a subfolder's .claude/skills once it
// works there. .agents is the shared skills folder (.agents/skills:
// Codex, Gemini, Pi; .agents/plugins/marketplace.json: Codex), and
// Codex also reads a marketplace from .claude-plugin. Sources are in
// the plan's decision log.
//
// Known gaps, by decision: config in the surface that points outside
// it (Pi's .pi/settings.json extension and skill paths, the plugin
// folders a Codex marketplace names) is trusted by its pointer, not
// its target's content; Gemini's .env, read from the cwd up to the
// repo root, is left out, since a worktree with a copied .env would
// lose trust.
var agentConfigSurface = map[agent.ID][]string{
	agent.IDClaude: {worktree.AnyDepth + ".claude", ".mcp.json"},
	agent.IDCodex:  {".codex", ".agents", ".claude-plugin"},
	agent.IDPi:     {".pi", ".agents"},
	agent.IDGemini: {".gemini", ".agents"},
}

// configSurface is every agent's surface together, sorted: a folder's
// trust does not depend on which agent asks, and a session can be
// handed from one kind to another.
func configSurface() []string {
	var out []string
	for _, paths := range agentConfigSurface {
		out = append(out, paths...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// sameRepo reports whether a and b share a git common dir. Either one
// unreadable is false.
func sameRepo(a, b string) bool {
	ca, err := worktree.CommonDir(a)
	if err != nil {
		return false
	}
	cb, err := worktree.CommonDir(b)
	return err == nil && agent.SamePath(ca, cb)
}

// acpTrustForTest, when set, decides folder trust in place of the real
// check, so the many tests that drive a fake adapter in a temp dir do not
// each have to register it as a trusted project.
var acpTrustForTest func(cwd string) bool

// acpFolderTrusted reports whether e may run cwd's project-scoped agent
// config. For a folder Hive answers for, the project's setting decides.
// Otherwise claudeStore lets Claude's own trust store (~/.claude.json)
// vouch for it, which is meaningful only for Claude. Re-evaluated at
// every start, never cached: a grant or a revocation applies on the
// next start. Must not be called with r.mu held.
func (r *Registry) acpFolderTrusted(e *Entry, cwd string, claudeStore bool) bool {
	if acpTrustForTest != nil {
		return acpTrustForTest(cwd)
	}
	if owned, trusted := r.hiveFolderTrust(e, cwd); owned {
		return trusted
	}
	if claudeStore {
		if home, err := os.UserHomeDir(); err == nil && agent.ClaudeFolderTrusted(agent.ClaudeStatePath(home), cwd) {
			return true
		}
	}
	return false
}

// createTrusted is the check a create makes before anything exists:
// the project must be trusted and, when the session resumes an
// existing worktree, that worktree must pass the provenance rule. A new
// worktree is judged again when the adapter starts (finishCreateACP),
// since what it will be cut from is not known yet. Runs git for an
// existing worktree; must not hold r.mu.
func (r *Registry) createTrusted(p createPlan, spec wire.CreateSpec) bool {
	if acpTrustForTest != nil {
		return acpTrustForTest(p.cwd)
	}
	if !r.ProjectTrusted(p.projectID) {
		return false
	}
	if spec.WorktreePath == "" {
		return true
	}
	return r.acpFolderTrusted(&Entry{ProjectID: p.projectID, WorktreePath: spec.WorktreePath}, spec.WorktreePath, false)
}

// needsUntrustedConfirm reports an agent whose ACP adapter runs a
// folder's config whatever Hive decides, so starting it in an
// untrusted folder takes the user's confirmation. Codex's adapter
// marks every cwd trusted; Pi honours --no-approve only from 0.79 on,
// and Hive cannot tell which Pi is installed.
func needsUntrustedConfirm(id agent.ID) bool {
	return id == agent.IDCodex || id == agent.IDPi
}

// TrustWorktree records the user's answer for a worktree of project
// projectID. trust records req.Head, the commit the user was shown, as
// one the project trusts (worktree.FromTrusted); it must still be what
// is checked out, or the grant is refused with ErrWorktreeMoved and the
// row's RevokedHeads updated so the question shows the new commit.
// Either accepted answer clears path from the project's
// RevokedWorktrees. path must be a session's worktree in the project or
// one migration listed.
func (r *Registry) TrustWorktree(req wire.TrustWorktreeReq) error {
	r.mu.Lock()
	p, ok := r.projects[req.ProjectID]
	if !ok {
		r.mu.Unlock()
		return ErrProjectNotFound
	}
	known := slices.Contains(p.RevokedWorktrees, req.Path)
	for _, e := range r.entries {
		if e.ProjectID == p.ID && e.WorktreePath != "" && e.WorktreePath == req.Path {
			known = true
		}
	}
	projectCwd := p.Cwd
	r.mu.Unlock()
	// Only the project's own repository: granting another repo's commit
	// here would vouch for history this project never saw.
	if !known || !sameRepo(projectCwd, req.Path) {
		return ErrNotWorktree
	}
	base := ""
	if req.Trust {
		r.gitMu.Lock()
		// The grant pins what is checked out now: this commit, and
		// later ones while they leave the config alone, are trusted.
		base = worktree.HeadCommit(req.Path)
		r.gitMu.Unlock()
		if base == "" {
			return ErrNotWorktree
		}
		if base != req.Head {
			r.noteRevokedHead(req.ProjectID, req.Path, base)
			return ErrWorktreeMoved
		}
	}

	r.mu.Lock()
	if cur, ok := r.projects[req.ProjectID]; !ok || cur != p {
		r.mu.Unlock()
		return ErrProjectNotFound
	}
	p.RevokedWorktrees = slices.DeleteFunc(slices.Clone(p.RevokedWorktrees), func(s string) bool { return s == req.Path })
	if _, ok := p.RevokedHeads[req.Path]; ok {
		p.RevokedHeads = maps.Clone(p.RevokedHeads)
		delete(p.RevokedHeads, req.Path)
		if len(p.RevokedHeads) == 0 {
			p.RevokedHeads = nil
		}
	}
	if base != "" && !slices.Contains(p.TrustedCommits, base) {
		p.TrustedCommits = append(slices.Clone(p.TrustedCommits), base)
		if n := len(p.TrustedCommits); n > maxTrustedCommits {
			p.TrustedCommits = p.TrustedCommits[n-maxTrustedCommits:]
		}
	}
	if len(p.RevokedWorktrees) == 0 {
		p.RevokedWorktrees = nil
	}
	err := r.persistProjectLocked(p)
	info := p.Info()
	r.mu.Unlock()
	r.broadcastProject(wire.ProjectEventUpdated, info)
	return err
}

// noteRevokedHead records head as what is checked out at path, a
// worktree still awaiting the user's answer, and tells clients. Must
// not hold r.mu.
func (r *Registry) noteRevokedHead(projectID, path, head string) {
	r.mu.Lock()
	p, ok := r.projects[projectID]
	if !ok || !slices.Contains(p.RevokedWorktrees, path) || p.RevokedHeads[path] == head {
		r.mu.Unlock()
		return
	}
	p.RevokedHeads = maps.Clone(p.RevokedHeads)
	if p.RevokedHeads == nil {
		p.RevokedHeads = map[string]string{}
	}
	p.RevokedHeads[path] = head
	if err := r.persistProjectLocked(p); err != nil {
		log.Printf("registry: project %s: %v", projectID, err)
	}
	info := p.Info()
	r.mu.Unlock()
	r.broadcastProject(wire.ProjectEventUpdated, info)
}

// MigrateFolderTrust finishes what load() started for projects written
// before explicit folder trust. Every worktree session of a migrated
// trusted project is checked against the provenance rule; one that
// fails had trust it now loses, so it is listed in RevokedWorktrees for
// its row to show once. Then project.json is written with folder_trust
// set, so migration never runs twice. A daemon boot chore: it shells
// out to git, so it runs off the caller's path, under gitMu and never
// under r.mu.
func (r *Registry) MigrateFolderTrust() {
	// Once this has run, a project without folder_trust is never legacy
	// again (see projectFromMeta). The marker lives outside project.json
	// because an older daemon rewrites that file without the field.
	defer r.markTrustAware()
	r.mu.Lock()
	ids := r.trustMigrate
	r.trustMigrate = nil
	scan := map[string][]string{} // project id → worktree paths
	cwds := map[string]string{}   // project id → its folder
	for _, id := range ids {
		p, ok := r.projects[id]
		if !ok || !p.trusted() {
			continue
		}
		cwds[id] = p.Cwd
		for _, e := range r.entries {
			if e.ProjectID == id && e.WorktreePath != "" && !slices.Contains(scan[id], e.WorktreePath) {
				scan[id] = append(scan[id], e.WorktreePath)
			}
		}
	}
	r.mu.Unlock()
	if len(ids) == 0 {
		return
	}

	revoked := map[string][]string{}
	heads := map[string]string{} // revoked path → its HEAD
	for id, paths := range scan {
		for _, path := range paths {
			if _, err := os.Stat(path); err != nil {
				continue // gone: nothing left to warn about
			}
			r.gitMu.Lock()
			ok := worktreeTrusted(cwds[id], path, nil)
			if !ok {
				heads[path] = worktree.HeadCommit(path)
			}
			r.gitMu.Unlock()
			if !ok {
				revoked[id] = append(revoked[id], path)
			}
		}
	}

	r.mu.Lock()
	var infos []wire.ProjectInfo
	for _, id := range ids {
		p, ok := r.projects[id]
		if !ok {
			continue
		}
		for _, path := range revoked[id] {
			if !slices.Contains(p.RevokedWorktrees, path) {
				p.RevokedWorktrees = append(p.RevokedWorktrees, path)
			}
			if heads[path] != "" {
				if p.RevokedHeads == nil {
					p.RevokedHeads = map[string]string{}
				}
				p.RevokedHeads[path] = heads[path]
			}
		}
		if err := r.persistProjectLocked(p); err != nil {
			log.Printf("registry: folder trust migration for project %s: %v", id, err)
		}
		if len(revoked[id]) > 0 {
			log.Printf("registry: folder trust migration: project %s keeps its trust; %d worktree(s) lose it: %v", id, len(revoked[id]), revoked[id])
		}
		infos = append(infos, p.Info())
	}
	r.mu.Unlock()
	for _, info := range infos {
		r.broadcastProject(wire.ProjectEventUpdated, info)
	}
}

// trustAwareMarker is the file that says this state directory has been
// run by a daemon with explicit folder trust. A plain file in
// projects/, which an older daemon's loader skips (it reads only
// directories there) and never writes.
func trustAwareMarker(stateDir string) string {
	return filepath.Join(ProjectsDir(stateDir), "folder-trust.json")
}

// markTrustAware writes the marker, retrying a transient failure. One
// that persists is logged as an error, and trustAware stays false so
// the state is not claimed migrated: until a write succeeds, a
// project.json that loses folder_trust reads as legacy again. Sessions
// are safe either way, since their grandfathering keys on the
// session.json itself (Entry.preTrust).
func (r *Registry) markTrustAware() {
	r.mu.Lock()
	done := r.trustAware
	r.mu.Unlock()
	if done {
		return
	}
	var err error
	for try := range 3 {
		if err = writeAtomic(trustAwareMarker(r.stateDir), []byte(`{"version":1}`+"\n")); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond << try)
	}
	if err != nil {
		log.Printf("registry: ERROR: folder trust marker not written, explicit trust is not recorded for this state directory: %v", err)
		return
	}
	r.mu.Lock()
	r.trustAware = true
	r.mu.Unlock()
}
