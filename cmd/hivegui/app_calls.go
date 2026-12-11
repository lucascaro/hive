// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// App methods that are thin control-connection RPCs: the agent
// catalog, sessions, projects, and worktrees. Each one validates its
// arguments, forwards a wire request, and lets the control read loop
// in app_control.go deliver the answer as an event. Split out of
// app.go; see app.go for the App type itself.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	wruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/lucascaro/hive/internal/agent"
	"github.com/lucascaro/hive/internal/laya"
	"github.com/lucascaro/hive/internal/statedir"
	"github.com/lucascaro/hive/internal/wire"
	"github.com/lucascaro/hive/internal/worktree"
)

type AgentInfo struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Color      string   `json:"color"`
	Available  bool     `json:"available"`
	InstallCmd []string `json:"installCmd,omitempty"`
	// TakesPrompt reports whether this agent can be handed an opening
	// prompt at all — either as argv or typed into its prompt box. The
	// launcher needs it because it offers the prompt box BEFORE the
	// agent is chosen: without it, picking the shell agent (the first
	// row) silently discards what the user wrote. The daemon is still
	// the authority; this only stops the GUI promising something it
	// will refuse.
	TakesPrompt bool `json:"takesPrompt"`
	// ACP reports whether the agent can run as an ACP session at all
	// (spec 496); ACPAvailable whether it can right now, with ACPReason
	// saying why not. ACPExperimental marks an adapter spike 492 never
	// probed (Gemini, Copilot).
	ACP             bool   `json:"acp"`
	ACPAvailable    bool   `json:"acpAvailable"`
	ACPReason       string `json:"acpReason,omitempty"`
	ACPExperimental bool   `json:"acpExperimental"`
	// ACPModes is the agent's ACP permission modes, least permissive
	// first, and ACPDefaultMode the ceiling with no setting — for the
	// Settings screen's ceiling picker. Empty when Hive cannot cap the
	// agent's mode (Gemini, Copilot).
	ACPModes       []agent.ACPMode `json:"acpModes,omitempty"`
	ACPDefaultMode string          `json:"acpDefaultMode,omitempty"`
	// ImagePasteKey: see agent.Def.ImagePasteKey.
	ImagePasteKey string `json:"imagePasteKey,omitempty"`
}

// ListAgents returns every agent definition — built-ins plus the
// user's custom agents. The frontend uses this to populate the
// launcher menu.
func (a *App) ListAgents() []AgentInfo {
	defs := agent.All()
	out := make([]AgentInfo, 0, len(defs))
	// The ACP gates (Pi's unattended setting) are judged on the same
	// file hived reads at spawn.
	st := agent.SpawnSettings()
	for _, d := range defs {
		info := AgentInfo{
			ID:         string(d.ID),
			Name:       d.Name,
			Color:      d.Color,
			Available:  d.Available(),
			InstallCmd: d.InstallCmd,
			// Mirrors registry.deliveryFor's two positive cases. A
			// custom agent is neither: validateCustom builds its Def
			// with ID/Name/Cmd/Color only, so both flags are false by
			// construction.
			TakesPrompt:   d.PositionalPrompt || d.TypedPrompt,
			ImagePasteKey: d.ImagePasteKey,
		}
		if spec := d.ACP(); spec != nil {
			info.ACP = true
			info.ACPExperimental = spec.Experimental
			info.ACPModes, info.ACPDefaultMode = spec.Modes, spec.DefaultMode
			info.ACPAvailable, info.ACPReason = d.ACPAvailable(st)
		}
		out = append(out, info)
	}
	return out
}

// CustomAgent is the JSON shape the settings modal edits. It mirrors
// agent.Custom; camelCase tags match AgentInfo above (the snake_case
// convention applies to the daemon's wire payloads, not to these
// Wails bindings).
type CustomAgent struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Cmd   []string `json:"cmd"`
	Color string   `json:"color"`
}

// ListCustomAgents returns the user's custom agent definitions as
// stored on disk, for the settings modal to edit. Invalid entries are
// included deliberately — the user has to see a broken row to fix it.
//
// A malformed agents.json is an error, not an empty list. Returning
// empty would render as "no custom agents yet" and a subsequent Save
// would overwrite the very file the user needs to repair.
func (a *App) ListCustomAgents() ([]CustomAgent, error) {
	list, err := agent.LoadCustom()
	if err != nil {
		return nil, err
	}
	out := make([]CustomAgent, 0, len(list))
	for _, c := range list {
		out = append(out, CustomAgent{ID: c.ID, Name: c.Name, Cmd: c.Cmd, Color: c.Color})
	}
	return out, nil
}

// SaveCustomAgents validates and writes the full custom-agent list,
// assigning IDs to new entries. It returns a validation error rather
// than silently dropping bad entries so the modal can show the user
// what was wrong — a warning in hived.log would be invisible to them.
//
// The daemon picks the change up on its next agent.Get; no reload
// message is needed.
func (a *App) SaveCustomAgents(list []CustomAgent) error {
	in := make([]agent.Custom, 0, len(list))
	for _, c := range list {
		in = append(in, agent.Custom{ID: c.ID, Name: c.Name, Cmd: c.Cmd, Color: c.Color})
	}
	return agent.SaveCustom(in)
}

// AgentSettings is the payload of GetAgentSettings/SaveAgentSettings —
// a main-package mirror of agent.Settings, for the same reason
// CustomAgent mirrors agent.Custom: Wails generates the TypeScript model
// from the bound type.
type AgentSettings struct {
	// ClaudeTaskTools opts newly started Claude sessions into Claude
	// Code's task tools, which is where the sidebar's plan progress
	// comes from.
	ClaudeTaskTools bool `json:"claude_task_tools"`
	// PiTodoTool has Hive's Pi extension add its hive_todo tool to newly
	// started Pi sessions, which is where a Pi session's plan comes from.
	PiTodoTool bool `json:"pi_todo_tool"`
	// PinTool gives newly started Claude and Pi sessions Hive's pin tool
	// and asks them to pin important responses (spec 566).
	PinTool bool `json:"pin_tool"`
	// LayaEnabled / LayaURL / LayaModel configure the optional Laya
	// state classifier (spec 458). Read live by the daemon.
	LayaEnabled bool   `json:"laya_enabled"`
	LayaURL     string `json:"laya_url"`
	LayaModel   string `json:"laya_model"`
	// ACPModeCeiling is, per agent id, the most permissive mode an ACP
	// session of that agent may run in (spec 496). Missing = the
	// agent's default. Read by hived at every ACP start.
	ACPModeCeiling map[string]string `json:"acp_mode_ceiling"`
}

// GetAgentSettings reads agent-settings.json. A malformed file is an
// error rather than the defaults, so the Settings screen can refuse to
// save over the file the user was trying to fix.
func (a *App) GetAgentSettings() (AgentSettings, error) {
	s, err := agent.LoadSettings()
	return AgentSettings{
		ClaudeTaskTools: s.ClaudeTaskTools, PiTodoTool: s.PiTodoTool, PinTool: s.PinTool,
		LayaEnabled: s.LayaEnabled, LayaURL: s.LayaURL, LayaModel: s.LayaModel,
		ACPModeCeiling: s.ACPModeCeiling,
	}, err
}

// SaveAgentSettings writes agent-settings.json. hived reads it when it
// spawns a session, so no IPC is needed — and so the change reaches
// newly started sessions only: a running process keeps the environment
// it was started with.
func (a *App) SaveAgentSettings(s AgentSettings) error {
	return agent.SaveSettings(agent.Settings{
		ClaudeTaskTools: s.ClaudeTaskTools, PiTodoTool: s.PiTodoTool, PinTool: s.PinTool,
		LayaEnabled: s.LayaEnabled, LayaURL: s.LayaURL, LayaModel: s.LayaModel,
		ACPModeCeiling: s.ACPModeCeiling,
	})
}

// layaHealthTimeout bounds the Settings screen's connection test. A
// local server answers /health in milliseconds; a hung one should not
// hold the button for long.
const layaHealthTimeout = 2 * time.Second

// layaProbeTimeout bounds the test classification, which on a cold
// server includes loading the checkpoint.
const layaProbeTimeout = 20 * time.Second

// TestLayaConnection checks that endpoint can actually classify, and
// returns "" when it can or a one-line reason otherwise. /health alone
// is not proof: any service answers 200 there, so it then asks one
// real /v1/systemone question — about a one-character placeholder
// screen, never a session's text — of model, the checkpoint the daemon
// will ask (empty: the server's default). An empty endpoint tests the
// default URL.
// The key, if any, is HIVE_LAYA_API_KEY, as for the daemon.
func (a *App) TestLayaConnection(endpoint, model string) string {
	base := agent.Settings{LayaURL: endpoint}.LayaEndpoint()
	client := laya.NewClient()
	ctx, cancel := context.WithTimeout(context.Background(), layaHealthTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/health", nil)
	if err != nil {
		return err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return err.Error()
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Sprintf("%s/health answered %s", base, resp.Status)
	}
	// A cold server loads its checkpoint on the first question, so this
	// one gets longer than the health check.
	qctx, qcancel := context.WithTimeout(context.Background(), layaProbeTimeout)
	defer qcancel()
	if _, err := laya.Classify(qctx, client, laya.Request{
		BaseURL: base, Model: strings.TrimSpace(model), APIKey: os.Getenv("HIVE_LAYA_API_KEY"),
	}, "$"); err != nil {
		return "reachable, but it could not classify: " + err.Error()
	}
	return ""
}

// ExternalPlanReviewer mirrors agent.ExternalReviewer for the bound
// method below.
type ExternalPlanReviewer struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Active bool   `json:"active"`
}

// GetExternalPlanReviewers lists the other ExitPlanMode reviewers the
// user has set up, so the Settings screen can say what choosing Hive as
// the reviewer will and will not switch off. User and managed settings
// plus plugins only: the Settings screen has no project directory, and
// a project-level reviewer is detected per session by the daemon.
func (a *App) GetExternalPlanReviewers() []ExternalPlanReviewer {
	home, err := os.UserHomeDir()
	if err != nil {
		return []ExternalPlanReviewer{}
	}
	out := []ExternalPlanReviewer{}
	for _, r := range agent.ExternalPlanReviewers(agent.ReviewerPaths{Home: home, Managed: agent.ManagedSettingsPath()}) {
		out = append(out, ExternalPlanReviewer{Kind: r.Kind, ID: r.ID, Active: r.Active})
	}
	return out
}

// CreateSessionOpts is the request CreateSession takes. A struct, not
// a parameter list: the positional form had reached twelve arguments,
// which is well past the point where the next reader can call it
// correctly, and Wails names each field in the generated TS binding.
//
// Zero values mean "unset" throughout, so the frontend passes only the
// fields an opening actually decides.
type CreateSessionOpts struct {
	// Agent is the canonical ID from ListAgents (e.g. "claude"), or ""
	// for a generic shell.
	Agent string `json:"agent"`
	// Project is the owning project; "" means the default project.
	Project string `json:"project"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Cols    int    `json:"cols"`
	Rows    int    `json:"rows"`
	// UseWorktree, when true and the project's cwd is a git repo, makes
	// the daemon spawn the session inside a fresh git worktree under
	// <gitRoot>/.worktrees/.
	UseWorktree bool `json:"useWorktree"`
	// InsertAfter names the session the new one should sit directly
	// beneath in the display order (usually the active session); ""
	// appends.
	InsertAfter string `json:"insertAfter"`
	// Branch names the worktree's branch when UseWorktree is set; ""
	// lets the daemon generate one.
	Branch string `json:"branch"`
	// WorktreePath runs the session in an EXISTING worktree instead of
	// creating one — the worktree browser's "open a session here"
	// action — and takes precedence over UseWorktree.
	WorktreePath string `json:"worktreePath"`
	// ContinueConversation asks the agent to pick up its most recent
	// conversation in that worktree rather than starting a fresh one.
	ContinueConversation bool `json:"continueConversation"`
	// InitialPrompt is the opening turn to seed the agent with — the
	// inbox's "Start session" action. Claude and Pi take it as an argv
	// positional; every other agent has it typed into the PTY once the
	// session first goes idle.
	InitialPrompt string `json:"initialPrompt"`
	// IdeaID is the idea the session is being started from. The daemon
	// flips it to `started` once the prompt is delivered.
	IdeaID string `json:"ideaId"`
	// Kind is the session kind: "" or "pty" for a terminal session,
	// "acp" for one the daemon drives over ACP (spec 496).
	Kind string `json:"kind"`
	// Orchestrator grants the new session leave to message its siblings
	// (spec 389): the launcher's "May direct other sessions".
	Orchestrator bool `json:"orchestrator"`
	// AllowUntrustedConfig is the user's confirmation that a Codex or
	// Pi ACP session may start in a folder they have not trusted.
	AllowUntrustedConfig bool `json:"allowUntrustedConfig"`
	// ReqID, when non-zero, is echoed on the ERROR that answers this
	// create, so the GUI can tell which of its creates was refused.
	ReqID int `json:"reqId"`
}

// CreateSession asks the daemon to create a new session. The daemon
// broadcasts a SESSION_EVENT(added) over the control connection; the
// frontend updates the sidebar from that, so there is no session id to
// return here.
func (a *App) CreateSession(opts CreateSessionOpts) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	if opts.WorktreePath != "" {
		// Resuming existing work never creates a worktree; asking for
		// both would stack a nested one inside it.
		opts.UseWorktree = false
	}
	return cs.WriteJSON(wire.FrameCreateSession, wire.CreateSpec{
		Agent:                opts.Agent,
		ProjectID:            opts.Project,
		Name:                 opts.Name,
		Color:                opts.Color,
		Cols:                 opts.Cols,
		Rows:                 opts.Rows,
		UseWorktree:          opts.UseWorktree,
		Branch:               opts.Branch,
		WorktreePath:         opts.WorktreePath,
		ContinueConversation: opts.ContinueConversation,
		InsertAfterSessionID: opts.InsertAfter,
		InitialPrompt:        opts.InitialPrompt,
		IdeaID:               opts.IdeaID,
		Kind:                 opts.Kind,
		Orchestrator:         opts.Orchestrator,
		AllowUntrustedConfig: opts.AllowUntrustedConfig,
		ReqID:                opts.ReqID,
	})
}

// ListWorktrees asks the daemon for the project's worktree inventory.
// The reply arrives asynchronously as the "worktree:list" event on the
// control connection — the same fanout every other control response
// uses — so the browser re-renders from the event, not from a return
// value.
func (a *App) ListWorktrees(projectID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameListWorktrees, wire.ListWorktreesReq{ProjectID: projectID})
}

// RemoveWorktree deletes a worktree. The daemon refuses with
// "worktree_in_use", "worktree_dirty" or "worktree_unpushed" on the
// control:error channel; the GUI confirms and retries with force for
// the latter two. force never overrides the in-use refusal.
// deleteBranch additionally removes the branch the worktree was on.
// The GUI sends no req_id and no workflow_run_id (those are a plugin's),
// so it never gets an ACK and never gets the run-branch unpushed
// exemption: the WORKTREES reply is its only confirmation.
func (a *App) RemoveWorktree(projectID, path string, force, deleteBranch, deleteRemote bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRemoveWorktree, wire.RemoveWorktreeReq{
		ProjectID: projectID, Path: path, Force: force,
		DeleteBranch: deleteBranch, DeleteRemote: deleteRemote,
	})
}

// CreateWorktree materializes a worktree for a branch — normally one
// that already exists with no worktree (an orphaned branch).
func (a *App) CreateWorktree(projectID, branch string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameCreateWorktree, wire.CreateWorktreeReq{
		ProjectID: projectID, Branch: branch,
	})
}

// PrepareWorktree asks the daemon for a worktree on a workflow run's
// branch (spec 528). The answer is the "worktree:prepared" event, or a
// "control:error" carrying reqID. No GUI surface uses it yet; it is
// bound for the workflow UI.
func (a *App) PrepareWorktree(reqID int, projectID, runID, branch, base string, merge []string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FramePrepareWorktree, wire.PrepareWorktreeReq{
		ReqID: reqID, ProjectID: projectID, WorkflowRunID: runID,
		Branch: branch, Base: base, Merge: merge,
	})
}

// CommitWorktree commits everything in a workflow run's worktree (spec
// 528). The answer is the "control:ack" event carrying reqID.
func (a *App) CommitWorktree(reqID int, projectID, runID, branch, message string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameCommitWorktree, wire.CommitWorktreeReq{
		ReqID: reqID, ProjectID: projectID, WorkflowRunID: runID,
		Branch: branch, Message: message,
	})
}

// SendPluginMessage sends a message to a running plugin (spec 528). The
// plugin's own messages arrive as the "plugin:message" event. dataJSON is
// any JSON document, or empty for none; the daemon refuses a topic that
// is not [a-z][a-z0-9._-]{0,63}, a frame over 64 KiB, and a plugin that
// is not running.
func (a *App) SendPluginMessage(pluginID, topic, dataJSON string) error {
	var data json.RawMessage
	if strings.TrimSpace(dataJSON) != "" {
		if !json.Valid([]byte(dataJSON)) {
			return errors.New("plugin message data is not valid JSON")
		}
		data = json.RawMessage(dataJSON)
	}
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FramePluginMessage, wire.PluginMessage{PluginID: pluginID, Topic: topic, Data: data})
}

// DeleteBranch removes a local branch that has no worktree. The daemon
// refuses with "branch_unmerged" when the branch holds commits that are
// not merged; the GUI confirms and retries with force.
func (a *App) DeleteBranch(projectID, branch string, force, deleteRemote bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameDeleteBranch, wire.DeleteBranchReq{
		ProjectID: projectID, Branch: branch, Force: force, DeleteRemote: deleteRemote,
	})
}

// RenameWorktree renames a worktree's branch and moves its directory
// to match. Refused while a session is running inside it.
func (a *App) RenameWorktree(projectID, path, newBranch string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRenameWorktree, wire.RenameWorktreeReq{
		ProjectID: projectID, Path: path, NewBranch: newBranch,
	})
}

// SetWorktreeLabel names a worktree group, or clears the name when
// label is empty. It renames nothing — not the sessions in the
// worktree, not the branch, not the directory — and unlike the other
// worktree calls it is allowed while sessions are running inside it.
func (a *App) SetWorktreeLabel(projectID, path, label string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetWorktreeLabel, wire.SetWorktreeLabelReq{
		ProjectID: projectID, Path: path, Label: label,
	})
}

// DuplicateSession creates a new session pinned to an explicit cwd —
// used by the GUI's ⌘K / ⇧⌘K shortcuts to fork the active session into
// the same project + directory (and same worktree, if the source had
// one). The caller resolves the cwd on the JS side from the source
// session's worktree path or its project's cwd.
//
// UseWorktree is forced to false here: when cwd already points inside a
// worktree, we want to *reuse* it, not stack a nested worktree on top.
// Passing agentID="" creates a generic shell session.
// insertAfter is normally the id of the session being duplicated, so
// the copy lands directly beneath its source; "" appends.
func (a *App) DuplicateSession(agentID, projectID, cwd string, insertAfter string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameCreateSession, wire.CreateSpec{
		Agent:                agentID,
		ProjectID:            projectID,
		Cwd:                  cwd,
		UseWorktree:          false,
		InsertAfterSessionID: insertAfter,
	})
}

// CreateProject creates a new project. folderTrusted is the user's
// choice to trust the folder's agent config (hooks, MCP servers).
func (a *App) CreateProject(name, color, cwd string, runWorktreeHooks, folderTrusted bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameCreateProject, wire.CreateProjectReq{
		Name: name, Color: color, Cwd: cwd, RunWorktreeHooks: runWorktreeHooks,
		FolderTrusted: folderTrusted,
	})
}

// SetProjectFolderTrust trusts or untrusts a project's folder: whether
// its own agent config (Claude hooks, .mcp.json servers, Codex and Pi
// folder config) may run. A refusal (trust_refused for a home or root
// folder) arrives on control:error.
func (a *App) SetProjectFolderTrust(id string, on bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUpdateProject, wire.UpdateProjectReq{
		ProjectID: id, FolderTrusted: &on,
	})
}

// TrustWorktree answers a worktree whose folder trust was withheld by
// the provenance rule: trust head, the commit the user was shown (and
// later commits on it that leave the agent config alone), or keep it
// untrusted. The result arrives as project:event.
func (a *App) TrustWorktree(projectID, path string, trust bool, head string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameTrustWorktree, wire.TrustWorktreeReq{
		ProjectID: projectID, Path: path, Trust: trust, Head: head,
	})
}

// SetProjectWorktreeHooks opts a project in or out of running the repo's
// own git hooks (post-checkout) when the daemon creates a worktree for it.
// Separate from UpdateProject because a bool cannot say "no change".
func (a *App) SetProjectWorktreeHooks(id string, on bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUpdateProject, wire.UpdateProjectReq{
		ProjectID: id, RunWorktreeHooks: &on,
	})
}

// KillProject removes a project. If killSessions is true, every
// session in the project is also killed; otherwise sessions are
// reassigned to the default project. deleteIdeas is the confirmation
// override for project_has_ideas: the daemon refuses while the project
// still holds open ideas, and the GUI retries with it set once the user
// has said yes.
func (a *App) KillProject(id string, killSessions, deleteIdeas bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameKillProject, wire.KillProjectReq{
		ProjectID: id, KillSessions: killSessions, DeleteIdeas: deleteIdeas,
	})
}

// UpdateProject patches name/color/cwd/order. Empty strings on
// name/color/cwd mean "no change"; -1 on order means "no change".
func (a *App) UpdateProject(id, name, color, cwd string, order int) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	req := wire.UpdateProjectReq{ProjectID: id}
	if name != "" {
		req.Name = &name
	}
	if color != "" {
		req.Color = &color
	}
	if cwd != "" {
		req.Cwd = &cwd
	}
	if order >= 0 {
		req.Order = &order
	}
	return cs.WriteJSON(wire.FrameUpdateProject, req)
}

// LaunchDir returns the cwd captured at GUI startup; useful for the
// new-project default cwd.
func (a *App) LaunchDir() string { return a.launchDir }

// StateDirID identifies the daemon registry this GUI is attached to,
// as the first 8 hex chars of sha256(statedir.Path()).
//
// Every hivegui process shares ONE webview localStorage — WKWebView
// keys its store on the bundle id, not on the socket — while each
// daemon owns a registry with its own project UUIDs. The frontend
// suffixes its persisted project-id sets with this value so a GUI on
// one state dir stops pruning away another's ids as "projects that no
// longer exist" (#340).
//
// Hashed rather than returned raw so a filesystem path never lands in
// web storage; truncated because 8 hex chars is plenty to separate the
// handful of state dirs one machine ever has.
func (a *App) StateDirID() string {
	// Cleaned first: the same directory spelled two ways (trailing
	// slash, a relative path) would otherwise hash to different buckets
	// and silently start that instance from a clean slate.
	sum := sha256.Sum256([]byte(filepath.Clean(statedir.Path())))
	return hex.EncodeToString(sum[:])[:8]
}

// PickDirectory opens the OS native folder picker and returns the
// selected path, or "" if the user cancelled. defaultDir, if
// non-empty, sets the dialog's starting location.
func (a *App) PickDirectory(defaultDir string) (string, error) {
	open := func(dir string) (string, error) {
		return wruntime.OpenDirectoryDialog(a.ctx, wruntime.OpenDialogOptions{
			Title:                "Choose project directory",
			DefaultDirectory:     dir,
			CanCreateDirectories: true,
		})
	}
	return pickDirectoryWith(open, pickDirectoryDefault(defaultDir, a.launchDir))
}

// pickDirectoryDefault chooses the folder the picker opens on: the
// caller's directory if it exists, else launchDir if that does, else
// none. macOS NSOpenPanel silently fails when DefaultDirectory points
// at a missing path, which is why a saved cwd that no longer exists
// falls through rather than being passed along.
//
// Each candidate is resolved through resolveDir first. Wails validates
// DefaultDirectory with os.Lstat, so a symlink — or, on Windows, a
// junction such as C:\Users\me\git -> D:\git — is refused as "does not
// exist" even though os.Stat (and the user) see a directory. That
// refusal is what made New Project's Browse… do nothing for a Hive
// launched from inside a junction. The resolved path is what the dialog
// opens on either way.
func pickDirectoryDefault(defaultDir, launchDir string) string {
	for _, dir := range []string{defaultDir, launchDir} {
		if dir == "" {
			continue
		}
		resolved, err := resolveDir(dir)
		if err != nil {
			// Unresolvable is as good as missing: handing the raw path
			// over would only move the refusal into the runtime.
			continue
		}
		if st, err := os.Stat(resolved); err == nil && st.IsDir() {
			return resolved
		}
	}
	return ""
}

// pickDirectoryWith runs the dialog and, if the runtime refuses the
// default directory it was given, runs it once more with none: a picker
// that opens on the wrong folder beats one that never opens. Any other
// error, and a cancel ("" with no error), is returned as-is.
func pickDirectoryWith(open func(dir string) (string, error), dir string) (string, error) {
	res, err := open(dir)
	if err != nil && dir != "" && isDefaultDirRefusal(err) {
		return open("")
	}
	return res, err
}

// isDefaultDirRefusal matches the error Wails' runtime returns from its
// own pre-check ("default directory '…' does not exist"), which is the
// only failure that happens before the dialog is shown. Anything else
// that mentions a missing path came from the dialog itself and is not
// worth a second showing.
func isDefaultDirRefusal(err error) bool {
	msg := err.Error()
	return strings.HasPrefix(msg, "default directory ") && strings.HasSuffix(msg, "does not exist")
}

// Confirm shows a native yes/no dialog and reports the user's choice.
// Wails' WebKit on macOS silently no-ops window.confirm(), so the
// frontend routes confirmations through here instead.
func (a *App) Confirm(title, message string) bool {
	res, err := wruntime.MessageDialog(a.ctx, wruntime.MessageDialogOptions{
		Type:          wruntime.QuestionDialog,
		Title:         title,
		Message:       message,
		Buttons:       []string{"OK", "Cancel"},
		DefaultButton: "OK",
		CancelButton:  "Cancel",
	})
	if err != nil {
		return false
	}
	return confirmAccepted(res)
}

// confirmAccepted reports whether a MessageDialog result is the
// affirmative answer. The label we get back is the backend's choice,
// not ours: macOS honours the Buttons slice above and returns "OK", but
// Wails' Windows backend ignores Buttons entirely — a QuestionDialog
// becomes MB_YESNO, so the user sees native Yes/No and the Win32 code
// is mapped through a fixed table whose affirmatives are "Yes" (IDYES)
// and "Ok" (IDOK, lowercase k — "OK" never appears). Matching only
// "OK" made Confirm return false forever on Windows, silently
// no-opping every confirm-gated action. See TestConfirmAccepted.
func confirmAccepted(res string) bool {
	switch res {
	case "OK", "Ok", "Yes":
		return true
	}
	return false
}

// OpenNewWindow spawns a second Hive GUI process. Wails v2 does not
// natively support multiple windows in a single process, so we
// re-exec the GUI binary as a detached child. The two GUIs share
// the same hived (single-instance daemon enforced by the socket
// lock), so sessions are visible from either window — each window
// can independently maximize a different session.
func (a *App) OpenNewWindow() error {
	return spawnNewGUI(a.launchDir)
}

// CloseWindow quits this GUI process. Because each window is its own
// process (multi-window is implemented by re-exec), closing the last
// window naturally ends Hive — no explicit "quit app" plumbing
// needed.
func (a *App) CloseWindow() {
	log.Printf("hivegui: CloseWindow requested by frontend")
	wruntime.Quit(a.ctx)
}

// KillSession asks the daemon to terminate a session. force=true
// skips the dirty-worktree safety check and discards uncommitted
// changes. Without force, killing a session whose worktree has
// uncommitted changes returns a "worktree_dirty" control error so
// the GUI can confirm with the user.
func (a *App) KillSession(id string, force bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameKillSession, wire.KillSessionReq{
		SessionID: id, Force: force,
	})
}

// KillSessionAndWorktree closes the session and deletes its worktree in
// one daemon-side operation. Kept separate from KillSession so the
// destructive variant is never reachable by passing the wrong boolean.
func (a *App) KillSessionAndWorktree(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameKillSession, wire.KillSessionReq{
		SessionID: id, Force: true, RemoveWorktree: true,
	})
}

// RestoreSession reopens a session closed earlier, rebuilding it from
// the tombstone the close left in the daemon's state dir. An empty id
// means "the most recently closed one" — resolved daemon-side so the
// client cannot race a retention prune between listing and restoring.
//
// The restored entry arrives on the ordinary session event stream; a
// "session:restored" event follows with whatever could not be brought
// back (scrollback never can be).
func (a *App) RestoreSession(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRestoreSession, wire.RestoreSessionReq{SessionID: id})
}

// ListClosedSessions asks for the sessions that can still be reopened,
// most recently closed first. The daemon answers with a "closed:list"
// event rather than a return value, like every other control query.
func (a *App) ListClosedSessions() error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameListClosed, wire.ListClosedReq{})
}

// ArchiveSession stops a session and keeps a durable record of it so it
// can be brought back later (spec 518). Unlike KillSession it never
// touches the worktree, so there is no dirty-worktree confirm. The
// removal arrives on the ordinary session event stream, then an
// "archived:list" event refreshes the archived list. The GUI sends no
// req_id, so the daemon's optional ACK (a plugin's confirmation) is not
// used here.
func (a *App) ArchiveSession(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameArchiveSession, wire.ArchiveSessionReq{SessionID: id})
}

// ListArchivedSessions asks for every archived session; the daemon
// answers with an "archived:list" event.
func (a *App) ListArchivedSessions() error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameListArchived, wire.ListArchivedReq{})
}

// UnarchiveSession brings an archived session back. The id is
// required: there is no "latest" shorthand. The entry arrives on the
// session event stream, followed by "session:restored" with whatever
// could not be brought back.
func (a *App) UnarchiveSession(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUnarchiveSession, wire.UnarchiveSessionReq{SessionID: id})
}

// DeleteArchivedSession discards an archived session for good.
// removeWorktree also deletes its worktree; force allows that when the
// worktree has uncommitted changes, which otherwise comes back as a
// "worktree_dirty" control error.
func (a *App) DeleteArchivedSession(id string, removeWorktree, force bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameDeleteArchived, wire.DeleteArchivedReq{
		SessionID: id, RemoveWorktree: removeWorktree, Force: force,
	})
}

// RestartSession asks the daemon to recycle the agent process for
// the given session in place. The session entry (name/color/order/
// worktree) is preserved; the new process uses the agent's resume
// flag (e.g. `claude --continue`) when available so the prior
// conversation is picked back up.
func (a *App) RestartSession(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRestartSession, wire.RestartSessionReq{
		SessionID: id,
	})
}

// IsGitRepo reports whether path is inside a git repository. The GUI
// uses this to gate the launcher's worktree checkbox.
func (a *App) IsGitRepo(path string) bool {
	return worktree.IsGitRepo(path)
}

// OpenURL hands a URL to the OS default browser. Used by the xterm
// web-links addon and the OSC 8 link handler when the user clicks a
// URL in a session.
//
// Only web and mail schemes are forwarded. Terminal content is
// attacker-influenced (agent output, a cat'd README), and OSC 8 lets
// it label a file:// or custom-scheme URI with any visible text;
// BrowserOpenURL would launch whatever handles that scheme.
func (a *App) OpenURL(rawURL string) {
	if !allowedURL(rawURL) {
		log.Printf("hivegui: refusing to open URL with disallowed scheme: %q", rawURL)
		return
	}
	wruntime.BrowserOpenURL(a.ctx, rawURL)
}

// allowedURL reports whether raw parses as an absolute URL whose
// scheme is http, https or mailto.
func allowedURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

// UpdateSession patches name/color/order. Empty strings on name/color
// mean "do not change"; -1 on order means "do not change".
func (a *App) UpdateSession(id, name, color string, order int) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	req := wire.UpdateSessionReq{SessionID: id}
	if name != "" {
		req.Name = &name
	}
	if color != "" {
		req.Color = &color
	}
	if order >= 0 {
		req.Order = &order
	}
	return cs.WriteJSON(wire.FrameUpdateSession, req)
}

// SetSessionAttention tells the daemon whether a session still wants
// the user's attention. The GUI calls it with false when the user
// focuses a session — the daemon sets the flag from the terminal bell,
// but only a client knows the user has actually looked.
//
// Its own binding rather than another positional argument on
// UpdateSession: everything that one carries is persisted state
// broadcast as "updated", and this is neither. The daemon routes the
// two apart for that reason, and a shared entry point would invite
// them back together.
func (a *App) SetSessionAttention(id string, want bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUpdateSession, wire.UpdateSessionReq{
		SessionID:      id,
		NeedsAttention: &want,
	})
}

// ---------- ideas ----------
//
// Same shape as the project and session calls above: a request goes
// out, and the daemon's answer (IDEAS, or an IDEA_EVENT fanned out to
// every control connection) arrives through the read loop in
// app_control.go as an "idea:list" / "idea:event" event.

// ListIdeas asks for one project's ideas, or for every project's when
// projectID is empty. The frontend calls it once at boot; after that
// the fan-out keeps it current.
func (a *App) ListIdeas(projectID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameListIdeas, wire.ListIdeasReq{ProjectID: projectID})
}

// GetActivity asks for one session's stored tool ring and plan. The
// frontend calls it when an activity view first renders a session;
// after that the ACTIVITY fan-out keeps it current, which is why
// nobody pays for the whole ring of every session at connect.
func (a *App) GetActivity(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameGetActivity, wire.GetActivityReq{SessionID: sessionID})
}

// GetPins asks for one session's pin headers (spec 566). They arrive as
// one or more "pins:page" events, done on the last; after that the
// "pins:changed" fan-out keeps them current.
func (a *App) GetPins(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameGetPins, wire.GetPinsReq{SessionID: sessionID})
}

// GetPinBody asks for one pin's body, answered as a "pins:body" event.
func (a *App) GetPinBody(sessionID, pinID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameGetPinBody, wire.GetPinBodyReq{SessionID: sessionID, ID: pinID})
}

// Unpin removes one pin; "pins:changed" reports it to every window.
func (a *App) Unpin(sessionID, pinID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUnpin, wire.UnpinReq{SessionID: sessionID, ID: pinID})
}

// UnpinAll removes every pin in a session. The GUI confirms first.
func (a *App) UnpinAll(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUnpinAll, wire.UnpinAllReq{SessionID: sessionID})
}

// GetAcpTranscript asks for an ACP session's whole transcript. The
// answer arrives as an "acp:transcript" event with reset set; after
// that the ACP_TRANSCRIPT fan-out keeps it current.
func (a *App) GetAcpTranscript(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameGetAcpTranscript, wire.GetAcpTranscriptReq{SessionID: sessionID})
}

// PromptAcp sends one user turn to an ACP session. The daemon refuses
// with "acp_busy" on the control:error channel while a turn is running.
func (a *App) PromptAcp(sessionID, text string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FramePromptAcp, wire.PromptAcpReq{SessionID: sessionID, Text: text})
}

// CancelAcp stops an ACP session's running turn (idempotent: a session
// with no turn running is a no-op). No GUI surface uses it yet; it is
// bound for the workflow UI.
func (a *App) CancelAcp(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameCancelAcp, wire.CancelAcpReq{SessionID: sessionID})
}

// AnswerPermission answers the permission request an ACP session is
// blocked on with one of the options it offered.
func (a *App) AnswerPermission(sessionID, requestID, optionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameAnswerPermission, wire.AnswerPermissionReq{
		SessionID: sessionID, RequestID: requestID, OptionID: optionID,
	})
}

// SetSessionKind takes an ACP session over in a terminal (kind "pty")
// or hands it back to ACP ("acp"). allowUntrusted is the user's
// confirmation for a hand-back to Codex or Pi in an untrusted folder.
// Refusals arrive on control:error.
func (a *App) SetSessionKind(sessionID, kind string, allowUntrusted bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetSessionKind, wire.SetSessionKindReq{
		SessionID: sessionID, Kind: kind, AllowUntrustedConfig: allowUntrusted,
	})
}

// SendToSession hands a session a one-line note (spec 338). The answer
// arrives as "session:sent"; a refusal (session_busy, session_dead,
// delivery_failed, no_such_session, bad_payload) arrives as
// "control:error" carrying the session id.
func (a *App) SendToSession(sessionID, text string, queue bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSendToSession, wire.SendToSessionReq{SessionID: sessionID, Text: text, Queue: queue})
}

// ReportFocusedSession tells the daemon which session this window is
// showing the user (spec 553), so the menu bar's capture HUD can offer
// it as the default target. Fire-and-forget: a report that misses (no
// control connection yet) is replaced by the next one.
func (a *App) ReportFocusedSession(sessionID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetFocusedSession, wire.SetFocusedSessionReq{SessionID: sessionID})
}

// SetGlobalHotkey stores the capture-HUD chord with the daemon (spec
// 553), as a macOS virtual key code and Carbon modifier mask. The
// frontend converts the user's keymap chord; the daemon answers with a
// DICTATION broadcast ("dictation:settings") when it changed. Only the
// chord is sent, so the Handy switch is left as it is.
func (a *App) SetGlobalHotkey(keyCode, modifiers uint32, enabled bool) error {
	h := wire.GlobalHotkey{KeyCode: keyCode, Modifiers: modifiers, Enabled: enabled}
	return a.setDictation(wire.SetDictationReq{Hotkey: &h})
}

// SetHandyAutoStart switches whether opening the capture HUD starts
// Handy recording (spec 573). Only the switch is sent.
func (a *App) SetHandyAutoStart(on bool) error {
	return a.setDictation(wire.SetDictationReq{HandyAutoStart: &on})
}

func (a *App) setDictation(req wire.SetDictationReq) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetDictation, req)
}

// SetSessionNotifyWhenIdle arms or disarms the one-shot "ping me when
// this session stops working" bell (spec 338). The daemon clears it
// after it fires and announces that with a SESSION_EVENT(idle_ping).
func (a *App) SetSessionNotifyWhenIdle(sessionID string, want bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUpdateSession, wire.UpdateSessionReq{SessionID: sessionID, NotifyWhenIdle: &want})
}

// SetSessionOrchestrator grants or revokes a session's leave to message
// its siblings (spec 389). The daemon persists it and announces the
// change as an ordinary session update.
func (a *App) SetSessionOrchestrator(sessionID string, want bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameUpdateSession, wire.UpdateSessionReq{SessionID: sessionID, Orchestrator: &want})
}

// SearchTranscript asks the daemon to search one session's agent
// transcript. The answer arrives as the "transcript:matches" event.
//
// The daemon searches rather than handing over the file: a frame is
// capped at 1 MiB and real transcripts reach tens of MB.
func (a *App) SearchTranscript(sessionID string, query string, maxMatches int, reqID int) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSearchTranscript, wire.SearchTranscriptReq{
		SessionID: sessionID, ReqID: reqID, Query: query, MaxMatches: maxMatches,
	})
}

// GetTranscriptLines asks for a window of transcript lines centered on
// one match. reqID is echoed back so the caller can discard a stale
// response: two windows differing only in center carry no other
// distinguishing field and can land out of order.
//
// focusLine/focusCol name the active match (focusLine < 0 for none), so a
// long line holding it is sent as a slice around the match.
func (a *App) GetTranscriptLines(sessionID string, reqID int, center int, count int, focusLine int, focusCol int) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	req := wire.GetTranscriptLinesReq{
		SessionID: sessionID, ReqID: reqID, Center: center, Count: count,
	}
	if focusLine >= 0 {
		req.Focus = &wire.TranscriptFocus{Line: focusLine, Col: focusCol}
	}
	return cs.WriteJSON(wire.FrameGetTranscriptLines, req)
}

// AddIdea files one idea. sessionID is the session it was captured
// from and may be empty; projectID may be empty too, in which case the
// daemon resolves it from sessionID's live registry entry. An empty
// kind means "idea".
func (a *App) AddIdea(sessionID, projectID, kind, text string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameAddIdea, wire.AddIdeaReq{
		SessionID: sessionID, ProjectID: projectID, Kind: kind, Text: text,
	})
}

// UpdateIdea patches an idea. Empty strings mean "do not change", the
// same convention as UpdateProject/UpdateSession — none of these
// fields has a legitimate empty value: the text is never empty, and
// status, kind and project id are closed sets with no empty member.
//
// kind and projectID are the inbox's correction path: the capture
// sheet pre-fills the project from whatever session was focused, so a
// mis-filed note is an ordinary mistake rather than user error.
func (a *App) UpdateIdea(id, text, status, sessionID, kind, projectID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	req := wire.UpdateIdeaReq{ID: id}
	if text != "" {
		req.Text = &text
	}
	if status != "" {
		req.Status = &status
	}
	if sessionID != "" {
		req.SessionID = &sessionID
	}
	if kind != "" {
		req.Kind = &kind
	}
	if projectID != "" {
		req.ProjectID = &projectID
	}
	return cs.WriteJSON(wire.FrameUpdateIdea, req)
}

// ResolvePrompt settles a session's pending opening prompt: paste
// places it in the agent's input box (unsubmitted — the user presses
// Enter), dismiss discards it. Either way the affordance goes away.
//
// The daemon does the writing. The GUI never opens a PTY (DESIGN.md),
// and this keeps one code path for what text a session's agent
// receives.
func (a *App) ResolvePrompt(sessionID string, paste bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameResolvePrompt, wire.ResolvePromptReq{
		SessionID: sessionID, Paste: paste,
	})
}

// ResolveWorktreeChoice answers a session parked on a worktree-setup
// failure: retry the step, proceed with the degraded outcome (the
// cached upstream ref, or no worktree at all), or cancel the create.
//
// The session is waiting indefinitely until this arrives — nothing on
// the daemon side is blocked while it does, which is what lets the
// dialog stay up for as long as the user needs.
// parkID echoes PendingWorktreeChoice.ParkID so an answer composed
// against a question the session has already moved on from is ignored
// rather than applied under the new one's meaning. Empty is accepted
// and means "answer whatever is parked".
func (a *App) ResolveWorktreeChoice(sessionID string, choice string, parkID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameResolveWorktreeChoice, wire.ResolveWorktreeChoiceReq{
		SessionID: sessionID, Choice: choice, ParkID: parkID,
	})
}

// GetPlanReview asks the daemon for the plan text of a session's
// pending review. The answer arrives as the "planreview:plan" event, or
// a "control:error" with code plan_review_stale.
func (a *App) GetPlanReview(sessionID, reviewID string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameGetPlanReview, wire.GetPlanReviewReq{SessionID: sessionID, ReviewID: reviewID})
}

// PlanReviewAnswer is the user's answer to a plan review.
type PlanReviewAnswer struct {
	SessionID string             `json:"session_id"`
	ReviewID  string             `json:"review_id"`
	Decision  string             `json:"decision"` // "approve" | "deny"
	Comments  []wire.PlanComment `json:"comments"`
	Feedback  string             `json:"feedback"`
}

// ResolvePlanReview sends the user's approve or deny. The agent has been
// waiting on it; an answer for a review that already ended is ignored.
func (a *App) ResolvePlanReview(ans PlanReviewAnswer) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	req := wire.ResolvePlanReviewReq{
		SessionID: ans.SessionID, ReviewID: ans.ReviewID, Decision: ans.Decision,
		Comments: ans.Comments, Feedback: ans.Feedback,
	}
	if err := req.Validate(); err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameResolvePlanReview, req)
}

// RemoveIdea deletes one idea outright. The GUI confirms first.
func (a *App) RemoveIdea(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRemoveIdea, wire.RemoveIdeaReq{ID: id})
}

// ---------- plugins ----------
//
// The same request-out, event-back shape as ideas: PLUGINS answers
// ListPlugins and PLUGIN_EVENT fans every change out to every window,
// both as "plugin:list" / "plugin:event". InstallPlugin carries a
// frontend-chosen nonce that the daemon echoes on the resulting "added"
// event or plugin_install_failed error, so only the window that asked
// shows the trust prompt (src/app/plugins.ts). Nothing here awaits:
// the frontend owns the correlation, which keeps these bindings and
// the ws-bridge's raw forwards one shape.

// ListPlugins asks for every installed plugin.
func (a *App) ListPlugins() error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameListPlugins, struct{}{})
}

// InstallPlugin installs from a local directory or git URL. The plugin
// always lands disabled; enabling it is a separate, consented step.
func (a *App) InstallPlugin(source, nonce string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameInstallPlugin, wire.InstallPluginReq{Source: source, Nonce: nonce})
}

// SetPluginEnabled starts or stops a plugin without restarting hived.
func (a *App) SetPluginEnabled(id string, enabled bool) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetPluginEnabled, wire.SetPluginEnabledReq{ID: id, Enabled: enabled})
}

// SetPluginConfig stores a UI plugin's settings; every window gets the
// new value as a PLUGIN_EVENT (updated). config is a JSON object.
func (a *App) SetPluginConfig(id string, config map[string]any) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetPluginConfig, wire.SetPluginConfigReq{ID: id, Config: raw})
}

// SetClientUI tells the daemon which plugin UIs this window runs, so it
// parks a plan review only while one can show it. The last value is
// kept and re-sent on every control reconnect (ConnectControl): a
// redialed connection starts out announcing nothing.
func (a *App) SetClientUI(ids []string) error {
	if ids == nil {
		ids = []string{}
	}
	a.mu.Lock()
	a.clientUI = ids
	a.mu.Unlock()
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameSetClientUI, wire.SetClientUIReq{PluginUIs: ids})
}

// PluginAssetBase is the origin UI plugin files are imported from. In
// the app it is "": the asset server's Handler serves /plugins/<id>/ on
// the page's own origin (window_options.go). The browser test harnesses
// replace this binding to point at their own server.
func (a *App) PluginAssetBase() string { return "" }

// RemovePlugin stops a plugin and deletes its install; its data dir is
// kept.
func (a *App) RemovePlugin(id string) error {
	cs, err := a.requireControl()
	if err != nil {
		return err
	}
	return cs.WriteJSON(wire.FrameRemovePlugin, wire.RemovePluginReq{ID: id})
}

func (a *App) requireControl() (*wire.Client, error) {
	a.mu.Lock()
	cs := a.control
	a.mu.Unlock()
	if cs == nil {
		return nil, errors.New("no control connection")
	}
	return cs, nil
}
