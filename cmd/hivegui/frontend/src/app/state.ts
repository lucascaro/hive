// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// ---------- app state: the shared type surface ----------
//
// This file used to own the app's data as one mutable object, and then
// (Phases 0-5) a `state` facade that read and wrote through to the
// store. Phase 6 deleted the facade: the data lives in store/store.ts
// (zustand) and store/terms.ts (the terminal registry), and every module
// reads it there directly.
//
// What is left is the type surface. It stays in app/ rather than moving
// into store/ because SessionInfo/ProjectInfo are wire shapes and
// TermTile describes a SessionTerm, none of which the store owns; and
// because ~30 files import these types, so a move is a diff through all
// of them for no gain.
//
// Nothing here imports the store, which is what broke the old
// app/state <-> store/store import cycle.

import type { NavHistory } from '../lib/nav-history.js';
import type { ViewMode } from '../lib/view.js';
import type { GridSelectMode } from '../lib/grid-select.js';
import type { ReplayFlags, ReplayXterm } from '../lib/scrollback.js';
import type { xtermTheme } from '../theme/theme.js';

export interface SessionInfo {
  id: string;
  name?: string;
  agent?: string;
  color?: string;
  order?: number;
  alive?: boolean;
  project_id?: string;
  projectId?: string;
  worktree_path?: string;
  worktreePath?: string;
  worktree_branch?: string;
  worktreeBranch?: string;
  // Why the dead-session overlay reads: events.ts:174 and
  // session-term.ts:1269 both fall back off it.
  last_error?: string;
  lastError?: string;
  // Lifecycle phase (internal/wire/control.go Phase*). Absent/empty
  // means ready — the daemon omits it in the steady state.
  phase?: string;
  // Session kind (internal/wire KindPTY / KindACP, spec 496). Absent
  // or "pty" is a terminal session; "acp" is one the daemon drives over
  // the Agent Client Protocol, which has no terminal — the tile shows
  // its transcript instead. Single-spelled: the wire tag is `kind`.
  kind?: string;
  // Who started the session (SessionInfo.SpawnedBy): absent for the
  // user, otherwise a principal such as "plugin:<id>". Daemon-stamped.
  spawned_by?: string;
  // OSC 0/2 window title the running program most recently set, read off
  // the daemon's VT mirror (internal/wire/control.go SessionInfo.Title).
  // Daemon-owned and in-memory only, so it is absent for a session with
  // no live process and after a daemon restart. Single-spelled: the
  // daemon emits `title` and there is no camelCase variant to fall back
  // to.
  title?: string;
  // True while the program on this session has rung the terminal bell
  // and nobody has looked since (internal/wire SessionInfo.NeedsAttention).
  // Daemon-owned, so every window and the menu bar agree; omitted when
  // false. Single-spelled, like `title`.
  needs_attention?: boolean;
  // True while the session is armed to ping the user when it next stops
  // working (internal/wire SessionInfo.NotifyWhenIdle, spec 338). One
  // shot and in-memory on the daemon: it clears after firing and a
  // daemon restart disarms it. Single-spelled snake_case.
  notify_when_idle?: boolean;
  // True when the user granted this session leave to message its
  // siblings (internal/wire SessionInfo.Orchestrator, spec 389).
  // Persisted by the daemon. Single-spelled snake_case.
  orchestrator?: boolean;
  // What the daemon believes this session is doing right now
  // (internal/wire/control.go State*). Absent means idle — that is the
  // omitempty case AND what a daemon too old to send it looks like, on
  // purpose, so no client needs an "unknown" branch.
  //
  // Single-spelled snake_case like `title` and `needs_attention`: these
  // come straight off the wire as JSON, where the daemon's struct tags
  // are the only spelling that exists.
  state?: string;
  // Which tier produced `state` (internal/wire/control.go StateSource*).
  // Absent means the heuristic tier — derived from PTY bytes alone, and
  // so a guess. The UI marks the difference rather than presenting a
  // guess as a fact.
  state_source?: string;
  // How far the agent is through its own plan, and what it is running
  // right now (internal/wire/control.go SessionInfo.PlanDone /
  // PlanTotal / CurrentTool).
  //
  // plan_total absent or 0 means "no plan", and the row renders exactly
  // as it did before these existed — which is every session on the
  // heuristic tier, and every Claude session that has not called
  // TodoWrite yet.
  //
  // Single-spelled snake_case like `state` and `state_source`: they are
  // daemon-owned and arrive as raw wire JSON, so there is no camelCase
  // bridge variant to fall back to.
  plan_done?: number;
  plan_total?: number;
  current_tool?: string;
  // Subagents the agent has started and not yet ended
  // (SessionInfo.SubagentsRunning). Their tools never drive
  // current_tool, state or the plan, so this is where they show.
  subagents_running?: number;
  // Responses the agent pinned (spec 566). Absent or 0 = none, and the
  // row shows no pin badge. The pins themselves come from GET_PINS.
  pin_count?: number;
  // The first thing this session was asked to do, and what the agent
  // said as it finished its last turn. Both absent on the heuristic
  // tier, which cannot know either.
  last_prompt?: string;
  last_summary?: string;
  /** An opening prompt waiting for the user to place it. Set only for a
   *  session started from an idea whose agent takes its prompt by
   *  typing; the paste/dismiss bar renders from this. Hive never types
   *  it in on its own — see components/PendingPrompt.tsx. */
  pending_prompt?: string;
  /** camelCase tolerated at the boundary, like every other reader. */
  pendingPrompt?: string;
  /** Worktree setup failed and this session is parked until the user
   *  says what to do. The dialog renders from this; the session waits
   *  indefinitely. See internal/wire PendingWorktreeChoice. */
  pending_worktree_choice?: PendingWorktreeChoice;
  /** camelCase tolerated at the boundary, like every other reader. */
  pendingWorktreeChoice?: PendingWorktreeChoice;
  /** An agent plan waiting for the user to approve or deny it (#457).
   *  The session is alive and its terminal live. Shown by the bundled
   *  plan-review plugin, which fetches the plan text itself. */
  pending_plan_review?: PendingPlanReview;
  /** camelCase tolerated at the boundary, like every other reader. */
  pendingPlanReview?: PendingPlanReview;
}

/** Mirrors wire.PendingPlanReview — snake_case on the wire. */
export interface PendingPlanReview {
  review_id?: string;
  reviewId?: string;
  /** "claude" or "pi". */
  source?: string;
  created_at?: string;
}

/** A worktree-setup failure awaiting a user decision. Mirrors
 *  wire.PendingWorktreeChoice — snake_case on the wire. */
export interface PendingWorktreeChoice {
  /** Identifies this park; echoed back so an answer to a superseded
   *  question is not applied under the new one's meaning. */
  park_id?: string;
  /** camelCase tolerated at the boundary, like every other reader. */
  parkId?: string;
  /** 'fetch_failed' | 'create_failed' */
  kind: string;
  /** git's own stderr, trimmed. */
  message: string;
  branch?: string;
  cached_ref?: string;
  /** camelCase tolerated at the boundary, like every other reader. */
  cachedRef?: string;
  cached_tip?: string;
  cachedTip?: string;
  /** 0 ⇒ unknown, which renders as "unknown age", not "brand new". */
  cached_tip_age_secs?: number;
  /** camelCase tolerated at the boundary, like every other reader. */
  cachedTipAgeSecs?: number;
}

/** Reads the daemon's attention flag off a session, defaulting to false
 * for the omitempty case and for a daemon too old to send it. */
export function readNeedsAttention(s: SessionInfo): boolean {
  return s.needs_attention === true;
}

/** One captured idea (internal/wire/control.go IdeaInfo).
 *
 * Single-spelled snake_case like `needs_attention`: these arrive as
 * raw JSON on the control connection, where the daemon's struct tags
 * are the only spelling that exists. `external_ref` is deliberately
 * absent — the daemon persists it but does not put it on the wire. */
/** One archived session (internal/wire/control.go ArchivedSessionInfo).
 * `project_name` is a snapshot taken at archive time: the project may
 * have been deleted since, and the list still has to group by name. */
export interface ArchivedSessionInfo {
  session_id: string;
  name: string;
  color?: string;
  agent?: string;
  project_id?: string;
  project_name?: string;
  worktree_branch?: string;
  /** RFC 3339. */
  archived_at: string;
}

/** One installed plugin, as PLUGINS / PLUGIN_EVENT carry it
 * (internal/wire/control.go PluginInfo). */
export interface PluginInfo {
  id: string;
  name: string;
  version: string;
  api_version: string;
  description?: string;
  /** What the user installed from: a local directory or a git URL. */
  source: string;
  /** The pinned commit of a git install. */
  commit?: string;
  /** The manifest's main command — what will run once enabled. */
  command: string[];
  enabled: boolean;
  status: 'stopped' | 'running' | 'crashed' | 'failed' | 'refused' | string;
  status_detail?: string;
  restarts: number;
  /** The manifest's app-side entry (spec 471), when the plugin has one. */
  ui?: { entry: string; style?: string };
  /** A UI plugin's stored settings (its ui-config.json). */
  config?: Record<string, unknown>;
  /** Ships inside Hive: enabled and disabled, never removed. */
  builtin?: boolean;
}

export interface PluginEvent {
  kind: 'added' | 'updated' | 'removed';
  plugin: PluginInfo;
  /** Set only on the 'added' event an install this window asked for. */
  nonce?: string;
}

export interface IdeaInfo {
  id: string;
  project_id: string;
  kind: string;
  text: string;
  status: string;
  /** RFC 3339. */
  created: string;
  updated: string;
  /** The session it was filed from, when it was filed from one. */
  source_session_id?: string;
  /** The session started from it, set together with status=started. */
  session_id?: string;
}

export interface ProjectInfo {
  id: string;
  name?: string;
  cwd?: string;
  color?: string;
  order?: number;
  // Worktree group names, keyed by the session worktree path they were
  // set against. Dual-spelled like every other wire field: snake_case on
  // the wire, camelCase through some bridges.
  worktree_labels?: Record<string, string>;
  worktreeLabels?: Record<string, string>;
  // Opt-in: run the repo's own git hooks when a worktree is created.
  run_worktree_hooks?: boolean;
  runWorktreeHooks?: boolean;
  // The user trusts this folder's agent config (hooks, MCP servers).
  folder_trusted?: boolean;
  folderTrusted?: boolean;
  // Worktree paths that lost trust when explicit folder trust arrived,
  // until the user answers each (TrustWorktree).
  revoked_worktrees?: string[];
  revokedWorktrees?: string[];
  // Per revoked path, the commit the daemon last saw there: what the
  // question shows and a grant must name.
  revoked_heads?: Record<string, string>;
  revokedHeads?: Record<string, string>;
}

// A structural view of SessionTerm (app/session-term.ts). Wave 3 typed
// the registry `unknown` so its files couldn't pretend to know the class;
// wave 5b reversed that, because view.ts and focus.ts touch these members
// at ~30 sites and the alternative is 12 unchecked `as` casts at the
// `state.terms.get()` calls.
//
// Wave 6 was expected to replace this with SessionTerm's own type once
// that file converted. It deliberately did NOT: `Map<string, SessionTerm>`
// would force every DOM-test stub to spell out 53 fields instead of 16.
// The interface stays, listing only what app modules actually reach for,
// and SessionTerm satisfies it structurally — which is the check
// `state.terms.set()` already performs at every insertion site.
//
// `term` stays optional and structural rather than `import { Terminal }`
// so a TermTile is still assignable to SnapTarget (lib/view-scroll.ts) —
// which view.ts relies on at snapVisibleTermsToBottom(). The shared
// `term` key is also what keeps that assignment out of TS's weak-type
// check, since every SnapTarget member is optional.
//
// Extends ReplayFlags and types `term` as ReplayXterm so a TermTile is
// accepted where lib/scrollback.ts wants a ReplayTerm — events.ts hands
// tiles straight to handleScrollbackEvent/abandonReplays, and the
// alternative was a cast at each of those five call sites.
/** One search step's result. `capped` marks the addon's 1000 ceiling. */
export interface SearchHit {
  index: number;
  total: number;
  capped: boolean;
}

/** What one ensureAttached call achieved. 'deferred' means another path
 * owns finishing it (phase not ready, no box yet, dead session). */
export type AttachOutcome = 'attached' | 'deferred' | 'failed';

export interface TermTile extends ReplayFlags {
  host: HTMLElement;
  // The chrome mount points. components/TileChrome.tsx portals the
  // header's children into `header` and the overlays into `overlays`;
  // both elements are created and destroyed by SessionTerm, never by
  // React. Optional because the DOM-test stubs render no chrome.
  header?: HTMLElement;
  overlays?: HTMLElement;
  // Required, not optional: session-term.ts:514,520 always initializes
  // both and every reader branches on the value, never on absence
  // (scrollback.ts:28 states the rule).
  attached: boolean;
  needsReattach: boolean;
  // Timestamp of the last replay event, used by the scroll-jump
  // detector to label a following up-move (session-term.ts:682,816).
  _lastReplayTs?: number;
  // `options` is here for applyFontSize and applyXtermTheme
  // (session-term.ts), the two app-side writers of xterm's live config.
  // Optional like the rest of the intersection: the DOM-test stubs omit
  // `term` entirely.
  term?:
    | (ReplayXterm & {
        focus?: () => void;
        options?: {
          fontSize?: number;
          fontFamily?: string;
          theme?: Partial<ReturnType<typeof xtermTheme>>;
        };
      })
    | null;
  // The find box (spec 431). Optional for the same reason as `term`:
  // the DOM-test stubs render no terminal, so there is nothing to
  // search. Implemented by SessionTerm.
  bufferType?(): string | undefined;
  beginSearch?(): void;
  endSearch?(): void;
  searchNext?(query: string): SearchHit;
  searchPrev?(query: string): SearchHit;
  searchNewest?(query: string): SearchHit;
  clearSearch?(): void;
  // Dead-session overlay. Required for the same reason as `attached`:
  // session-term.ts:613 initializes it and setDead writes it on every
  // transition, so readers branch on the value, never on absence.
  // The dead-overlay key scope (app/key-scopes.ts) routes Enter/r/Escape
  // to the three handlers when it's shown.
  deadOverlayShown: boolean;
  _closeDead(): void;
  _restartDead(): void;
  /** In-flight overlay restart; see SessionTerm. Optional for stubs. */
  _restartPending?: boolean;
  _dismissDead(): void;
  show(): void;
  hide(): void;
  // Resolves to the attach outcome; the reattach backoff in events.ts
  // retries only on 'failed'. `quiet` skips painting the failure into
  // the pane, for timer-driven retries that would otherwise repeat it.
  ensureAttached(opts?: { quiet?: boolean }): Promise<AttachOutcome> | void;
  // Reattach bookkeeping for a daemon-dropped attach (events.ts
  // scheduleReattach). Optional for the DOM-test stubs.
  _attaching?: boolean;
  _reattachTimer?: number;
  _reattachAttempts?: number;
  _attachEpoch?: number;
  rebaselineReplayCols(reason: string): void;
  // The single resize entry point. applyFontSize (session-term.ts) calls it
  // explicitly because a font-size change doesn't resize the body box, so
  // the ResizeObserver never fires on its own.
  _onBodyResize(): void;
  // Uncovers the terminal after older history loaded. Optional for the
  // DOM-test stubs.
  endLoadOlder?(): void;
  setInfo(info: SessionInfo): void;
  // Both params are optional because the implementation defaults them
  // (`name || ''`, `color || '#888'`) and ProjectInfo's fields are optional.
  setProject(name?: string, color?: string): void;
  setDead(isDead: boolean, reason?: string): void;
  // Lifecycle phase (lib/phase-steps.ts). `phase` is required for the
  // same reason as `attached`: SessionTerm initializes it and every
  // reader branches on the value.
  phase: string;
  setPhase(phase: string): void;
  // Called on scrollback_replay_done to drop the loading panel once
  // the terminal has painted.
  revealAfterReplay(): void;
  writeData(b64: string): void;
  destroy(): void;
}

export interface AppState {
  projects: ProjectInfo[];
  sessions: SessionInfo[];
  collapsed: Set<string>;
  minimizedProjects: Set<string>;
  attentionReturnId: string | null;
  attentionRestored: Set<string>;
  attentionRestoredProjects: Set<string>;
  nav: NavHistory;
  minimized: Set<string>;
  aliveById: Map<string, boolean>;
  phaseById: Map<string, string>;
  dismissedDead: Set<string>;
  terms: Map<string, TermTile>;
  activeId: string | null;
  currentProjectId: string | null;
  view: ViewMode;
  gridProjectId: string | null;
  gridSelection: string[];
  gridSelectMode: GridSelectMode;
  fontSize: number;
}

/** isAcpSession reports whether a session runs over ACP rather than in
 *  a terminal. */
export function isAcpSession(info: SessionInfo | undefined): boolean {
  return info?.kind === 'acp';
}
