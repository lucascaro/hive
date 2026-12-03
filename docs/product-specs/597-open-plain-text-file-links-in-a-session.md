---
issue: 597
pr: 598
shipped: 2026-12-02
title: Open plain-text file:// links in a session
type: enhancement
complexity: S
priority: P2
stage: DONE
---

# Open plain-text file:// links in a session

- **Issue:** #597
- **Exec plan:** [docs/exec-plans/completed/597-open-plain-text-file-links-in-a-session.md](../exec-plans/completed/597-open-plain-text-file-links-in-a-session.md)

## Problem

A `file:///…/page.html` URL printed as plain text in a session is not
clickable: the web-links addon only matches `http(s)`, and the file-path
detector (spec 449) skips any token containing `://`. OSC 8 `file://`
links already open, but agents usually print the bare URL — for a
generated local HTML report, for instance — and the user has to copy it
into a browser by hand.

## Desired behavior

A plain-text `file://` URL naming an existing local file is underlined on
hover and opens with ⌘-click (Ctrl-click off macOS), or in the configured
editor with ⇧⌘-click — the same gesture and the same `OpenFile` path as a
detected file path. The spec 449 launchable-file guard decides the
outcome: a viewable file such as `.html` opens in its default app (the
browser), anything the OS would run is revealed in the file manager
instead.

## Success criteria

- `file:///abs/path/page.html` printed as plain text is underlined when the
  file exists, and ⌘-click calls `OpenFile` with the decoded local path
  (`/abs/path/page.html`), never `OpenURL`.
- Percent-encoded paths decode (`file:///tmp/a%20b.html` opens `/tmp/a b.html`),
  `file://localhost/…` is accepted, and a Windows drive URL
  (`file:///C:/x/page.html`) resolves to `C:/x/page.html`.
- A `file://` URL naming another host, or the UNC form `file:////host/share/x`,
  is never underlined and never reaches `ResolveFilePaths` or `OpenFile`.
- A `file://` URL whose file does not exist is not underlined.
- A plain click on such a link does nothing beyond what a plain click on a
  file path does today (selection / click-to-position).
- A launchable target (e.g. `file:///tmp/x.command`) is revealed, not
  opened — by the existing Go guard, with no new Go code path.

## Non-goals

- Opening `file://` links on a plain (unmodified) click.
- A separate HTML-only allowlist: the existing guard is the policy.
- Preserving `#fragment` or `?query` — the OS opens a path, not a URL.
- Other non-http schemes (`vscode://`, custom schemes); `OpenURL`'s
  allowlist is unchanged.

## Notes

Builds on spec 449 (`docs/product-specs/449-cmd-click-file-paths-in-a-session-to-open-them.md`).
