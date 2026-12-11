// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

//go:build !windows

package worktree

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// execEnv is one trapped repo. trap(name) is a script that records that
// it ran by touching markers/<name>, then fails (a trap that "works"
// would only hide whether the daemon ran it).
type execEnv struct {
	repo, bare, url, markers string
	global                   string // the isolated global config file
	scripts                  string
}

func (e *execEnv) trap(name string) string {
	p := filepath.Join(e.scripts, name+".sh")
	body := "#!/bin/sh\ntouch '" + filepath.Join(e.markers, name) + "'\nexit 1\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		panic(err)
	}
	return p
}

func (e *execEnv) fired(name string) bool {
	_, err := os.Stat(filepath.Join(e.markers, name))
	return err == nil
}

func (e *execEnv) cfg(t *testing.T, args ...string) {
	t.Helper()
	mustGit(t, e.repo, append([]string{"config"}, args...)...)
}

// newExecEnv builds a repo with two commits' worth of history, a bare
// origin it can push to and a 401-ing http server, under an isolated
// global config (workflowRepo) so the dev machine's own config cannot
// leak in.
func newExecEnv(t *testing.T) *execEnv {
	t.Helper()
	e := &execEnv{repo: workflowRepo(t), markers: t.TempDir(), scripts: t.TempDir()}
	e.global = os.Getenv("GIT_CONFIG_GLOBAL")
	e.bare = filepath.Join(t.TempDir(), "origin.git")
	mustGit(t, e.repo, "init", "-q", "--bare", e.bare)
	mustGit(t, e.repo, "remote", "add", "origin", e.bare)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

type execCase struct {
	name string
	// plant writes the repo-local trap(s) named after the case (name, or
	// name+"..." for extra ones) and returns the git args that trigger it.
	plant func(t *testing.T, e *execEnv) []string
}

func attrCommit(t *testing.T, e *execEnv, attr string) {
	t.Helper()
	mustWrite(t, filepath.Join(e.repo, ".gitattributes"), attr)
	mustWrite(t, filepath.Join(e.repo, "a.txt"), "one\n")
	mustGit(t, e.repo, "add", "-A")
	mustGit(t, e.repo, "commit", "-q", "-m", "attrs")
}

var execCases = []execCase{
	{"ssh-command", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "core.sshCommand", e.trap("ssh-command"))
		return []string{"ls-remote", "ssh://u@host.invalid/r"}
	}},
	{"ssh-command-mixed-case", func(t *testing.T, e *execEnv) []string {
		f, err := os.OpenFile(filepath.Join(e.repo, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("[CoRe]\n\tSSHCommand = " + e.trap("ssh-command-mixed-case") + "\n"); err != nil {
			t.Fatal(err)
		}
		return []string{"ls-remote", "ssh://u@host.invalid/r"}
	}},
	{"ssh-command-included", func(t *testing.T, e *execEnv) []string {
		inc := filepath.Join(t.TempDir(), "inc")
		mustWrite(t, inc, "[core]\n\tsshCommand = "+e.trap("ssh-command-included")+"\n")
		e.cfg(t, "include.path", inc)
		return []string{"ls-remote", "ssh://u@host.invalid/r"}
	}},
	{"ssh-command-worktree-scope", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "extensions.worktreeConfig", "true")
		e.cfg(t, "--worktree", "core.sshCommand", e.trap("ssh-command-worktree-scope"))
		return []string{"ls-remote", "ssh://u@host.invalid/r"}
	}},
	{"git-proxy", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "core.gitProxy", e.trap("git-proxy"))
		return []string{"ls-remote", "git://host.invalid/r"}
	}},
	{"credential-helper", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "credential.helper", "!"+e.trap("credential-helper"))
		return []string{"ls-remote", e.url + "/r.git"}
	}},
	{"credential-helper-url-scoped", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "credential."+e.url+".helper", "!"+e.trap("credential-helper-url-scoped"))
		return []string{"ls-remote", e.url + "/r.git"}
	}},
	{"ask-pass", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "core.askPass", e.trap("ask-pass"))
		return []string{"ls-remote", e.url + "/r.git"}
	}},
	{"uploadpack", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "remote.origin.uploadpack", e.trap("uploadpack"))
		return []string{"ls-remote", "origin"}
	}},
	{"receivepack", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "remote.origin.receivepack", e.trap("receivepack"))
		return []string{"push", "origin", "HEAD:refs/heads/x"}
	}},
	{"filter-clean", func(t *testing.T, e *execEnv) []string {
		attrCommit(t, e, "*.txt filter=x\n")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
		e.cfg(t, "filter.x.clean", e.trap("filter-clean"))
		return []string{"status", "--porcelain"}
	}},
	{"filter-smudge", func(t *testing.T, e *execEnv) []string {
		attrCommit(t, e, "*.txt filter=x\n")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
		e.cfg(t, "filter.x.smudge", e.trap("filter-smudge"))
		return []string{"checkout", "-f", "--", "a.txt"}
	}},
	{"filter-process", func(t *testing.T, e *execEnv) []string {
		attrCommit(t, e, "*.txt filter=x\n")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
		e.cfg(t, "filter.x.process", e.trap("filter-process"))
		return []string{"status", "--porcelain"}
	}},
	{"merge-driver", func(t *testing.T, e *execEnv) []string {
		attrCommit(t, e, "a.txt merge=x\n")
		mustGit(t, e.repo, "branch", "feature")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "main\n")
		mustGit(t, e.repo, "commit", "-q", "-am", "main side")
		mustGit(t, e.repo, "checkout", "-q", "feature")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "feature\n")
		mustGit(t, e.repo, "commit", "-q", "-am", "feature side")
		mustGit(t, e.repo, "checkout", "-q", "-")
		e.cfg(t, "merge.x.driver", e.trap("merge-driver")+" %O %A %B")
		return []string{"merge", "--no-edit", "feature"}
	}},
	{"sequence-editor", func(t *testing.T, e *execEnv) []string {
		mustGit(t, e.repo, "commit", "--allow-empty", "-q", "-m", "second")
		e.cfg(t, "sequence.editor", e.trap("sequence-editor"))
		return []string{"rebase", "-i", "HEAD~1"}
	}},
	{"gpg-program", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "gpg.program", e.trap("gpg-program"))
		e.cfg(t, "tag.gpgSign", "true")
		return []string{"tag", "-m", "x", "v1"}
	}},
	{"trailer-command", func(t *testing.T, e *execEnv) []string {
		e.cfg(t, "trailer.t.command", e.trap("trailer-command"))
		return []string{"commit", "--allow-empty", "-q", "-m", "x", "--trailer", "t=v"}
	}},
}

func (c execCase) run(t *testing.T, mode string) (fired bool) {
	t.Helper()
	e := newExecEnv(t)
	args := c.plant(t, e)
	switch mode {
	case "plain":
		cmd := exec.Command("git", append([]string{"-C", e.repo}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
		_ = cmd.Run()
	case "trusted":
		defer RegisterRepoConfigTrust(func(dir string) bool { return dir == e.repo })()
		fallthrough
	case "untrusted":
		_, _ = gitRun(context.Background(), e.repo, "", args...)
	}
	return e.fired(c.name)
}

// The control: plain git fires every trap. Without it a scenario that
// never reaches its trap would pass the untrusted check for nothing.
func TestExecKeys_TrapsAreLive(t *testing.T) {
	for _, c := range execCases {
		t.Run(c.name, func(t *testing.T) {
			if !c.run(t, "plain") {
				t.Fatalf("plain git never ran the %s trap; the scenario does not reach it", c.name)
			}
		})
	}
}

// An untrusted repo's own exec keys run nothing; a trusted repo's do.
func TestExecKeys_UntrustedRunsNothingTrustedDoes(t *testing.T) {
	for _, c := range execCases {
		t.Run(c.name+"/untrusted", func(t *testing.T) {
			if c.run(t, "untrusted") {
				t.Fatalf("the %s trap ran for an untrusted repo", c.name)
			}
		})
		t.Run(c.name+"/trusted", func(t *testing.T) {
			if !c.run(t, "trusted") {
				t.Fatalf("the %s trap did not run for a trusted repo", c.name)
			}
		})
	}
}

// The trust answer is read on every call: flipping it needs no restart.
func TestExecKeys_TrustFlipTakesEffectImmediately(t *testing.T) {
	e := newExecEnv(t)
	e.cfg(t, "core.sshCommand", e.trap("ssh"))
	trusted := false
	defer RegisterRepoConfigTrust(func(string) bool { return trusted })()
	try := func() bool {
		_ = os.Remove(filepath.Join(e.markers, "ssh"))
		_, _ = gitRun(context.Background(), e.repo, "", "ls-remote", "ssh://u@host.invalid/r")
		return e.fired("ssh")
	}
	for i, want := range []bool{false, true, false, true} {
		trusted = want
		if got := try(); got != want {
			t.Fatalf("step %d: trusted=%v but trap fired=%v", i, want, got)
		}
	}
}

// What the user configured themselves, in global config, keeps working for
// an untrusted repo: ssh command, credential helper and filters.
func TestExecKeys_GlobalConfigStillRunsForUntrustedRepo(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, e *execEnv) []string
	}{
		{"ssh-command", func(t *testing.T, e *execEnv) []string {
			mustWrite(t, e.global, "[core]\n\tsshCommand = "+e.trap("ssh-command")+"\n")
			return []string{"ls-remote", "ssh://u@host.invalid/r"}
		}},
		{"credential-helper", func(t *testing.T, e *execEnv) []string {
			mustWrite(t, e.global, "[credential]\n\thelper = !"+e.trap("credential-helper")+"\n")
			return []string{"ls-remote", e.url + "/r.git"}
		}},
		{"filter-clean", func(t *testing.T, e *execEnv) []string {
			attrCommit(t, e, "*.txt filter=x\n")
			mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
			mustWrite(t, e.global, "[filter \"x\"]\n\tclean = "+e.trap("filter-clean")+"\n")
			return []string{"status", "--porcelain"}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newExecEnv(t)
			args := c.setup(t, e)
			// The repo adds its own, different, trap for the same key.
			switch c.name {
			case "ssh-command":
				e.cfg(t, "core.sshCommand", e.trap("repo-ssh"))
			case "credential-helper":
				e.cfg(t, "credential.helper", "!"+e.trap("repo-cred"))
			case "filter-clean":
				e.cfg(t, "filter.x.clean", e.trap("repo-filter"))
			}
			_, _ = gitRun(context.Background(), e.repo, "", args...)
			if !e.fired(c.name) {
				t.Errorf("the user's own global %s no longer runs", c.name)
			}
			for _, repoTrap := range []string{"repo-ssh", "repo-cred", "repo-filter"} {
				if e.fired(repoTrap) {
					t.Errorf("the repo's own %s ran", repoTrap)
				}
			}
		})
	}
}

// Blanking a clean filter must not change what gets staged, and a
// blanked merge driver must conflict, never report a clean merge.
func TestExecKeys_NeutralValuesFailSafe(t *testing.T) {
	t.Run("clean filter leaves content as is", func(t *testing.T) {
		e := newExecEnv(t)
		attrCommit(t, e, "*.txt filter=x\n")
		e.cfg(t, "filter.x.clean", "sh -c 'echo rewritten'")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
		if _, err := gitRun(context.Background(), e.repo, "", "add", "-A"); err != nil {
			t.Fatalf("add: %v", err)
		}
		got, err := gitRun(context.Background(), e.repo, "", "show", ":a.txt")
		if err != nil || string(got) != "two\n" {
			t.Fatalf("staged %q (err %v), want the file as written", got, err)
		}
	})
	t.Run("a required filter fails closed", func(t *testing.T) {
		e := newExecEnv(t)
		attrCommit(t, e, "*.txt filter=x\n")
		e.cfg(t, "filter.x.clean", "sh -c 'echo rewritten'")
		e.cfg(t, "filter.x.required", "true")
		mustWrite(t, filepath.Join(e.repo, "a.txt"), "two\n")
		if _, err := gitRun(context.Background(), e.repo, "", "add", "-A"); err == nil {
			t.Fatal("add succeeded without running a required filter")
		}
	})
	t.Run("merge driver conflicts", func(t *testing.T) {
		c := execCases[slices.IndexFunc(execCases, func(c execCase) bool { return c.name == "merge-driver" })]
		e := newExecEnv(t)
		args := c.plant(t, e)
		if _, err := gitRun(context.Background(), e.repo, "", args...); err == nil {
			t.Fatal("a neutralized merge driver reported a clean merge")
		}
	})
}

func TestExecKeyRuleFor(t *testing.T) {
	yes := []string{
		"core.sshcommand", "core.askpass", "core.pager", "core.editor", "core.gitproxy",
		"core.alternaterefscommand", "sequence.editor", "credential.helper",
		"credential.https://h.example.helper", "diff.external", "diff.x.command", "diff.x.textconv",
		"merge.x.driver", "filter.x.clean", "filter.x.smudge", "filter.x.process",
		"gpg.program", "gpg.ssh.program", "gpg.x509.program", "gpg.ssh.defaultkeycommand",
		"push.gpgsign", "tag.gpgsign", "remote.origin.uploadpack", "remote.origin.receivepack",
		"remote.origin.vcs", "pager.log", "trailer.t.command", "trailer.t.cmd",
		"submodule.s.update", "lfs.customtransfer.t.path", "lfs.extension.e.clean",
		"lfs.extension.e.smudge", "lfs.standalonetransferagent",
	}
	for _, k := range yes {
		if _, ok := execKeyRuleFor(k); !ok {
			t.Errorf("%s is not classified as an exec key", k)
		}
	}
	no := []string{
		"user.name", "core.fsmonitor", "core.hookspath", "core.bare", "remote.origin.url",
		"remote.origin.fetch", "filter.x.required", "diff.x.binary", "merge.x.name",
		"credential.username", "url.x.insteadof", "http.proxy", "pager",
	}
	for _, k := range no {
		if _, ok := execKeyRuleFor(k); ok {
			t.Errorf("%s is classified as an exec key", k)
		}
	}
}

func TestExecKeyOverrides(t *testing.T) {
	list := []byte(strings.Join([]string{
		"global\x00core.sshcommand\nssh -i global",
		"global\x00credential.helper\nglobal-helper",
		"global\x00credential.https://h.example.helper\nglobal-url-helper",
		"local\x00core.sshcommand\nevil",
		"local\x00credential.helper\n!evil",
		"local\x00filter.x.clean\nevil",
		"local\x00user.name\nme",
		"global\x00filter.y.smudge\nglobal-smudge",
		"",
	}, "\x00"))
	got := execKeyOverrides(parseConfigList(list)).cfg
	want := []string{
		"-c", "core.sshcommand=ssh -i global",
		"-c", "credential.helper=",
		"-c", "credential.helper=global-helper",
		"-c", "credential.https://h.example.helper=global-url-helper",
		"-c", "filter.x.clean=",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("overrides:\n got %q\nwant %q", got, want)
	}
	if n := execKeyOverrides(parseConfigList([]byte("global\x00core.sshcommand\nx\x00local\x00user.name\ny\x00"))); len(n.cfg) != 0 {
		t.Errorf("a repo that sets no exec key got overrides %q", n.cfg)
	}
}

// Every untrusted call keeps fetch and push out of submodules, even one
// whose parent sets no exec key.
func TestUntrustedCallsNeverRecurseIntoSubmodules(t *testing.T) {
	e := newExecEnv(t)
	cmd, err := gitCmd(context.Background(), e.repo, "fetch", "origin")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"fetch.recurseSubmodules=false", "submodule.recurse=false", "push.recurseSubmodules=no"} {
		if !slices.Contains(cmd.Args, want) {
			t.Errorf("args lack %s: %q", want, cmd.Args)
		}
	}
}
