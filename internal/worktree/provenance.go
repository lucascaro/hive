// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"strings"
)

// Worktree provenance (spec explicit-folder-trust): a worktree inherits
// its project's folder trust only when the commit it was cut from is
// reachable from a ref the project trusts. A branch name proves
// nothing, since anyone can point one at a fetched foreign commit; the
// commit it was created from does.

// BaseCommit is the commit the worktree at wtPath was cut from: the
// oldest reflog entry of its branch, which `git worktree add -b` and
// `git branch` both write as "branch: Created from …". A detached
// worktree, or a branch whose reflog expired, falls back to HEAD,
// which is the conservative answer: any unmerged commit on it then
// fails the reachability check. "" when git can tell nothing.
func BaseCommit(wtPath string) string {
	ctx := context.Background()
	if out, err := git(ctx, readTimeout, wtPath, "symbolic-ref", "-q", "HEAD"); err == nil {
		ref := strings.TrimSpace(string(out))
		if out, err := git(ctx, readTimeout, wtPath, "reflog", "show", "--format=%H", ref, "--"); err == nil {
			if sha := lastSHA(string(out)); sha != "" {
				return sha
			}
		}
	}
	out, err := git(ctx, readTimeout, wtPath, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err != nil {
		return ""
	}
	return lastSHA(string(out))
}

// lastSHA returns the last line of out that is a full object id.
func lastSHA(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); isObjectID(l) {
			return l
		}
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
// full refs/... name. A local
// main or master counts only when the repo has no origin at all,
// because a local branch can be pointed at anything. "" when none
// resolves.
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

// FromTrusted reports whether the worktree at wtPath was cut from a
// commit reachable from its repo's TrustedDefaultRef or from any of
// extra (commit ids the user granted). base is the commit it judged,
// "" when there was none to judge.
func FromTrusted(wtPath string, extra []string) (base string, ok bool) {
	base = BaseCommit(wtPath)
	if base == "" {
		return "", false
	}
	refs := extra
	if ref := TrustedDefaultRef(wtPath); ref != "" {
		refs = append([]string{ref}, extra...)
	}
	for _, ref := range refs {
		if IsAncestorCommit(wtPath, base, ref) {
			return base, true
		}
	}
	return base, false
}

// IsAncestorCommit reports whether commit is reachable from ref (or is
// ref). Unknown objects report false, the safe direction.
func IsAncestorCommit(dir, commit, ref string) bool {
	if commit == "" || ref == "" || strings.HasPrefix(commit, "-") || strings.HasPrefix(ref, "-") {
		return false
	}
	_, err := git(context.Background(), readTimeout, dir, "merge-base", "--is-ancestor", commit, ref)
	return err == nil
}
