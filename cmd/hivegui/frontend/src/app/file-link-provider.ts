// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// The xterm link provider behind ⌘-click on a file path.
//
// xterm asks for links on the hovered line only, so the cost is one
// bridge round-trip per line the pointer crosses, and the underline
// appears only for paths Go confirms exist.
//
// Two rules live here rather than in Go, because they are about the
// *gesture*, not the file:
//   - a file link needs the platform modifier (⌘ / Ctrl). A plain
//     click keeps selecting text and positioning the cursor, which is
//     what a click in a terminal has always done.
//   - Shift picks the editor over the OS default handler.

import type {
  IBufferCellPosition,
  IBufferLine,
  IBufferRange,
  ILink,
  ILinkProvider,
  Terminal,
} from '@xterm/xterm';
import { OpenFile, ResolveFilePaths } from '../bridge.js';
import {
  findPathCandidates,
  isFileUri,
  type PathCandidate,
} from '../lib/file-links.js';
import { cmdOrCtrl } from '../lib/platform.js';
import { reportFailure } from './dom.js';
import {
  appendRow,
  breaksWithin,
  type CellText,
  joinedRange,
  MAX_LOGICAL_CHARS,
  MAX_WRAP_ROWS,
  rangeFor,
  readJoinedRows,
} from './hard-wrap.js';

// A link this provider created. session-term.ts's mouse-protocol
// workaround checks for this flag before swallowing a click: URL links
// keep activating on a plain click, file links do not.
export interface HiveFileLink extends ILink {
  hiveFile: true;
}

export function isHiveFileLink(link: unknown): link is HiveFileLink {
  return !!link && (link as HiveFileLink).hiveFile === true;
}

/**
 * True when the link under the cursor activates through openFileLink,
 * and so does nothing without the platform modifier.
 *
 * Two kinds qualify: the links this provider creates, and the OSC 8
 * `file://` links xterm's own OscLinkProvider emits (which
 * linkHandler.activate routes to openFileLink too). session-term.ts's
 * mouse-protocol workaround must not swallow a plain click on either,
 * or the click is lost to selection and click-to-position as well.
 */
export function isFileLinkTarget(
  link: { text?: string; hiveFile?: boolean } | null | undefined,
): boolean {
  return isHiveFileLink(link) || isFileUri(link?.text ?? '');
}

/** True when this mouse event should activate a file link at all. */
export function fileLinkModifier(e: MouseEvent): boolean {
  return cmdOrCtrl(e);
}

/** True when the click asks for the configured editor (⇧⌘-click). */
export function fileLinkEditorModifier(e: MouseEvent): boolean {
  return cmdOrCtrl(e) && e.shiftKey;
}

/**
 * openFileLink is the single activation path for both provider links
 * and OSC 8 `file://` links. Returns false when the gesture was not a
 * file-link gesture, so the caller can leave the event alone.
 */
export function openFileLink(
  e: MouseEvent,
  baseDir: string,
  path: string,
  line?: number,
  col?: number,
): boolean {
  if (!fileLinkModifier(e)) return false;
  OpenFile(baseDir, path, line ?? 0, col ?? 0, fileLinkEditorModifier(e)).catch(
    reportFailure('open file'),
  );
  return true;
}

// xterm wraps a long line across rows, and a path is exactly the kind
// of long token that gets split, so reassemble the logical line.
function readLogicalLine(
  term: Terminal,
  bufferLineNumber: number,
): CellText | null {
  const buf = term.buffer.active;
  // xterm hands provideLinks a 1-based line number.
  const lineAt = (y: number): IBufferLine | undefined => buf.getLine(y);
  const hovered = bufferLineNumber - 1;
  if (!lineAt(hovered)) return null;

  let first = hovered;
  let walked = 0;
  while (first > 0 && lineAt(first)?.isWrapped && walked++ < MAX_WRAP_ROWS) {
    first--;
  }
  let last = hovered;
  walked = 0;
  while (lineAt(last + 1)?.isWrapped && walked++ < MAX_WRAP_ROWS) last++;

  const out: CellText = { text: '', cells: [] };
  for (let y = first; y <= last; y++) {
    const line = lineAt(y);
    if (!line) break;
    appendRow(term, line, y, out);
    // An agent printing a megabyte without a newline would otherwise be
    // walked in full on every hovered row. Past this the line is not
    // plausibly a path any more; give up rather than burn the frame.
    if (out.text.length > MAX_LOGICAL_CHARS) return null;
  }
  return out;
}

interface Located extends PathCandidate {
  range: IBufferRange;
}

function overlaps(a: IBufferRange, b: IBufferRange): boolean {
  const before = (p: IBufferCellPosition, q: IBufferCellPosition) =>
    p.y < q.y || (p.y === q.y && p.x < q.x);
  return !before(a.end, b.start) && !before(b.end, a.start);
}

// Bounds the extra stats one hover costs.
const MAX_JOINED = 20;

// The paths that cross a row break the program made. A row that merely
// ends at the edge looks like a cut one, so every run of consecutive
// rows is tried, longest first, and the existence check picks.
function joinedCandidates(
  term: Terminal,
  bufferLineNumber: number,
  mode: 'path' | 'loose',
): Located[] {
  const out: Located[] = [];
  for (const joined of readJoinedRows(term, bufferLineNumber, mode)) {
    const edges = [0, ...joined.breaks.map((b) => b.at), joined.text.length];
    for (let span = edges.length - 1; span >= 2; span--) {
      for (let i = 0; i + span < edges.length; i++) {
        const text = joined.text.slice(edges[i], edges[i + span]);
        for (const c of findPathCandidates(text)) {
          const start = c.start + edges[i];
          const end = c.end + edges[i];
          if (!breaksWithin(joined, start, end).length) continue;
          if (out.some((o) => o.path === c.path)) continue;
          const range = joinedRange(joined, start, end, bufferLineNumber);
          if (range) out.push({ ...c, range });
          if (out.length >= MAX_JOINED) return out;
        }
      }
    }
  }
  return out;
}

// Every path the hovered line may hold, and the order to prefer them in.
//
// Paths cut at the edge lead: a fragment of one can name a real file too
// (its parent directory, say), and the whole path is the better answer.
// Rows joined without that evidence come last, so they count only where
// no fragment is a file. They cover cuts at a width nobody recorded,
// such as output from before the GUI started.
//
// The line's own paths are still asked about first: Go answers only the
// first 64 of a call, and a guess must not cost a certain one its place.
function candidatesOn(
  term: Terminal,
  bufferLineNumber: number,
): { ask: Located[]; prefer: Located[] } {
  const cut = joinedCandidates(term, bufferLineNumber, 'path');
  const loose = joinedCandidates(term, bufferLineNumber, 'loose').filter(
    (c) => !cut.some((o) => o.path === c.path),
  );
  const plain: Located[] = [];
  const logical = readLogicalLine(term, bufferLineNumber);
  for (const c of logical ? findPathCandidates(logical.text) : []) {
    const range = logical && rangeFor(logical, c.start, c.end);
    if (range) plain.push({ ...c, range });
  }
  return {
    ask: [...plain, ...cut, ...loose],
    prefer: [...cut, ...plain, ...loose],
  };
}

/**
 * createFileLinkProvider builds the provider for one session.
 * getBaseDir is read per call, not captured, so a session that learns
 * its worktree path later still resolves relative paths correctly.
 */
export function createFileLinkProvider(
  term: Terminal,
  getBaseDir: () => string,
): ILinkProvider {
  // Moving the pointer along one row asks for that row's links over and
  // over, and each miss costs an IPC round-trip plus one stat per
  // candidate. Memoise the *answer* per (baseDir, candidate list) so a
  // hover that crosses the same line repeatedly is free.
  //
  // Bounded and short-lived on purpose: a file created or deleted after
  // the answer was cached should start (or stop) underlining without a
  // restart, so entries expire quickly and the map stays small.
  // The in-flight promise is cached, not just the settled answer: the
  // pointer crossing a row asks again within milliseconds, well before
  // the first bridge call returns, and caching only results would fire
  // a duplicate round-trip every time.
  const memo = new Map<string, { at: number; resolved: Promise<string[]> }>();
  const MEMO_TTL_MS = 3000;
  const MEMO_MAX = 64;
  const resolveCached = (
    baseDir: string,
    paths: string[],
  ): Promise<string[]> => {
    const key = `${baseDir}\u0000${paths.join('\u0000')}`;
    const hit = memo.get(key);
    const now = Date.now();
    if (hit && now - hit.at < MEMO_TTL_MS) return hit.resolved;
    const resolved = ResolveFilePaths(baseDir, paths);
    // A rejected lookup must not be cached, or one transient bridge
    // failure suppresses every link on that line for the whole TTL.
    resolved.catch(() => memo.delete(key));
    if (memo.size >= MEMO_MAX) {
      // Oldest insertion first: Map preserves insertion order.
      const oldest = memo.keys().next().value;
      if (oldest !== undefined) memo.delete(oldest);
    }
    memo.set(key, { at: now, resolved });
    return resolved;
  };

  return {
    provideLinks(bufferLineNumber, callback) {
      const baseDir = getBaseDir();
      const { ask, prefer } = candidatesOn(term, bufferLineNumber);
      if (ask.length === 0) {
        callback(undefined);
        return;
      }
      // One batched existence check per hovered line. Anything Go
      // cannot resolve comes back empty and gets no underline —
      // that check is the whole underline rule (spec criterion 1).
      resolveCached(
        baseDir,
        ask.map((c) => c.path),
      )
        .then((resolved) => {
          const links: HiveFileLink[] = [];
          const found = new Set(ask.filter((_, i) => resolved[i]));
          prefer.forEach((c) => {
            if (!found.has(c)) return;
            if (links.some((l) => overlaps(l.range, c.range))) return;
            links.push({
              hiveFile: true,
              text: c.path,
              range: c.range,
              // Underline on hover, but keep the I-beam: the hand
              // cursor promises a plain click does something, and for
              // a file link a plain click deliberately does nothing
              // (it stays selection and click-to-position). xterm
              // defaults both decorations to true when the field is
              // absent, so this has to be stated.
              decorations: { underline: true, pointerCursor: false },
              activate: (e) => {
                openFileLink(e, baseDir, c.path, c.line, c.col);
              },
            });
          });
          callback(links.length ? links : undefined);
        })
        .catch(() => callback(undefined));
    },
  };
}
