// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"bytes"
	"context"
	"os"
	"strings"
	"sync"
)

// Repo-local exec keys (spec repo-local-git-exec-keys). A sandboxed agent
// can write .git/config, so a config key that makes git run a program is
// code execution by the daemon, outside the sandbox, on its next fetch,
// push, status or merge. For a repo the user has not trusted, gitCmd
// replaces every such key the repo's own config (local or worktree scope,
// includes followed) sets with the value the user's system/global config
// gives it, or a neutral one. The user's own global setup (an ssh
// command, a credential helper, LFS filters) keeps working; only what the
// repo adds is dropped. A trusted repo behaves as the user's own git.
//
// Trust is decided by whoever registered with RegisterRepoConfigTrust
// (the registry); no registration, or any doubt, means untrusted.
//
// Residual: dynamically named keys (filter.<x>.*, credential.<url>.helper,
// ...) are found by listing the config just before the command runs, so an
// agent that flips a key on and off in a loop can slip one in between the
// two. Submodule configs (.git/modules/*) are not listed at all; the
// recursion switches below keep fetch and push out of them, but `git
// status` still inspects an initialized submodule with that submodule's own
// config (a clean filter there runs). Known gap; see the exec plan.

// execKeyRule says what a config key does to the daemon.
type execKeyRule struct {
	neutral string // used when no non-repo value exists
	multi   bool   // every value counts (credential helpers); reset first
	// firstWins marks keys git reads first-value-wins, so a later -c cannot
	// replace the repo's value. They are pinned by other means: see
	// execOverrides.
	firstWins firstWins
}

type firstWins int

const (
	notFirstWins firstWins = iota
	uploadPack             // remote.<n>.uploadpack: --upload-pack on fetch and ls-remote
	receivePack            // remote.<n>.receivepack: --receive-pack on push
	gitProxy               // core.gitProxy: GIT_PROXY_COMMAND
)

// execKeyRuleFor classifies a full config key (section[.subsection].variable).
// Section and variable are case-insensitive, the subsection is not.
// Keys #593 already pins for every call (core.fsmonitor, core.hooksPath,
// hook.*, protocol.ext.allow, commit.gpgSign) are not repeated here.
func execKeyRuleFor(key string) (execKeyRule, bool) {
	dot := strings.IndexByte(key, '.')
	last := strings.LastIndexByte(key, '.')
	if dot < 0 {
		return execKeyRule{}, false
	}
	section := strings.ToLower(key[:dot])
	variable := strings.ToLower(key[last+1:])
	sub := ""
	if last > dot {
		sub = key[dot+1 : last]
	}
	plain := func(vars map[string]string) (execKeyRule, bool) {
		n, ok := vars[variable]
		return execKeyRule{neutral: n}, ok && sub == ""
	}
	named := func(vars map[string]string) (execKeyRule, bool) {
		n, ok := vars[variable]
		return execKeyRule{neutral: n}, ok && sub != ""
	}
	switch section {
	case "core":
		if variable == "gitproxy" && sub == "" {
			return execKeyRule{firstWins: gitProxy}, true
		}
		ssh := "ssh"
		if g := os.Getenv("GIT_SSH"); g != "" {
			ssh = g // core.sshCommand outranks GIT_SSH, so keep the user's
		}
		return plain(map[string]string{
			"sshcommand": ssh, "askpass": "", "pager": "cat", "editor": "true",
			"alternaterefscommand": "",
		})
	case "sequence":
		return plain(map[string]string{"editor": "true"})
	case "credential": // credential.helper and credential.<url>.helper
		return execKeyRule{multi: true}, variable == "helper"
	case "diff":
		if sub == "" {
			return plain(map[string]string{"external": ""})
		}
		return named(map[string]string{"command": "", "textconv": ""})
	case "merge":
		// `false`, not "": it always ends in a conflict, whatever a given
		// git does with an empty driver command.
		return named(map[string]string{"driver": "false"})
	case "filter":
		return named(map[string]string{"clean": "", "smudge": "", "process": ""})
	case "gpg":
		if sub == "" {
			return plain(map[string]string{"program": "gpg"})
		}
		switch strings.ToLower(sub) {
		case "ssh":
			return named(map[string]string{"program": "ssh-keygen", "defaultkeycommand": ""})
		case "x509":
			return named(map[string]string{"program": "gpgsm"})
		}
		return named(map[string]string{"program": "gpg"})
	case "push", "tag":
		return plain(map[string]string{"gpgsign": "false"})
	case "remote":
		switch variable {
		case "uploadpack":
			return execKeyRule{firstWins: uploadPack}, sub != ""
		case "receivepack":
			return execKeyRule{firstWins: receivePack}, sub != ""
		}
		return named(map[string]string{"vcs": ""})
	case "pager": // pager.<cmd>
		return execKeyRule{neutral: "false"}, sub == ""
	case "trailer":
		return named(map[string]string{"command": "", "cmd": ""})
	case "submodule":
		return named(map[string]string{"update": "checkout"})
	case "lfs":
		lsub := strings.ToLower(sub)
		switch {
		case strings.HasPrefix(lsub, "customtransfer."):
			return execKeyRule{}, variable == "path"
		case strings.HasPrefix(lsub, "extension."):
			return execKeyRule{}, variable == "clean" || variable == "smudge"
		}
		return plain(map[string]string{"standalonetransferagent": ""})
	}
	return execKeyRule{}, false
}

// untrustedRecursion keeps fetch and push out of submodules, whose own
// config (.git/modules/*/config) the listing cannot see. Added to every
// untrusted call: a parent that sets fetch.recurseSubmodules=true needs no
// exec key of its own to reach a submodule's.
var untrustedRecursion = []string{
	"-c", "fetch.recurseSubmodules=false",
	"-c", "submodule.recurse=false",
	"-c", "push.recurseSubmodules=no",
}

type configEntry struct {
	scope, key, value string
	hasValue          bool
}

// parseConfigList reads `config --list -z --show-scope`: per entry
// "scope\0key\nvalue\0", or "scope\0key\0" for a key with no value.
func parseConfigList(b []byte) []configEntry {
	var out []configEntry
	f := bytes.Split(b, []byte{0})
	for i := 0; i+1 < len(f); i += 2 {
		key, val, hasValue := strings.Cut(string(f[i+1]), "\n")
		out = append(out, configEntry{string(f[i]), key, val, hasValue})
	}
	return out
}

// execOverrides is what gitCmd adds to one untrusted call.
type execOverrides struct {
	cfg []string // -c arguments, before the subcommand
	env []string // environment additions
	// Flags for the subcommand, for the keys git will not let -c replace.
	pinUploadPack, pinReceivePack bool
}

// execKeyOverrides undoes every exec key the repo (local or worktree
// scope) sets in entries, a `config --list` listing.
func execKeyOverrides(entries []configEntry) execOverrides {
	type group struct {
		key     string // spelling of the first entry, used for -c
		rule    execKeyRule
		repo    bool
		general []configEntry // system, global and command scope, in order
	}
	var order []string
	groups := map[string]*group{}
	for _, e := range entries {
		rule, ok := execKeyRuleFor(e.key)
		if !ok {
			continue
		}
		id := e.key
		if rule.multi {
			id = "credential.helper"
		}
		g := groups[id]
		if g == nil {
			g = &group{key: e.key, rule: rule}
			groups[id] = g
			order = append(order, id)
		}
		if e.scope == "local" || e.scope == "worktree" {
			g.repo = true
		} else {
			g.general = append(g.general, e)
		}
	}
	var o execOverrides
	set := func(key string, e configEntry) {
		if e.hasValue {
			key += "=" + e.value
		}
		o.cfg = append(o.cfg, "-c", key)
	}
	for _, id := range order {
		g := groups[id]
		if !g.repo {
			continue
		}
		switch {
		case g.rule.firstWins == uploadPack:
			o.pinUploadPack = true
		case g.rule.firstWins == receivePack:
			o.pinReceivePack = true
		case g.rule.firstWins == gitProxy:
			// An empty GIT_PROXY_COMMAND is no proxy, whatever the repo says.
			o.env = append(o.env, "GIT_PROXY_COMMAND=")
		case g.rule.multi:
			o.cfg = append(o.cfg, "-c", "credential.helper=") // an empty value resets the list
			for _, e := range g.general {
				set(e.key, e)
			}
		default:
			v := configEntry{value: g.rule.neutral, hasValue: true}
			if n := len(g.general); n > 0 {
				v = g.general[n-1]
			}
			set(g.key, v)
		}
	}
	return o
}

// Trust decision. The registry owns folder trust; this package only asks.
var (
	trustMu  sync.RWMutex
	trusters = map[int]func(dir string) bool{}
	trusterN int
)

// RegisterRepoConfigTrust registers fn as an authority on whether the
// repo or worktree at dir (the path handed to git -C) may use its own
// exec-capable config. A dir is trusted when any registered fn says so;
// fn is asked on every git call, so a change of trust needs no restart.
// The returned func unregisters. fn must not take locks that callers of
// this package may hold while running git.
func RegisterRepoConfigTrust(fn func(dir string) bool) (unregister func()) {
	trustMu.Lock()
	defer trustMu.Unlock()
	trusterN++
	id := trusterN
	trusters[id] = fn
	return func() {
		trustMu.Lock()
		delete(trusters, id)
		trustMu.Unlock()
	}
}

type untrustedKey struct{}

// untrustedCtx marks a call untrusted without asking anyone. The trust
// check itself runs git (provenance) and must not recurse into itself.
func untrustedCtx() context.Context {
	return context.WithValue(context.Background(), untrustedKey{}, true)
}

func repoConfigTrusted(ctx context.Context, dir string) bool {
	if forced, _ := ctx.Value(untrustedKey{}).(bool); forced {
		return false
	}
	trustMu.RLock()
	fns := make([]func(string) bool, 0, len(trusters))
	for _, fn := range trusters {
		fns = append(fns, fn)
	}
	trustMu.RUnlock()
	for _, fn := range fns {
		if fn(dir) {
			return true
		}
	}
	return false
}
