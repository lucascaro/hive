---
id: session-recency-means-user-interaction-never-agent
title: "Session recency means user interaction, never agent output"
status: proposed
date: 2026-12-10
source: operator
origin: "brainstorm: Sort the sidebar by recent use across projects"
tags: sidebar,recency,ordering
supersedes:
superseded_by:
---

## Context
Spec 609 adds a Recent sort mode to the sidebar. Ordering by agent output would reshuffle the list constantly, and ordering by focus makes next/prev navigation ping-pong between the top two rows.
## Decision
A session's recency is bumped only by input reaching it: typing or paste, a dictation send, answering a Hive UI prompt, or a message from another session. Focusing, clicking or jumping to a session, and agent output, never bump it.
## Consequences
A plan that reorders sessions on focus, selection or agent output, or adds output-based recency, contradicts this record and must supersede it explicitly.
