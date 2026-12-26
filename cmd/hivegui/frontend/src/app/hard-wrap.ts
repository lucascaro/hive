// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Rejoining links that the running program broke across rows itself.
//
// When a long line reaches the edge, xterm wraps it and flags the next
// row `isWrapped`. Agents that lay out their own text (Claude Code, for
// one) never get that far: they cut the word at their own width, move
// the cursor down and indent the rest. xterm sees unrelated rows, so
// nothing records that the two halves were one URL or one path.
//
// It has to be guessed, from the shape such a cut leaves: the upper row
// runs to the right edge and the lower one starts with text.

import type { IBufferLine, ILink, ILinkProvider, Terminal } from '@xterm/xterm';

/** Text gathered from buffer rows, with the cell each character is in. */
export interface CellText {
  text: string;
  /**
   * Cell position of each character of `text`, same length as `text`.
   *
   * A cell is not a character: a CJK glyph or an emoji occupies two
   * columns, a combining mark adds a character to the same cell, and a
   * wrapped row restarts at column 1. Deriving (x, y) from the string
   * offset arithmetically — offset % cols — is therefore right only for
   * pure-ASCII lines, and lands the underline on the wrong cells for
   * everything else.
   */
  cells: { x: number; y: number }[];
}

/** Bounds on one reassembly, in rows each way and in characters. */
export const MAX_WRAP_ROWS = 64;
export const MAX_LOGICAL_CHARS = 8192;

/** Append row `y` (0-based) to `out`, one entry per UTF-16 code unit. */
export function appendRow(
  term: Terminal,
  line: IBufferLine,
  y: number,
  out: CellText,
): void {
  const cell = term.buffer.active.getNullCell();
  for (let x = 0; x < line.length; x++) {
    if (!line.getCell(x, cell)) continue;
    // Width 0 is the trailing half of a wide glyph: it holds no
    // characters of its own and must not shift the mapping.
    if (cell.getWidth() === 0) continue;
    const chars = cell.getChars() || ' ';
    // One entry per UTF-16 code unit, not per code point: match offsets
    // come from String.matchAll and index `text` in UTF-16 units. An
    // astral-plane glyph (😀) is one code point but two units, so
    // iterating code points here would leave cells shorter than text
    // and shift every later link's range.
    for (let k = 0; k < chars.length; k++) {
      out.text += chars[k];
      // xterm's buffer ranges are 1-based in both axes.
      out.cells.push({ x: x + 1, y: y + 1 });
    }
  }
}

/** The buffer range of text[start, end), or null if it has no cells. */
export function rangeFor(from: CellText, start: number, end: number) {
  const { cells } = from;
  const first = cells[start];
  // end is exclusive here, inclusive in xterm's range.
  const last = cells[Math.min(end, cells.length) - 1];
  if (!first || !last) return null;
  return { start: first, end: last };
}

/** A row break the program made, at offset `at` of the joined text. */
interface HardBreak {
  at: number;
  /** Columns the program had for text: upper row's end less the indent. */
  room: number;
}

export interface JoinedRows extends CellText {
  breaks: HardBreak[];
}

// How far short of the last column a cut row may stop. Claude Code
// stops at the last column in its replies and one before it in the
// echoed prompt; the extra column is slack.
const EDGE_SLACK = 2;

// A lower row that opens like this starts something new.
const NEW_ITEM =
  /^(?:(?:https?|file):\/\/|[A-Za-z]:[\\/]|\d+[.)]\s|[-*+>•●❯⎿]\s)/i;

interface Row extends CellText {
  /** Whether blanks separate words within the row, ignoring its ends. */
  hasGap: boolean;
  wrapped: boolean;
}

function readRow(term: Terminal, y: number): Row | null {
  const line = term.buffer.active.getLine(y);
  if (!line) return null;
  const row: CellText = { text: '', cells: [] };
  appendRow(term, line, y, row);
  const start = row.text.length - row.text.trimStart().length;
  const text = row.text.trim();
  return {
    text,
    cells: row.cells.slice(start, start + text.length),
    hasGap: /\s/.test(text),
    wrapped: line.isWrapped,
  };
}

// Whether the text may run on from `upper` to `lower`: null when it
// does not, otherwise the room the program had (0 for xterm's own wrap,
// which needs no guessing).
function joint(term: Terminal, upper: Row, lower: Row): number | null {
  if (!upper.text || !lower.text) return null;
  if (lower.wrapped) return 0;
  const end = upper.cells[upper.cells.length - 1].x;
  if (end < term.cols - EDGE_SLACK) return null;
  if (NEW_ITEM.test(lower.text)) return null;
  return end - (lower.cells[0].x - 1);
}

/**
 * readJoinedRows gathers the rows a word touching the given 1-based row
 * could span, dropping the indent at each break. Null when no row break
 * by the program is involved: the ordinary readers cover that.
 *
 * The walk stops at a row with a gap in it, since no single word passes
 * through one.
 */
export function readJoinedRows(
  term: Terminal,
  bufferLineNumber: number,
): JoinedRows | null {
  const hovered = bufferLineNumber - 1;
  const first = readRow(term, hovered);
  if (!first) return null;
  const rows = [first];
  const rooms: number[] = [];

  for (let y = hovered - 1; y >= 0 && rows.length <= MAX_WRAP_ROWS; y--) {
    const upper = readRow(term, y);
    const room = upper && joint(term, upper, rows[0]);
    if (!upper || room === null) break;
    rows.unshift(upper);
    rooms.unshift(room);
    if (upper.hasGap) break;
  }
  for (let y = hovered + 1; rows.length <= 2 * MAX_WRAP_ROWS; y++) {
    const lower = readRow(term, y);
    const room = lower && joint(term, rows[rows.length - 1], lower);
    if (!lower || room === null) break;
    rows.push(lower);
    rooms.push(room);
    if (lower.hasGap) break;
  }
  if (!rooms.some((r) => r > 0)) return null;

  const out: JoinedRows = { text: '', cells: [], breaks: [] };
  rows.forEach((row, i) => {
    if (i > 0 && rooms[i - 1] > 0) {
      out.breaks.push({ at: out.text.length, room: rooms[i - 1] });
    }
    out.text += row.text;
    out.cells.push(...row.cells);
  });
  return out.text.length > MAX_LOGICAL_CHARS ? null : out;
}

/** The program's row breaks that fall inside text[start, end). */
export function breaksWithin(
  joined: JoinedRows,
  start: number,
  end: number,
): HardBreak[] {
  return joined.breaks.filter((b) => b.at > start && b.at < end);
}

// The web-links addon's own pattern, which it does not export, so a
// broken URL ends where an unbroken one would.
const URL_PATTERN =
  /https?:\/\/[^\s"'!*(){}|\\^<>`]*[^\s"':,.!?{}|\\^~[\]`()<>]/gi;

// URL.canParse is missing from the older WebKit webviews.
function parses(uri: string): boolean {
  try {
    new URL(uri);
    return true;
  } catch {
    return false;
  }
}

/**
 * createHardWrappedUrlProvider links http(s) URLs the program broke
 * across rows, and only those. Register it before the web-links addon:
 * the earlier provider wins a cell, and the addon would otherwise claim
 * the first row's fragment and open a truncated URL.
 */
export function createHardWrappedUrlProvider(
  term: Terminal,
  open: (uri: string) => void,
): ILinkProvider {
  return {
    provideLinks(bufferLineNumber, callback) {
      const joined = readJoinedRows(term, bufferLineNumber);
      const links: ILink[] = [];
      for (const m of joined?.text.matchAll(URL_PATTERN) ?? []) {
        if (!joined) break;
        const uri = m[0];
        const start = m.index ?? 0;
        const breaks = breaksWithin(joined, start, start + uri.length);
        // Nothing can confirm a URL the way a stat confirms a path, so
        // ask for evidence: word wrap moves a word that fits on a row
        // down whole and cuts only one that does not. A URL that would
        // have fit just happened to end at the edge, and what follows
        // is the next word.
        if (!breaks.length || breaks.some((b) => uri.length <= b.room)) {
          continue;
        }
        const range = rangeFor(joined, start, start + uri.length);
        if (!range || !parses(uri)) continue;
        links.push({ text: uri, range, activate: () => open(uri) });
      }
      callback(links.length ? links : undefined);
    },
  };
}
