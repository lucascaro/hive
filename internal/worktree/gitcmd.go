// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/lucascaro/hive/internal/proc"
)

// gitCmd builds `git -C dir <hardening> <args…>`; it is the only way
// this package runs git against a repository (TestGitOnlyThroughGitCmd).
// Callers keep their own I/O and exit-code handling.
//
// The repos it runs in are writable by agents, some of them inside an OS
// sandbox. Anything such an agent writes into .git/config or
// .gitattributes that makes an ordinary git command run a program would
// run that program outside the sandbox, as the daemon. So, whatever the
// repo says:
//   - no hooks: core.hooksPath points nowhere, and every config-defined
//     hook event is disabled by name (git 2.54+, see gitversion.go);
//   - no fsmonitor;
//   - no external diff and no textconv on the diff family;
//   - no ext:: transport, no commit signing.
//
// The keys fetch, push and LFS depend on (credential helpers,
// core.sshCommand, filter and merge drivers, remote upload/receive-pack,
// and the rest of execkeys.go) follow folder trust instead: honoured
// from the repo's own config only where RegisterRepoConfigTrust's
// authority trusts the folder, otherwise replaced by the user's
// system/global value. http.* and url.*.insteadOf stay on.
//
// args may start with `-c key=value` pairs; the subcommand follows them.
func gitCmd(ctx context.Context, dir string, args ...string) (*exec.Cmd, error) {
	full := []string{"-C", dir}
	// A project that opted in (WithHooks) gets its own hooks on the
	// `git worktree add` that creates a worktree, and nowhere else.
	if !(hooksAllowed(ctx) && isWorktreeAdd(args)) {
		hooks, err := noHooksPath()
		if err != nil {
			return nil, fmt.Errorf("worktree: no-hooks path: %w", err)
		}
		for _, ev := range configHookEvents {
			full = append(full, "-c", "hook."+ev+".enabled=false")
		}
		full = append(full, "-c", "core.hooksPath="+hooks)
	}
	full = append(full,
		"-c", "core.fsmonitor=false",
		"-c", "protocol.ext.allow=never",
		"-c", "commit.gpgSign=false",
	)
	var ov execOverrides
	if !repoConfigTrusted(ctx, dir) {
		var err error
		if ov, err = untrustedOverrides(ctx, dir); err != nil {
			return nil, fmt.Errorf("worktree: read git config of %s: %w", dir, err)
		}
		full = append(full, ov.cfg...)
	}
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	full = append(full, args[:i]...)
	if i < len(args) {
		full = append(full, args[i])
		if diffFamily[args[i]] {
			full = append(full, "--no-ext-diff", "--no-textconv")
		}
		// git keeps the first remote.<n>.uploadpack it reads, the repo's,
		// so only the command-line flag can replace it.
		if ov.pinUploadPack && (args[i] == "fetch" || args[i] == "ls-remote") {
			full = append(full, "--upload-pack=git-upload-pack")
		}
		if ov.pinReceivePack && args[i] == "push" {
			full = append(full, "--receive-pack=git-receive-pack")
		}
		full = append(full, args[i+1:]...)
	}
	cmd := proc.CommandContext(ctx, "git", full...)
	cmd.Env = append(gitEnv(), ov.env...)
	// Die with the whole process tree on ctx expiry. `git fetch` forks
	// ssh and credential helpers that inherit its stdout/stderr; killing
	// only git leaves them holding the pipe, and Wait would block until
	// they exit — forever, if one is hung. Callers hold the registry's
	// git lock across these calls, so one stuck child used to freeze
	// every close and create behind it.
	reapOnCancel(cmd)
	return cmd, nil
}

// reapOnCancel makes cmd's whole process tree die with its context and
// bounds the wait for pipes a descendant still holds.
func reapOnCancel(cmd *exec.Cmd) {
	proc.OwnGroup(cmd)
	cmd.Cancel = func() error { return proc.KillTree(cmd.Process) }
	cmd.WaitDelay = pipeGrace
}

// untrustedOverrides lists dir's config and returns the -c arguments that
// undo the repo's own exec keys (see execkeys.go). The listing runs no
// hook and no filter; it is built here, beside gitCmd, as the one other
// process this package starts for a repo.
func untrustedOverrides(ctx context.Context, dir string) (execOverrides, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, "git", "-C", dir, "config", "--list", "-z", "--show-scope", "--includes")
	cmd.Env = gitEnv()
	reapOnCancel(cmd)
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	if ctx.Err() == context.DeadlineExceeded {
		return execOverrides{}, errors.New("git config: timed out")
	}
	if err != nil {
		return execOverrides{}, err
	}
	o := execKeyOverrides(parseConfigList(out))
	o.cfg = append(o.cfg, untrustedRecursion...)
	return o, nil
}

// pipeGrace is how long a git is given to release its output pipes,
// after a kill or after exiting, before Wait gives up on them.
const pipeGrace = 2 * time.Second

// combinedOutput is cmd.CombinedOutput that does not mistake a clean
// exit for a failure. When git exits 0 but a descendant (a background
// helper such as `git maintenance`, or ssh) still holds the pipe, Go
// reports exec.ErrWaitDelay once WaitDelay lapses; the command itself
// succeeded, and treating it as failed would make a good fetch look
// stale or a created worktree look absent.
func combinedOutput(cmd *exec.Cmd) ([]byte, error) {
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	return out, err
}

type hooksKey struct{}

// WithHooks marks ctx as coming from a project that opted in to running
// the repo's own git hooks (post-checkout, e.g. husky or npm install) when
// Hive creates a worktree. gitCmd honours it for `git worktree add` only;
// every other git call keeps hooks off. The hooks run as the daemon,
// outside any agent sandbox, which is why it is opt-in per project.
func WithHooks(ctx context.Context, on bool) context.Context {
	if !on {
		return ctx
	}
	return context.WithValue(ctx, hooksKey{}, true)
}

func hooksAllowed(ctx context.Context) bool {
	on, _ := ctx.Value(hooksKey{}).(bool)
	return on
}

// isWorktreeAdd reports whether args (after any leading -c pairs) is
// `worktree add`.
func isWorktreeAdd(args []string) bool {
	i := 0
	for i+1 < len(args) && args[i] == "-c" {
		i += 2
	}
	return i+1 < len(args) && args[i] == "worktree" && args[i+1] == "add"
}

// diffFamily are the subcommands that honour diff.external and textconv
// drivers. Others reject the flags; none of the others this package runs
// (status without -v included) produces a diff.
var diffFamily = map[string]bool{
	"diff": true, "diff-index": true, "diff-files": true, "diff-tree": true,
	"log": true, "show": true,
}

// configHookEvents are the hook events this package's git commands can
// fire. Config-defined hooks (git 2.54+) run beside the hooks directory,
// so each event is disabled by name; older git ignores the keys.
// TestSafeGit_ConfigHooksDoNotRun proves the list covers every event the
// workflow commands fire.
var configHookEvents = []string{
	"pre-commit", "prepare-commit-msg", "commit-msg", "post-commit",
	"pre-merge-commit", "post-merge", "post-checkout", "reference-transaction",
	"post-index-change", "pre-auto-gc", "pre-push",
}

// scrubbedEnv names the variables that would redirect git at another
// repository or index, whatever the repo itself says.
var scrubbedEnv = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR",
	"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_NAMESPACE", "GIT_PREFIX",
}

// gitEnv is the daemon's environment without scrubbedEnv, plus:
//   - a C locale, so error-text matching means the same on every system;
//   - GIT_OPTIONAL_LOCKS=0, so a read-only status never takes index.lock
//     and races the user's own git (commands that write take their
//     mandatory lock regardless);
//   - GIT_TERMINAL_PROMPT=0: the daemon has no terminal to prompt on.
func gitEnv() []string {
	env := make([]string, 0, len(os.Environ())+4)
envLoop:
	for _, kv := range os.Environ() {
		for _, bad := range scrubbedEnv {
			if strings.HasPrefix(kv, bad+"=") {
				continue envLoop
			}
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C", "LANG=C", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
}
