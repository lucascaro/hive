// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Session row — docs/design-docs/ui/components.md › sessionRow.
//
// 40px, two lines: name over window title. Grid is
// [state 14px] [text 1fr] [meta auto]; the meta column (key hint,
// worktree, agent code) is swapped for the action buttons on hover or
// keyboard focus — see patterns.md › Hover-revealed actions.
//
// React port of src/ui/session-row.ts. The build path and the
// updateSessionRow() patch path collapse into this one render — the two
// could not disagree because there is only one of them now.
//
// Drag-reorder, inline rename and double-click stay with the caller
// (components/Sidebar.tsx), which owns that behaviour, and reach the row
// through the drag/dblclick props and `nameRef`.
import { useEffect, useRef, type CSSProperties, type Ref } from 'react';
import type { DragRowProps } from '../lib/drag-row.js';
import { Icon, StateIcon } from './Icon.js';
import { IconButton } from './IconButton.js';
import { Kbd } from './Kbd.js';
import { isClosing, phaseOf } from '../lib/phase-steps.js';
import {
  isInferredSource,
  type SessionState,
  stateTooltip,
} from '../lib/session-state.js';
import { displayTitle } from '../lib/term-title.js';
import { isMac } from '../lib/platform.js';
import { isSelectToggle } from '../lib/grid-select.js';
import { useAppStore } from '../store/store.js';
import type { SessionInfo } from '../app/state.js';
import { PluginBadges } from './PluginSurfaces.js';

// planOf reads the compact summary the daemon puts on SessionInfo. The
// row renders from these fields alone and never reads the activity
// ring — that is the whole reason the summary rides the snapshot.
//
// Staleness is approximated by state_source rather than measured:
// when the hook tier goes quiet past HookStaleAfter while the session
// is working, the machine hands it back to the heuristic tier, and
// that shows up here — the same moment ActivityMsg.stale_at would say
// so, which is why the row does not read the activity store. It does
// NOT catch a hook that died while the session was at rest (Output
// bails on the waits, Tick only demotes working), and nothing can: no
// reporter heartbeats, so a healthy tier at rest is just as silent.
function planOf(s: SessionInfo): {
  done: number;
  total: number;
  pct: number;
  stale: boolean;
} | null {
  const total = s.plan_total ?? 0;
  if (total <= 0) return null;
  const done = Math.min(Math.max(s.plan_done ?? 0, 0), total);
  return {
    done,
    total,
    pct: Math.round((done / total) * 100),
    stale: isInferredSource(s.state_source),
  };
}

// The running-subagent count, as the plan indicator's corner badge
// (spec 416 Phase 2, placement A). A two-character badge is the most
// the corner holds, so the count reads 9+ past nine; the exact number
// stays in the label.
function subagentsOf(s: SessionInfo): {
  count: number;
  badge: string;
  label: string;
  short: string;
} | null {
  const count = s.subagents_running ?? 0;
  if (count <= 0) return null;
  const noun = count === 1 ? 'subagent' : 'subagents';
  return {
    count,
    badge: count > 9 ? '9+' : String(count),
    label: `${count} ${noun} running`,
    short: `${count} ${noun}`,
  };
}

export interface SessionRowProps {
  session: SessionInfo;
  state: SessionState;
  selected: boolean;
  /** In the ⌘-click selection (spec 533); marked beside the active row. */
  inSelection: boolean;
  minimized: boolean;
  /** The key hint shown as `[…]`: the switch digit, or null. */
  index: number | string | null;
  /** `toggle` is true for a ⌘ (macOS) or Ctrl (elsewhere) click. */
  onSelect: (toggle: boolean) => void;
  onMinimize: () => void;
  onRestore: () => void;
  onRestart: () => void;
  onKill: () => void;
  /** Arm or disarm the one-shot "notify me when idle" bell (spec 338). */
  onToggleBell: () => void;
  onWorktrees: () => void;
  onColor: (hex: string) => void;
  onDoubleClick: () => void;
  nameRef: Ref<HTMLSpanElement>;
  // Drag-to-reorder handlers from lib/drag-row.ts, spread onto the row.
  // Absent in Recent sort (spec 609), where there is no manual order.
  drag?: DragRowProps;
  /** The owning project, shown on the row's second line in Recent sort
      (spec 609), where rows from every project share one list. */
  project?: { name: string; color?: string };
  /** The idea this session was started from, when it came from one. */
  ideaText: string;
  /** Render the window title as the row's PRIMARY line and drop the
      name. Set for a session inside a worktree group whose name is the
      branch-derived default the panel header already states — a name the
      user chose is never hidden. */
  titleOnly: boolean;
  /** How many sessions share this row's worktree; 1 (or 0) when it is not
      shared. The row is linked to its group by colour — sessions inherit the
      colour of the worktree they adopt — and colour alone is not a signal
      everyone can read, so the count is the second channel. */
  worktreeShared: number;
}

// Line 2 when the program has published no window title. One channel per
// fact (README principle 2): the row says what the session is doing, and
// when it is doing nothing it says why. Never both title and state words.
function subtitleFor(s: SessionInfo, state: SessionState): string {
  const t = displayTitle(s.title, s.name);
  if (t) return t;
  // A teardown is not a startup. sessionState() folds both into
  // 'starting' (neither is `ready`), which is the right call for the
  // status ICON — but the words have to tell them apart, or a session
  // being killed says "Starting…" for the seconds a worktree removal
  // takes. Display-layer only: session-state.ts's resolution is Phase 2
  // semantics with its own tests.
  if (isClosing(phaseOf(s))) return 'Closing…';
  if (state === 'starting') return 'Starting…';
  if (state === 'exited') return 'Exited';
  if (state === 'failed') return 'Stopped on an error';
  if (state === 'error') {
    const err = (s.last_error ?? s.lastError ?? '').trim();
    return err ? `Exited — ${err}` : 'Exited';
  }
  return '';
}

// Agent short code: two letters, mono, in the meta column. `cl`, `co`,
// `ge`, `sh` fall out of "first two letters" for the built-ins, so there
// is no table to keep in sync with settings' user-defined agents.
export function agentCode(agent?: string): string {
  return (agent ?? '').trim().slice(0, 2).toLowerCase();
}

export function SessionRow(p: SessionRowProps) {
  const s = p.session;
  const name = s.name ?? 'session';
  const sub = subtitleFor(s, p.state);
  const plan = planOf(s);
  const subs = subagentsOf(s);
  // Same not-live rule as planOf, for a badge with no plan under it.
  const stale = plan ? plan.stale : isInferredSource(s.state_source);
  const code = agentCode(s.agent);
  // The agent's own colour, from the catalog ListAgents() returned at
  // boot. Undefined before that reply lands and for a custom agent that
  // declares none — both render the plain code, never an invented hue.
  const agentColor = useAppStore((st) => st.agentColors.get(s.agent ?? ''));
  const wtBranch = s.worktreeBranch ?? s.worktree_branch;
  const shared = p.worktreeShared;
  // A detached worktree has no branch (internal/worktree: inventory), and the
  // glyph is where the count and the words live. Without this the cue on such
  // a row would be the colour bar alone — which is the one thing
  // patterns.md > Selection vs attention says it must never be.
  const wtLabel = wtBranch || 'detached HEAD';
  // A note can be 4 KiB. A tooltip is a glance and a screen reader
  // announces the label in full, so both take the first line's worth
  // and stop.
  const ideaLabel = p.ideaText
    ? `Started from an idea: ${
        p.ideaText.length > 80 ? `${p.ideaText.slice(0, 80)}…` : p.ideaText
      }`
    : '';
  // Responses the agent pinned (spec 566), listed in the inspector.
  const pins = s.pin_count ?? 0;
  const pinsLabel = `${pins} pinned ${pins === 1 ? 'response' : 'responses'}`;
  const hint = p.index === null ? null : `[${p.index}]`;
  // Restart is only offered where it means something (exited/error, both
  // dead): a running session's restart is the tile's job, not a one-click
  // sidebar action — and a `failed` session is still running.
  // patterns.md › Exited sessions — rotate first, x second.
  const wantsRestart = p.state === 'exited' || p.state === 'error';

  // The colour picker keeps its native input (components.md › Form
  // fields) and stays UNCONTROLLED: a controlled `value` would snap the
  // swatch back on every unrelated re-render while the user is still
  // dragging inside the native picker. Written only when the session's
  // colour actually changes, which is what the imperative row did.
  const colorRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (colorRef.current) colorRef.current.value = s.color || '#888888';
  }, [s.color]);

  const style = s.color
    ? ({ '--session-color': s.color } as CSSProperties)
    : undefined;

  return (
    // Click-to-select on the row is a convenience, not the keyboard
    // path: ⌘1–⌘9 and ⌘↑/⌘↓ select sessions (app/key-scopes.ts) and every
    // control in the row is a real <button>. Carried over verbatim from
    // src/ui/session-row.ts.
    // biome-ignore lint/a11y/useKeyWithClickEvents: see above
    <li
      className="hv-session-row"
      data-sid={s.id}
      data-pid={s.projectId ?? s.project_id ?? ''}
      data-state={p.state}
      data-selected={p.selected ? '' : undefined}
      data-in-selection={p.inSelection ? '' : undefined}
      data-minimized={p.minimized ? '' : undefined}
      data-wt-shared={shared > 1 ? '' : undefined}
      data-drag-row={p.drag ? '' : undefined}
      {...p.drag}
      style={style}
      onClick={(e) => {
        // The colour bar opens the native picker; it must not also
        // switch sessions.
        if (
          e.target instanceof Element &&
          e.target.closest('.hv-session-row__colour')
        ) {
          return;
        }
        const toggle = isSelectToggle(e, isMac);
        // A ⌘-click edits the selection; it must not also start a text
        // selection or a focus change on the row.
        if (toggle) e.preventDefault();
        p.onSelect(toggle);
      }}
      onDoubleClick={p.onDoubleClick}
    >
      <StateIcon
        state={p.state}
        className="hv-session-row__state"
        detail={stateTooltip(s, p.state)}
      />
      {plan || subs ? (
        /* The plan indicator takes the cell UNDER the state icon
           (grid-column 1 / grid-row 2), which was empty: the window
           title starts at column 2. Because the cell is unused it
           cannot push the row taller, which is what a mark placed
           behind the agent code would have risked.

           At compact density there is no row 2 — the title moves up
           into row 1 — so the CSS moves this into row 1 beside the
           icon and widens column 1 to fit both. */
        <span
          className={`hv-session-row__plan${
            stale ? ' hv-session-row__plan--stale' : ''
          }`}
          role="img"
          aria-label={[
            plan &&
              `Plan: ${plan.done} of ${plan.total} steps done${
                stale ? ', not currently reporting' : ''
              }${s.current_tool ? `, running ${s.current_tool}` : ''}`,
            subs?.label,
          ]
            .filter(Boolean)
            .join(', ')}
          title={[
            plan && `${plan.done}/${plan.total} steps`,
            plan && s.current_tool,
            subs?.short,
          ]
            .filter(Boolean)
            .join(' · ')}
          style={
            plan ? ({ '--hv-plan-pct': plan.pct } as CSSProperties) : undefined
          }
        >
          {subs ? (
            <span className="hv-session-row__subagents" aria-hidden="true">
              {subs.badge}
            </span>
          ) : null}
        </span>
      ) : null}
      {/* Name and title are direct grid children, not a stacked column:
          line 2 spans from the name's column to the row's right edge
          (session-row.css), which a wrapper confined to column 2 could
          never do. The wrapper was the reason the window title truncated
          ~70px early. */}
      <span
        className="hv-session-row__name"
        ref={p.nameRef}
        title={p.titleOnly && sub ? sub : undefined}
      >
        {/* subtitleFor() is empty for a running session that has published
            no window title, and displayTitle() suppresses one that just
            echoes the name — so titleOnly falls back to the name rather
            than rendering a row with no line at all. */}
        {p.titleOnly && sub ? sub : name}
      </span>
      {p.titleOnly && !p.project ? null : (
        <span
          className="hv-session-row__sub"
          title={sub}
          data-project-only={p.titleOnly ? '' : undefined}
        >
          {p.project ? (
            <span
              className="hv-session-row__project"
              style={
                p.project.color
                  ? ({ '--project-color': p.project.color } as CSSProperties)
                  : undefined
              }
            >
              {p.project.name}
            </span>
          ) : null}
          {p.titleOnly ? null : sub}
        </span>
      )}
      {/* The worktree control is NOT in `meta`: meta is the half of the
          hover swap that disappears the moment the pointer enters the row
          (or focus lands in it), so a button living there could never be
          clicked, and tabbing to it would display:none the focused
          element out from under the browser. It is both an indicator and
          a control, so it gets its own always-on slot outside the swap. */}
      {/* Where the session came from. An indicator, not a control —
          the inbox is reached from the project card's badge, and a
          second route to it from every row would put the same action
          in two places. Beside the worktree slot rather than in `meta`
          for the same reason that one is: `meta` is display:none the
          moment the pointer enters the row. */}
      <PluginBadges session={s} />
      {/* Passive marks — where it came from, and what the agent pinned
          (spec 566). One cell, so either alone adds one gap, not two. */}
      {p.ideaText || pins > 0 ? (
        <span className="hv-session-row__marks">
          {p.ideaText ? (
            <span
              className="hv-session-row__idea"
              role="img"
              title={ideaLabel}
              aria-label={ideaLabel}
            >
              <Icon name="idea" size={12} />
            </span>
          ) : null}
          {pins > 0 ? (
            <span
              className="hv-session-row__pins"
              role="img"
              title={pinsLabel}
              aria-label={pinsLabel}
            >
              <Icon name="pin" size={12} />
              <span className="hv-session-row__pins-count">{pins}</span>
            </span>
          ) : null}
        </span>
      ) : null}
      {wtBranch || shared > 1 ? (
        <span className="hv-session-row__worktree-slot">
          <IconButton
            icon="branch"
            label={
              shared > 1
                ? `Worktree: ${wtLabel} — shared with ${shared - 1} other ${
                    shared === 2 ? 'session' : 'sessions'
                  } — manage worktrees`
                : `Worktree: ${wtLabel} — manage worktrees`
            }
            className="hv-session-row__worktree"
            onClick={(e) => {
              e.stopPropagation();
              p.onWorktrees();
            }}
          />
          {shared > 1 ? (
            <span className="hv-session-row__worktree-count" aria-hidden="true">
              {shared}
            </span>
          ) : null}
        </span>
      ) : null}
      <span className="hv-session-row__meta">
        {s.orchestrator ? (
          <span
            className="hv-session-row__orchestrator"
            role="img"
            title="May direct other sessions"
            aria-label="May direct other sessions"
          >
            <Icon name="orchestrator" size={12} />
          </span>
        ) : null}
        {s.notify_when_idle ? (
          <span
            className="hv-session-row__bell"
            role="img"
            title="Will notify when this session stops working"
            aria-label="Will notify when this session stops working"
          >
            <Icon name="bell" size={12} />
          </span>
        ) : null}
        {hint ? <Kbd>{hint}</Kbd> : null}
        {code ? (
          <span
            className={`hv-session-row__agent${
              agentColor ? '' : ' hv-session-row__agent--plain'
            }`}
            style={
              agentColor
                ? ({ '--agent-color': agentColor } as CSSProperties)
                : undefined
            }
          >
            {code}
          </span>
        ) : null}
      </span>
      <span className="hv-session-row__actions">
        {s.alive === false ? null : (
          <IconButton
            icon="bell"
            label={
              s.notify_when_idle
                ? `Stop notifying when ${name} is idle`
                : `Notify me when ${name} is idle`
            }
            action="notify-when-idle"
            onClick={(e) => {
              e.stopPropagation();
              p.onToggleBell();
            }}
          />
        )}
        <IconButton
          icon={p.minimized ? 'plus' : 'minus'}
          label={`${p.minimized ? 'Restore' : 'Minimize'} ${name}`}
          action="minimize"
          onClick={(e) => {
            e.stopPropagation();
            if (p.minimized) p.onRestore();
            else p.onMinimize();
          }}
        />
        {wantsRestart ? (
          <IconButton
            icon="rotate"
            label={`Restart ${name}`}
            action="restart"
            onClick={(e) => {
              e.stopPropagation();
              p.onRestart();
            }}
          />
        ) : null}
        <IconButton
          icon="x"
          label={`Kill ${name}`}
          action="kill"
          onClick={(e) => {
            e.stopPropagation();
            p.onKill();
          }}
        />
      </span>
      {/* The session colour, and its control, are the same thing: a 3px
          bar on the row's right edge that widens to 12px on hover or
          keyboard focus and opens the native picker. The row reserves
          that 12px permanently (session-row.css), so widening costs no
          reflow and never moves the hover-revealed actions. */}
      <span className="hv-session-row__colour">
        <input
          type="color"
          ref={colorRef}
          defaultValue={s.color || '#888888'}
          aria-label={`Colour for ${name}`}
          onChange={(e) => p.onColor(e.target.value)}
        />
      </span>
    </li>
  );
}
