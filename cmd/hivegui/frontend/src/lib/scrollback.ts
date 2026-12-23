// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Scrollback-replay decision helpers. Pure functions so the resize-
// driven replay logic in app/session-term.ts can be unit-tested without dragging
// xterm.js or the Wails bridge into jsdom.

// A viewport within this many lines of the bottom counts as "at the
// bottom". Tolerates TUIs (codex etc.) that park a line or two short.
const STICKY_BOTTOM_LINES = 2;

// Column-count change that warrants a fresh scrollback replay. Picked
// to ignore minor font-kerning jitter while still firing on single ↔
// grid transitions (which typically change cols by tens of columns).
export const REPLAY_COL_THRESHOLD = 4;

// Debounce window so dragging a divider doesn't spam replays — only
// the final settled width sends a request.
export const REPLAY_DEBOUNCE_MS = 100;

// How many lines of history an attach carries at most: historyRows in
// internal/session/vt.go.
const ATTACH_HISTORY_ROWS = 500;

// shouldLoadOlder decides whether a scroll that ended at `viewportY` should
// fetch the rest of the session's history (#257). An attach carries only the
// newest lines, because everything in it is painted on the way in; the daemon
// keeps far more. Fewer lines than an attach can carry means there is nothing
// older to fetch. The screen counts too: an attach is rendered at the old
// window size, so a taller window shows part of the history on screen.
export function shouldLoadOlder(
  buf: { type?: string; length: number; viewportY: number },
  alreadyLoaded: boolean,
): boolean {
  return (
    !alreadyLoaded &&
    buf.type === 'normal' &&
    buf.viewportY === 0 &&
    buf.length >= ATTACH_HISTORY_ROWS
  );
}

// Structural stand-ins for the xterm Terminal — this module is
// deliberately xterm-free so the state machine can be unit-tested
// against plain mocks. lib/view-scroll.ts carries a smaller sibling
// (SnapTarget) for the same reason; wave 3's globals.d.ts is where a
// shared SessionTerm type belongs, not here.
//
// Split by what each helper actually touches, rather than one
// everything-optional shape: an all-optional interface accepts `{}` as
// a terminal, which would let `applyRebaseline` write an `undefined`
// baseline that `decideResizeReplay` then reads as "never measured".
// A field is optional here ONLY where the code branches on its absence.

// The replay bookkeeping every helper below mutates. A real SessionTerm
// satisfies this; so does a bare `{}` before its first replay.
export interface ReplayFlags {
  _replayBaselineCols?: number;
  _replayTimer?: number;
  _replayWantsBottom?: boolean;
  _replayPrevFromBottom?: number;
  _replaysInFlight?: number;
  _followBottom?: boolean;
  // _searchActive: the find box owns the viewport (spec 431).
  //
  // findNext moves the viewport, and four separate sites would drag it
  // back. Clearing _followBottom alone does NOT cover them: it *enables*
  // the replay-done restore branch below, which then overwrites
  // _followBottom from geometry — and it does not survive
  // resetFollowIntent(), which any mid-search re-attach calls.
  _searchActive?: boolean;
}

// applyRebaseline reads exactly one thing off the terminal.
export interface RebaselineTerm extends ReplayFlags {
  term?: { cols: number } | null;
}

// handleScrollbackEvent drives the terminal. `reset` is REQUIRED: the
// begin handler calls it unconditionally, and a term that can't be
// wiped would paint the replay on top of the existing buffer —
// duplicated scrollback, silently. The rest are optional because the
// code genuinely branches on them (`typeof … === 'function'`), and
// there is a test for a term with no `write`.
export interface ReplayXterm {
  buffer?: { active?: { baseY?: number; viewportY?: number } };
  reset(): void;
  write?(data: string, callback?: () => void): void;
  scrollToBottom?(): void;
  scrollToLine?(line: number): void;
}

export interface ReplayTerm extends ReplayFlags {
  term?: ReplayXterm | null;
  info?: { id?: string };
  decoder?: TextDecoder | null;
}

// Returns true when a resize from prevCols → nextCols should trigger
// a scrollback replay request. Encapsulates "first measurement"
// (prevCols falsy) as well: an undefined / 0 prev means we haven't
// measured yet, so suppress — the initial attach already sent a
// replay.
export function shouldRequestReplay(
  prevCols: number | undefined,
  nextCols: number | undefined,
  threshold = REPLAY_COL_THRESHOLD,
): boolean {
  if (!prevCols || !nextCols) return false;
  return Math.abs(nextCols - prevCols) >= threshold;
}

// decideResizeReplay runs at replay-debounce fire time, once a resize has
// already passed shouldRequestReplay. It answers two coupled questions:
// whether to actually send the replay, and what the new replay baseline is.
//
//   - alternate screen (claude/codex/pi and other full-screen TUIs): SKIP.
//     The alt buffer has no user-facing scrollback, and the program repaints
//     itself from the SIGWINCH ResizeSession already sent — so replaying the
//     daemon's whole raw byte ring (multi-MB on a long-lived session, toward
//     the 8 MB cap) would freeze the renderer for seconds to repaint a screen
//     the TUI already redrew. Crucially the baseline is LEFT UNCHANGED: the
//     normal-buffer scrollback may be wrapped at the old width, and there is
//     no alt→normal re-sync handler, so keeping the old baseline lets the next
//     normal-buffer resize still cross the threshold and send the corrective
//     replay.
//   - normal screen, FOLLOWING the bottom: SKIP, and advance the baseline to
//     the new width. The full-ring replay exists only to reflow user-facing
//     HISTORY at the new width — but a follower is looking at the bottom, not
//     history. Replaying anyway tears the buffer down and rebuilds it under
//     live output, so on a high-output session the viewport thrashes for the
//     whole multi-hundred-ms parse (the "lots of scrolling on mode switch"
//     bug: many viewport-jumps, following:true, clustered on each replay).
//     The post-fit scrollToBottom keeps the newest output correct; the
//     tradeoff is that OLD history stays wrapped at the previous width until
//     the next replay (i.e. until the user scrolls up AND a later resize
//     crosses the threshold). Newest content is always right.
//   - normal screen, scrolled UP into history: replay, and advance the
//     baseline. This is the only case that actually needs the reflow.
export function decideResizeReplay({
  bufferType,
  cols,
  baselineCols,
  followingBottom,
}: {
  bufferType?: string;
  cols: number;
  baselineCols?: number;
  followingBottom?: boolean;
}): { replay: boolean; baseline: number | undefined } {
  if (bufferType === 'alternate')
    return { replay: false, baseline: baselineCols };
  if (followingBottom) return { replay: false, baseline: cols };
  return { replay: true, baseline: cols };
}

// Handle one EventScrollback{Begin,Done} payload by mutating the
// session-term object accordingly. Extracted from main.js so the
// state machine can be unit-tested against a mock term object
// without dragging xterm.js + jsdom into the suite.
//
// Returns true if `kind` matched a known event, false otherwise.
// On Begin we call `st.term.reset()` to wipe xterm's buffer so the
// incoming replay bytes paint onto a clean slate, AND reset the
// UTF-8 decoder so a partial multi-byte rune sitting across the
// boundary doesn't corrupt the first replay character. On Done we
// scroll to bottom so the user sees the cursor / newest output
// rather than landing mid-history — UNLESS `st._replayWantsBottom`
// was explicitly set to `false` by the caller that armed the replay
// (see _onBodyResize: a user actively reading scrollback when a
// resize triggers a replay must not be yanked to the bottom). The
// flag is consumed (deleted) after each Done so it does not leak
// across replays.
// applyRebaseline snaps the replay baseline to the term's current cols
// and clears any pending debounced replay timer. Used when grid
// geometry changes for a non-resize reason (first attach in grid,
// minimize/restore reflowing remaining tiles): the next _onBodyResize
// would otherwise see a >=REPLAY_COL_THRESHOLD delta against a stale
// baseline and trigger a spurious scrollback replay that visibly
// drops or duplicates lines. Pure user window resizes do NOT call
// this — they should continue through shouldRequestReplay.
//
// Mutates `st` in place and returns it. `st.term.cols` is required;
// `st._replayTimer` is cleared via the injected clearTimer (defaults
// to global clearTimeout) when present and truthy.
export function applyRebaseline(
  st: RebaselineTerm | null | undefined,
  clearTimer: (id: number) => void = clearTimeout,
): RebaselineTerm | null | undefined {
  if (!st?.term) return st;
  st._replayBaselineCols = st.term.cols;
  if (st._replayTimer) {
    clearTimer(st._replayTimer);
    st._replayTimer = 0;
  }
  // Always clear the pending restore-intent PAIR on rebaseline. The
  // armed replay (if any) is being canceled here; leaving the flag
  // would let a later unrelated replay-done read a stale `false` and
  // skip its default bottom snap, and leaving the captured distance
  // would let an already-latched done's parse-time finish scrollToLine
  // back into history. The pair must be cleared together at every
  // override site (here and in snapVisibleTermsToBottom).
  delete st._replayWantsBottom;
  delete st._replayPrevFromBottom;
  return st;
}

// Abandon any in-flight scrollback replays for this term. The in-flight
// counter keeps a FOLLOWING viewport pinned to the bottom during a restream
// (see SessionTerm.onScroll); it is incremented on replay-begin and only
// decremented on the matching replay-done. A dropped connection or a buffer
// wipe for a non-replay reason (disconnect, reattach, revival) means those
// done events will never arrive — so the count must be cleared here, or it
// leaks >0 and pins the viewport to the bottom forever, re-correcting the
// parse-driven cap-trim drift that #228 deliberately leaves alone.
export function abandonReplays(st: ReplayFlags | null | undefined): void {
  if (st) st._replaysInFlight = 0;
}

// resetFollowIntent re-latches "show me the latest": follow the bottom, and
// drop any stale restore-into-history intent from a prior resize. Called at
// every deliberate attach/focus (SessionTerm.ensureAttached) — the choke
// point every tile passes through — so "land at bottom" holds regardless of
// WHEN a deferred tile attaches or WHEN a multi-second restream finishes: the
// replay-done handler (and the onScroll re-pin) already honor _followBottom,
// so setting it here makes the bottom-snap timing-independent instead of
// racing setView's one-shot snap timer.
//
// The inverse of applyRebaseline (which CANCELS a replay's bottom intent):
// these run at opposite moments, so keep them separate. Mutates `st`, returns
// it. Pure — no xterm import — so it's unit-testable against a plain object.
export function resetFollowIntent(
  st: ReplayFlags | null | undefined,
): ReplayFlags | null | undefined {
  if (!st) return st;
  // A find box owns the viewport; re-latching "show me the latest"
  // here would silently revoke its claim. Any mid-search
  // ensureAttached() reaches this, so without the guard a search jump
  // is undone by the next re-attach.
  if (st._searchActive) return st;
  st._followBottom = true;
  delete st._replayWantsBottom;
  delete st._replayPrevFromBottom;
  return st;
}

// `trace` (optional) is scrollTrace.rec — when supplied, the replay
// restore decision is recorded at parse time (wantsBottom, the captured
// fromBottom distance, the computed scrollToLine target, and the
// resulting viewport). This is the smoking gun for the jump-up bug: a
// `wantsBottom:false` restore to a target far above baseY while the user
// was actually at the bottom shows the heuristic misfired.
export function handleScrollbackEvent(
  st: ReplayTerm | null | undefined,
  kind: string,
  trace?: ((tag: string, data?: Record<string, unknown>) => void) | null,
): boolean {
  if (!st?.term) return false;
  // Hoisted so the parse-ordered callbacks below close over a non-null
  // terminal; `st.term` is never reassigned inside this function.
  const term = st.term;
  switch (kind) {
    case 'scrollback_replay_begin': {
      // Capture the reader's position as a distance from the bottom
      // BEFORE the wipe. The replay rebuilds the buffer with the
      // viewport tracking the bottom, so "skip the snap on done" alone
      // cannot preserve a scrolled-up reading position — the position
      // is destroyed at reset time, not at done time. (This was the
      // real mechanism behind "scrolling jumps around with codex":
      // any resize/mode-reflow replay dumped a reading user at the
      // bottom despite #213's wants-bottom flag.)
      const capture = () => {
        const buf = term.buffer?.active;
        if (
          buf &&
          typeof buf.baseY === 'number' &&
          typeof buf.viewportY === 'number'
        ) {
          st._replayPrevFromBottom = Math.max(0, buf.baseY - buf.viewportY);
        } else {
          delete st._replayPrevFromBottom;
        }
      };
      // Parse-ordered reset: xterm's write() is async-queued, so a
      // synchronous reset() jumps the queue — any not-yet-parsed live
      // bytes would repaint AFTER the wipe and then appear a second
      // time when the replay re-streams them (duplicated lines under
      // codex-rate output). The empty-write callback executes exactly
      // between the pre-begin backlog and the replay bytes.
      //
      // The capture is parse-ordered too, for the same reason: the
      // backlog parsing between the begin event and the wipe grows
      // baseY while a scrolled-up reader's viewportY stays put, and
      // the replay re-streams those backlog bytes into the rebuilt
      // buffer. Measuring at reset time includes them, so the done-
      // restore lands on the content the reader was actually on
      // instead of a backlog's-worth of lines below it.
      if (typeof term.write === 'function') {
        term.write('', () => {
          capture();
          term.reset();
        });
      } else {
        capture();
        term.reset();
      }
      // The decoder resets immediately: writeData decodes at event
      // time (queueing decoded strings), so decode order == event
      // order and the fresh decoder must be in place for the first
      // replay chunk, not parse time.
      if (st.decoder) st.decoder = new TextDecoder('utf-8');
      // Mark a replay as in flight so the term's onScroll can keep a
      // FOLLOWING viewport pinned to the bottom for the whole restream
      // (a full-buffer replay spans many frames; the reset above wipes the
      // viewport to the top and cap-trim then strands it in history). A
      // counter, not a flag: resizes can overlap, so several replays are
      // in flight at once and the last done must not clear an earlier
      // replay's pin. Decremented in the done handler's parse-ordered finish.
      st._replaysInFlight = (st._replaysInFlight || 0) + 1;
      return true;
    }
    case 'scrollback_replay_done': {
      const wantsBottom = st._replayWantsBottom !== false;
      delete st._replayWantsBottom;
      const finish = () => {
        st._replaysInFlight = Math.max(0, (st._replaysInFlight || 0) - 1);
        // Consume the captured distance here, at parse time — the
        // begin handler sets it from its own parse-ordered callback,
        // which at done-EVENT time has usually not flushed yet (the
        // replay bytes are still in the queue). Reading it at event
        // time would see undefined and silently skip the restore.
        // Queue order pairs each begin's capture with its done's
        // finish even when events interleave.
        const fromBottom = st._replayPrevFromBottom;
        delete st._replayPrevFromBottom;
        // Respect _followBottom: only snap to bottom if the user was
        // actually following. If they scrolled up (even mid-replay),
        // restore their reading position instead of yanking them back.
        // This prevents the replay-done handler from overriding the
        // user's scroll intent — the root cause of the scroll-jump bug.
        // The find box's claim beats both branches: neither snap to
        // the bottom nor "restore the reader's position", because the
        // reader's position right now is the match they searched for.
        if (st._searchActive) {
          return;
        }
        if (wantsBottom && st._followBottom) {
          if (typeof term.scrollToBottom === 'function') term.scrollToBottom();
          // Replay landed at the bottom — keep following. (Without this,
          // a stale _followBottom=false could survive a snap-to-bottom.)
          st._followBottom = true;
          if (trace) {
            const b = term.buffer?.active;
            trace('replay-restore', {
              id: st.info?.id,
              wants: true,
              fromBottom,
              baseY: b?.baseY,
              viewportY: b?.viewportY,
            });
          }
          return;
        }
        // Restore the reader's distance from the bottom. Soft-wrapped
        // line counts can differ after the rewrap at the new width, so
        // this is an approximation — but it keeps the reader in
        // history near where they were instead of at the bottom.
        const buf = term.buffer?.active;
        let target: number | undefined;
        // Only restore when fromBottom > 0: the user was scrolled up
        // BEFORE the replay started. If fromBottom is 0 (user was at
        // bottom at replay start) and _followBottom is false (they
        // scrolled up mid-replay), do not yank them back — that would
        // reintroduce the scroll-jump we are fixing.
        // The baseY/viewportY typeof checks mirror the begin handler's:
        // without them an absent field made this compute
        // scrollToLine(NaN) instead of skipping the restore.
        if (
          typeof fromBottom === 'number' &&
          fromBottom > 0 &&
          buf &&
          typeof buf.baseY === 'number' &&
          typeof buf.viewportY === 'number' &&
          typeof term.scrollToLine === 'function'
        ) {
          target = Math.max(0, buf.baseY - fromBottom);
          // Before the scroll, not only after: lines replayed within the
          // grace period of the reader's last wheel tick look like them
          // scrolling to the bottom and set this. SessionTerm.onScroll
          // would then re-pin the viewport from inside scrollToLine, which
          // leaves xterm's scrollbar at the bottom and its text here, and
          // the next wheel tick jumps.
          st._followBottom = false;
          term.scrollToLine(target);
          // Set _followBottom based on where the restore actually landed,
          // not on the pre-replay fromBottom value (which may be stale if
          // the user scrolled during the replay).
          st._followBottom = buf.baseY - buf.viewportY <= STICKY_BOTTOM_LINES;
        }
        if (trace) {
          trace('replay-restore', {
            id: st.info?.id,
            wants: false,
            fromBottom,
            target,
            baseY: buf?.baseY,
            viewportY: term.buffer?.active?.viewportY,
          });
        }
      };
      // Parse-ordered: at done-event time the replay bytes may still
      // be sitting in xterm's write queue — "done" must mean "fully
      // parsed" before the viewport is placed, or the restore target
      // is computed against a half-built buffer.
      if (typeof term.write === 'function') term.write('', finish);
      else finish();
      return true;
    }
    default:
      return false;
  }
}
