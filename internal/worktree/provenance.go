// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree trust (spec explicit-folder-trust): a worktree inherits its
// project's folder trust only when the agent config it would run is
// config the project already trusts. What a branch is called, or where
// it was cut from, proves nothing: a branch can be pointed or reset at
// anything after it is made. What is on disk now can be compared.
//
// The rule: HEAD shares history with the repo's default ref (or
// descends from a commit the user granted), and the config surface —
// the files at the given paths as they are on disk, whatever git's
// index says about them — is byte-identical to that trusted commit. So
// an agent's own commits keep the worktree trusted unless they touch
// the config, and a reset onto foreign history, a commit that edits a
// hook or an untracked .mcp.json all lose it.
//
// What this guards against is untrusted repository content. It does not
// guard against a local actor with a shell, who can as easily move the
// remote-tracking ref (git update-ref) or edit ~/.claude itself.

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
// above, for the config surface paths (repo-root names), against:
//   - its repo's TrustedDefaultRef: the config must equal the merge-base
//     of HEAD and that ref, a commit the ref's own history vouches for;
//   - or a commit the user granted (granted): HEAD must descend from it,
//     and the config must equal the granted commit itself. Not a
//     merge-base: the user saw that commit, not whatever older history
//     it shares with HEAD.
//
// Any git failure reports false, the safe direction.
// ponytail: up to ~4 git calls per granted commit; batch them if grants
// ever grow past a handful.
func FromTrusted(wtPath string, granted, paths []string) bool {
	ctx := context.Background()
	if ref := TrustedDefaultRef(wtPath); ref != "" {
		out, err := git(ctx, readTimeout, wtPath, "merge-base", "HEAD", ref)
		if base := strings.TrimSpace(string(out)); err == nil && isObjectID(base) && configMatches(wtPath, base, paths) {
			return true
		}
	}
	for _, g := range granted {
		if !isObjectID(g) {
			continue
		}
		if _, err := git(ctx, readTimeout, wtPath, "merge-base", "--is-ancestor", g, "HEAD"); err != nil {
			continue // HEAD does not descend from the grant
		}
		if configMatches(wtPath, g, paths) {
			return true
		}
	}
	return false
}

const (
	modeGitlink = "160000"
	modeSymlink = "120000"
)

// configMatches reports whether the files in the surface paths (see
// inSurface) in the worktree at wtPath, as they are on disk, are
// exactly the blobs commit base holds there. It never consults the index, which can be told to lie
// (assume-unchanged, skip-worktree, sparse checkout, a forged stat):
// it lists base's tree, walks the disk and hashes what it finds.
//
// Names match case-insensitively, because APFS and NTFS serve
// .Claude/settings.json to an agent that opens .claude/settings.json.
// A symlink or a submodule anywhere in the surface, in base or on
// disk, fails: neither has content git can vouch for here.
func configMatches(wtPath, base string, paths []string) bool {
	want, ok := treeSurface(wtPath, base, paths)
	if !ok {
		return false
	}
	have, ok := diskSurface(wtPath, paths)
	if !ok || len(have) != len(want) {
		return false
	}
	if len(have) == 0 {
		return true
	}
	names := make([]string, 0, len(have))
	for _, name := range have {
		if _, ok := want[name]; !ok {
			return false
		}
		names = append(names, name)
	}
	// hash-object applies the clean conversions `git add` would (line
	// endings, working-tree-encoding), so a CRLF checkout of an LF blob
	// still matches.
	// ponytail: those conversions follow the worktree's .gitattributes,
	// so an `ident` attribute lets "$Id: anything$" stand in for a
	// committed "$Id$". Pin attributes to base with --attr-source once
	// every supported git has it (2.40+; Apple's git lags).
	out, err := gitRun(context.Background(), wtPath, strings.Join(names, "\n")+"\n", "hash-object", "--stdin-paths")
	if err != nil {
		return false
	}
	ids := strings.Fields(string(out))
	if len(ids) != len(names) {
		return false
	}
	for i, name := range names {
		if ids[i] != want[name] {
			return false
		}
	}
	return true
}

// AnyDepth prefixes a surface entry matched as a path component at
// any depth ("**/.claude": Claude loads skills from a subfolder's
// .claude/skills), not only at the repo root.
const AnyDepth = "**/"

// inSurface reports whether rel, a repo-relative slash path, lies in
// the surface paths, case-insensitively.
func inSurface(rel string, paths []string) bool {
	comps := strings.Split(rel, "/")
	for _, p := range paths {
		if name, ok := strings.CutPrefix(p, AnyDepth); ok {
			for _, c := range comps {
				if strings.EqualFold(c, name) {
					return true
				}
			}
		} else if strings.EqualFold(comps[0], p) {
			return true
		}
	}
	return false
}

// treeSurface lists the blobs in the surface in commit base,
// repo-relative slash path → object id. ok is false on a git failure,
// a symlink or a submodule.
// ponytail: one repo-wide ls-tree per check, cheap next to the disk
// walk; a tree-by-tree descent would only pay off on huge repos.
func treeSurface(wtPath, base string, paths []string) (map[string]string, bool) {
	out, err := gitRun(context.Background(), wtPath, "", "ls-tree", "-r", "-z", "--full-tree", base)
	if err != nil {
		return nil, false
	}
	want := map[string]string{}
	for _, e := range lsTree(out) {
		if !inSurface(e.name, paths) {
			continue
		}
		if e.mode == modeGitlink || e.mode == modeSymlink || e.typ != "blob" {
			return nil, false
		}
		want[e.name] = e.oid
	}
	return want, true
}

type treeEntry struct{ mode, typ, oid, name string }

// lsTree parses `git ls-tree -z` output: "<mode> <type> <oid>\t<name>\0".
func lsTree(out []byte) []treeEntry {
	var es []treeEntry
	for _, rec := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 3 {
			continue
		}
		es = append(es, treeEntry{f[0], f[1], f[2], name})
	}
	return es
}

// diskSurface lists the regular files in the surface in the worktree
// at wtPath, as repo-relative slash paths. ok is false if any entry is
// a symlink, a nested repository or anything but a file or a folder,
// or the disk cannot be read.
//
// Repo-root entries are walked directly. Entries at any depth are
// found by `git ls-files --cached --others` (no --exclude-standard, so
// ignored files count): the index can lie about a file's content, never
// about which names it holds, and --others lists every name it lacks.
// Each name found is then checked on disk, not trusted.
func diskSurface(wtPath string, paths []string) ([]string, bool) {
	root, err := os.ReadDir(wtPath)
	if err != nil {
		return nil, false
	}
	seen := map[string]bool{}
	var have []string
	add := func(rel string) {
		if !seen[rel] {
			seen[rel] = true
			have = append(have, rel)
		}
	}
	for _, top := range root {
		if !inSurface(top.Name(), paths) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(wtPath, top.Name()), func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil:
				return err
			case d.IsDir():
				return nil
			case !d.Type().IsRegular(): // symlink, socket, device
				return errUnsafeEntry
			}
			rel, err := filepath.Rel(wtPath, p)
			if err != nil {
				return err
			}
			add(filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, false
		}
	}
	var spec []string
	for _, p := range paths {
		if name, ok := strings.CutPrefix(p, AnyDepth); ok {
			// The folder itself too: a symlink there is listed as a file.
			spec = append(spec, ":(glob,icase)**/"+name, ":(glob,icase)**/"+name+"/**")
		}
	}
	if len(spec) == 0 {
		return have, true
	}
	// ponytail: --others without excludes walks every untracked tree,
	// node_modules included, once per check. Prune known-inert folders
	// if a big worktree makes starts slow.
	out, err := gitRun(context.Background(), wtPath, "", append([]string{"ls-files", "-z", "--cached", "--others", "--"}, spec...)...)
	if err != nil {
		return nil, false
	}
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel == "" || seen[rel] || !inSurface(rel, paths) {
			continue
		}
		if strings.HasSuffix(rel, "/") {
			return nil, false // a nested repository or a sparse directory: unseen content
		}
		fi, err := os.Lstat(filepath.Join(wtPath, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // in the index, not on disk: nothing to load
		case err != nil, !fi.Mode().IsRegular():
			return nil, false
		}
		add(rel)
	}
	return have, true
}

var errUnsafeEntry = errors.New("worktree: not a regular file")

// gitRun is git with stdout alone (output that is parsed must not pick
// up a warning from stderr), and stdin when it is not "".
func gitRun(ctx context.Context, dir, stdin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	cmd, err := gitCmd(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	return out, err
}
