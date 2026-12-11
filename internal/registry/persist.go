// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
)

// MetaFile is what we write to <session_dir>/session.json.
type MetaFile struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color"`
	// Order is advisory. index.json's id slice is the authority and
	// is what load() derives each entry's Order from; this copy is
	// only refreshed when the entry itself is rewritten, so it goes
	// stale whenever a sibling is killed or moved.
	Order          int       `json:"order"`
	Created        time.Time `json:"created"`
	Agent          string    `json:"agent,omitempty"`           // canonical agent ID; "" = shell
	ProjectID      string    `json:"project_id,omitempty"`      // owning project; "" = default
	WorktreePath   string    `json:"worktree_path,omitempty"`   // absolute path; "" = no worktree
	WorktreeBranch string    `json:"worktree_branch,omitempty"` // branch backing the worktree
	// AgentSessionID is the agent CLI's conversation id used for
	// per-id resume across daemon restarts. For Claude this equals
	// ID (we pin it via --session-id at first launch); for Codex it's
	// the codex-generated UUID captured post-spawn from the rollout
	// file. Empty ⇔ not pinned / not yet captured / agent does not
	// support per-id resume.
	AgentSessionID string `json:"agent_session_id,omitempty"`
	// AwaitingWorktreeChoice marks an entry that was registered but
	// never spawned because its worktree setup is parked on a user
	// decision (see Entry.awaitingChoice). The resume state itself is
	// in-memory, so this bit exists only to stop boot from reviving
	// such an entry as an ordinary session. Absent in records written
	// by older daemons, which decodes to false — the pre-451 behaviour,
	// and correct for every entry they wrote.
	AwaitingWorktreeChoice bool `json:"awaiting_worktree_choice,omitempty"`
	// Kind is wire.KindACP for an ACP session (spec 496); empty, as in
	// every record written before it, means a PTY session.
	Kind string `json:"kind,omitempty"`
	// SpawnedBy is the principal that created the session; "" = the user.
	SpawnedBy string `json:"spawned_by,omitempty"`
	// ACPMode is the ACP mode CreateSpec.ACPMode asked for; "" = the
	// ceiling. Meaningful only for Kind "acp".
	ACPMode string `json:"acp_mode,omitempty"`
	// ResultSchema is CreateSpec.ResultSchema; nil = none. Meaningful
	// only for Kind "acp".
	ResultSchema json.RawMessage `json:"result_schema,omitempty"`
	// UntrustedConfigOK is Entry.UntrustedConfigOK, always written (false
	// too): a session.json without the key predates explicit folder
	// trust, which is how load() knows which ACP sessions to grandfather.
	UntrustedConfigOK *bool `json:"untrusted_config_ok,omitempty"`
	// Orchestrator is the user's grant (spec 389) letting this session
	// message its siblings. Persisted because it is intent, not derived
	// state: losing it on a restart would silently break a setup.
	Orchestrator bool `json:"orchestrator,omitempty"`
}

// IndexFile is what we write to sessions/index.json.
type IndexFile struct {
	Order []string `json:"order"` // session IDs in display order
}

// ProjectMetaFile is what we write to <project_dir>/project.json.
type ProjectMetaFile struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Color   string    `json:"color"`
	Cwd     string    `json:"cwd,omitempty"`
	Order   int       `json:"order"` // advisory; see MetaFile.Order
	Created time.Time `json:"created"`
	// WorktreeLabels names this project's worktree groups, keyed by
	// worktree path. Absent from every project.json written before the
	// feature existed, which unmarshals to a nil map — safe to read
	// from, so the load path needs no migration.
	WorktreeLabels map[string]string `json:"worktree_labels,omitempty"`
	// RunWorktreeHooks: absent (false) in every project.json written
	// before the setting existed.
	RunWorktreeHooks bool `json:"run_worktree_hooks,omitempty"`
	// FolderTrust: "trusted" or "untrusted". Absent in a project.json
	// written before explicit folder trust, which load() migrates (see
	// trust.go) and writes back with the field set.
	FolderTrust      string            `json:"folder_trust,omitempty"`
	TrustedCommits   []string          `json:"trusted_commits,omitempty"`
	RevokedWorktrees []string          `json:"revoked_worktrees,omitempty"`
	RevokedHeads     map[string]string `json:"revoked_heads,omitempty"`
}

// ProjectIndexFile is what we write to projects/index.json.
type ProjectIndexFile struct {
	Order []string `json:"order"`
}

// IdeaFile is what we write to ideas/<id>.json. There is no index
// file: display order is derived from Created (newest first), so
// nothing has to arbitrate it.
type IdeaFile struct {
	ID        string    `json:"id"`
	ProjectID string    `json:"project_id"`
	Kind      string    `json:"kind"` // wire.IdeaKind*
	Text      string    `json:"text"`
	Status    string    `json:"status"` // wire.IdeaStatus*
	Created   time.Time `json:"created"`
	Updated   time.Time `json:"updated"`
	// SourceSessionID is the session the idea was filed from, kept as
	// provenance only — the idea belongs to the project and outlives
	// that session.
	SourceSessionID string `json:"source_session_id,omitempty"`
	// SessionID is the session started from this idea.
	SessionID string `json:"session_id,omitempty"`
	// ExternalRef is reserved for the GitHub issue an idea is later
	// promoted into. Persisted but not on wire.IdeaInfo: nothing
	// renders it yet, and adding an omitempty field to the wire type
	// when something does is a zero-cost change.
	ExternalRef string `json:"external_ref,omitempty"`
}

// writeAtomic replaces path with data: unique temp file in the same
// directory, then rename. No fsync: right for records that are cheap
// to lose (tombstones, ideas, pins, dictation settings). State the
// registry cannot rebuild goes through writeDurable.
func writeAtomic(path string, data []byte) error {
	return writeFile(path, data, false)
}

// writeFile is the one temp-file-and-rename implementation. The temp
// name is unique (os.CreateTemp) so two concurrent writers of the same
// path cannot clobber each other's temp. With durable, the temp file is
// fsynced before the rename and the directory after it, via the syncFile
// / syncDir seams in archive.go.
func writeFile(path string, data []byte, durable bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if durable {
		if err := syncFile(f); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	if durable {
		return syncDir(dir)
	}
	return nil
}

func marshalJSON(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	return b, nil
}

func writeJSON(path string, v any) error {
	b, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return writeAtomic(path, b)
}

// writeJSONDurable is writeJSON plus fsync of file and directory. Used
// for session.json, project.json and both index.json files: user
// actions write them (create, kill, rename, reorder, never per output
// byte), and a power loss that empties one loses a session's identity
// or the whole ordering.
func writeJSONDurable(path string, v any) error {
	b, err := marshalJSON(v)
	if err != nil {
		return err
	}
	return writeDurable(path, b)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// readState reads one state file into v for load(). It reports whether v
// was filled. A missing file is normal (false, silent). Any other
// failure (unreadable, unparseable) logs path and error, renames the file
// to <name>.corrupt-<unix-ts> so it is kept for inspection and not
// re-read, and counts it toward QuarantinedCount. Nothing is deleted.
func (r *Registry) readState(path string, v any) bool {
	err := readJSON(path, v)
	if err == nil {
		return true
	}
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	dst := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
	for n := 1; ; n++ { // two corruptions in one second must not overwrite
		if _, serr := os.Lstat(dst); serr != nil {
			break
		}
		dst = fmt.Sprintf("%s.corrupt-%d-%d", path, time.Now().Unix(), n)
	}
	r.quarantined.Add(1)
	if rerr := os.Rename(path, dst); rerr != nil {
		log.Printf("registry: corrupt state file %s: %v (quarantine to %s failed: %v)", path, err, dst, rerr)
		return false
	}
	log.Printf("registry: corrupt state file %s: %v; moved to %s", path, err, dst)
	return false
}

// QuarantinedCount is how many corrupt state files load() set aside
// since Open. A later change can surface it in the UI.
func (r *Registry) QuarantinedCount() int { return int(r.quarantined.Load()) }

// removeSessionDir deletes a session's on-disk state, session.json
// first. If the directory removal then fails or the process dies, what
// is left has no session.json, so the next load() cannot re-adopt it.
func (r *Registry) removeSessionDir(id string) {
	dir := filepath.Join(SessionsDir(r.stateDir), id)
	if err := os.Remove(filepath.Join(dir, "session.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("registry: remove session.json for %s: %v", id, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		log.Printf("registry: remove session dir for %s: %v", id, err)
	}
}

// sweepStaleTemps removes *.json.tmp-* files that writeFile left behind
// when the process died between CreateTemp and rename. Run from load(),
// before any writer exists, over the session and project trees (the
// directory itself plus one level of per-entity subdirectories).
func sweepStaleTemps(roots ...string) {
	for _, root := range roots {
		for _, pat := range []string{"*.json.tmp-*", "*/*.json.tmp-*"} {
			matches, _ := filepath.Glob(filepath.Join(root, pat))
			for _, m := range matches {
				if err := os.Remove(m); err != nil {
					log.Printf("registry: remove stale temp %s: %v", m, err)
				}
			}
		}
	}
}
