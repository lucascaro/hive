// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package workflowe2e

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/acp/acptest"
)

// The plugin hived ships (plugins/embed.go, materialized by the daemon, no
// test seam) lists its bundled workflows and runs one end to end against the
// fake ACP adapter: spec criterion 2 of workflow-engine-review-and-completion.
func TestEmbedded_BundledWorkflowRunsEndToEnd(t *testing.T) {
	f, dir := newAgentFixtureFrom(t, true, acptest.FlagGate)
	pid, _ := f.project()

	var ids []string
	list, _ := f.ok("workflows.list", nil)["workflows"].([]any)
	for _, w := range list {
		ids = append(ids, w.(map[string]any)["id"].(string))
	}
	for _, want := range []string{"plan-implement-verify", "review-loop", "fan-out-then-verify"} {
		if !slices.Contains(ids, want) {
			t.Fatalf("workflows.list = %v, missing %q", ids, want)
		}
	}
	// The seam is not compiled out, it is off: the topic is unknown, so it is never answered and no run starts.
	body, _ := json.Marshal(map[string]any{"nonce": "seam", "project_id": pid, "ir": ir("x", []any{human("h", "p")}), "input": map[string]any{}})
	if err := f.c.SendPluginMessage(pluginID, "test.start-run", body); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // the engine handles messages concurrently; give a wrongly enabled seam time to start its run
	if runs, _ := f.ok("runs.list", nil)["runs"].([]any); len(runs) != 0 {
		t.Fatalf("the embedded plugin started a run from test.start-run: %v", runs)
	}

	f.onTurns(dir, func(tc *turn) {
		if strings.HasSuffix(tc.node(), "/work") {
			tc.write("done.txt", "x")
			tc.submit(map[string]any{"summary": "implemented"})
			return
		}
		tc.submit(map[string]any{"verdict": "approve", "feedback": ""})
	})
	run := f.ok("run.start", map[string]any{
		"project_id": pid,
		"workflow":   "review-loop",
		"agents":     map[string]any{"implementer": "claude", "reviewer": "claude"},
		"input":      map[string]any{"task": "add done.txt"},
	})["run_id"].(string)
	f.waitRun(run, "done", wait)
	if got := f.nodeOutput(run, "fix[1]/review")["verdict"]; got != "approve" {
		t.Errorf("review verdict = %v, want approve", got)
	}
	f.eventually(30*time.Second, "the run's sessions to be archived", func() bool { return f.runSessions(run) == 0 })
}
