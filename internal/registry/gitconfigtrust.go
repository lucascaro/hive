// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/worktree"
)

// Repo-local git config (spec repo-local-git-exec-keys): the daemon's git
// honours a repo's own exec-capable config (ssh command, credential
// helper, filter and merge drivers, ...) only where the user trusts the
// folder. The decision is made here, from persisted state, on every git
// call, so toggling a project's trust takes effect on the next call.
//
//   - A project's main checkout is trusted when the project is.
//   - A worktree must also pass the provenance rule (worktreeTrusted): a
//     worktree whose agent config left the trusted history is not
//     trusted, even in a trusted project.
//   - Anything that is not a known project folder or worktree, and any
//     project that shares the repo and is untrusted, is untrusted.
//
// Git config is shared by a repo and all its worktrees, so a trusted
// worktree's calls still read config an agent in an untrusted sibling may
// have written; the untrusted sibling's own calls are the guarded ones.
// The guarantee is per call, not per repo. See the exec plan.

// worktreeTrustTTL bounds how long a worktree's provenance verdict is
// reused. The check runs several git commands, and the gate asks on every
// git call. Project trust is never cached.
const worktreeTrustTTL = 5 * time.Second

type wtVerdict struct {
	ok bool
	at time.Time
}

type wtVerdicts struct {
	mu sync.Mutex
	m  map[string]wtVerdict
}

// repoConfigTrusted reports whether git run in dir may use that repo's
// own exec-capable config. Registered with the worktree package in Open;
// must not be called with r.mu held.
func (r *Registry) repoConfigTrusted(dir string) bool {
	type candidate struct {
		cwd     string
		trusted bool
		granted []string
		wtPaths []string
	}
	r.mu.Lock()
	cands := make([]candidate, 0, len(r.projects))
	for id, p := range r.projects {
		c := candidate{cwd: p.Cwd, trusted: p.trusted(), granted: slices.Clone(p.TrustedCommits)}
		for _, e := range r.entries {
			if e.ProjectID == id && e.WorktreePath != "" {
				c.wtPaths = append(c.wtPaths, e.WorktreePath)
			}
		}
		cands = append(cands, c)
	}
	r.mu.Unlock()

	matched := false
	for _, c := range cands {
		if c.cwd == "" {
			continue
		}
		root := fsRepoRoot(c.cwd)
		isWorktree := slices.ContainsFunc(c.wtPaths, func(p string) bool { return agent.SamePath(p, dir) }) ||
			(root != "" && worktree.IsManaged(root, dir))
		if !isWorktree && !agent.SamePath(dir, c.cwd) && (root == "" || !agent.SamePath(dir, root)) {
			continue
		}
		matched = true
		if !c.trusted {
			return false
		}
		if isWorktree && !r.worktreeVerdict(c.cwd, dir, c.granted) {
			return false
		}
	}
	return matched
}

// worktreeVerdict is worktreeTrusted with a short cache.
func (r *Registry) worktreeVerdict(projectCwd, wtPath string, granted []string) bool {
	v := &r.wtTrust
	v.mu.Lock()
	if c, ok := v.m[wtPath]; ok && time.Since(c.at) < worktreeTrustTTL {
		v.mu.Unlock()
		return c.ok
	}
	v.mu.Unlock()
	ok := worktreeTrusted(projectCwd, wtPath, granted)
	v.mu.Lock()
	if v.m == nil {
		v.m = map[string]wtVerdict{}
	}
	v.m[wtPath] = wtVerdict{ok, time.Now()}
	v.mu.Unlock()
	return ok
}

// fsRepoRoot walks up from dir to the first folder holding a .git entry,
// with no git run (the gate runs inside git calls). "" when none.
func fsRepoRoot(dir string) string {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}
