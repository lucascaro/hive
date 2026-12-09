// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/lucascaro/hive/internal/acp/acptest"
	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/registry"
	"github.com/lucascaro/hive/internal/session"
)

// The ACP tests re-execute this test binary as a fake ACP agent.
func TestMain(m *testing.M) {
	if acptest.IsAgent() {
		acptest.Main()
		return
	}
	refuseRealAgents()
	os.Exit(m.Run())
}

// refuseRealAgents makes any spawn whose argv starts with a built-in
// agent's binary (claude, codex, …) fail instead of exec'ing it, as
// does any ACP adapter launch, and stubs the `claude --version` probe:
// a unit test must never start the developer's real agent CLI. A test
// that needs an agent argv stubs the spawn (registry.SetStartSessionForTest
// or SetACPCommandForTest), which replaces this guard. Kept apart from
// internal/registry's identical guard so the change stays test-only.
func refuseRealAgents() {
	bins := map[string]bool{}
	for _, d := range agent.All() {
		for _, argv := range [][]string{d.Cmd, d.ResumeCmd} {
			if len(argv) > 0 {
				bins[argv[0]] = true
			}
		}
	}
	// ACP adapters (npx -y <adapter>) launch outside the PTY seam. This
	// also trusts every folder, as every daemon ACP test already does.
	registry.SetACPCommandForTest(func(agent.Def) ([]string, []string) {
		return []string{"/hive-test-refuses-real-acp-adapter"}, nil
	})
	agent.SetClaudeVersionProbeForTest(func() ([]byte, error) {
		return nil, errors.New("claude --version is not run under test")
	})
	registry.SetStartSessionForTest(func(opts session.Options) (*session.Session, error) {
		if len(opts.Cmd) > 0 && bins[filepath.Base(opts.Cmd[0])] {
			return nil, fmt.Errorf("test tried to spawn the real agent CLI %q; stub the spawn with registry.SetStartSessionForTest", opts.Cmd)
		}
		return session.Start(opts)
	})
}
