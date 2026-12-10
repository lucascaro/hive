// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// ---------- agent launcher ----------
//
// React port of src/app/modals/launcher.ts. The component mounts on
// #launcher, which keeps its id, its `role="menu"` and its `.hidden`
// class — the class is the open/closed signal every keyboard gate and
// e2e assertion reads, so it is applied from a layout effect the same
// way the chrome components apply theirs.
//
// The launcher's own listeners (keydown, mousedown, focusout, and the
// document-level outside click) stay on the root element rather than on
// a React wrapper: #launcher's children are styled as direct children,
// so an extra <div> would change the layout, and keyboard.ts bails out
// for the whole window while #launcher is visible — these listeners are
// the only thing handling keys while it is up.
//
// Per-open state (query, selection, the fetched agent list) is the body
// component's own state and is reset by remounting it on every open:
// `key={req.seq}`. That is what guarantees a reopen — ⌘T over an already
// open launcher — starts with an empty query, which the imperative
// version got by wiping #launcher.

import {
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  CreateSession,
  DuplicateSession,
  IsGitRepo,
  ListAgents,
} from '../../bridge.js';
import { flashStatus, reportFailure } from '../../app/dom.js';
import {
  confirmUntrustedStart,
  maybeShowTrustNotice,
  nextCreateReqId,
  noteUnconfirmedCreate,
} from '../../app/folder-trust.js';
import {
  needsUntrustedConfirm,
  runsFolderConfig,
} from '../../lib/folder-trust.js';
import { activeProjectId } from '../../app/selectors.js';

import { focusableWithin } from '../../lib/focus-trap.js';
import { ORCHESTRATOR_GRANT_HINT } from '../../lib/orchestrator.js';
import { cmdOrCtrl } from '../../lib/platform.js';
import { type PopupSide, placePopup } from '../../lib/popup-place.js';
import {
  bumpAgentUsage,
  closeLauncher,
  loadAgentUsage,
  openLauncher,
} from '../../app/modals/launcher.js';
import { loadAgentPrefs, orderAgents } from '../../lib/agent-order.js';
import {
  appStore,
  useAppStore,
  type LauncherRequest,
} from '../../store/store.js';

// Live read of the store, for the submit handlers' non-reactive lookups.
const appData = () => appStore.getState();
import { Kbd } from '../Kbd.js';
// Type-only, so the generated module is erased before Vite resolves it.
import type { main } from '../../../wailsjs/go/models';

export interface LauncherProps {
  root: HTMLElement | null;
  /** Drops the active tile's visual focus — the modal owns the keyboard. */
  setFocusedTile: (id: string | null) => void;
}

export function Launcher({ root, setFocusedTile }: LauncherProps): ReactNode {
  const entry = useAppStore((s) => s.modals.find((m) => m.id === 'launcher'));
  const open = !!entry;

  // #launcher sits outside React's tree, so its open/closed class is
  // applied here — as a layout effect, so the popup is visible in the
  // same frame its contents first paint.
  useLayoutEffect(() => {
    root?.classList.toggle('hidden', !open);
  }, [root, open]);

  // Attached once and live even while the launcher is closed, exactly as
  // initLauncher() attached it: a click that OPENS the launcher must not
  // also close it, and this listener runs after the opener's own handler
  // on the same event.
  const openRef = useRef(open);
  openRef.current = open;
  useEffect(() => {
    function onDocClick(e: MouseEvent) {
      if (!openRef.current || !root) return;
      const target = e.target as Element | null;
      // The sidebar's project actions are exempt because their buttons
      // open the launcher; any other opener opts in with
      // data-opens-launcher (the worktree browser's "Open session" does).
      const inAction =
        target?.closest('.hv-project-card__actions') ??
        target?.closest('[data-opens-launcher]');
      if (!root.contains(target) && !inAction) closeLauncher();
    }
    document.addEventListener('click', onDocClick);
    return () => document.removeEventListener('click', onDocClick);
  }, [root]);

  if (!entry || !root) return null;
  return (
    <LauncherBody
      key={entry.seq}
      req={entry.req}
      root={root}
      setFocusedTile={setFocusedTile}
    />
  );
}

function LauncherBody({
  req,
  root,
  setFocusedTile,
}: {
  req: LauncherRequest;
  root: HTMLElement;
  setFocusedTile: (id: string | null) => void;
}): ReactNode {
  const [query, setQuery] = useState('');
  const [selected, setSelected] = useState(0);
  // The usage-ordered list ListAgents returned, kept so filtering
  // re-renders from memory instead of refetching.
  const [agents, setAgents] = useState<main.AgentInfo[]>([]);
  // The catalog is not empty but Settings hides every agent in it — worth
  // its own message, since "No agents found" would read as broken.
  const [allHidden, setAllHidden] = useState(false);
  // True until the request settles. Without it an empty list is
  // indistinguishable from "the query excluded everything", and the
  // first character typed during the round trip would replace the
  // loading row with "No agents match".
  const [loading, setLoading] = useState(true);
  const [useWorktree, setUseWorktree] = useState(req.useWorktree);
  // Per-open and never remembered (spec 389): every grant is a fresh,
  // deliberate choice.
  const [orchestrator, setOrchestrator] = useState(false);
  const [branch, setBranch] = useState('');
  // The opening prompt, seeded from the idea and editable. Per-open
  // state like every other field here, so reopening the launcher over
  // an edited one starts from the note again.
  const [prompt, setPrompt] = useState(req.initialPrompt);
  // Terminal or ACP (spec 496). Terminal is the default and stays the
  // default on every opening: nothing changes for a user who never
  // picks ACP.
  const [kind, setKind] = useState<'pty' | 'acp'>('pty');
  // Null until the IsGitRepo probe answers; false disables the worktree
  // row. The row renders enabled meanwhile — the probe almost always
  // beats the user to the checkbox.
  const [isGit, setIsGit] = useState<boolean | null>(null);

  // Where the pointer last actually was. `mouseenter` fires when the
  // element moves under a STATIONARY cursor too, and the rows do move:
  // the capability warning appears and disappears with the selection,
  // which changes the popup's height. Selection → warning → reflow →
  // a different row lands under the cursor → mouseenter → selection is
  // a loop that does not settle. Honouring only real pointer movement
  // breaks it at the source; the reserved space below merely stops the
  // jitter being visible.
  const pointerAt = useRef<{ x: number; y: number } | null>(null);
  const pointerMoved = (e: { clientX: number; clientY: number }) => {
    const last = pointerAt.current;
    const moved = !last || last.x !== e.clientX || last.y !== e.clientY;
    pointerAt.current = { x: e.clientX, y: e.clientY };
    return moved;
  };

  const searchRef = useRef<HTMLInputElement | null>(null);
  const branchRef = useRef<HTMLInputElement | null>(null);
  const promptRef = useRef<HTMLTextAreaElement | null>(null);
  const selectedRef = useRef<HTMLDivElement | null>(null);

  // In duplicate mode the cwd is fixed to the source session, so the
  // worktree toggle is meaningless. In resume mode the worktree already
  // exists, so neither the toggle nor the branch box has anything to
  // decide.
  const canWorktree = !req.duplicateFrom && !req.worktreePath;
  const worktreeOff = canWorktree && isGit === false;

  // Two readings of the same box, on purpose. `query` decides whether
  // the user is typing — the digit handler tests the same raw value, or
  // a lone space would show [n] hints that no longer fire. `q` decides
  // what matches, where surrounding whitespace is just noise.
  const q = query.trim().toLowerCase();
  const matches = q
    ? agents.filter((a) => a.name.toLowerCase().includes(q))
    : agents;

  // Whether the row the user is about to launch can be handed an
  // opening prompt at all. The shell agent and any custom agent cannot
  // (registry.deliveryFor), and Shell is the FIRST row — so without
  // this the most likely accidental pick silently discards what the
  // user wrote. Only asked while there is a prompt to lose.
  const promptDropped =
    prompt.trim() !== '' && matches[selected]?.takesPrompt === false;
  // Whether the prompt box is on screen at all — it changes the
  // keyboard model (see the Tab branch below), so it is derived once.
  const hasPrompt = !!(req.ideaId || req.initialPrompt);
  // ACP is offered only for a plain new session: the daemon refuses
  // kind=acp with continueConversation, a duplicate copies a terminal
  // session's command, and an ACP session takes no opening prompt.
  const offerKind =
    !req.duplicateFrom &&
    !hasPrompt &&
    !req.continueConversation &&
    agents.some((a) => a.acp);
  const acp = offerKind && kind === 'acp';
  // Why a row cannot launch as ACP, or '' when it can.
  const acpBlocked = (a: main.AgentInfo): string =>
    !acp
      ? ''
      : !a.acp
        ? 'No ACP support'
        : a.acpAvailable
          ? ''
          : a.acpReason || 'ACP is not available';

  // Position and focus, before the first paint: the popup is anchored
  // under the resolved project's card header so the user can see which
  // project the new session lands in. The header, not its + button: the
  // card's actions are `display: none` until the header is hovered
  // (components/ProjectCard.tsx), and a display:none anchor measures as a
  // zero rect at the origin. Falls back to the global new-project button
  // if the project's card isn't in the DOM (a minimized project), and to
  // a fixed spot over the sidebar if neither anchor exists.
  // Mount-only: one opening, one anchor. A re-anchor mid-open would move
  // the popup out from under the pointer.
  //
  // The vertical side is not mount-only (#580): below the header when it
  // fits, else above it, else clamped into the window (lib/popup-place.ts).
  // The popup's own size decides that, and it is not known here — this
  // runs child-first, while #launcher is still display:none, and the
  // agent list and worktree rows arrive later. So a ResizeObserver on the
  // popup re-places it on reveal and on every size change after. Only the
  // popup's size moves it; the anchor rect is never re-read.
  // biome-ignore lint/correctness/useExhaustiveDependencies: see above
  useLayoutEffect(() => {
    const anchorEl =
      document.querySelector(
        `.hv-project-card[data-pid="${req.projectId}"] .hv-project-card__header`,
      ) ?? document.getElementById('new-project-btn');
    const r = anchorEl?.getBoundingClientRect();
    const anchor = r ? { top: r.top, bottom: r.bottom } : null;
    root.style.left = r ? `${r.left}px` : '16px';
    let side: PopupSide | undefined;
    const place = () => {
      const p = placePopup(anchor, root.offsetHeight, window.innerHeight, side);
      side = p.side;
      const top = `${p.top}px`;
      if (root.style.top !== top) root.style.top = top;
    };
    place();
    setFocusedTile(null);
    // jsdom has no ResizeObserver; the popup keeps the provisional top.
    const ro =
      typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(place);
    ro?.observe(root);
    window.addEventListener('resize', place);
    return () => {
      ro?.disconnect();
      window.removeEventListener('resize', place);
    };
  }, []);

  // Focus is a PASSIVE effect, deliberately. Layout effects run
  // child-first, so at that point #launcher is still `.hidden` — and
  // focus() on a display:none element is a silent no-op, which is
  // exactly how it shipped broken to the browser while jsdom (no CSS)
  // stayed green. Passive effects run after the modal's layout effect
  // has revealed the popup.
  useEffect(() => {
    searchRef.current?.focus();
  }, []);

  // The agent list, and the git probe that decides whether a worktree is
  // even possible. Both are per-open (this body is remounted per open),
  // so the "did the launcher get reopened under me?" generation check the
  // imperative version needed is now just the unmount guard.
  useEffect(() => {
    let live = true;
    ListAgents()
      .then((list) => {
        if (!live) return;
        setLoading(false);
        // Hidden agents dropped, pinned ones first, the rest by usage —
        // the rule and its reasons are in lib/agent-order.ts.
        const all = list || [];
        const shown = orderAgents(all, loadAgentUsage(), loadAgentPrefs());
        setAllHidden(all.length > 0 && shown.length === 0);
        setAgents(shown);
      })
      // Anything thrown in the chain above used to land here silently —
      // the user pressed ⌘T and nothing happened, with no trace. Close
      // the loading shell too: an empty popup with a stale "Loading
      // agents…" would be worse.
      .catch((err) => {
        reportFailure('launcher')(err);
        if (!live) return;
        setLoading(false);
        closeLauncher();
      });
    return () => {
      live = false;
    };
  }, []);

  const projCwd =
    appData().projects.find((p) => p.id === req.projectId)?.cwd ?? '';
  useEffect(() => {
    if (!canWorktree || !projCwd) return;
    let live = true;
    IsGitRepo(projCwd)
      .then((ok) => {
        if (!live) return;
        setIsGit(!!ok);
        if (!ok) {
          setUseWorktree(false);
          setBranch('');
        }
      })
      .catch(() => {
        // Intentionally silent: the probe rejects only when the bridge
        // itself is down. Worst case the daemon later refuses worktree
        // creation via control:error, which IS surfaced.
      });
    return () => {
      live = false;
    };
  }, [canWorktree, projCwd]);

  // Narrowing the list invalidates the old index — the row that was
  // selected may not even be rendered any more. Always land on the top
  // match so Enter means "the obvious one". The deps ARE the trigger
  // here; the body reads neither, which is what the rule objects to.
  // biome-ignore lint/correctness/useExhaustiveDependencies: see above
  useEffect(() => {
    setSelected(0);
  }, [query, agents]);

  // Same shape: `selected` is the trigger, the ref is how the row is
  // reached.
  // biome-ignore lint/correctness/useExhaustiveDependencies: see above
  useEffect(() => {
    selectedRef.current?.scrollIntoView?.({ block: 'nearest' });
  }, [selected]);

  // launchSelected runs the create/duplicate-session sequence shared by
  // the keyboard-select path and the per-row click handler: bump usage,
  // flash status, call the daemon, close the launcher.
  function launchSelected(agentId: string) {
    const agent = agents.find((a) => a.id === agentId);
    const blocked = agent ? acpBlocked(agent) : '';
    if (blocked) {
      // Kept open: the user picked ACP and a row that cannot run it, and
      // the next pick should not need the toggle again.
      flashStatus(`${agent?.name ?? 'This agent'}: ${blocked}`, true);
      return;
    }
    bumpAgentUsage(agentId);
    flashStatus('creating session…');
    // Anchor the new session under the one it came from (duplicate) or
    // under the active one, so it lands next to its context instead of
    // at the bottom of the sidebar.
    const anchor = req.duplicateFrom?.id || appData().activeId || '';
    if (req.duplicateFrom) {
      DuplicateSession(
        agentId,
        req.projectId || '',
        req.duplicateCwd,
        anchor,
      ).catch(reportFailure('duplicate session'));
    } else {
      // An idea belongs to a project, so a locked opening must not
      // fall back to whatever is focused.
      const project = req.lockProject
        ? req.projectId || ''
        : req.projectId || activeProjectId();
      const kind = acp ? 'acp' : '';
      const opts = {
        agent: agentId,
        project,
        name: '',
        color: '',
        cols: 0,
        rows: 0,
        useWorktree: !!useWorktree,
        insertAfter: anchor,
        // Trimmed here rather than on every keystroke so the box stays
        // typable; a blank name means "let the daemon generate one".
        branch: branch.trim(),
        worktreePath: req.worktreePath,
        continueConversation: req.continueConversation,
        // Trimmed for the same reason branch is. Emptied entirely
        // means "just start the session" — and the daemon still links
        // the idea, since there is no delivery left to wait for.
        initialPrompt: prompt.trim(),
        ideaId: req.ideaId,
        kind,
        orchestrator,
        allowUntrustedConfig: false,
        reqId: 0,
      };
      const proj = appData().projects.find((x) => x.id === project);
      if (needsUntrustedConfirm(agentId, kind, proj)) {
        // Asked after the launcher closes: the dialog is its own modal.
        closeLauncher();
        confirmUntrustedStart(agentId, agent?.name ?? '').then((ok) => {
          if (!ok) return;
          CreateSession({ ...opts, allowUntrustedConfig: true }).catch(
            reportFailure('new session'),
          );
        });
        return;
      }
      if (kind === 'acp') maybeShowTrustNotice(project);
      if (runsFolderConfig(agentId, kind)) {
        // Keyed, so a refusal names this create and no other.
        opts.reqId = nextCreateReqId();
        noteUnconfirmedCreate(opts.reqId, opts, agentId, agent?.name ?? '');
      }
      CreateSession(opts).catch(reportFailure('new session'));
    }
    closeLauncher();
  }

  function activateAt(i: number) {
    const a = matches[i];
    if (a) launchSelected(a.id);
  }

  function moveSelection(delta: number) {
    const n = matches.length;
    if (n === 0) return;
    setSelected((cur) => (cur + delta + n) % n);
  }

  // ---------- the listeners that live on #launcher ----------
  //
  // Re-attached on every render so they always close over the current
  // query and match list; removal is exact, so nothing accumulates.
  useEffect(() => {
    function onKeyDown(e: KeyboardEvent) {
      const handle = (fn: () => void) => {
        e.preventDefault();
        e.stopPropagation();
        fn();
      };
      // Arrows move the agent selection — except inside the prompt
      // box, where they are how you move the caret through four rows of
      // text. Tab does NOT stand in for them there; see the Tab branch
      // below, which cycles the popup's own text fields whenever a
      // prompt box exists so the textarea is reachable at all.
      // The Terminal/ACP radio group keeps its own arrows too: that is
      // how a radio choice moves once Tab has reached it.
      const inPrompt =
        e.target === promptRef.current ||
        (e.target as Element | null)?.closest?.('.launcher-kind') != null;
      if (e.key === 'ArrowDown' && !inPrompt)
        return handle(() => moveSelection(+1));
      if (e.key === 'ArrowUp' && !inPrompt)
        return handle(() => moveSelection(-1));
      // Tab CYCLES the popup's own fields: the filter box, the prompt
      // box, the worktree toggle, the branch box, "May direct other
      // sessions" (spec 389) and the Terminal/ACP choice (spec 496) — every control that would otherwise be
      // mouse-only. The arrows are the list's navigation. Tab is never
      // handed to the browser: nothing traps focus in #launcher, and the
      // focusout handler below closes the popup the moment focus leaves,
      // so one Tab past the last field would dismiss the launcher and
      // throw away a sharpened brief.
      if (e.key === 'Tab') {
        // focusableWithin, not a hand-rolled visibility test: jsdom has
        // no layout, so an offsetParent rule collapses the list and the
        // cycle tests assert nothing. This app's convention is the
        // `.hidden` class, which `.launcher-branch.hidden` uses, so the
        // branch field joins and leaves the cycle with the worktree
        // toggle. A radio group is one stop, at its checked radio — the
        // browser's own rule; the arrows inside it are the radio's.
        const fields = focusableWithin(root).filter(
          (el) =>
            el === searchRef.current ||
            el === promptRef.current ||
            el === branchRef.current ||
            el.closest('.launcher-worktree') !== null ||
            el.closest('.launcher-orchestrator') !== null ||
            (el.closest('.launcher-kind') !== null &&
              (el as HTMLInputElement).checked),
        );
        if (fields.length > 0) {
          const at = fields.indexOf(e.target as HTMLElement);
          const next =
            (at + (e.shiftKey ? -1 : 1) + fields.length) % fields.length;
          return handle(() => fields[next]?.focus());
        }
      }
      // Enter launches from anywhere in the popup, including the two
      // text boxes — that is what the branch box already did. ⇧Enter
      // inside the prompt is a newline instead, the same convention
      // spec 217 settled on for every multi-line input in this app.
      if (e.key === 'Enter') {
        if (e.shiftKey && e.target === promptRef.current) return;
        return handle(() => activateAt(selected));
      }
      if (e.key === 'Escape') return handle(closeLauncher);
      if (cmdOrCtrl(e) && (e.key === 'n' || e.key === 'N'))
        return handle(closeLauncher);
      // ⌘T / ⇧⌘T while already open re-opens (and so clears the query).
      // keyboard.ts bails out for #launcher entirely, so the binding has
      // to be repeated here or it would silently stop working.
      if (cmdOrCtrl(e) && (e.key === 't' || e.key === 'T'))
        return handle(() => {
          // Passing undefined re-resolves the active project rather than
          // pinning the one this opening was anchored to.
          if (e.shiftKey) openLauncher(undefined, { forceWorktree: true });
          else openLauncher();
        });
      // Digit shortcut: 1–9 picks the corresponding row, but only while
      // the filter box is empty — past that the user is typing a query
      // and a digit is just a character. Raw value, not trimmed: a typed
      // space is already a query. Skipped when a modifier is held so ⌘1
      // and friends aren't swallowed, and inside the branch box, where a
      // digit is part of the branch name (`fix-2`).
      if (
        !e.metaKey &&
        !e.ctrlKey &&
        !e.altKey &&
        /^[1-9]$/.test(e.key) &&
        query === '' &&
        e.target !== branchRef.current &&
        e.target !== promptRef.current
      ) {
        const i = parseInt(e.key, 10) - 1;
        if (i < matches.length) {
          return handle(() => {
            setSelected(i);
            activateAt(i);
          });
        }
      }
    }
    // Nothing but the text boxes may take focus. Clicking anything
    // else would blur them, and the keydown listener above only fires
    // while focus is inside #launcher — so the search would silently
    // stop responding to typing. preventDefault on mousedown suppresses
    // only the focus shift and text selection: click still fires, so
    // agent rows still launch and the worktree checkbox still toggles.
    function onMouseDown(e: MouseEvent) {
      const target = e.target as Element | null;
      if (
        target === searchRef.current ||
        target === branchRef.current ||
        target === promptRef.current
      )
        return;
      e.preventDefault();
    }
    // Focus leaving the launcher closes it: keyboard.ts bails out for the
    // whole window while #launcher is visible and this module's keydown
    // listener only fires while focus is inside it, so a launcher that
    // stays visible after focus moves away is one nobody is listening
    // for, Escape included. relatedTarget null means focus went nowhere —
    // that's closeLauncher's own blur, so ignore it rather than recursing.
    function onFocusOut(e: FocusEvent) {
      const next = e.relatedTarget as Node | null;
      if (next && !root.contains(next)) closeLauncher();
    }
    root.addEventListener('keydown', onKeyDown);
    root.addEventListener('mousedown', onMouseDown);
    root.addEventListener('focusout', onFocusOut);
    return () => {
      root.removeEventListener('keydown', onKeyDown);
      root.removeEventListener('mousedown', onMouseDown);
      root.removeEventListener('focusout', onFocusOut);
    };
  });

  return (
    <>
      <input
        ref={searchRef}
        type="text"
        className="launcher-search"
        placeholder="Filter agents…"
        aria-label="Filter agents"
        autoComplete="off"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
      />
      {/* What the session will open with, when it was started from an
          idea — and editable, because the note was jotted down mid-task
          and this is the last moment to sharpen it before an agent acts
          on it. Edits here do NOT touch the stored idea: the record is
          what was noticed, this is the brief for one session. Above the
          worktree row because it is context for the choice below it. */}
      {hasPrompt ? (
        <label className="launcher-prompt">
          <span className="launcher-prompt__label">
            Opening prompt
            {/* AGENTS.md › Key Discoverability: the key goes next to
                the thing it acts on. Enter launching from inside a
                four-row edit box is surprising without it. */}
            <span className="launcher-prompt__hint">
              <Kbd>[⇧enter]</Kbd> newline <Kbd>[enter]</Kbd> launch
            </span>
          </span>
          <textarea
            ref={promptRef}
            id="launcher-prompt"
            className="launcher-prompt__text"
            rows={4}
            aria-label="Opening prompt"
            aria-describedby="launcher-prompt-warn"
            autoComplete="off"
            value={prompt}
            onChange={(e) => setPrompt(e.target.value)}
          />
          {/* Said before the launch, not after: the daemon simply will
              not deliver this, and a note the user then has to retype
              is the outcome this whole feature exists to prevent. The
              idea stays in the inbox in that case, which is what makes
              "start it again" true rather than consoling. */}
          <span
            className="launcher-prompt__warn"
            id="launcher-prompt-warn"
            // Announced, not just drawn: it appears in response to
            // moving the selection, so a screen-reader user who cannot
            // see it changing gets no other signal that the text they
            // typed is about to be dropped.
            //
            // Mounted whether or not there is anything to say, and only
            // the TEXT swaps — the same shape BootState and StatusBar
            // use. A live region inserted at the same moment as its
            // content is routinely missed by NVDA and VoiceOver, which
            // would leave exactly the user this is for with no signal.
            role="status"
          >
            {promptDropped
              ? `${matches[selected]?.name ?? 'This agent'} cannot take an opening prompt — it will not be sent, and the idea stays in the inbox.`
              : ''}
          </span>
        </label>
      ) : null}
      {/* Between the filter box and the list, and only once the agent
          list has landed — the same order and timing the imperative
          version inserted it with. */}
      {canWorktree && !loading ? (
        <>
          <label
            className={
              worktreeOff ? 'launcher-worktree disabled' : 'launcher-worktree'
            }
          >
            <input
              type="checkbox"
              checked={useWorktree}
              disabled={worktreeOff}
              onChange={(e) => {
                const on = e.target.checked;
                setUseWorktree(on);
                if (!on) setBranch('');
              }}
            />
            <span>
              {worktreeOff
                ? 'Worktree (project is not a git repo)'
                : 'Create in git worktree'}
            </span>
          </label>
          {/* Revealed only while the toggle is on: it is meaningless
              otherwise, and an always-visible field would push the agent
              list down on every open. */}
          <input
            ref={branchRef}
            type="text"
            className={
              useWorktree ? 'launcher-branch' : 'launcher-branch hidden'
            }
            placeholder="branch name (optional)"
            aria-label="Worktree branch name"
            value={branch}
            onChange={(e) => setBranch(e.target.value)}
          />
        </>
      ) : null}
      {!loading && !req.duplicateFrom ? (
        <label className="launcher-orchestrator">
          {/* Named by its own span and described by the hint, so a
              screen reader hears the label, then the caveat. */}
          <input
            type="checkbox"
            checked={orchestrator}
            aria-labelledby="launcher-orchestrator-label"
            aria-describedby="launcher-orchestrator-hint"
            onChange={(e) => setOrchestrator(e.target.checked)}
          />
          <span id="launcher-orchestrator-label">
            May direct other sessions
          </span>
          <span
            id="launcher-orchestrator-hint"
            className="launcher-orchestrator__hint"
          >
            {ORCHESTRATOR_GRANT_HINT}
          </span>
        </label>
      ) : null}
      {offerKind && !loading ? (
        <div
          className="launcher-kind"
          role="radiogroup"
          aria-label="Session kind"
        >
          {(['pty', 'acp'] as const).map((k) => (
            <label key={k} className="launcher-kind__option">
              <input
                type="radio"
                name="launcher-kind"
                value={k}
                checked={kind === k}
                onChange={() => setKind(k)}
              />
              <span>{k === 'pty' ? 'Terminal' : 'ACP'}</span>
            </label>
          ))}
        </div>
      ) : null}
      <div className="launcher-list">
        {matches.length === 0 ? (
          // Three different facts, and conflating any two of them
          // misreads as a broken agent list: the request is still in
          // flight, the daemon returned nothing, or the query excluded
          // everything.
          loading ? (
            <div className="launcher-loading">Loading agents…</div>
          ) : (
            <div className="launcher-empty">
              {q
                ? 'No agents match'
                : allHidden
                  ? 'All agents are hidden — enable some in Settings → Agents'
                  : 'No agents found'}
            </div>
          )
        ) : null}
        {matches.map((a, idx) => (
          // The rows are the launcher's keyboard path already: 1-9 pick
          // one directly, arrows move the selection and Enter launches
          // it (the listener on #launcher above). A role and a key
          // handler here would put a second, undocumented way to do the
          // same thing in the tab order — and the popup deliberately
          // keeps focus in the filter box.
          // biome-ignore lint/a11y/noStaticElementInteractions: see above
          // biome-ignore lint/a11y/useKeyWithClickEvents: see above
          <div
            key={a.id}
            ref={idx === selected ? selectedRef : undefined}
            className="launcher-item"
            data-selected={idx === selected ? '' : undefined}
            data-available={a.available && !acpBlocked(a) ? undefined : 'false'}
            style={{ ['--agent-color' as string]: a.color }}
            onClick={() => launchSelected(a.id)}
            onMouseEnter={(e) => {
              if (pointerMoved(e)) setSelected(idx);
            }}
          >
            {/* Number keys 1–9 select that row directly; 10+ rows show no
                number. While a query is active the digits type into it
                instead of selecting, so the hints come off — a visible
                [n] that does nothing is worse than none (AGENTS.md, Key
                Discoverability). */}
            <span className="agent-num">
              {!query && idx < 9 ? <Kbd>{`[${idx + 1}]`}</Kbd> : null}
            </span>
            <span className="agent-dot" />
            <span className="agent-name">{a.name}</span>
            {acp && a.acpExperimental ? (
              <span
                className="experimental-tag"
                title="This agent's ACP adapter has not been probed by Hive yet"
              >
                experimental
              </span>
            ) : null}
            {acpBlocked(a) ? (
              <span className="install-tag" title={acpBlocked(a)}>
                {acpBlocked(a)}
              </span>
            ) : null}
            {!acpBlocked(a) && !a.available && a.installCmd?.length ? (
              <span className="install-tag" title={a.installCmd.join(' ')}>
                install?
              </span>
            ) : null}
          </div>
        ))}
      </div>
    </>
  );
}
