// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// ---------- bell + attention + daemon events ----------
//
// Moved verbatim from main.js. wireDaemonEvents(deps) registers every
// EventsOn handler; view/focus callbacks and the scroll tracer are
// injected because they live in main.tsx until later stages.

import { withKey } from '../lib/chord-label.js';
import { shortcutLabel } from './bindings.js';
import {
  EventsOn,
  Notify,
  KillSession,
  KillSessionAndWorktree,
  ConnectControl,
  LogFrontend,
  SetSessionAttention,
  NoteInteraction,
  ResolveWorktreeChoice,
} from '../bridge.js';
import {
  noteLocalClose,
  onSessionRemoved,
  onSessionRestored,
} from './undo-close.js';
import {
  onArchiveError,
  onArchivedList,
  onArchivedWorktreeDirty,
  onUnarchived,
  refreshArchived,
} from './archive.js';
import type {
  ArchivedSessionInfo,
  AttachOutcome,
  IdeaInfo,
  PluginEvent,
  PluginInfo,
  SessionInfo,
  ProjectInfo,
  TermTile,
} from './state.js';
import {
  claimPluginEvent,
  claimPluginInstallError,
  deliverPluginMessage,
  type PluginMessage,
  relistPluginsIfWanted,
} from './plugins.js';
import { readNeedsAttention } from './state.js';
import {
  addIdea,
  addProject,
  addSession,
  clearDismissedDead,
  forgetSession,
  pruneToLiveSessions,
  removeProject,
  removeSession,
  setActiveId,
  setAlive,
  applyProjectList,
  removeIdea,
  setIdeas,
  setPlugins,
  upsertPlugin,
  dropPlugin,
  setSessionPhase,
  setSessions,
  updateIdea,
  updateProject,
  updateSession,
} from '../store/store.js';
import { deleteTerm, termsMap } from '../store/terms.js';
import {
  applyActivityFrame,
  forgetActivity,
  resetActivityOnSessionList,
} from '../store/activity.js';
import {
  applyPinBody,
  applyPinsChanged,
  applyPinsPage,
  forgetPins,
  resetPinsOnSessionList,
  type PinBody,
  type PinsChanged,
  type PinsPage,
} from '../store/pins.js';
import type { ActivityMsg } from '../lib/activity.js';
import type { AcpTranscriptMsg } from '../lib/acp.js';
import {
  applyAcpError,
  applyAcpFrame,
  forgetAcp,
  resetAcpOnSessionList,
} from '../store/acp.js';
import { appStore } from '../store/store.js';
import { setStatus, flashStatus, reportFailure, setBootState } from './dom.js';
import {
  adHocGridSessions,
  ensureGridSnapshot,
  orderedSessions,
} from './selectors.js';
import { handleWorktreesPayload } from './modals/worktrees.js';
import {
  claimWorkflowsNotRunning,
  resyncWorkflows,
  routeWorkflowClick,
  syncWorkflowsPlugin,
} from './workflows.js';
import { refreshIdeas } from './modals/idea-inbox.js';
import {
  openChoiceDialog,
  dismissChoiceDialog,
} from './modals/choice-dialog.js';
import { KillProject } from '../bridge.js';
import { onMessageError, onMessageSent } from './modals/message-session.js';
import type { WorktreesPayload } from '../lib/worktrees.js';
import { PHASE, phaseOf, isReady, isClosing } from '../lib/phase-steps.js';
import { pruneNav } from '../lib/nav-history.js';
import { DAEMON_STATE } from '../lib/session-state.js';
import { handleScrollbackEvent, abandonReplays } from '../lib/scrollback.js';
import { createScrollTrace } from '../lib/scroll-debug.js';
import type { ScrollTrace } from '../lib/scroll-debug.js';
import { applyLines, applyMatches } from './find-box.js';

// Live read of the store. A function, not a destructured snapshot: this
// module runs inside event handlers and must never cache a slice across
// a store write.
const appData = () => appStore.getState();

export interface EventsDeps {
  switchTo: (id: string) => void;
  // The sidebar, the minimized tray and the empty-state pane all render
  // themselves from the store since Phase 2 of the React rewrite, so
  // none of them needs a repaint call here any more.
  // enforceViewFloor comes through the deps seam rather than a direct
  // view.ts import: view.ts pulls in sidebar and the modals, and
  // events.ts is deliberately kept out of that graph.
  enforceViewFloor: () => void;
  updateAppTitle: () => void;
  focusActiveTerm: () => void;
  refocusActiveTerm: () => void;
  isDaemonRestarting: () => boolean;
  // Runs the update check. Comes through the deps seam rather than a
  // direct banners.ts import for the same reason enforceViewFloor
  // does: banners.ts is not in events.ts's import graph and should
  // stay out of it.
  checkForUpdates: () => void;
  // Unlike view.ts's Pick<…, 'rec' | 'count'>, the pty:data probe also
  // reads `counters` directly.
  scrollTrace: Pick<ScrollTrace, 'rec' | 'count' | 'counters'>;
}

// Pre-wireDaemonEvents stub. A real disabled tracer rather than a
// hand-rolled `{ rec }` literal, same as view.ts: enabled:false
// short-circuits inside rec/count, so the no-op behavior is identical
// and the stub can't drift out of the interface.
let deps: EventsDeps = {
  switchTo: () => {},
  enforceViewFloor: () => {},
  updateAppTitle: () => {},
  focusActiveTerm: () => {},
  refocusActiveTerm: () => {},
  isDaemonRestarting: () => false,
  checkForUpdates: () => {},
  scrollTrace: createScrollTrace({ enabled: false }),
};

// Wire payloads the daemon pushes over EventsOn. Hand-written for the
// same reason SessionInfo is (state.ts): these cross as raw JSON, never
// as a bound method's return, so they are absent from wailsjs/go/models.
interface ProjectEvent {
  kind: 'added' | 'removed' | 'updated';
  project: ProjectInfo;
}

interface SessionEvent {
  // 'title', 'attention' and 'state' are session-only kinds driven by the child
  // process rather than by the daemon's own view of the session — a
  // re-title (SessionEventTitle) and a terminal bell
  // (SessionEventAttention). Both are kept out of 'updated' so that
  // churn from the PTY never triggers the full re-render 'updated'
  // means.
  kind:
    | 'added'
    | 'removed'
    | 'updated'
    | 'title'
    | 'attention'
    | 'state'
    | 'idle_ping'
    | 'interaction';
  session: SessionInfo;
}

interface IdeaEvent {
  kind: 'added' | 'removed' | 'updated';
  idea: IdeaInfo;
}

interface ControlError {
  code?: string;
  message?: string;
  session_id?: string;
  // Set on project_has_ideas, so the confirm knows which project to
  // re-issue the delete for without guessing from the focused one.
  project_id?: string;
  // Echoes an INSTALL_PLUGIN nonce on plugin_install_failed.
  nonce?: string;
}

interface PtyError {
  code?: string;
  message?: string;
}

// Control-connection reconnect loop. Guarded so overlapping disconnect
// events don't spawn parallel loops. Backoff climbs 500ms → 5s cap so a
// daemon that's slow to come back doesn't get hammered. Stops if a
// RestartDaemon takes over (that path spawns a fresh GUI) or once
// ConnectControl succeeds — the daemon then re-pushes the session list.
let _reconnecting = false;
export async function reconnectControl(
  maxAttempts = Infinity,
): Promise<boolean> {
  if (_reconnecting) return false;
  _reconnecting = true;
  let delay = 500;
  let attempts = 0;
  try {
    for (;;) {
      if (deps.isDaemonRestarting()) return false; // fresh GUI is taking over
      try {
        await ConnectControl();
        setStatus('connected');
        // A reconnect is a fresh control connection, so it needs the
        // same one-shot idea fetch boot does — see main.tsx.
        refreshIdeas();
        relistPluginsIfWanted();
        resyncWorkflows();
        try {
          LogFrontend('control reconnected');
        } catch {
          /* bridge absent in tests */
        }
        return true;
      } catch (err) {
        try {
          LogFrontend(`control reconnect failed: ${err}`);
        } catch {
          /* ignore */
        }
        attempts += 1;
        // A drop mid-session retries forever: the daemon existed a
        // moment ago. The boot path passes a cap instead — a daemon
        // that never came up is a failure to surface, not one to keep
        // dialing (and every failed dial can spawn a fresh hived).
        if (attempts >= maxAttempts) return false;
        await new Promise((r) => setTimeout(r, delay));
        delay = Math.min(delay * 2, 5000);
      }
    }
  } finally {
    _reconnecting = false;
  }
}

// The PTY BEL byte no longer decides anything: the daemon's bell
// scanner sees the same byte and raises needs_attention through the
// `attention` session event below, which is the only writer of this
// window's copy — there is no local flag left to disagree with it.
// SessionTerm's onBell hook was deleted along with onSessionBell; what
// it existed for (the CSS pulse + the OS notification) now lives here,
// driven off the session's own field.
//
// attentionEdge tracks, per session id, whether this window currently
// believes the session needs attention — ONLY to detect the false→true
// EDGE for a desktop notification. It is not a second "wants the user"
// answer: every reader of that question (sidebar, tile, ⌘B, the pulse
// class) reads session.needs_attention straight off the session list.
// See the frozen transition table,
// docs/exec-plans/completed/336-session-state-model.md.
const attentionEdge = new Set<string>();
let sawFirstSessionList = false;

// syncAttentionClass keeps a tile's `.attention` pulse class in sync
// with its session's needs_attention field and fires the notification
// on the edge. `silent` is for the very first session:list snapshot: a
// session that was already waiting before this window opened should be
// visible, not announced — the same rule the old syncAttentionFromSessions
// followed.
function syncAttentionClass(session: SessionInfo, silent = false) {
  const wants = readNeedsAttention(session);
  termsMap().get(session.id)?.host.classList.toggle('attention', wants);
  const was = attentionEdge.has(session.id);
  if (wants && !was) {
    attentionEdge.add(session.id);
    if (silent) return;
    const isActive = session.id === appData().activeId;
    // A session you are already watching gets no desktop notification —
    // a bell is a request, and having the window focused is not an
    // answer to it. noteUserInput/setActive are what answer it.
    if (!(isActive && document.hasFocus())) fireBellNotification(session);
  } else if (!wants && was) {
    attentionEdge.delete(session.id);
  }
}

// noteUserInput records that the user typed into a session, which is
// the one unambiguous "I have seen this" signal there is. Window focus
// is not: a focused window can sit untouched for an hour, and a bell
// that arrives while the session is already active fires no focus event
// at all — which is how a session came to sit marked "waiting for you"
// forever while the person it was waiting for was looking right at it.
//
// Cheap on the hot path by design: this runs per keystroke, and the
// common case is that the session doesn't need attention.
//
// It is also the Recent sidebar sort's typing signal (spec 609): the
// daemon cannot tell keystrokes from xterm's own replies on the attach
// stream (focus-in/out, cursor reports), so the GUI reports them.
export function noteUserInput(sessionId: string) {
  reportInteraction(sessionId);
  const s = appData().sessions.find((x) => x.id === sessionId);
  if (!s || !readNeedsAttention(s)) return;
  clearAttention(sessionId);
}

// The daemon coalesces repeats inside a second anyway; this keeps a held
// key from sending one control frame per keystroke. Leading edge, per
// session, so typing into a new session reports at once.
export const INTERACTION_REPORT_MS = 1000;
const lastReport = new Map<string, number>();
// The session this window reported last. Typing into another one in
// between makes the next report count again (A, B, A within a second
// must leave A on top), exactly as the daemon's own coalescing does.
let lastReportedId: string | null = null;

export function reportInteraction(sessionId: string, now = Date.now()) {
  const last = lastReport.get(sessionId);
  if (
    sessionId === lastReportedId &&
    last !== undefined &&
    now - last < INTERACTION_REPORT_MS
  )
    return;
  // An entry only matters inside its window, so expired ones go: closed
  // sessions would otherwise stay in the map for the life of the window.
  for (const [id, t] of lastReport)
    if (now - t >= INTERACTION_REPORT_MS) lastReport.delete(id);
  lastReport.set(sessionId, now);
  lastReportedId = sessionId;
  // Fire-and-forget. A failed report keeps its timestamp, so a dead
  // control connection costs one call a second, not one per keystroke;
  // the first keystroke after the window retries it.
  NoteInteraction(sessionId).catch(() => {});
}

/** Test seam: forget the throttle's per-session state. */
export function resetInteractionReports() {
  lastReport.clear();
  lastReportedId = null;
}

export function clearAttention(sessionId: string) {
  // The flag lives on the daemon, not here. Its reply arrives on the
  // session list / `attention` event like any other client's — that is
  // what drives the class and the edge tracker above. Told regardless of
  // this window's belief: another window may have seen the bell first,
  // or this one may have missed it, and skipping the RPC would leave the
  // menu bar and every other window still insisting the session wants
  // you.
  SetSessionAttention(sessionId, false).catch(reportFailure('clear attention'));
}

// fireBellNotification routes through Go because Wails' WKWebView on
// macOS doesn't implement the HTML5 Notification API. The Go side
// dispatches per-platform (NSUserNotification / notify-send / Windows
// toast). The session id is passed as the tag so the OS can dedupe
// repeated bells from the same session and the click handler knows
// which session to switch to.
function fireBellNotification(info: SessionInfo) {
  const proj = appData().projects.find(
    (p) => p.id === (info.projectId ?? info.project_id),
  );
  const projectName = proj?.name ?? '';
  const title = info.name || 'Session';
  const subtitle = projectName;
  // Name the state rather than saying "input" for everything: a
  // permission prompt is a different ask from an open-ended question,
  // and a notification that blurs the two makes the user open the
  // window to find out which it was. Anything else that reaches
  // needs_attention (a bare bell on the heuristic tier) keeps the
  // original wording, which is still true for it.
  const body =
    info.state === DAEMON_STATE.waitingPermission
      ? 'Waiting for permission — click to switch.'
      : info.state === DAEMON_STATE.error
        ? 'Stopped on an error — click to switch.'
        : 'Waiting for input — click to switch.';
  Notify(title, subtitle, body, info.id).catch(() => {
    // Best-effort; the visual sidebar pulse covers the user even if
    // the OS notification fails (no notify-send installed, etc.).
  });
}

// A session armed with "notify me when idle" stopped working (spec 338).
// Fired from the idle_ping event, which every window receives: the
// session id is the tag, so the OS collapses the duplicates exactly as
// it does for bells.
function fireIdleNotification(info: SessionInfo) {
  const proj = appData().projects.find(
    (p) => p.id === (info.projectId ?? info.project_id),
  );
  const summary = (info.last_summary ?? '').trim();
  const verdict =
    info.state === DAEMON_STATE.exited
      ? 'Exited'
      : info.state === DAEMON_STATE.error
        ? 'Stopped on an error'
        : 'Finished';
  Notify(
    info.name || 'Session',
    proj?.name ?? '',
    summary ? `${verdict} — ${summary}` : `${verdict} — click to switch.`,
    info.id,
  ).catch(() => {
    // Best-effort, like the bell: the sidebar state still shows it.
  });
}

// Sessions whose worktree dialog is open or queued. A parked session
// attracts repeated `updated` events, and without this each one would
// ask again for a question already on screen.
const askingWorktreeChoice = new Set<string>();

// Parked questions are asked ONE AT A TIME, through this chain.
//
// openChoiceDialog() dismisses whatever is already open
// (choice-dialog.ts). This dialog sets dismissValue: '' so that is a
// non-answer rather than a destructive one — but a second parked
// session raising its own question would still take the first one off
// the screen unseen, and the first would then sit deferred with only
// its tile to say so. That is the common case, not a corner: when the
// remote is unreachable, every session launched in that batch parks.
// Queue them instead, so each is actually asked.
let worktreeChoiceChain: Promise<void> = Promise.resolve();

// The session whose worktree dialog is on screen right now, or null.
// Tracked separately from askingWorktreeChoice (which also holds
// QUEUED ids) so that dismissing on removal closes this dialog and
// never an unrelated one that happens to be open.
let openWorktreeChoiceId: string | null = null;

/** "3 days old" / "unknown age" for the cached-ref button. */
function ageWords(secs: number | undefined): string {
  if (!secs || secs <= 0) return 'unknown age';
  const days = Math.floor(secs / 86400);
  if (days >= 1) return `${days} day${days === 1 ? '' : 's'} old`;
  const hours = Math.floor(secs / 3600);
  if (hours >= 1) return `${hours} hour${hours === 1 ? '' : 's'} old`;
  const mins = Math.max(1, Math.floor(secs / 60));
  return `${mins} minute${mins === 1 ? '' : 's'} old`;
}

// maybeAskWorktreeChoice raises the decision a parked session is
// waiting on: its worktree setup failed, and the daemon will not guess.
//
// Nothing is blocked on the daemon side while this is open, so the
// dialog can stay up as long as the user needs. Escape and the scrim
// resolve to dismissValue — '' here, meaning "not answered" — so
// neither can decide anything on the user's behalf; the question is
// deferred and the tile carries the way back to it.
function maybeAskWorktreeChoice(info: SessionInfo) {
  const q = info.pending_worktree_choice ?? info.pendingWorktreeChoice;
  if (!q) {
    // Answered (by this client or another window) — allow a future
    // failure on the same id to ask again.
    askingWorktreeChoice.delete(info.id);
    // A second window may still be showing the question that was just
    // answered elsewhere. Take it down rather than leave a stale modal
    // whose buttons are now no-ops. dismissValue makes this a
    // non-answer, so nothing is decided on the user's behalf.
    if (openWorktreeChoiceId === info.id) dismissChoiceDialog();
    return;
  }
  if (askingWorktreeChoice.has(info.id)) return;
  askingWorktreeChoice.add(info.id);
  // Queue behind any question already being asked, and re-read the
  // session when this one's turn comes: it may have been killed, or
  // answered from another window, while it waited.
  worktreeChoiceChain = worktreeChoiceChain
    .then(() => askWorktreeChoice(info.id))
    // One rejection must not poison the chain for the window's
    // lifetime: every later parked session would then never be asked.
    .catch((err) => {
      askingWorktreeChoice.delete(info.id);
      reportFailure('worktree choice')(err);
    });
}

/**
 * Re-raise the question a parked session is waiting on. The tile's
 * "Answer…" button calls this: a dismissal deliberately does not
 * answer and does not re-ask, so this is the way back in.
 */
export function raiseWorktreeChoice(id: string) {
  const info = appData().sessions.find((s) => s.id === id);
  if (info) maybeAskWorktreeChoice(info);
}

async function askWorktreeChoice(id: string) {
  const info = appData().sessions.find((s) => s.id === id);
  const q = info
    ? (info.pending_worktree_choice ?? info.pendingWorktreeChoice)
    : undefined;
  if (!info || !q) {
    askingWorktreeChoice.delete(id);
    return;
  }

  const fetchFailed = q.kind === 'fetch_failed';
  const branch = q.branch ?? 'this worktree';
  // No cached_ref means origin/HEAD never resolved, so proceeding
  // branches from local HEAD. Say THAT. Defaulting the label to
  // 'origin/main' told the user one base while the daemon used
  // another, which is the silent-wrong-base outcome this feature
  // exists to delete.
  // snake_case ?? camelCase at the boundary, like every other reader.
  const cachedRef = q.cached_ref ?? q.cachedRef;
  const cachedAge = q.cached_tip_age_secs ?? q.cachedTipAgeSecs;
  const proceedLabel = !fetchFailed
    ? 'Use project directory'
    : cachedRef
      ? `Use cached ${cachedRef} (${ageWords(cachedAge)})`
      : 'Use local HEAD (origin never resolved)';
  openWorktreeChoiceId = id;
  const answer = await openChoiceDialog({
    title: fetchFailed
      ? 'Could not reach origin'
      : 'Could not create the worktree',
    detail: info.name ?? 'Session',
    bullets: [q.message],
    note: !fetchFailed
      ? `The session can still start in the project directory, without ` +
        `the worktree ${branch}. Nothing is created until you choose.`
      : cachedRef
        ? `The new branch ${branch} would be based on the last fetched ` +
          'state of origin, which may be behind. Retry once the remote is ' +
          'reachable, or use the cached state deliberately.'
        : `Nothing was ever fetched from origin here, so ${branch} would ` +
          'come off this checkout\u2019s local HEAD rather than upstream. ' +
          'Retry once the remote is reachable.',
    // Retry leads, because with no defaultValue the FIRST choice is the
    // one Enter answers — and this dialog raises itself, unprompted, possibly
    // while the user is typing. A stray Enter must not destroy a
    // session, and Retry is the one answer that neither destroys work
    // nor commits to a degraded base. Cancel sits last, marked
    // danger, because it discards the worktree and deletes the
    // session with no undo.
    //
    // Ordering is free to serve focus because dismissValue below
    // decouples it from dismissal: before that, choices[0] was also
    // what Escape and the scrim resolved to, which is why Cancel
    // used to lead.
    choices: [
      { label: 'Retry', value: 'retry' },
      { label: proceedLabel, value: 'proceed' },
      { label: 'Cancel', value: 'cancel', danger: true },
    ],
    // A dismissal must not answer at all. Unrelated code dismisses
    // whatever dialog is open on paths with nothing to do with this
    // question — every worktree:list repaint, closing the worktree
    // browser or the idea inbox, any other dialog opening — and the
    // session waits here indefinitely, so that window is wide.
    dismissValue: '',
  });

  openWorktreeChoiceId = null;
  if (answer === '') {
    // Dismissed, not answered — by Escape, or by unrelated code that
    // dismisses whatever is open. Do NOT re-raise here: the choice
    // dialog owns the keyboard app-wide, so re-asking in the same turn
    // makes Escape inert and leaves the whole GUI unreachable until
    // every parked session is answered. Step aside instead. The
    // session stays parked and says so on its tile, which carries the
    // way back: an "Answer…" button (TileOverlays) and Enter on the
    // focused tile (keyboard.ts). A later session:list snapshot — a
    // reconnect, or a new window — raises it again too, but nothing
    // generates one on its own, so the affordance is the real path.
    askingWorktreeChoice.delete(id);
    return;
  }
  try {
    await ResolveWorktreeChoice(info.id, answer, q.park_id ?? q.parkId ?? '');
  } catch (err) {
    reportFailure('resolve worktree choice')(err);
  } finally {
    // A retry that fails again parks the session afresh, and the next
    // event must be able to raise the dialog again.
    askingWorktreeChoice.delete(info.id);
  }
}

// onSessionDeath fires once when a session transitions Alive→dead.
// Shows the in-tile overlay, marks attention, and posts a desktop
// notification distinct from a normal bell.
function onSessionDeath(info: SessionInfo) {
  clearDismissedDead(info.id);
  const t = termsMap().get(info.id);
  if (t) {
    // Flip attached eagerly so a switch-back before pty:disconnect arrives
    // doesn't try to reuse the dying connection.
    t.attached = false;
    // A fresh death (e.g. a restarted process that died again) re-arms
    // the card's Restart.
    t._restartPending = false;
    t.setDead(
      true,
      info.last_error || 'The process running in this session has exited.',
    );
  }
  // The pulse class only: a dead session already renders as `exited`
  // from its state, and the attention flag belongs to the daemon.
  termsMap().get(info.id)?.host.classList.add('attention');
  const proj = appData().projects.find(
    (p) => p.id === (info.projectId ?? info.project_id),
  );
  // Best-effort like fireBellNotification: the overlay + sidebar pulse
  // already cover the user if the OS notification fails.
  Notify(
    info.name || 'Session',
    proj?.name ?? '',
    'Session ended.',
    info.id,
  ).catch(() => {});
}

// neighbourOf returns the session to focus when `id` goes away: the
// one before it in display order, or the one after when it's first.
function neighbourOf(id: string): string | null {
  // In the ad-hoc grid the neighbour must be another tile, or killing one
  // would hand focus to an unselected session and collapse the grid.
  const ord =
    appData().view === 'grid-select' ? adHocGridSessions() : orderedSessions();
  const idx = ord.findIndex((s) => s.id === id);
  if (idx < 0) return null;
  const nb = idx > 0 ? ord[idx - 1] : ord[idx + 1];
  return nb?.id ?? null;
}

// Backoff for reattaching a tile whose attach connection dropped.
// Doubles per consecutive failed or dropped attach, capped, and resets
// once a replay completes (see the pty:event handler).
export const REATTACH_BASE_MS = 500;
export const REATTACH_MAX_MS = 5000;

function tileVisible(st: TermTile, id: string): boolean {
  return (
    (appData().view === 'single' && appData().activeId === id) ||
    (appData().view !== 'single' && st.host.classList.contains('in-grid'))
  );
}

// reattach re-opens a dropped attach on a tile that is still wanted.
// Shared by the alive=true session event (Restart Session) and the
// backoff timer (a daemon hang-up, #461), so the two can race safely:
// whichever runs second finds the tile attached or attaching and stops.
// needsReattach is cleared by ensureAttached on a successful dial, not
// here, so a failed dial leaves it up for the next attempt. A hidden
// tile is only reset: switchTo and the next layout pass attach it when
// it is shown.
//
// Every failed attempt re-arms the backoff, whichever path made it: an
// attach already in flight (setPhase, a resize, the alive event) is
// joined rather than skipped, so its failure is seen here too.
async function reattach(
  st: TermTile,
  id: string,
  quiet: boolean,
): Promise<AttachOutcome | 'skipped'> {
  if (!st.needsReattach || st.attached) return 'skipped';
  if (isClosing(st.phase) || appData().aliveById.get(id) === false)
    return 'skipped';
  if (!st._attaching) {
    try {
      st.term?.reset();
    } catch {}
    abandonReplays(st); // the wipe abandons any in-flight restream
    if (!tileVisible(st, id)) {
      st.needsReattach = false;
      return 'skipped';
    }
  }
  const out = (await st.ensureAttached({ quiet })) ?? 'deferred';
  if (out === 'attached' && appData().activeId === id) deps.focusActiveTerm();
  if (out === 'failed' && st.needsReattach) scheduleReattach(st, id);
  return out;
}

// scheduleReattach arms one backoff attempt. Only a 'failed' dial
// re-arms (from reattach): 'deferred' means another path (setPhase,
// the resize observer) owns finishing the attach, and 'skipped' means
// nothing is left to do.
function scheduleReattach(st: TermTile, id: string) {
  if (st._reattachTimer) return;
  const attempts = st._reattachAttempts ?? 0;
  const delay = Math.min(REATTACH_BASE_MS * 2 ** attempts, REATTACH_MAX_MS);
  st._reattachAttempts = attempts + 1;
  st._reattachTimer = window.setTimeout(async () => {
    st._reattachTimer = 0;
    if (termsMap().get(id) !== st) return; // closed or replaced meanwhile
    await reattach(st, id, true);
  }, delay);
}

export function wireDaemonEvents(injected: EventsDeps) {
  deps = injected;

  // Whenever the window regains focus, restore xterm focus: macOS
  // fullscreen toggles, ⌘-tab returns, and menu actions can leave the
  // window focused but no element inside it, so typing would land on
  // the body and be lost.
  //
  // Deliberately NOT a third place that clears attention: the frozen
  // transition table allows exactly two client-driven clears —
  // noteUserInput (a keystroke) and setActive's switch guard — and a
  // window regaining focus is neither. An earlier version of this
  // handler did clear here too, which is a real "I looked" in some
  // cases but not others (a window can be refocused with the mouse over
  // a background tile), so it is left to the two paths that are always
  // unambiguous.
  window.addEventListener('focus', () => {
    try {
      LogFrontend('window focus')?.catch?.(() => {});
    } catch {
      /* bridge absent in tests */
    }
    deps.refocusActiveTerm();
  });

  // Commands relayed by the daemon from another client — in practice
  // the menu bar, which has no window of its own and so cannot focus a
  // session or open the update flow directly. reload_gui never gets
  // here: Go handles it (see App.handleClientCommand), because the
  // reload destroys this page and a page cannot be put in charge of
  // that.
  EventsOn('client:command', (jsonStr: string) => {
    let cmd: { cmd?: string; session_id?: string };
    try {
      cmd = JSON.parse(jsonStr);
    } catch {
      return;
    }
    try {
      LogFrontend(`client:command ${cmd.cmd} ${cmd.session_id}`)?.catch?.(
        () => {},
      );
    } catch {
      /* bridge absent in tests */
    }
    if (cmd.cmd === 'focus_session' && cmd.session_id) {
      // Only if we still have it: the menu bar's list can be a moment
      // stale, and switching to a session that has gone would leave
      // the user staring at an empty pane.
      if (appData().sessions.some((s) => s.id === cmd.session_id)) {
        deps.switchTo(cmd.session_id);
      }
      return;
    }
    if (cmd.cmd === 'check_update') {
      deps.checkForUpdates();
    }
  });

  EventsOn('project:list', (jsonStr: string) => {
    const { projects } = JSON.parse(jsonStr) as { projects?: ProjectInfo[] };
    // setProjects also defaults currentProjectId and drops persisted
    // collapse / minimize entries for projects that no longer exist, so
    // the localStorage keys can't grow forever. That pruning belongs to
    // this event, not to any render path: this is the arrival of
    // authoritative project data, and pruning against a
    // not-yet-populated project list would wipe the sets instead.
    applyProjectList(projects || []);
  });

  // The daemon answers LIST_WORKTREES — and every worktree mutation —
  // with a WORKTREES frame, fanned out as this event. The browser
  // re-renders from it; nothing else in the app reads worktree
  // inventory.
  EventsOn('worktree:list', (jsonStr: string) => {
    let payload: WorktreesPayload;
    try {
      payload = JSON.parse(jsonStr) as WorktreesPayload;
    } catch {
      flashStatus('bad worktree payload', true);
      return;
    }
    handleWorktreesPayload(payload);
  });

  // The daemon does not push ideas in its initial snapshot — the GUI
  // asks once per connection (app/modals/idea-inbox.ts refreshIdeas)
  // and the fan-out below keeps it current from then on.
  EventsOn('idea:list', (jsonStr: string) => {
    let payload: { ideas?: IdeaInfo[] };
    try {
      payload = JSON.parse(jsonStr) as { ideas?: IdeaInfo[] };
    } catch {
      flashStatus('bad idea payload', true);
      return;
    }
    setIdeas(payload.ideas || []);
  });

  EventsOn('idea:event', (jsonStr: string) => {
    let ev: IdeaEvent;
    try {
      ev = JSON.parse(jsonStr) as IdeaEvent;
    } catch {
      flashStatus('bad idea event', true);
      return;
    }
    if (ev.kind === 'added') addIdea(ev.idea);
    else if (ev.kind === 'removed') removeIdea(ev.idea.id);
    else if (ev.kind === 'updated') updateIdea(ev.idea);
  });

  // Plugins (#460). The list arrives when the Plugins tab asks; the
  // fan-out keeps every window's copy current from then on, and an
  // "added" carrying this window's nonce also settles its install.
  EventsOn('plugin:list', (jsonStr: string) => {
    try {
      setPlugins(
        (JSON.parse(jsonStr) as { plugins?: PluginInfo[] }).plugins || [],
      );
      syncWorkflowsPlugin();
    } catch {
      flashStatus('bad plugin payload', true);
    }
  });

  EventsOn('plugin:event', (jsonStr: string) => {
    let ev: PluginEvent;
    try {
      ev = JSON.parse(jsonStr) as PluginEvent;
    } catch {
      flashStatus('bad plugin event', true);
      return;
    }
    // One notice per transition into failed: the supervisor gave up
    // (spec 528), and Settings → Plugins may not be open.
    const wasFailed =
      appData().plugins.find((p) => p.id === ev.plugin.id)?.status === 'failed';
    if (ev.kind === 'removed') dropPlugin(ev.plugin.id);
    else {
      upsertPlugin(ev.plugin);
      if (ev.plugin.status === 'failed' && !wasFailed)
        flashStatus(
          `Plugin ${ev.plugin.name} stopped after repeated crashes`,
          true,
        );
    }
    claimPluginEvent(ev);
    syncWorkflowsPlugin();
  });

  // A plugin's message to the GUI (spec 528). Passed through untouched;
  // a malformed frame is dropped (it can only come from a daemon bug).
  EventsOn('plugin:message', (jsonStr: string) => {
    let m: PluginMessage;
    try {
      m = JSON.parse(jsonStr) as PluginMessage;
    } catch {
      return;
    }
    if (m && typeof m.plugin_id === 'string' && typeof m.topic === 'string') {
      deliverPluginMessage(m);
    }
  });

  // Agent activity (spec 416): every session's tool calls and plan, plus
  // the GET_ACTIVITY answers. A malformed frame costs one delta, not the
  // feed — and it is too frequent to flash a status line for.
  EventsOn('activity:event', (jsonStr: string) => {
    try {
      applyActivityFrame(JSON.parse(jsonStr) as ActivityMsg);
    } catch {
      /* dropped */
    }
  });

  // Pinned responses (spec 566): header pages, one body, and the deltas.
  EventsOn('pins:page', (jsonStr: string) => {
    try {
      applyPinsPage(JSON.parse(jsonStr) as PinsPage);
    } catch {
      /* dropped */
    }
  });
  EventsOn('pins:body', (jsonStr: string) => {
    try {
      applyPinBody(JSON.parse(jsonStr) as PinBody);
    } catch {
      /* dropped */
    }
  });
  EventsOn('pins:changed', (jsonStr: string) => {
    try {
      applyPinsChanged(JSON.parse(jsonStr) as PinsChanged);
    } catch {
      /* dropped */
    }
  });

  // ACP transcripts (spec 496): snapshots this client asked for and
  // every ACP session's deltas, in one ordered stream. A malformed frame
  // costs one delta; the next epoch check refetches if it mattered.
  EventsOn('acp:transcript', (jsonStr: string) => {
    try {
      applyAcpFrame(JSON.parse(jsonStr) as AcpTranscriptMsg);
    } catch {
      /* dropped */
    }
  });

  // Transcript search (spec 431). Both responses are dropped on a parse
  // failure rather than surfaced: a malformed frame costs one search,
  // and the box re-issues on the next keystroke.
  EventsOn('transcript:matches', (jsonStr: string) => {
    try {
      applyMatches(JSON.parse(jsonStr));
    } catch {
      /* dropped */
    }
  });

  EventsOn('transcript:lines', (jsonStr: string) => {
    try {
      applyLines(JSON.parse(jsonStr));
    } catch {
      /* dropped */
    }
  });

  EventsOn('project:event', (jsonStr: string) => {
    const ev = JSON.parse(jsonStr) as ProjectEvent;
    const i = appData().projects.findIndex((p) => p.id === ev.project.id);
    if (ev.kind === 'added') {
      // addProject also makes a first-ever project current.
      addProject(ev.project);
    } else if (ev.kind === 'removed') {
      // removeProject also drops the id from the two persisted sets and
      // re-points currentProjectId when it was this project.
      removeProject(ev.project.id);
    } else if (ev.kind === 'updated') {
      if (i >= 0) updateProject(ev.project);
      // Refresh tile-header project color for every session belonging
      // to this project so grid/single-mode title bars reflect rename
      // and recolor in real time.
      for (const s of appData().sessions) {
        const pid = s.projectId ?? s.project_id;
        if (pid !== ev.project.id) continue;
        const st = termsMap().get(s.id);
        if (st) st.setProject(ev.project.name, ev.project.color);
      }
    }
  });

  // processAliveTransition compares incoming Alive against the last
  // known value for this session and fires the death/revive side
  // effects on the boundary. First sight of a session (no prior entry)
  // just records the value without firing anything.
  function processAliveTransition(info: SessionInfo) {
    const prev = appData().aliveById.get(info.id);
    const phase = phaseOf(info);
    const prevPhase = appData().phaseById.get(info.id);
    const wasPending = prevPhase !== undefined && !isReady(prevPhase);
    setAlive(info.id, !!info.alive);
    setSessionPhase(info.id, phase);
    // A restart (back to ready) or a revive (dead to alive) gives the
    // daemon a fresh activity machine under the same id. Drop the old
    // life here, running calls included, so a shown panel refetches.
    if (
      (wasPending && isReady(phase)) ||
      (prev === false && info.alive === true && isReady(phase))
    ) {
      forgetActivity(info.id);
    }
    // A revive clears the dead overlay. Restart Session brings the
    // process back while the phase still reads restarting, and only
    // reports ready after it, so that edge counts too.
    if (
      prev === false &&
      info.alive === true &&
      (isReady(phase) || phase === PHASE.restarting)
    ) {
      clearDismissedDead(info.id);
      const t = termsMap().get(info.id);
      if (t) {
        // Wipe stale frame from the previous (dead) shell so the revived
        // session's prompt lands on a clean screen instead of stacking on
        // the old cursor position.
        try {
          t.term?.reset();
        } catch {}
        abandonReplays(t); // the wipe abandons any in-flight restream
        t.attached = false;
        t.setDead(false);
        // Re-open the dial the revived PTY needs. Without it the
        // cleared tile sits blank until the next switchTo/render/
        // resize. Unconditional like the ready-edge attach in
        // setPhase (the restart path gates on visibility instead);
        // safe because ensureAttached is idempotent and gated on
        // phase, liveness and a non-zero box.
        t.ensureAttached();
      }
    }
    // A session that hasn't finished starting is not dead — it has no
    // PTY *yet*. Death is only meaningful once the daemon says ready.
    if (!isReady(phase)) return;
    if (prev === true && info.alive === false) {
      onSessionDeath(info);
    } else if (prev === undefined && info.alive === false) {
      // Session was born dead (e.g. agent binary not found).
      onSessionDeath(info);
    } else if (prev === false && info.alive === false && wasPending) {
      // Reached ready still dead: the spawn failed. Alive-transition
      // detection can't see this — `added` already recorded
      // alive:false while the session was merely starting, so this is
      // false→false — and without the explicit call a born-dead
      // session would sit under the loading panel forever.
      onSessionDeath(info);
    }
  }

  EventsOn('session:list', (jsonStr: string) => {
    // First list = the daemon answered. Anything the pane renders from
    // here on is the truth, so the boot overlay's job is done.
    setBootState(null);
    const { sessions } = JSON.parse(jsonStr) as { sessions?: SessionInfo[] };
    setSessions(sessions || []);
    // Booting straight into a saved grid view never ran setView, which
    // is where a Recent grid freezes its tile order (spec 609).
    ensureGridSnapshot();
    // A fresh page load (or a GUI reload) starts with no local edge
    // tracking at all, so the very first snapshot is where this window
    // learns what was already waiting — silently, like the old
    // syncAttentionFromSessions: a session that rang before this window
    // existed should be visible, not announced.
    for (const s of appData().sessions) {
      syncAttentionClass(s, !sawFirstSessionList);
      processAliveTransition(s);
      termsMap().get(s.id)?.setPhase(phaseOf(s));
      // A session parked on a worktree decision waits indefinitely, so
      // it is routinely still parked when this window arrives — after a
      // GUI reload, a control reconnect, or in a second window that
      // never saw the original `added` event. The snapshot is the only
      // place those learn about it; without this the session is
      // unanswerable and can only be killed.
      maybeAskWorktreeChoice(s);
    }
    sawFirstSessionList = true;
    // Drop any ids whose sessions no longer exist (e.g. after a daemon
    // restart or list reset) so the tray doesn't leak stale chips and
    // the transition-detection maps don't grow for the life of the
    // process. A snapshot is the only path that can retire a session
    // without a per-session `removed` event.
    pruneToLiveSessions();
    // A snapshot can retire a tile of the ad-hoc grid without a `removed`
    // event, leaving a one-tile grid-select. Only that grid: the floor
    // persists its exit for the others, and a boot or reconnect snapshot
    // (active session still unset) must not overwrite the saved view.
    if (appData().view === 'grid-select') deps.enforceViewFloor();
    const liveIds = new Set(appData().sessions.map((s) => s.id));
    // attentionEdge lives here rather than in the store, so
    // pruneToLiveSessions cannot reach it — prune it alongside. A left
    // -over id suppresses the next false→true notification for a
    // recycled id, which is the bug the edge tracking exists to avoid.
    for (const id of attentionEdge)
      if (!liveIds.has(id)) attentionEdge.delete(id);
    pruneNav(appData().nav, (id) => liveIds.has(id));
    // Sent on every (re)connect: refetch what may have missed deltas.
    resetActivityOnSessionList(liveIds);
    resetPinsOnSessionList(liveIds);
    // Spec 608: the sidebar's Archived count. archived:list only reaches
    // the window that asked, so each window fetches its own at boot and
    // on every reconnect.
    refreshArchived();
    resetAcpOnSessionList(liveIds);
    if (!appData().activeId && appData().sessions.length > 0) {
      deps.switchTo(orderedSessions()[0].id);
    }
  });

  // Spec 518: the daemon's archived list, sent in answer to every
  // archive, unarchive, delete and list request.
  EventsOn('archived:list', (jsonStr: string) => {
    try {
      const r = JSON.parse(jsonStr) as {
        archived?: ArchivedSessionInfo[] | null;
      };
      onArchivedList(r.archived ?? []);
    } catch {
      // A malformed frame is the daemon's bug; the old list stays up.
    }
  });

  // What a restore could NOT bring back. Its own event rather than a
  // field on the session, because it describes the transition, not the
  // session — a tile that has been open for an hour should not still
  // be advertising that its worktree was rebuilt.
  EventsOn('session:restored', (jsonStr: string) => {
    try {
      const ev = JSON.parse(jsonStr);
      // An unarchive this window asked for reports on the status line;
      // everything else is a ⌘Z reopen and uses the undo banner.
      if (!onUnarchived(ev)) onSessionRestored(ev);
    } catch {
      // A malformed payload costs the user the "what was lost" line,
      // not the restored session — the tile already arrived on the
      // ordinary session event stream.
    }
  });

  EventsOn('session:event', (jsonStr: string) => {
    const ev = JSON.parse(jsonStr) as SessionEvent;
    const i = appData().sessions.findIndex((s) => s.id === ev.session.id);
    if (ev.kind === 'added' || ev.kind === 'updated') {
      processAliveTransition(ev.session);
    }
    if (ev.kind === 'added' || ev.kind === 'updated') {
      // A session parked on a worktree-setup failure. Raised as soon as
      // it lands, like the dead-session card: the whole point of #451 is
      // that these stop being silent. Must sit BEFORE the `added` branch
      // below, which returns early — a parked session arrives as `added`
      // first, and hooking in after it would never see one.
      // maybeAskWorktreeChoice dedupes, so the repeated `updated` events
      // a parked session attracts do not stack dialogs.
      maybeAskWorktreeChoice(ev.session);
    }
    if (ev.kind === 'added') {
      // Spec 608: an unarchive in ANY window arrives everywhere as an
      // `added` session; session:restored and the fresh archived:list go
      // only to the window that asked. So this is where every other
      // window learns its Archived section shrank. A brand-new session
      // costs one redundant list.
      refreshArchived();
      addSession(ev.session);
      deps.switchTo(ev.session.id);
      return;
    }
    // The program on the PTY re-titled itself. Its own kind, not an
    // `updated`, so the store write stays narrow: only the retitled
    // session's object is replaced. components/Sidebar.tsx's memoized
    // SessionItem turns that into a single re-rendered row. (The
    // imperative sidebar needed a whole second patch path here — a
    // rebuild at the child process's redraw rate ate dblclick pairs.)
    if (ev.kind === 'title') {
      if (i >= 0) updateSession(ev.session);
      return;
    }
    // The user interacted with the session, in any window (spec 609).
    // Narrow like 'title': the Recent sort re-derives from the new stamp.
    if (ev.kind === 'interaction') {
      if (i >= 0) updateSession(ev.session);
      return;
    }
    // The session started or stopped working, or an agent reported what
    // it is blocked on. Its own kind for the same reason as 'title':
    // this fires at the rate an agent changes what it is doing, and
    // riding 'updated' would make every consumer re-render at that
    // rate. The narrow store write repaints one sidebar row.
    if (ev.kind === 'state') {
      if (i >= 0) updateSession(ev.session);
      // needs_attention is derived from state, so a state change can
      // flip it too (a hook-tier turn_end or error, say) — keep the pulse
      // and the notification edge in sync here as well, not only on the
      // `attention` kind below.
      syncAttentionClass(ev.session);
      return;
    }
    // An armed session stopped working (spec 338). The payload carries the
    // flag already cleared, so storing it also drops the row's bell.
    if (ev.kind === 'idle_ping') {
      if (i >= 0) updateSession(ev.session);
      fireIdleNotification(ev.session);
      return;
    }
    // The daemon's bell scanner fired, or another client reported that
    // the user looked. Its own kind, like 'title', so a bell never
    // triggers the full re-render that 'updated' means.
    if (ev.kind === 'attention') {
      if (i >= 0) updateSession(ev.session);
      syncAttentionClass(ev.session);
      return;
    }
    if (ev.kind === 'updated' && phaseOf(ev.session) === PHASE.closing) {
      // Don't make the user watch a teardown: the moment the daemon
      // starts closing, hand focus to the neighbour. The tile itself
      // stays (dimmed) until `removed` lands, which can be seconds
      // later on a big worktree.
      //
      // `closing` only, not isClosing() — that also covers `checking`,
      // the daemon's pre-flight `git status` on the worktree, which can
      // still end in a refusal and the "Close this session anyway?"
      // dialog. Switching then puts that dialog over a different
      // session than the one it is about, and a cancel leaves the user
      // parked on the neighbour.
      if (appData().activeId === ev.session.id) {
        const next = neighbourOf(ev.session.id);
        if (next) deps.switchTo(next);
      }
    }
    if (ev.kind === 'removed') {
      // Spec 608: the session may have been archived, possibly from
      // another window that got the only archived:list reply (the daemon
      // answers archive/unarchive to the asking window only). A close
      // costs one redundant list.
      refreshArchived();
      // A parked session can be killed from another window (or by this
      // one) while its dialog is up. Take the question down with it,
      // rather than leaving a modal asking about a session that is
      // gone — answering it would be a no-op the user cannot see.
      const wasAsking = askingWorktreeChoice.delete(ev.session.id);
      if (wasAsking && openWorktreeChoiceId === ev.session.id) {
        dismissChoiceDialog();
      }
      // Offers undo, but only for a close this client issued.
      onSessionRemoved(ev.session.id);
      forgetSession(ev.session.id);
      forgetActivity(ev.session.id);
      forgetPins(ev.session.id);
      forgetAcp(ev.session.id);
      const nextId =
        appData().activeId === ev.session.id
          ? neighbourOf(ev.session.id)
          : null;
      if (i >= 0) removeSession(ev.session.id);
      const t = termsMap().get(ev.session.id);
      if (t) {
        t.destroy();
        deleteTerm(ev.session.id);
      }
      // Prune AFTER the splice above: until then the removed id is
      // still in appData().sessions, so an exists-check would keep it.
      pruneNav(appData().nav, (id) =>
        appData().sessions.some((s) => s.id === id),
      );
      if (appData().activeId === ev.session.id) {
        setActiveId(null);
        if (nextId) deps.switchTo(nextId);
      }
      // Killing the second-to-last tile leaves a one-tile grid, which is
      // the degenerate state setView refuses to enter.
      deps.enforceViewFloor();
      // No repaint call: removeSession() drops the id from the grid
      // scope, which moves GridView's signature. (The explicit
      // renderGrid() that used to stand here existed because the only
      // other repaint on this path was the switchTo above, which fires
      // solely when the *active* tile was the one killed.)
    } else if (ev.kind === 'updated') {
      // A reorder arrives as `updated` events carrying new .order
      // values. The layout pass appends tiles in gridScopeSessions
      // order, and that order is part of GridView's signature, so the
      // store write below is the repaint — a rename, which changes the
      // sessions array but not the order, still costs nothing.
      if (i >= 0) updateSession(ev.session);
      // Push the new name/color/worktree branch into the cached
      // SessionTerm so the grid tile-header refreshes immediately.
      // Without this, renames look broken in grid mode — the sidebar
      // updates but the tile keeps showing the old name.
      const st = termsMap().get(ev.session.id);
      if (st) {
        st.setInfo(ev.session);
        // Phase drives the loading panel and the attach gate. Set it
        // after setInfo so the panel's labels (branch, agent) come
        // from the fresh info.
        st.setPhase(phaseOf(ev.session));
        const pid = ev.session.projectId ?? ev.session.project_id;
        const proj = appData().projects.find((p) => p.id === pid);
        st.setProject(proj?.name ?? '', proj?.color ?? '');
        // Restart Session path: pty:disconnect already flipped attached
        // off and set needsReattach. Now that the daemon has confirmed
        // a fresh alive=true PTY, reattach the visible term so its
        // resumed stream starts flowing without a manual switch.
        // Hidden terms are left dirty; switchTo and the next layout
        // pass will ensureAttached when they next become visible.
        if (ev.session.alive) void reattach(st, ev.session.id, false);
      }
      if (appData().activeId === ev.session.id) deps.updateAppTitle();
    }
    // Only `removed` and `updated` reach here — `added` and `title` both
    // returned above. Both are store writes; the sidebar re-renders the
    // rows whose SessionInfo reference actually changed, so `updated`
    // (the high-frequency kind: one per phase step, one per surviving
    // session when a kill recompacts the order, one when the
    // agent-session-id capture poll lands up to 30s after a spawn) costs
    // a row, not a rebuild.
  });

  EventsOn('pty:data', (id: string, b64: string) => {
    // Daemon-traffic probe: is the freeze the daemon flooding us? Count
    // every inbound frame + (base64) byte volume, and drop a timestamped
    // checkpoint every 200 frames so a flood shows as a steep bytes/sec
    // slope to line up against the heartbeat-stall timestamps. Cheap and
    // gated; counters ride the dump (rotation-proof) so the total survives
    // even when the ring churns under a flood.
    if (deps.scrollTrace.rec.enabled) {
      deps.scrollTrace.count('ptyFrames');
      deps.scrollTrace.count('ptyB64Bytes', b64 ? b64.length : 0);
      if (deps.scrollTrace.counters.ptyFrames % 200 === 0) {
        deps.scrollTrace.rec('pty-checkpoint', {
          frames: deps.scrollTrace.counters.ptyFrames,
          b64Bytes: deps.scrollTrace.counters.ptyB64Bytes,
        });
      }
    }
    termsMap().get(id)?.writeData(b64);
  });

  EventsOn('pty:event', (id: string, jsonStr: string) => {
    try {
      const ev = JSON.parse(jsonStr) as { kind: string };
      const st = termsMap().get(id);
      if (!st) return;
      // Begin: wipe xterm so replay paints onto a clean slate (otherwise
      // the new bytes would overlay whatever's already rendered — the
      // bug-2 symptom). Done: scroll to bottom so the user lands at the
      // cursor. Wire-order is what guarantees no live bytes land
      // between Begin and Done — see daemon's SubscribeWithAtomicReplay
      // and EmitAtomicReplay.
      if (deps.scrollTrace.rec.enabled) {
        const buf = st.term?.buffer?.active;
        // Count replay events by kind too: a daemon stuck re-streaming the
        // scrollback ring shows up as a runaway scrollback_replay_begin
        // count (the #222/#228/#232 suspects), distinct from a raw data
        // flood (ptyFrames). A storm here = the daemon is the freeze.
        deps.scrollTrace.count(`ptyEvent:${ev.kind}`);
        deps.scrollTrace.rec(ev.kind, {
          id,
          viewportY: buf?.viewportY,
          baseY: buf?.baseY,
          wants: st._replayWantsBottom,
        });
        // Mark replay activity so the scroll-jump detector can label a
        // following up-move as replay-driven (tiny sinceReplayMs) vs an
        // unrelated renderer/resize jump.
        try {
          st._lastReplayTs = performance.now();
        } catch {
          /* no perf clock */
        }
      }
      handleScrollbackEvent(
        st,
        ev.kind,
        deps.scrollTrace.rec.enabled ? deps.scrollTrace.rec : undefined,
      );
      // Replay done = the daemon has finished painting the settled
      // screen, which is the cue to drop the loading panel.
      if (ev.kind === 'scrollback_replay_done') {
        st.revealAfterReplay();
        // A full replay landed: this attach is healthy, so the next
        // drop starts its backoff from the beginning again.
        st._reattachAttempts = 0;
      }
    } catch {
      /* ignore */
    }
  });

  EventsOn('pty:disconnect', (id: string) => {
    const st = termsMap().get(id);
    if (st) {
      st.attached = false;
      // A dial still pending for this tile is on the conn that just
      // closed; see SessionTerm._attachEpoch.
      st._attachEpoch = (st._attachEpoch ?? 0) + 1;
      if (isClosing(st.phase)) {
        // The daemon killed this PTY on its way to removing the
        // session. Marking it for reattach would send us dialing a
        // session that is being deleted.
        abandonReplays(st);
        return;
      }
      // The connection dropped: any in-flight replay's done will never
      // arrive, so clear the in-flight count (else it pins the viewport
      // to the bottom forever after reattach).
      abandonReplays(st);
      // Mark the term as needing reattach. Restart Session closes the
      // daemon-side PTY (which lands here) and respawns; the subsequent
      // session:event(updated, alive=true) re-opens it. The daemon also
      // hangs up on a client that stops reading (#461), and then no
      // updated event follows, so a backoff timer retries as well.
      // Whichever fires first attaches; the other finds the tile
      // attached (or attaching) and does nothing.
      st.needsReattach = true;
      scheduleReattach(st, id);
    }
  });

  EventsOn('pty:error', (id: string, jsonStr: string) => {
    const st = termsMap().get(id);
    // A session mid-create or mid-teardown is *expected* to refuse
    // (session_starting / no_such_session); painting that in red into
    // the pane is how a normal close used to look broken.
    if (st && isReady(st.phase)) {
      try {
        const e = JSON.parse(jsonStr) as PtyError;
        st.term?.write?.(
          `\r\n\x1b[31m[hived: ${e.code}: ${e.message}]\x1b[0m\r\n`,
        );
      } catch {}
    }
  });

  EventsOn('control:disconnect', () => {
    // During a user-initiated RestartDaemon we knowingly close the
    // control conn; the banner already says "Restarting hived…". Don't
    // also flash an alarming red status line in that window.
    if (deps.isDaemonRestarting()) return;
    // The control conn is the GUI's only channel for session/project
    // state and commands. Before, a drop (macOS sleep/wake, a daemon
    // replaced by an upgrade) was terminal: ConnectControl ran once at
    // boot and nothing reconnected, so the UI sat frozen until the user
    // restarted. Retry with backoff — ConnectControl is idempotent and
    // the daemon re-pushes a full SESSIONS snapshot on connect, so the
    // UI re-syncs automatically once it's back.
    setStatus('reconnecting…', true);
    reconnectControl();
  });

  // User clicked a notification toast. Route to that session in the
  // current view (single keeps single, grid keeps grid) without toggling
  // modes. switchTo handles the view-aware repaint.
  EventsOn('bell-click', (sessionId: string) => {
    try {
      LogFrontend(`bell-click tag=${sessionId}`)?.catch?.(() => {});
    } catch {
      /* bridge absent in tests */
    }
    if (!sessionId) return;
    // A workflow human wait (spec 530) is tagged wf:<run_id>:<key>.
    if (routeWorkflowClick(sessionId)) return;
    const info = appData().sessions.find((s) => s.id === sessionId);
    if (!info) return;
    deps.switchTo(sessionId);
    clearAttention(sessionId);
  });

  // The answer to SEND_TO_SESSION (spec 338). A refusal arrives below as
  // control:error carrying the session id.
  EventsOn('session:sent', (jsonStr: string) => {
    try {
      const r = JSON.parse(jsonStr) as { session_id: string; delivery: string };
      onMessageSent(r.session_id, r.delivery);
    } catch {
      // A malformed frame is the daemon's bug; nothing to tell the user.
    }
  });

  EventsOn('control:error', async (jsonStr: string) => {
    let e: ControlError;
    try {
      e = JSON.parse(jsonStr) as ControlError;
    } catch {
      flashStatus('hived error', true);
      return;
    }
    // This window's own install failure: the Plugins tab shows it.
    if (claimPluginInstallError(e)) return;
    // A workflow request to an engine that is not running: the modal shows
    // the plugin's real state, so the generic error line stays quiet.
    if (claimWorkflowsNotRunning(e)) return;
    // A refused note: the sheet explains it (busy -> queue offer) or the
    // status line does.
    if (onMessageError(e.code, e.session_id)) return;
    // Archive's own refusals. A dirty worktree on delete is a question,
    // not an error: it gets its own confirm before anything is forced.
    if (e.code === 'archived_worktree_dirty' && e.session_id) {
      void onArchivedWorktreeDirty(e.session_id);
      return;
    }
    if (onArchiveError(e.code, e.session_id)) return;
    // An ACP refusal names its session: give a refused prompt back to
    // its box and stop showing a refused snapshot as loading. The status
    // line below still says why.
    applyAcpError(e);
    // A plan review ended between the session event and the fetch. The
    // plan-review plugin hears this error too and moves on; it is not
    // worth a status line.
    if (e.code === 'plan_review_stale') return;
    // Worktree-dirty kill: confirm with the user. The daemon already
    // refused to kill, so we can safely retry with force=true if the
    // user accepts.
    if (e.code === 'worktree_dirty' && e.session_id) {
      const sess = appData().sessions.find((s) => s.id === e.session_id);
      const branch =
        sess?.worktreeBranch ?? sess?.worktree_branch ?? 'this worktree';
      const answer = await openChoiceDialog({
        title: 'Close this session anyway?',
        detail: sess?.name ?? 'Session',
        bullets: [`It has uncommitted changes in ${branch}.`],
        note:
          'Closing keeps the worktree and its changes — find it under ' +
          `${withKey('Worktrees', shortcutLabel('worktrees'))} to resume or delete later. Cleaning up deletes ` +
          'the worktree and those changes now, which cannot be undone.',
        choices: [
          { label: 'Cancel', value: 'cancel' },
          { label: 'Close session', value: 'close' },
          {
            label: 'Close and delete worktree',
            value: 'close-and-clean',
            danger: true,
          },
        ],
        // No defaultValue: Enter answers Cancel. This question arrives
        // after the daemon refuses the kill, and closing stops a running
        // agent — the async rule (AGENTS.md). Only `[esc] Cancel` is
        // shown (operator's call): an `[enter] Cancel` hint reads as
        // wrong once Tab moves focus.
        enterHint: false,
      });
      if (answer === 'cancel') return;
      // The dialog is async + modal; the session may have been removed
      // (or its worktree resolved) while the dialog was open. Re-check
      // before issuing a second kill that would just produce a confusing
      // "no_such_session" control error.
      if (!appData().sessions.find((s) => s.id === e.session_id)) return;
      const sessName = sess?.name ?? 'Session';
      if (answer === 'close-and-clean') {
        // Deleting the worktree is the one close that destroys work,
        // so the banner it raises says so rather than offering a plain
        // "Undo" the restore cannot honour in full.
        noteLocalClose(e.session_id, sessName, true);
        // One daemon-side operation: the worktree is occupied until
        // this session is gone, so closing and then asking to remove it
        // would race its own teardown and be refused as in-use.
        KillSessionAndWorktree(e.session_id).catch(
          reportFailure('close and delete worktree'),
        );
        return;
      }
      noteLocalClose(e.session_id, sessName);
      KillSession(e.session_id, true).catch(reportFailure('force kill'));
      return;
    }
    // Deleting a project destroys its ideas, so the daemon refuses
    // while any is still open and this is the confirmation that
    // overrides it — the same refuse-then-force contract as
    // worktree_dirty above. killSessions is recomputed exactly as
    // confirmAndDeleteProject (app/actions.ts) computes it, so the
    // retry carries the same answer the first attempt did.
    if (e.code === 'project_has_ideas' && e.project_id) {
      const proj = appData().projects.find((p) => p.id === e.project_id);
      const answer = await openChoiceDialog({
        title: 'Delete this project and its ideas?',
        detail: proj?.name ?? 'Project',
        bullets: [e.message ?? 'It still has open ideas.'],
        note: 'The ideas captured for it are deleted with it — nothing else can reach them once the project is gone. This cannot be undone.',
        choices: [
          { label: 'Cancel', value: 'cancel' },
          { label: 'Delete project and ideas', value: 'delete', danger: true },
        ],
        // No defaultValue: Enter answers Cancel. This question arrives
        // after an async gap (the daemon's refusal of the native
        // Confirm), possibly with Enter still held, and its only yes
        // deletes the ideas for good — the async rule (AGENTS.md). Only
        // `[esc] Cancel` is shown, as on the dirty-close refusal.
        enterHint: false,
      });
      if (answer !== 'delete') return;
      // The dialog is async and modal: the project may be gone (another
      // window deleted it) by the time it resolves.
      if (!appData().projects.some((p) => p.id === e.project_id)) return;
      const sessions = appData().sessions.filter(
        (s) => (s.projectId ?? s.project_id) === e.project_id,
      );
      KillProject(e.project_id, sessions.length > 0, true).catch(
        reportFailure('delete project'),
      );
      return;
    }
    // The capture sheet refuses an oversize note before sending, so
    // this is the case that outruns it — another client, or a note
    // that grew past the cap between the check and the write. Named,
    // because the generic fallback below prints the raw code.
    if (e.code === 'idea_too_long') {
      flashStatus('idea is too long — shorten it and try again', true);
      return;
    }
    // Same shape as idea_too_long: the client guard above it normally
    // wins, so this is the case that outruns it — another window, or a
    // daemon whose cap differs from this build's mirror.
    if (e.code === 'worktree_label_too_long') {
      flashStatus('group name is too long — shorten it and try again', true);
      return;
    }
    // Worktree-browser refusals. worktree_in_use is not overridable,
    // so there is nothing to confirm — say what to do instead.
    if (e.code === 'worktree_in_use') {
      flashStatus('close the sessions in that worktree first', true);
      return;
    }
    if (e.code === 'worktree_unpushed' || e.code === 'worktree_dirty') {
      flashStatus(`worktree kept: ${e.message}`, true);
      return;
    }
    // No live process to paste into (restarting, or it just exited).
    // The daemon deliberately leaves the offer standing here, so "try
    // again" is true advice and the note is safe.
    if (e.code === 'resolve_prompt_no_live_session') {
      flashStatus(
        'the session has no running process yet — try again once it is up',
        true,
      );
      return;
    }
    // Any OTHER resolve failure has already cleared the prompt, so the
    // note is gone. Saying "try again" here would point at an
    // affordance that no longer exists — the same silent-loss shape
    // this feature has been fixed for twice already.
    if (e.code === 'resolve_prompt_failed') {
      flashStatus(`the opening prompt was not pasted: ${e.message}`, true);
      return;
    }
    flashStatus(`${e.code}: ${e.message}`, true);
    console.warn('hived control error:', e);
  });
}
