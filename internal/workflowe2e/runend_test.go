// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package workflowe2e

import (
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lucascaro/hive/internal/acp/acptest"
)

// Run end (B3d as narrowed by the 2026-12 review), against a real hived:
// the engine archives its node sessions and removes, without force, the run
// worktrees no session was in. Branches are always kept.

// runSessions counts the live sessions the run's principal made.
func (f *fixture) runSessions(runID string) int {
	want := "plugin:" + pluginID + "/workflow:" + runID
	reg := f.d.Registry()
	n := 0
	for _, s := range reg.List() {
		if e := reg.Get(s.ID); e != nil && e.SpawnedBy == want {
			n++
		}
	}
	return n
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

func TestRunEnd_ArchivesNodeSessions(t *testing.T) {
	f, dir := newAgentFixture(t, acptest.FlagGate)
	pid, _ := f.project()
	f.onTurns(dir, func(tc *turn) {
		tc.write(tc.node()+".txt", "x")
		tc.submit(map[string]any{"summary": "ok"})
	})
	run := f.startRun(pid, ir("arch", []any{agentNode("a", "p", nil), agentNode("b", "p", nil)}, edge("a", "b")))
	f.waitRun(run, "done", wait)
	f.eventually(30*time.Second, "the run's sessions to be archived", func() bool { return f.runSessions(run) == 0 })
	var names []string
	for _, a := range f.d.Registry().ListArchived() {
		names = append(names, a.Name)
	}
	for _, want := range []string{"arch · a", "arch · b"} {
		if !slices.Contains(names, want) {
			t.Errorf("archived %v, want %q among them (restorable from the archive)", names, want)
		}
	}
	// An agent's worktree goes with its archived session: it is still there, holding the node's work.
	for _, key := range []string{"a", "b"} {
		if wt, _ := f.nodeInfo(run, key)["worktree"].(string); wt == "" || gone(wt) {
			t.Errorf("node %s's worktree %q was removed; it belongs to the archived session", key, wt)
		}
	}
}

func TestCleanup_CommittedRunWorktreeNotRefusedAsUnpushed(t *testing.T) {
	f, dir := newAgentFixture(t, acptest.FlagGate)
	pid, repo := f.project()
	f.onTurns(dir, func(tc *turn) {
		tc.write(tc.node()+".txt", "x")
		tc.submit(map[string]any{"summary": "ok"})
	})
	// Two agents into one check: the check runs in a merge worktree whose branch holds a merge commit nobody pushed.
	run := f.startRun(pid, ir("merge", []any{agentNode("a", "p", nil), agentNode("b", "p", nil), check("c", f.nodeScript("")...)}, edge("a", "c"), edge("b", "c")))
	f.waitRun(run, "done", wait)
	wt, _ := f.nodeInfo(run, "c")["worktree"].(string)
	if wt == "" {
		t.Fatal("the check recorded no worktree")
	}
	f.eventually(30*time.Second, "the merge worktree to be removed", func() bool { return gone(wt) })
	if !slices.Contains(branches(t, repo, run), "hive/wf/"+run+"/c") {
		t.Errorf("branches %v: the merge branch must be kept", branches(t, repo, run))
	}
	if !treeHas(t, repo, "hive/wf/"+run+"/c", "a.txt") || !treeHas(t, repo, "hive/wf/"+run+"/c", "b.txt") {
		t.Error("the kept merge branch lost a node's work")
	}
}

func TestCleanup_RemovesCleanKeepsDirty(t *testing.T) {
	f := newFixture(t)
	pid, _ := f.project()
	// Two checks, each in a base worktree of its own: one leaves an untracked file behind.
	run := f.startRun(pid, ir("dirty", []any{check("clean", f.nodeScript("")...), check("dirty", f.nodeScript("require('fs').writeFileSync('left.txt','x')")...)}))
	f.waitRun(run, "done", wait)
	clean, _ := f.nodeInfo(run, "clean")["worktree"].(string)
	dirty, _ := f.nodeInfo(run, "dirty")["worktree"].(string)
	var kept []any
	f.eventually(30*time.Second, "the dirty worktree to be recorded as kept", func() bool {
		r, _ := f.ok("run.get", map[string]any{"run_id": run})["run"].(map[string]any)
		kept, _ = r["kept_worktrees"].([]any)
		return len(kept) > 0
	})
	if len(kept) != 1 || kept[0] != dirty {
		t.Errorf("kept_worktrees = %v, want [%s]", kept, dirty)
	}
	if gone(dirty) {
		t.Error("the dirty worktree was removed: the user's work must be kept")
	}
	if !gone(clean) {
		t.Errorf("the clean worktree %s was not removed", clean)
	}
}

func TestRunRetry_AfterArchive_CreatesInSameWorktree(t *testing.T) {
	f, dir := newAgentFixture(t, acptest.FlagGate)
	pid, _ := f.project()
	var mu sync.Mutex
	turns := 0
	sawWip := false
	f.onTurns(dir, func(tc *turn) {
		mu.Lock()
		turns++
		n := turns
		if n > 1 {
			sawWip = tc.exists("wip.txt")
		}
		mu.Unlock()
		if n == 1 {
			tc.write("wip.txt", "half done")
			tc.submitEnvelope(map[string]any{"status": "error", "summary": "no"})
			return
		}
		tc.submit(map[string]any{"summary": "ok"})
	})
	run := f.startRun(pid, ir("again", []any{agentNode("a", "p", nil)}))
	f.waitRun(run, "failed", wait)
	first := f.nodeInfo(run, "a")
	f.eventually(30*time.Second, "the failed run's session to be archived", func() bool { return f.runSessions(run) == 0 })
	f.ok("run.retry", map[string]any{"run_id": run})
	f.waitRun(run, "done", wait)
	now := f.nodeInfo(run, "a")
	if now["worktree"] != first["worktree"] {
		t.Errorf("the retry ran in %v, want the archived attempt's worktree %v", now["worktree"], first["worktree"])
	}
	if now["session_id"] == first["session_id"] {
		t.Errorf("the retry reused session %v, want a fresh one beside the archived one", now["session_id"])
	}
	mu.Lock()
	defer mu.Unlock()
	if !sawWip {
		t.Error("the retry did not see the failed attempt's work in its worktree")
	}
}
