---
issue: null
title: "Orchestration that works the same across agents"
type: enhancement
complexity: M
priority: P2
stage: PLAN
---

# Orchestration that works the same across agents

- **Issue:** —
- **Type:** enhancement
- **Complexity:** M
- **Priority:** P2
- **Roadmap:** [expert-review-roadmap](../exec-plans/active/expert-review-roadmap.md)

## Problem
Hive has two orchestration tracks.

**Agent-led (specs 389–391):**
- an orchestrator grant
- `hived session list` / `wait` / `msg`
- agent-spawned sessions (391, active plan, unshipped)

**Engine-led:** the workflow engine (#527).

The user wants orchestration to work **similarly across agents** (Claude, Codex, Gemini, Pi, plain PTY and ACP). Today delivery and state differ by agent. Some examples:
- `SEND_TO_SESSION` reaches Claude through its inbox socket and Pi through its extension inbox. For others it types into the PTY only when idle (`internal/registry/deliver.go`).
- Multi-line text becomes separate submitted lines.
- State fidelity depends on hooks, ACP or screen heuristics.

Claude now ships native agent teams, which overlap the agent-led track for Claude only.

## Desired behavior
1. A capability matrix, agent × {state detection, message delivery, plan review, result submission, spawn, wait}, committed to `docs/design-docs/agent-orchestration.md`. It is generated from the agent catalog where possible, so it can't drift.
2. A uniform delivery contract. Every agent receives a message as one turn, never as split lines:
   - Use bracketed paste where the target has enabled it (the session VT records mode 2004 in a private field; add an exported accessor on `Session` for `internal/registry/deliver.go` to read).
   - Refuse delivery to plain shell sessions unless explicitly forced, so a message is never run line-by-line as commands.
3. `hived session wait` and `list` give the same state semantics for every agent, documenting which tier (hook, ACP or heuristic) reported each state.
4. Decide, with the user, how the agent-led track (391) and the engine relate. Proposed: the engine is the cross-agent orchestrator; 389/390 stay as primitives; 391 stays parked unless the engine needs it.

## Success criteria
1. The matrix exists and a test keeps it in sync with the catalog.
2. Delivery tests for each agent kind: a multi-line message arrives as one turn; a shell session refuses.
3. `wait` returns the same states for a PTY Claude and an ACP Codex session. Tested with fakes.

## Non-goals
Building on Claude-only agent-teams features.
