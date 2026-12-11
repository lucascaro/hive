// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The sidebar — the React replacement for src/app/sidebar.ts.
//
// One root on #projects renders the project cards and their session
// rows; the minimized-project tray (#minimized-projects) is a sibling
// element, so it is reached from this same tree through a portal — one
// subscription, one render pass, and the tray's `.hidden` class (which
// lives on the portal container, outside React's tree) is applied by an
// effect.
//
// What the imperative module needed three code paths for — renderSidebar,
// updateSidebarSelection, updateSidebarTitles — is one render here.
// Stable `key`s are what fixes the bug those paths existed to work
// around: a full rebuild between two clicks replaced the <li> and ate the
// dblclick pair that starts a rename.
//
// View/focus callbacks arrive as props from main.tsx, the composition
// root, for the same reason initSidebar(deps) took them: importing
// view.ts / keyboard.ts here would close an import cycle.
import { isDefaultIn, labelIn, type Keymap } from '../lib/bindings.js';
import { isMac } from '../lib/platform.js';
import {
  Fragment,
  memo,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type MouseEvent,
  type ReactNode,
} from 'react';
import { createPortal } from 'react-dom';
import {
  Confirm,
  KillSession,
  RestartSession,
  SetSessionNotifyWhenIdle,
  UpdateProject,
  UpdateSession,
  SetWorktreeLabel,
} from '../bridge.js';
import { updateOrCheck } from '../app/banners.js';
import { useShortcutLabel } from '../app/bindings.js';
import { runCommand } from '../app/command-registry.js';
import { flashStatus, reportFailure } from '../app/dom.js';
import { beginInlineRename } from '../app/inline-rename.js';
import { openLauncher } from '../app/modals/launcher.js';
import { openProjectEditor } from '../app/modals/project-editor.js';
import { openHelp } from '../app/modals/help.js';
import { openWhatsNew } from '../app/modals/whats-new.js';
import { openWorktrees } from '../app/modals/worktrees.js';
import { openIdeaInbox } from '../app/modals/idea-inbox.js';
import { activeProjectId, numberedSessions } from '../app/selectors.js';
import type { IdeaInfo, ProjectInfo, SessionInfo } from '../app/state.js';
import { noteLocalClose } from '../app/undo-close.js';
import { moveIndex } from '../lib/agent-order.js';
import { dragRowProps } from '../lib/drag-row.js';
import { attentionSummary, sessionState } from '../lib/session-state.js';
import { hasUnread, latestVersion } from '../lib/whats-new.js';
import { revealRow } from '../lib/reveal-row.js';
import { COLLAPSE_MS } from '../lib/use-collapse.js';
import { readProjectId } from '../lib/wire.js';
import {
  DAY_BUCKET_LABELS,
  type DayBucket,
  dayBucket,
  recentUnits,
} from '../lib/recent-order.js';
import {
  appStore,
  ideaForSession,
  openIdeasOf,
  toggleCollapsed,
  useAppStore,
} from '../store/store.js';

// Live read of the store, for the event handlers' non-reactive lookups.
const appData = () => appStore.getState();
import { Chip } from './Chip.js';
import { Icon } from './Icon.js';
import { IconButton } from './IconButton.js';
import { ProjectCard } from './ProjectCard.js';
import { runReorder } from '../app/reorder-runner.js';
import { SessionRow } from './SessionRow.js';
import { WorktreeGroup } from './WorktreeGroup.js';
import {
  clusterDropOps,
  clusterSessions,
  MAX_WORKTREE_LABEL,
  worktreeGroups,
  worktreeKey,
  worktreeLabelTooLong,
} from '../lib/worktree-groups.js';

// Per-module, not a shared deps union: the sidebar wants
// refocusActiveTerm where view wants focusActiveTerm, and one union type
// would loosen both.
export interface SidebarProps {
  /** Plain click on a row: switch, ending any ad-hoc selection. */
  selectSession: (id: string) => void;
  /** ⌘/Ctrl-click on a row: add or remove it from the ad-hoc grid. */
  toggleGridSelection: (id: string) => void;
  switchToProject: (pid: string) => void;
  // Owned by view.ts: minimizing repaints the grid and can move focus.
  minimizeProject: (pid: string) => void;
  restoreProject: (pid: string) => void;
  minimizeSession: (id: string) => void;
  restoreSession: (id: string) => void;
  confirmAndDeleteProject: (p: ProjectInfo) => void;
  refocusActiveTerm: () => void;
  /** #minimized-projects. Null in tests that mount only #projects. */
  trayEl: HTMLElement | null;
}

// keyHints maps a session id to the key hint shown on its row: the digit
// ⌘n selects it with. The switch-N command (app/commands.ts) resolves it
// against numberedSessions()[n-1], so the hint has to be read off the same
// list — a per-project counter would label rows with keys that jump
// somewhere else entirely. A switch-N the user rebound shows its new key
// instead, and one with no key shows nothing (spec 477).
function keyHints(keymap: Keymap): Map<string, string> {
  const hints = new Map<string, string>();
  numberedSessions()
    .slice(0, 9)
    .forEach((s, i) => {
      const id = `switch-${i + 1}`;
      const hint = isDefaultIn(keymap, id, isMac)
        ? String(i + 1)
        : labelIn(keymap, id, isMac);
      if (hint) hints.set(s.id, hint);
    });
  return hints;
}

// restoreChipLabel is the words channel for what a minimized project chip
// shows as glyphs. A screen reader gets no count from a number rendered in
// a span next to an icon, so the accessible name carries both — the same
// obligation the state icon meets with its own <title> (icons.md › state
// is shape + colour + words).
function restoreChipLabel(
  name: string,
  total: number,
  wanting: number,
): string {
  const n = `${total} session${total === 1 ? '' : 's'}`;
  const k =
    wanting === 0 ? '' : `, ${wanting} need${wanting === 1 ? 's' : ''} you`;
  return `Restore ${name}, ${n}${k}`;
}

// killSession routes a live session through the native confirm (AGENTS.md:
// destructive actions never skip it) and a dead one straight through, which
// is the rule session-term.ts's _closeDead already follows — there is
// nothing left to lose once the process is gone.
//
// force=false on the live branch, like every other kill path (main.tsx's
// close-session command, ⌘W, the menu): it lets the daemon refuse with
// worktree_dirty so events.ts can ask the real three-way question
// (cancel / close / close and delete the worktree). Forcing here would
// make this confirm — which only mentions scrollback — silently agree to
// throwing away uncommitted changes. The dead branch keeps force=true:
// there is no process to refuse and no worktree state worth guarding.
function killSession(s: SessionInfo) {
  const alive = s.alive !== false;
  if (!alive) {
    KillSession(s.id, true).catch(reportFailure('kill session'));
    return;
  }
  Confirm(
    'Kill session',
    `Kill ${s.name ?? 'this session'}? Its scrollback is lost.`,
  )
    .then((ok) => {
      if (!ok) return;
      noteLocalClose(s.id, s.name ?? 'Session');
      KillSession(s.id, false).catch(reportFailure('kill session'));
    })
    .catch(reportFailure('kill session'));
}

// reorderDroppedProject converts an above/below drop into the new
// Order index expected by UpdateProject. The daemon's moveProjectLocked
// removes the dragged project then inserts at newOrder, so we
// compensate when the source sits before the target.
function reorderDroppedProject(
  draggedID: string,
  targetID: string,
  above: boolean,
) {
  const ordered = [...appData().projects].sort(
    (a, b) => (a.order ?? 0) - (b.order ?? 0),
  );
  const targetIdx = ordered.findIndex((p) => p.id === targetID);
  const draggedIdx = ordered.findIndex((p) => p.id === draggedID);
  if (targetIdx < 0 || draggedIdx < 0) return;
  const newOrder = moveIndex(draggedIdx, targetIdx, above);
  if (newOrder === draggedIdx) return;
  UpdateProject(draggedID, '', '', '', newOrder).catch(
    reportFailure('reorder project'),
  );
}

// reorderDroppedSession hands the drop to lib/worktree-groups.ts's
// clusterDropOps and forwards the result. The index math lives there, next to
// the keyboard path's clusterReorderOps, because both rest on the same
// invariant — the painted order IS the order — and because a pure function is
// the only way to table-test the off-by-one this used to have.
function reorderDroppedSession(
  draggedID: string,
  targetID: string,
  above: boolean,
) {
  // Sessions sharing a worktree paint as a block (clusterSessions), so
  // moving one member alone would look like nothing happened — the cluster
  // rule puts it straight back. Which block moves, and whether the drop
  // reorders inside a group instead, is clusterDropOps' call; runReorder
  // owns applying the ops in order and refusing to interleave two drops.
  const ops = clusterDropOps(appData().sessions, draggedID, targetID, above);
  if (ops.length === 0) return;
  void runReorder(ops);
}

// ---------- session row ----------

interface SessionItemProps {
  session: SessionInfo;
  index: string | null;
  selected: boolean;
  /** In the ⌘-click selection (the ad-hoc grid's tiles). */
  inSelection: boolean;
  minimized: boolean;
  // The whole prop bag rather than three bound callbacks: main.tsx builds
  // it once for the life of the app, so it is a referentially stable
  // prop, where `() => switchTo(s.id)` would be a fresh function on
  // every parent render and would defeat the memo below.
  sidebar: SidebarProps;
  /** The idea this session was started from, if any. */
  ideaText: string;
  /** How many sessions share this one's worktree. A number, not the group:
      SessionItem is memoized on primitives, and handing it the member list
      would re-render every row on every unrelated session event. */
  worktreeShared: number;
  /** Inside a group panel whose header already states this row's name. */
  titleOnly: boolean;
  /** Recent sort (spec 609): no drag, and the row names its project. */
  recent: boolean;
  projectName: string;
  projectColor: string;
}

// memo, and every other prop a primitive or the session's own object
// reference: this is where the phase's performance goal is actually
// collected. `updateSession()` replaces the sessions ARRAY on every
// title/updated event — one per phase step, one per surviving session
// when a kill recompacts the order, one when the agent-session-id poll
// lands — so the sidebar re-renders on each of them. Without this, every
// row's markup would be rebuilt at the child program's redraw rate,
// which is exactly the cost `updateSidebarTitles()` was added (spec 248)
// to avoid. With it, only the row whose SessionInfo reference actually
// changed re-renders.
//
// ProjectItem is deliberately NOT memoized: a card is a header and five
// icon buttons, its attention count is derived from the whole attention
// set, and the rows underneath it are already insulated by this memo.
const SessionItem = memo(function SessionItem(p: SessionItemProps) {
  const id = p.session.id;
  const nameRef = useRef<HTMLSpanElement>(null);

  // The callbacks below outlive the SessionInfo they were built from, so
  // they capture the id and read the session at call time. killSession in
  // particular branches on `alive`, and a stale `false` there sends
  // force=true, which skips the dirty-worktree refusal entirely.
  const live = (): SessionInfo =>
    appData().sessions.find((x) => x.id === id) ?? p.session;

  // Same-project drops only; cross-project moves are not supported yet
  // (would require also updating project_id on the wire).
  //
  // Shared by the row's own drop handler and the placeholder's: an
  // "insert above" spacer sits under the cursor, so the release often
  // lands on the spacer rather than on any row.
  const drag = p.recent
    ? undefined
    : dragRowProps({
        mime: 'text/x-hive-session',
        id,
        onCommit: (sid, target, above) => {
          const targetSID = target.dataset.sid ?? '';
          if (!targetSID || sid === targetSID) return;
          const dragged = appData().sessions.find((x) => x.id === sid);
          const dropped = appData().sessions.find((x) => x.id === targetSID);
          if (!dragged || !dropped) return;
          if (readProjectId(dragged) !== readProjectId(dropped)) return;
          reorderDroppedSession(sid, targetSID, above);
        },
      });

  return (
    <SessionRow
      session={p.session}
      ideaText={p.ideaText}
      state={sessionState(p.session)}
      selected={p.selected}
      inSelection={p.inSelection}
      minimized={p.minimized}
      index={p.index}
      worktreeShared={p.worktreeShared}
      titleOnly={p.titleOnly}
      nameRef={nameRef}
      onSelect={(toggle) =>
        toggle ? p.sidebar.toggleGridSelection(id) : p.sidebar.selectSession(id)
      }
      onMinimize={() => p.sidebar.minimizeSession(id)}
      onRestore={() => p.sidebar.restoreSession(id)}
      onRestart={() =>
        RestartSession(id).catch(reportFailure('restart session'))
      }
      onKill={() => killSession(live())}
      onToggleBell={() =>
        SetSessionNotifyWhenIdle(id, !live().notify_when_idle).catch(
          reportFailure('toggle idle bell'),
        )
      }
      onWorktrees={() => {
        const proj = appData().projects.find(
          (x) => x.id === readProjectId(live()),
        );
        if (proj) openWorktrees(proj);
      }}
      onColor={(hex) =>
        UpdateSession(id, '', hex, -1).catch(reportFailure('color change'))
      }
      onDoubleClick={() => {
        const el = nameRef.current;
        if (!el) return;
        const sess = live();
        beginInlineRename({
          className: 'name-input',
          value: sess.name ?? '',
          mount: (input) => el.replaceWith(input),
          unmount: (input) => input.replaceWith(el),
          onCommit: (next) =>
            UpdateSession(id, next, '', -1).catch(reportFailure('rename')),
          onDone: () => p.sidebar.refocusActiveTerm(),
        });
      }}
      drag={drag}
      project={
        p.recent
          ? { name: p.projectName, color: p.projectColor || undefined }
          : undefined
      }
    />
  );
});

// ---------- project card ----------

interface ProjectItemProps {
  project: ProjectInfo;
  sessions: SessionInfo[];
  activePID: string;
  collapsed: boolean;
  props: SidebarProps;
  hints: Map<string, string>;
  minimizedSessions: ReadonlySet<string>;
  activeId: string | null;
  /** The ad-hoc grid's selection (spec 533). */
  gridSelection: readonly string[];
  /** Open ideas for this project — the header badge's count. */
  ideaCount: number;
  /** Every idea, for the per-row "started from an idea" glyph. */
  ideas: IdeaInfo[];
  /** Rendering inside the Recent list (spec 609). */
  recent?: boolean;
}

// The rows of one project card, with each run of worktree-sharing
// sessions wrapped in a panel. The runs are already adjacent —
// clusterSessions() placed them, and that IS the painted order
// (lib/worktree-groups.ts › THE ONE ORDER) — so this walks the list it
// is handed rather than re-deriving an order of its own.
//
// `rows` is the painted subset of `o.sessions` (see ProjectItem). Panels
// wrap painted rows, so they are grouped from `rows`; a row's shared count
// is a fact about the worktree, so it counts every session on it — a
// minimized one still holds the worktree a kill would refuse to touch.
//
// `omit` is the active session's id when the card is collapsed (#563): its
// row is returned as `peek`, for the card to show beneath its header, and
// left out of `nodes`. Groups are still built from every painted row, so
// omitting one member of a two-member group does not dissolve the group —
// that would remount it and lose its collapse state. A group never peeks
// while the card does (`activeIndex` is -1), so one row has one home.
function renderRows(
  o: ProjectItemProps,
  rows: SessionInfo[],
  omit: string | null,
): { nodes: ReactNode[]; peek: ReactNode } {
  const groups = worktreeGroups(rows);
  const allGroups = worktreeGroups(o.sessions);
  const sharedCount = (s: SessionInfo) =>
    allGroups.get(worktreeKey(s))?.length ?? 1;
  const item = (s: SessionInfo, titleOnly: boolean) => (
    <SessionItem
      key={s.id}
      session={s}
      index={o.hints.get(s.id) ?? null}
      selected={s.id === o.activeId}
      inSelection={o.gridSelection.includes(s.id)}
      minimized={o.minimizedSessions.has(s.id)}
      // A string, not the IdeaInfo: SessionItem is memoized on
      // primitives, and a fresh object here would re-render every
      // row on every unrelated idea event.
      ideaText={ideaForSession(o.ideas, s.id)?.text ?? ''}
      worktreeShared={sharedCount(s)}
      titleOnly={titleOnly}
      sidebar={o.props}
      recent={!!o.recent}
      projectName={o.recent ? (o.project.name ?? '') : ''}
      projectColor={o.recent ? (o.project.color ?? '') : ''}
    />
  );

  const out: ReactNode[] = [];
  for (let i = 0; i < rows.length; ) {
    const key = worktreeKey(rows[i]);
    const members = key ? groups.get(key) : undefined;
    if (!members || members.length < 2) {
      if (rows[i].id !== omit) out.push(item(rows[i], false));
      i++;
      continue;
    }
    const run: SessionInfo[] = [];
    while (i < rows.length && worktreeKey(rows[i]) === key) {
      run.push(rows[i]);
      i++;
    }
    const head = run[0];
    const branch = head.worktreeBranch ?? head.worktree_branch ?? '';
    // The name registry/create.go gives a worktree session: the branch
    // with slashes flattened. A member still carrying it is saying
    // nothing the panel header does not already say; a member whose name
    // differs was renamed on purpose and keeps it.
    const defaultName = branch ? branch.replaceAll('/', '-') : '';
    // The group's own name, set by the operator and persisted on the
    // project. Keyed by the session's worktree path — the same string
    // worktreeKey() grouped by, and the same one SetWorktreeLabel is
    // called with, so the key cannot drift between writer and reader.
    const labels = o.project.worktree_labels ?? o.project.worktreeLabels ?? {};
    const label = labels[key] ?? '';
    out.push(
      <WorktreeGroup
        key={`wt:${key}`}
        activeIndex={omit ? -1 : run.findIndex((s) => s.id === o.activeId)}
        branch={branch}
        count={run.length}
        color={head.color ?? ''}
        attention={attentionSummary(run)}
        label={label}
        onRenameTitle={(el) =>
          beginInlineRename({
            className: 'group-name-input',
            value: label || branch,
            mount: (input) => el.replaceWith(input),
            unmount: (input) => input.replaceWith(el),
            // Emptying the field is how a group is UN-named; there is
            // nowhere else to say it. Opt-in because for a session or a
            // project an empty name is a mistake, not an instruction.
            allowEmpty: true,
            // Refuse client-side rather than letting the daemon do it:
            // the editor tears down on commit and SetWorktreeLabel is
            // fire-and-forget, so a rejected name would be lost and the
            // user would see only the raw error code. `validate` keeps
            // the editor open holding exactly what they typed.
            validate: (next) => {
              if (!worktreeLabelTooLong(next)) return true;
              flashStatus(
                `group name is too long (max ${MAX_WORKTREE_LABEL} bytes)`,
                true,
              );
              return false;
            },
            // Names the GROUP. Deliberately no UpdateSession call: the
            // members keep their own names, and the ones still carrying
            // the branch-derived default keep having it hidden by
            // `titleOnly` exactly as before.
            onCommit: (next) => {
              // Clearing a group that has no name is a write, a persist
              // and an all-window broadcast that change nothing. The
              // editor seeds from the BRANCH when unnamed, so emptying it
              // reads as "changed" to inline-rename and lands here.
              if (next === '' && label === '') return;
              SetWorktreeLabel(o.project.id, key, next).catch(
                reportFailure('name worktree group'),
              );
            },
            onDone: () => o.props.refocusActiveTerm(),
          })
        }
      >
        {run
          .filter((s) => s.id !== omit)
          .map((s) => item(s, !!defaultName && (s.name ?? '') === defaultName))}
      </WorktreeGroup>,
    );
  }
  // Flat, outside any group: a peeked row is the card's, not the panel's.
  const omitted = omit ? rows.find((s) => s.id === omit) : undefined;
  return { nodes: out, peek: omitted ? item(omitted, false) : null };
}

function ProjectItem(o: ProjectItemProps) {
  const p = o.project;
  const nameRef = useRef<HTMLSpanElement>(null);
  const headerRef = useRef<HTMLDivElement>(null);
  // Same helper the minimized chip uses, so the collapsed card's
  // "k waiting on you" and the chip's alert count can never disagree.
  const attentionCount = attentionSummary(o.sessions).count;
  // The rows this card paints: the sessions ⌘↑/⌘↓ can land on (#407). A
  // minimized session lives in the tray, except the active one — its row
  // stays so the selection is never invisible. The count and attention
  // above keep reading every session, so a bell on a hidden one still
  // bubbles to the card. Minimized projects never reach here (Sidebar).
  const rows = o.sessions.filter(
    (s) => !o.minimizedSessions.has(s.id) || s.id === o.activeId,
  );
  const body = renderRows(o, rows, o.collapsed ? o.activeId : null);

  // dragstart bubbles, so a session-row drag fires here too after its own
  // handler runs; dragRowProps ignores it rather than preventDefault-ing
  // (which would cancel the session drag). Drags that originate on the
  // project chrome — action buttons, the rename inputs — are cancelled,
  // since the card itself is the closest draggable. The worktree group's
  // rename editor lives in this card too and is NOT inside a session row,
  // so without it a text drag inside it would start a project drag.
  const drag = dragRowProps({
    mime: 'text/x-hive-project',
    id: p.id,
    cancelFrom:
      '.hv-project-card__actions, .project-name-input, .group-name-input',
    onCommit: (pid, target, above) => {
      const targetPID = target.dataset.pid ?? '';
      if (!targetPID || pid === targetPID) return;
      reorderDroppedProject(pid, targetPID, above);
    },
    // Anchored on the header's bounds, not the whole card: with sessions
    // expanded the card is tall, the cursor is almost always above its
    // midpoint, and the placeholder would land far from the cursor.
    aboveOf: (clientY, card) => {
      const r = (headerRef.current ?? card).getBoundingClientRect();
      return clientY - r.top < r.height / 2;
    },
  });

  return (
    <ProjectCard
      project={p}
      collapsed={o.collapsed}
      active={p.id === o.activePID}
      attention={attentionCount > 0}
      sessionCount={o.sessions.length}
      attentionCount={attentionCount}
      ideaCount={o.ideaCount}
      headerRef={headerRef}
      nameRef={nameRef}
      onSelect={() => o.props.switchToProject(p.id)}
      onToggleCollapse={() => toggleCollapsed(p.id)}
      onNewSession={() => openLauncher(p.id)}
      onMinimize={() => o.props.minimizeProject(p.id)}
      onWorktrees={() => openWorktrees(p)}
      onIdeas={() => openIdeaInbox(p)}
      onEdit={() => openProjectEditor(p)}
      onDelete={() => o.props.confirmAndDeleteProject(p)}
      onHeaderDoubleClick={(e: MouseEvent<HTMLDivElement>) => {
        const el = nameRef.current;
        if (!el) return;
        if (e.target !== el && e.target !== headerRef.current) return;
        beginInlineRename({
          className: 'project-name-input',
          value: p.name ?? '',
          mount: (input) => el.replaceWith(input),
          unmount: (input) => input.replaceWith(el),
          onCommit: (next) =>
            UpdateProject(p.id, next, '', '', -1).catch(
              reportFailure('rename project'),
            ),
          onDone: () => o.props.refocusActiveTerm(),
        });
      }}
      drag={drag}
      peek={body.peek}
    >
      {body.nodes}
    </ProjectCard>
  );
}

// ---------- the Recent list (spec 609) ----------

interface RecentListProps {
  projects: ProjectInfo[];
  sessions: SessionInfo[];
  props: SidebarProps;
  hints: Map<string, string>;
  minimizedSessions: ReadonlySet<string>;
  minimizedProjects: ReadonlySet<string>;
  activeId: string | null;
  gridSelection: readonly string[];
  ideas: IdeaInfo[];
}

// useLocalDay is "now" for the day headings, re-rendering at each local
// midnight: with no other state change across it, Today's rows would
// otherwise stay under Today. Next midnight from the local calendar, not
// now + 24h, so a daylight-saving day is the length it really is.
function useLocalDay(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const next = new Date(now);
    next.setHours(24, 0, 0, 0);
    const t = setTimeout(() => setNow(Date.now()), next.getTime() - now + 50);
    return () => clearTimeout(t);
  }, [now]);
  return Math.max(now, Date.now());
}

// Every project's sessions in one list, newest interaction first, under
// local calendar-day headings. A shared-worktree group is one unit: it is
// placed and bucketed by its newest member and keeps its panel. No drag,
// no project cards: minimize and manual order belong to Project sort.
function RecentList(o: RecentListProps) {
  const now = useLocalDay();
  const byId = new Map(o.projects.map((p) => [p.id, p]));
  const shown = (s: SessionInfo) =>
    !o.minimizedProjects.has(readProjectId(s)) &&
    (!o.minimizedSessions.has(s.id) || s.id === o.activeId);
  // A unit keeps the time it was ranked by even when some members are
  // hidden: recomputing it from the visible rows would file the unit
  // under a different heading than numberedSessions() counts it in.
  const units = recentUnits(o.sessions)
    .map((u) => ({
      pid: readProjectId(u.members[0]),
      key: u.members[0].id,
      rows: u.members.filter(shown),
      time: u.time,
    }))
    .filter((u) => u.rows.length > 0);
  const sections = new Map<DayBucket, typeof units>();
  for (const u of units) {
    const b = dayBucket(u.time, now);
    const list = sections.get(b);
    if (list) list.push(u);
    else sections.set(b, [u]);
  }
  const itemPropsFor = (pid: string): ProjectItemProps => {
    const project = byId.get(pid) ?? ({ id: pid, name: '' } as ProjectInfo);
    return {
      project,
      sessions: o.sessions.filter((s) => readProjectId(s) === pid),
      activePID: '',
      collapsed: false,
      props: o.props,
      hints: o.hints,
      minimizedSessions: o.minimizedSessions,
      activeId: o.activeId,
      gridSelection: o.gridSelection,
      ideaCount: 0,
      ideas: o.ideas,
      recent: true,
    };
  };
  const out: ReactNode[] = [];
  for (const bucket of ['today', 'yesterday', 'week', 'older'] as const) {
    const list = sections.get(bucket);
    if (!list) continue;
    const nodes: ReactNode[] = [];
    for (const u of list) {
      // Keyed per unit: renderRows keys a worktree group by its path,
      // which two projects' units could share in one list.
      nodes.push(
        <Fragment key={u.key}>
          {renderRows(itemPropsFor(u.pid), u.rows, null).nodes}
        </Fragment>,
      );
    }
    out.push(
      <section
        key={bucket}
        className="recent-list__section"
        data-bucket={bucket}
      >
        <h3 className="recent-list__heading">{DAY_BUCKET_LABELS[bucket]}</h3>
        <ul className="hv-project-card__rows recent-list__rows">{nodes}</ul>
      </section>,
    );
  }
  return <div className="recent-list">{out}</div>;
}

// ---------- the sidebar ----------

// Keeps the active session's row in view (#563). One reveal per change of
// active session — never on an unrelated render, or a status update would
// yank the list back after the user scrolled away. The reveal waits for
// the row: a spawned session can become active a render before its row
// paints, and a minimized project's rows paint only once it is restored.
// Until then the id stays pending; the next active change replaces it.
function useRevealActiveRow(activeId: string | null) {
  const pending = useRef<string | null>(null);
  const settle = useRef<ReturnType<typeof setTimeout>>(undefined);
  // Declared before the consumer below, so on the render that changes
  // activeId both run, in this order, in the same commit. Its cleanup
  // drops a settle re-reveal still due for the previous active session.
  useLayoutEffect(() => {
    pending.current = activeId;
    return () => clearTimeout(settle.current);
  }, [activeId]);
  // No deps: the row may first appear on any later render.
  useLayoutEffect(() => {
    const want = pending.current;
    if (!want) return;
    const scroller = document.getElementById('projects');
    const row = Array.from(
      scroller?.querySelectorAll<HTMLElement>('.hv-session-row') ?? [],
    ).find((el) => el.dataset.sid === want);
    if (!scroller || !row) return;
    pending.current = null;
    revealRow(row, scroller);
    // A card or group mid collapse/expand is still moving rows and capping
    // the scroll height, so the reveal above can clamp short. Finish it
    // once the transition settles (the margin covers a transition that
    // starts at this same style flush).
    if (scroller.querySelector('[data-animating]')) {
      settle.current = setTimeout(() => {
        if (row.isConnected) revealRow(row, scroller);
      }, COLLAPSE_MS + 50);
    }
  });
}

export function Sidebar(props: SidebarProps) {
  const projects = useAppStore((s) => s.projects);
  const sessions = useAppStore((s) => s.sessions);
  const activeId = useAppStore((s) => s.activeId);
  const gridSelection = useAppStore((s) => s.gridSelection);
  const collapsed = useAppStore((s) => s.collapsed);
  const minimizedProjects = useAppStore((s) => s.minimizedProjects);
  const minimized = useAppStore((s) => s.minimized);
  // The raw slice; each card filters its own out of it (openIdeasOf's
  // note explains why the filtering is not in the selector).
  const ideas = useAppStore((s) => s.ideas);
  const sidebarSort = useAppStore((s) => s.sidebarSort);
  // activeProjectId() reads currentProjectId / view / gridProjectId /
  // activeId off the store rather than taking them as arguments,
  // so it is subscribed as a derived string: the selector re-runs on
  // every store change, but only a different id re-renders the sidebar.
  const activePID = useAppStore(() => activeProjectId());
  useRevealActiveRow(activeId);

  const keymap = useAppStore((s) => s.keymap);
  const hints = keyHints(keymap);
  const visible = projects.filter((p) => !minimizedProjects.has(p.id));
  // Chips render in project order — the same order the rows would have if
  // nothing were minimized — so restoring one is visibly a no-op on
  // ordering.
  const minimizedList = projects.filter((p) => minimizedProjects.has(p.id));

  const tray = props.trayEl;
  // useLayoutEffect, not useEffect: the class lives on the portal
  // CONTAINER, outside React's tree, and the tray carries a border-top and
  // padding. A passive effect applies it after paint, so restoring the last
  // minimized project flashes one frame of an empty bordered stripe. The
  // imperative renderMinimizedProjects() toggled it in the same block that
  // emptied the tray; this is the same synchrony.
  useLayoutEffect(() => {
    tray?.classList.toggle('hidden', minimizedList.length === 0);
  }, [tray, minimizedList.length]);

  return (
    <>
      {sidebarSort === 'recent' ? (
        <RecentList
          projects={projects}
          sessions={sessions}
          props={props}
          hints={hints}
          minimizedSessions={minimized}
          minimizedProjects={minimizedProjects}
          activeId={activeId}
          gridSelection={gridSelection}
          ideas={ideas}
        />
      ) : null}
      {sidebarSort === 'recent'
        ? null
        : visible.map((p) => (
            <ProjectItem
              key={p.id}
              project={p}
              sessions={clusterSessions(
                sessions.filter((s) => readProjectId(s) === p.id),
              )}
              activePID={activePID}
              collapsed={collapsed.has(p.id)}
              props={props}
              hints={hints}
              minimizedSessions={minimized}
              activeId={activeId}
              gridSelection={gridSelection}
              ideaCount={openIdeasOf(ideas, p.id).length}
              ideas={ideas}
            />
          ))}
      {tray
        ? createPortal(
            minimizedList.map((p) => {
              const own = sessions.filter((s) => readProjectId(s) === p.id);
              // The chip is the only surface left carrying attention for a
              // project whose rows are gone (patterns.md › Attention
              // bubbling), and now the only one carrying its size too.
              const sum = attentionSummary(own);
              const restore = restoreChipLabel(
                p.name ?? '',
                own.length,
                sum.count,
              );
              return (
                <Chip
                  key={p.id}
                  pid={p.id}
                  label={p.name ?? ''}
                  color={p.color}
                  active={p.id === activePID}
                  title={p.cwd ? `${p.name} — ${p.cwd}` : (p.name ?? '')}
                  ariaLabel={restore}
                  count={own.length}
                  attention={
                    sum.state
                      ? { count: sum.count, state: sum.state }
                      : undefined
                  }
                  // Clicking the chip body restores the project — the same
                  // thing the restore control does. A minimized row is a
                  // thing you put away; the only reason to click it is to
                  // get it back.
                  onClick={() => props.restoreProject(p.id)}
                  onRestore={() => props.restoreProject(p.id)}
                  restoreLabel={restore}
                />
              );
            }),
            tray,
          )
        : null}
    </>
  );
}

// ---------- the sidebar header's icon controls ----------

// index.html owns the <header> and the #new-project-btn element itself —
// initProjectEditor() wires its click, the launcher uses it as a focus
// fallback and the dom tests reach it by id — so React fills in the icon
// and appends the sibling rather than owning the markup.
//
// "Check for updates" sits next to "New project" because until it existed
// the only manual trigger was the macOS app menu's "Check for Updates…"
// item, invisible on every other platform and undiscoverable on that one.
//
// Null-guarded on purpose, exactly as the imperative
// wireCheckUpdatesButton() was: dom tests mount scaffolds with no sidebar
// header at all (update-banner, restart-hive), and a missing header must
// render nothing rather than throw.
export function SidebarHeaderControls(): ReactNode {
  // Derived from the store, not component state: the modal also opens from
  // the command palette, and a `useState` the palette cannot reach would
  // record the read while leaving the dot on screen until a reload.
  const whatsNewSeen = useAppStore((s) => s.whatsNewSeen);
  const unread = hasUnread(latestVersion(), whatsNewSeen);
  // Where a background update check reports: a dot on the button rather
  // than a banner nobody asked for. Clicking still runs the check, and the
  // banner that shows the version and its Update action.
  const updatePending = useAppStore((s) => s.updatePending);
  // Every session, minimized ones included — the same count a project
  // card shows. A number selector, so the header re-renders only when it
  // changes.
  const total = useAppStore((s) => s.sessions.length);
  const recent = useAppStore((s) => s.sidebarSort === 'recent');
  const sortKey = useShortcutLabel('toggle-sidebar-sort');
  const newProjectBtn = document.getElementById('new-project-btn');
  const header = newProjectBtn?.parentElement;
  if (!newProjectBtn || !header) return null;
  const brand = header.querySelector('.brand');
  return (
    <>
      {/* Inside .brand, after the "Hive" text: a header sibling would be
          pushed into the button cluster by .brand's `margin-right: auto`.
          The text space keeps the accessible name "Hive 3", not "Hive3". */}
      {brand &&
        total > 0 &&
        createPortal(
          <>
            {' '}
            <span
              className="brand-count"
              title={`${total} session${total === 1 ? '' : 's'}`}
            >
              {total}
            </span>
          </>,
          brand,
        )}
      {createPortal(<Icon name="plus" />, newProjectBtn)}
      {/* Spec 609: the sort toggle. Pressed while the sidebar is in Recent
          sort; the label carries the key, per the discoverability rule. */}
      {createPortal(
        <IconButton
          id="sidebar-sort-btn"
          icon="clock"
          label={`Sort sidebar by recent use${sortKey ? ` (${sortKey})` : ''}`}
          size={22}
          pressed={recent}
          // Through the command registry: app/sidebar-sort.ts reaches
          // grid-layout.ts, which builds a ResizeObserver at import time.
          onClick={() => runCommand('toggle-sidebar-sort')}
        />,
        header,
      )}
      {createPortal(
        <IconButton
          id="check-updates-btn"
          icon="download"
          // Same pattern as the gift below: the dot is CSS, so the
          // accessible name carries it in words.
          label={
            updatePending
              ? 'Update available — click to install'
              : 'Check for updates'
          }
          size={22}
          className={updatePending ? 'hv-unread' : undefined}
          onClick={() => void updateOrCheck()}
        />,
        header,
      )}
      {/* Third: What's new. Portal order is DOM order here, so the order of
          these portals is the order the buttons appear in. */}
      {createPortal(
        <IconButton
          id="whats-new-btn"
          icon="gift"
          // The dot is a CSS ::after, so it says nothing to a screen reader.
          // The accessible name carries the same bit in words.
          label={unread ? "What's new — unread" : "What's new"}
          size={22}
          className={unread ? 'hv-unread' : undefined}
          onClick={openWhatsNew}
        />,
        header,
      )}
      {/* Fourth and rightmost: Help. Last in the fragment, so last in the
          header. It is the least-reached-for of the four, and the gift keeps
          the outer edge's attention for its unread dot. */}
      {createPortal(
        <IconButton
          id="help-btn"
          icon="help"
          label="Help"
          size={22}
          onClick={openHelp}
        />,
        header,
      )}
    </>
  );
}
