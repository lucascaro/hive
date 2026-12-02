# Open plain-text file:// links in a session

- **Spec:** [docs/product-specs/597-open-plain-text-file-links-in-a-session.md](../../product-specs/597-open-plain-text-file-links-in-a-session.md)
- **Issue:** #597
- **Status:** completed
- **PR:** #598
- **Branch:** feature/597-open-plain-text-file-links

## Summary

Make a bare `file://` URL in session output a ⌘-clickable file link by
teaching the spec 449 path detector to recognise it, so it flows through
the existing existence check, `OpenFile` and launchable-file guard.

## Research

### Relevant code

- `cmd/hivegui/frontend/src/lib/file-links.ts` — `findPathCandidates`
  (tokenises a line; `looksLikePath` returns false for any token with
  `://`, which is why a bare `file://` URL is dropped) and `parseFileUri`
  (already turns an OSC 8 `file://` URI into a local path: rejects remote
  hosts and the `file:////host` UNC smuggle, percent-decodes, strips the
  leading `/` from `/C:/…`). Both pure, unit-tested.
- `cmd/hivegui/frontend/src/app/file-link-provider.ts` — the xterm link
  provider. Sends each candidate's `path` to `ResolveFilePaths` (underline
  only if it exists), activates with `openFileLink` (⌘ / ⇧⌘ gesture →
  `OpenFile`). Links carry `hiveFile: true`, so `isFileLinkTarget` already
  keeps session-term's mouse-protocol workaround from swallowing a plain
  click. Needs no change if candidates carry the decoded path.
- `cmd/hivegui/frontend/src/app/session-term.ts:418-512` — OSC 8
  `linkHandler` (file URIs → `parseFileUri` → `openFileLink`) and the
  `WebLinksAddon`, whose default regex matches only `https?://`, so there
  is no overlap with a new `file://` candidate.
- `cmd/hivegui/file_open.go` / `file_open_guard.go` — `OpenFile`
  re-resolves, rejects network/device paths, resolves symlinks safely,
  reveals anything `isLaunchable`. `.html` is not launchable, so it opens
  in the default browser. No Go change needed.
- Tests: `test/unit/file-links.test.ts`, `test/dom/file-link-provider.test.ts`.

### Constraints

- Go stays the authority; the frontend only produces candidates.
- `README.md:449` keybind row and `site/features.json:45` blurb describe
  ⌘-click on file paths; extend both to mention `file://` URLs.

### Prior lessons

- No prior lessons matched.
- Decision records: none apply (`hs-decision list` printed nothing).

### Conventions card

- Build: `./build.sh`; tests: `scripts/test.sh` (layers `go · unit · dom · e2e`);
  lint/format: `npx biome ci .` in `cmd/hivegui/frontend`; `npm run typecheck`
  (needs `./scripts/ci-bootstrap.sh` in a fresh worktree).
- TDD: every behaviour change ships with its test.
- User-visible change → `.changesets/<slug>.md`; a feature → `site/features.json`
  entry with `since: "Unreleased"`; keep README keybinds table current.
- Never edit `CHANGELOG.md` or `docs/product-specs/index.md`.

## Approach

In `findPathCandidates`, after trimming punctuation and the `:line:col`
suffix, a token matching `/^file:\/\//i` (a real `file://` URL — not
`file:main.go` or `file:/tmp/x`, which `new URL` would also accept and
turn into a wrong absolute path) is handed to `parseFileUri`. Parsing
happens on the token *after* the position strip, so `file:///x.ts:12:5`
opens `/x.ts` at 12:5, and `#frag` / `?q` fall away in URL parsing. A non-null result becomes a candidate whose `path` is the
decoded local path and whose offsets cover the whole URL; null (remote
host, UNC, garbage) drops it. Every other token keeps the `looksLikePath`
rule. Query and fragment fall away because `parseFileUri` reads only the
URL's pathname.

Why here rather than a second link provider or a `WebLinksAddon` regex:
the candidate then inherits, with zero new code, the batched existence
check, memoisation, wrapped-line cell mapping, the ⌘/⇧⌘ gesture, the
plain-click exemption and the Go guard. A second provider would duplicate
all of that; routing through `OpenURL` would need a new Go scheme and
bypass the guard.

### Files to change

1. `cmd/hivegui/frontend/src/lib/file-links.ts` — `file://` branch in
   `findPathCandidates`; update the module comment and the `looksLikePath`
   `://` comment (other schemes stay with the web-links addon / ignored).
2. `cmd/hivegui/frontend/test/unit/file-links.test.ts` — new cases (below);
   the existing "ignores URLs and flags" case keeps asserting http(s) is ignored.
3. `cmd/hivegui/frontend/test/dom/file-link-provider.test.ts` — provider case.
4. `README.md` — extend the ⌘-click file-path keybind row.
5. `site/features.json` — extend the existing "Click a file path to open it"
   blurb (spec 449's shipped entry) rather than adding a duplicate feature.
6. `cmd/hivegui/frontend/test/e2e/file-links.spec.ts` — two cases (below).

### New files

- `.changesets/597-file-url-links.md` — `type: added`, `bump: minor`.

### Tests

`test/unit/file-links.test.ts`, `describe('findPathCandidates')`:
- `it('turns a plain-text file:// URL into its local path')` —
  `open file:///tmp/report.html now` → path `/tmp/report.html`, offsets
  cover `file:///tmp/report.html`.
- `it('decodes, accepts localhost and Windows drive file URLs')` —
  `file:///tmp/a%20b.html` → `/tmp/a b.html`; `file://localhost/tmp/x.html`
  → `/tmp/x.html`; `file:///C:/x/page.html` → `C:/x/page.html`; `FILE:///tmp/x`.
- `it('drops file URLs for another host or a UNC path')` —
  `file://evil.example.com/x.html` and `file:////host/share/x` yield no candidate.
- `it('strips prose punctuation, query and fragment from a file URL')` —
  `(file:///tmp/x.html#top).` → path `/tmp/x.html`, end excludes `).`;
  `file:///tmp/x.html?a=1` → `/tmp/x.html`.
- `it('keeps a position suffix on a file URL')` — `file:///tmp/x.ts:12:5`
  → path `/tmp/x.ts`, line 12, col 5.
- `it('needs the // of a real file URL')` — `file:main.go` and
  `file:/tmp/x` yield no candidate with a `file:`-derived path (no
  `/tmp/x`, no `/main.go`).
- `it('still ignores every other scheme')` — `ftp://x/y.html`,
  `vscode://file/tmp/x`, `https://e.com/a.html` yield nothing.

`test/dom/file-link-provider.test.ts`, `describe('createFileLinkProvider')`:
- `it('underlines a plain-text file:// URL and opens its decoded path')` —
  line containing `file:///tmp/a%20b.html`; asserts `ResolveFilePaths` got
  `['/tmp/a b.html']`, the link range covers the full URL, and ⌘-activate
  calls `OpenFile(base, '/tmp/a b.html', 0, 0, false)` and not `OpenURL`.
- `it('never asks Go about a remote-host file URL')` — `ResolveFilePaths`
  not called for `file://evil.example.com/x.html`.

`test/e2e/file-links.spec.ts` (Wails mock):
- `test('a plain-text file:// URL opens its file on cmd-click only')` —
  write `file:///tmp/report.html` as plain text; plain click records no
  `OpenFile`; ctrl/⌘-click records `OpenFile('/tmp/report.html', …)` and
  no `OpenURL`.
- `test('an OSC 8 file link whose text is the URL opens once')` — OSC 8
  `file:///tmp/report.md` with visible text equal to the URI; one
  ⌘-click records exactly one `OpenFile`. xterm's linkifier activates a
  single link per click, taking the earliest-registered provider that
  matches (OscLinkProvider, built in) — this pins that.

Existing `isFileLinkTarget` / `openFileLink` tests already cover the
plain-click and modifier rules for `hiveFile` links; the launchable reveal
is covered by spec 449's Go guard tests and is unchanged.

## Verification

- `cd cmd/hivegui/frontend && npx vitest run test/unit/file-links.test.ts test/dom/file-link-provider.test.ts`
  — the URL→path, decode, localhost, drive and position cases fail on
  today's code (`looksLikePath` rejects `://`); the `file:main.go` and
  other-scheme cases fail on an over-broad branch.
- `cd cmd/hivegui/frontend && CI=1 npx playwright test test/e2e/file-links.spec.ts`
- `scripts/test.sh unit dom` and `npx biome ci .` and `npm run typecheck`.
- `scripts/test.sh go` (sanity; no Go change).
- Manual-equivalent: `wails dev` + Playwright against `localhost:34115`,
  print `file://$PWD/x.html` in a session, assert the provider returns a link.

### Risks

- A file URL containing an unencoded space is split at the space — same
  rule as paths; accepted.
- `file:///x.ts:12` — position suffix is stripped before parsing, so it
  opens at line 12 in the editor. Intentional, matches paths.
- Runaway: none; candidates still pass `maxResolveCandidates` and the
  existing per-line bounds.

## Second opinion

Independent reviewer (hs-reviewer subagent), two rounds.

- Round 1: **revise**, confidence 7, 4 must-fix items, all applied. They were: tighten the trigger to `file://` (a bare `file:main.go` would have resolved to `/main.go`), test the position-strip ordering, add tests that other schemes are still ignored, and pin OSC 8 single activation in e2e.
- Round 2: **approve**, confidence 8, no must-fix items. Nice-to-haves: add a `file:///tmp/x.ts:12.` punctuation case (adopted into the unit tests), and consider `changed` over `added` for the changeset (kept `added`).

## Decision log

- **2026-12-02** — ⌘-click, not plain click, opens a `file://` URL. Why: operator choice; consistent with file paths and OSC 8 file links, keeps plain click for selection.
- **2026-12-02** — No HTML-only allowlist; reuse the spec 449 launchable guard. Why: operator choice; the guard already opens viewable files and reveals runnable ones.
- **2026-12-02** — Extend the shipped features.json entry instead of adding one. Why: same feature (spec 449) grown to a new link form; a second entry would duplicate it. Changeset still `added`/`minor`.
- **2026-12-02** — Plan approved by operator (chat). proposed records: none — no direction-setting decision (reuses the spec 449 guard and gesture).
- **2026-12-02** — Assumption: underline only when the file exists; remote host / UNC refused; `#fragment` and `?query` dropped; percent-encoding decoded.

## Progress

- **2026-12-02** — Spec, issue #597, research done.
- **2026-12-02** — Implemented; unit, dom, e2e, biome, typecheck and ui-lint green. xterm's Linkifier source confirms one activation per cell, earliest-registered provider first (OscLinkProvider), pinned by a real-pointer e2e. PR #598 opened.

## PR convergence ledger
- **2026-12-02 iter 1** — verdict: APPROVE; mergeable: MERGEABLE; findings_hash: empty; threads_open: 0; action: stop; head_sha: 339fceb.

## Gate verdict

- **2026-12-02** — verdict: PASS; phase: —; checks: 14 passed / 0 failed / 0 followups; followups: none; one-line: all 6 success criteria met, 4 non-goals respected, docs accurate, no accepted decision records.
  - 2026-12-02 dimensions:
    - acceptance — PASS — vitest file-links 44/44, e2e file-links 7/7, `go test -run 'Launchable|OpenFile'` ok; no Go diff; DOM test pins remote-host never reaching ResolveFilePaths.
    - non-goals — PASS — modifier gesture untouched, no allowlist, query/fragment dropped, `allowedURL` unchanged.
    - doc accuracy — PASS — changeset schema ok, README row and features.json blurb updated, whats-new test 20/20, CHANGELOG/index untouched.
    - decision records — PASS — `hs-decision check`: 0 rule(s) ok; no accepted records.
  - 2026-12-02 proposed records: none — verdict set no direction
