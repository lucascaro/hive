---
issue: null
title: "Small UX and accessibility fixes: dialog hints, reduced motion, link targets"
type: bug
complexity: S
priority: P2
stage: IMPLEMENT
---

# Small UX and accessibility fixes

## Problem
1. **Missing key hints.** The New/Edit project dialog (`cmd/hivegui/frontend/src/components/modals/ProjectEditor.tsx` ~:157-177) has buttons but no `[enter]`/`[esc]` hints. That breaks AGENTS.md "Feedback on Action". Every other modal passes `hints` (see `Settings.tsx`, `Worktrees.tsx`).
2. **Pulse ignores reduced motion.** The grid tile attention pulse (`src/theme/layout.css` ~:185) uses a hard-coded `1.2s infinite` animation instead of the `--motion-pulse` token. `tokens.css` (~:80-82) zeroes that token under `prefers-reduced-motion`, so this pulse ignores the user's setting. It also beats out of sync with the 1.6s sidebar/chip pulses.
3. **Terminal links hide their target.** OSC 8 hyperlinks in terminals open without showing their real target (`src/app/session-term.ts` ~:384-400 custom `linkHandler.activate`). A program can display "https://github.com/..." while linking elsewhere. The `OpenURL` scheme allowlist (`cmd/hivegui/app_calls.go` ~:839) stays.

## Desired behavior
1. ProjectEditor shows hints matching the other modals, e.g. `[enter] Save · [esc] Cancel`.
   - Enter runs the default action, and Esc cancels, exactly as the hints say.
   - Derive the labels the same way the other modals do; don't hard-code chords if they come from bindings.
2. The tile pulse uses `var(--motion-pulse)`, or the same token mechanism as the sidebar pulse, so reduced motion disables it and its rhythm matches the others. Follow `docs/design-docs/ui/` token rules; `scripts/ui-lint.sh` must pass.
3. Hovering an OSC 8 link shows its actual target URL: a tooltip or the status bar, whichever primitive the app already uses for hover hints; read `docs/design-docs/ui/`.
   - If the link's visible text looks like a URL and differs from the real target (compare by host), activating it first shows a confirm dialog naming the real target. Follow the overlay policy: `[enter] Open` default, `[esc] Cancel`.
   - Plain links whose text matches the target open as today. Keep it minimal.

## Success criteria
1. A DOM or e2e test asserts the ProjectEditor hints are present and Enter/Esc behave as labelled.
2. A test or CSS assertion shows the tile pulse uses the motion token. Validate in a real browser via the Playwright Wails-mock (vitest is CSS-blind): with reduced motion emulated, `getComputedStyle(tile).animationDuration` (or the equivalent) shows no running animation.
3. Tests cover: hover shows the target; a mismatched text/target triggers the confirm; a matching link opens directly.
4. `npm run typecheck`, `npx biome ci .`, `scripts/ui-lint.sh` and `scripts/test.sh unit dom e2e` (with `CI=1`) all pass.
5. Changeset `type: fixed`.

## Non-goals
The context sidebar or attention queue redesign. Keybinding default changes. The user explicitly wants defaults kept.
