---
issue: null
title: "Context sidebar redesign with an attention queue"
type: enhancement
complexity: L
priority: P1
stage: PLAN
---

# Context sidebar redesign with an attention queue

- **Issue:** —
- **Type:** enhancement
- **Complexity:** L
- **Priority:** P1
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
With 10 or more agents running, the user's core job is knowing which agent needs them and why. Today that signal is split across five places:
- ⌘B walks sessions in sidebar order and takes the first flagged one (`src/app/selectors.ts` ~:56). It ignores the kind of wait (permission vs failed vs done) and how long it has waited.
- The brand badge shows the *total* session count (`Sidebar.tsx` ~:756), not how many are waiting.
- The status-bar hints are static.
- The per-project counts appear only on cards.
- The right-hand panel (inspector: activity, pins, ⌘J) has no attention view. Activity, Pins, Plan, Ideas and Message each have a different home: badge, inspector, plugin banner, palette.

The user wants the right sidebar redesigned into a **context sidebar** that hosts the attention queue.

## Desired behavior
1. **Attention queue.** One ordered list of sessions waiting on the user:
   - Order by kind first: permission or plan waiting, then question/input, then failed, then done or idle-ping.
   - Within a kind, the longest wait comes first.
   - Each row shows the session, agent badge, kind, how long it has waited, and a one-line reason (the permission's tool, the error, the last message).
   - Selecting a row focuses that session.
   - ⌘B pops the head of the queue (default binding unchanged).
2. **Context sidebar.** The right sidebar becomes the single per-session context surface:
   - the attention queue on top, always visible
   - below it, tabs for the focused session: Activity, Pins, Notes/Ideas, plus plugin-contributed tabs (e.g. plan review when enabled)

   The surfaces now scattered move here. Each tab shows its key hint.
3. A global waiting count is visible when the context sidebar is collapsed: status bar and/or brand badge.
4. Data comes from the daemon's existing agent state (`internal/agentstate`) plus timestamps. Add a `waiting_since` to `SessionInfo` if it is missing. The queue is derived in a pure `lib/` module, unit-tested.

## Success criteria
1. Unit tests of the ordering (kind, then age) and of ⌘B popping the head.
2. With 3 sessions waiting on different kinds, the queue order matches the rule, and the collapsed indicator shows 3. Tested in e2e.
3. Each feature that moves into the context sidebar keeps working, and keyboard, ARIA and reduced-motion behave correctly. The sidebar rows are a listbox with `aria-selected`.
4. No default keybinding changes, per the user's decision.

## Open questions
- Exact layout and visual design: run a design pass (`/hs-feature-plan` with a prototype) before implementing.
- Which inspector surfaces move now and which later.
- Whether the queue also feeds desktop notifications (probably yes, as one model).

## Non-goals
Enabling plan review by default (it stays an opt-in experiment). Changing defaults.
