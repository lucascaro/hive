---
issue: null
title: "Small UX and accessibility fixes: dialog hints, reduced motion, link targets"
type: bug
complexity: S
priority: P2
stage: IMPLEMENT
---

# Exec plan: small UX and accessibility fixes

Spec: [docs/product-specs/small-ux-a11y-fixes.md](../../product-specs/small-ux-a11y-fixes.md)

## Summary
Three independent frontend fixes: ProjectEditor key hints, tile pulse on `--motion-pulse`, OSC 8 link target on hover plus a host-mismatch confirm.

## Steps
1. `ProjectEditor.tsx`: pass `hints` (`[enter] save`, `[esc] cancel`), as Settings does.
2. `layout.css`: tile pulse uses `var(--motion-pulse)`.
3. `lib/osc-link.ts` (pure host comparison); `session-term.ts` `linkHandler.hover` flashes the target in the status bar, `activate` confirms via `openChoiceDialog` (default Open) on mismatch.

## Files
`ProjectEditor.tsx`, `theme/layout.css`, `lib/osc-link.ts`, `app/session-term.ts`, `test/unit/osc-link.test.ts`, `test/e2e/small-ux-a11y.spec.ts`.

## Test strategy
Unit for the host comparison; Playwright (Wails mock) for hints, computed pulse duration with and without reduced motion, hover, mismatch confirm, matching and label links.

## Risks
Hover uses the status-bar flash (2.5s, no explicit leave). Visible text is read from the buffer range, so a link wrapped across lines is joined without separator.

## PR convergence ledger
