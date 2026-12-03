# PRODUCT_SENSE.md

The taste guide for product decisions. What this product is, what it isn't, and the heuristics that resolve ambiguous calls.

> Draft from the 2026-12 expert review. The owner should edit it freely.

## What this product is

Hive is a native, local-first control room for one developer running many coding agents from many vendors at once. Agents live in a daemon, so they survive the UI. Hive reads each agent's real state (hooks, ACP, extensions) to tell you which one needs you and why. It sits on top of the CLIs you already use; it does not replace them.

## Who it's for

A solo or staff engineer running roughly 5–20 concurrent agent sessions across Claude, Codex, Gemini and Pi. They live on the keyboard, keep their code on their own machine, and spend their scarce attention on supervising and reviewing, not on typing.

## What it is not

- Not an IDE or editor.
- Not a coding agent itself.
- Not a model gateway or API-key holder.
- Not a cloud runner.
- Not a team or project-management tool.
- Not a general-purpose terminal emulator.

## Heuristics

- **Spend attention, not keystrokes.** Prefer the feature that removes a context switch.
- **Trust what the agent did, not what it said.** A check, hook or diff beats an agent's claim.
- **Cross-agent by default.** A feature that works for one vendor ships with a fallback, or a plan, for the rest.
- **Sessions are sacred.** Never trade a running agent for UI convenience or an easier update.
- **Ship the bounded primitive before the framework.** A usage gate is met before the next layer gets built.
- **Agents never escalate their own power.** Every grant is visible, revocable and capped.
- **Keep defaults stable.** Users' muscle memory is a feature.

## Open product questions

- 2026-12: should agents survive a daemon crash (per-PTY holder process), or is restart-and-resume enough?
- 2026-12: does remote or mobile supervision belong in Hive? It depends on spec 554 landing first.
