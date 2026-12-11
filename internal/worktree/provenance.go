// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"strings"
)

// Worktree trust (spec explicit-folder-trust): a worktree inherits its
// project's folder trust only when the agent config it would run is
// config the project already trusts. What a branch is called, or where
// it was cut from, proves nothing: a branch can be pointed or reset at
// anything after it is made. What is on disk now can be compared.
//
// The rule: HEAD shares history with a trusted ref (the repo's default,
// or a commit the user granted), and the config surface — the files
// at the given paths, tracked, untracked and ignored, as they are on
// disk — is byte-identical to that shared commit. So an agent's own
// commits keep the worktree trusted unless they touch the config, and
// a reset onto foreign history, a commit that edits a hook or an
// untracked .mcp.json all lose it.

// HeadCommit is the commit checked out at wtPath, "" when git cannot
// tell.
func HeadCommit(wtPath string) string {
	out, err := git(context.Background(), readTimeout, wtPath, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	if s := strings.TrimSpace(string(out)); isObjectID(s) {
		return s
	}
	return ""
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// TrustedDefaultRef is the ref a repo's trust covers by default:
// origin/HEAD's target, else origin/main or origin/master, always as a
// full refs/... name. A local main or master counts only when the repo
// has no origin at all, because a local branch can be pointed at
// anything. "" when none resolves.
func TrustedDefaultRef(dir string) string {
	ctx := context.Background()
	// Full ref names only: a short "origin/main" resolves to a local
	// branch refs/heads/origin/main first, which anything can point at.
	if out, err := git(ctx, readTimeout, dir, "symbolic-ref", "-q", "refs/remotes/origin/HEAD"); err == nil {
		if ref := strings.TrimSpace(string(out)); strings.HasPrefix(ref, "refs/remotes/origin/") {
			return ref
		}
	}
	candidates := []string{"refs/remotes/origin/main", "refs/remotes/origin/master"}
	if _, err := git(ctx, readTimeout, dir, "remote", "get-url", "origin"); err != nil {
		candidates = []string{"refs/heads/main", "refs/heads/master"}
	}
	for _, c := range candidates {
		if _, err := git(ctx, readTimeout, dir, "rev-parse", "--verify", "--quiet", c+"^{commit}"); err == nil {
			return c
		}
	}
	return ""
}

// FromTrusted reports whether the worktree at wtPath passes the rule
// above against its repo's TrustedDefaultRef or any of granted (commit
// ids the user granted), for the config surface paths (repo-root
// relative). Any git failure reports false, the safe direction.
// ponytail: one merge-base and diff per ref, so up to ~2 git calls per
// granted commit; batch them if grants ever grow past a handful.
func FromTrusted(wtPath string, granted, paths []string) bool {
	refs := granted
	if ref := TrustedDefaultRef(wtPath); ref != "" {
		refs = append([]string{ref}, granted...)
	}
	for _, ref := range refs {
		if strings.HasPrefix(ref, "-") {
			continue
		}
		out, err := git(context.Background(), readTimeout, wtPath, "merge-base", "HEAD", ref)
		if err != nil {
			continue // no shared history with this ref
		}
		if base := strings.TrimSpace(string(out)); isObjectID(base) && configMatches(wtPath, base, paths) {
			return true
		}
	}
	return false
}

// configMatches reports whether the files at paths in the worktree at
// wtPath, as they are on disk, are exactly those in commit base:
// tracked ones unchanged (committed, staged or not) and no untracked or
// ignored file among them.
func configMatches(wtPath, base string, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	spec := make([]string, len(paths))
	for i, p := range paths {
		spec[i] = ":(top,literal)" + p
	}
	ctx := context.Background()
	// Exit 0 only when nothing differs; 1 (differs) and any failure are
	// both "no".
	if _, err := git(ctx, readTimeout, wtPath, append([]string{"diff", "--quiet", base, "--"}, spec...)...); err != nil {
		return false
	}
	// No --exclude-standard: ignored files count too (a gitignored
	// .claude/settings.local.json runs hooks like any other).
	out, err := git(ctx, readTimeout, wtPath, append([]string{"ls-files", "--others", "-z", "--"}, spec...)...)
	return err == nil && len(out) == 0
}
