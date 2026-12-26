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

import type {
  IBufferLine,
  ILink,
  ILinkProvider,
  IMarker,
  Terminal,
} from '@xterm/xterm';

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
  /** The rows sit between drawn borders, so a link must stay inside. */
  boxed: boolean;
}

/**
 * How much evidence a break needs before the rows are joined.
 *   - `url`: the row was cut at the edge, and the next one does not open
 *     with an ordinary word. Nothing can check a URL afterwards.
 *   - `path`: the row was cut at the edge.
 *   - `loose`: any row break. Only for paths, behind every other answer.
 */
export type JoinMode = 'url' | 'path' | 'loose';

// How far short of the last column a cut row may stop. Claude Code
// stops at the last column in its replies and one before it in the
// echoed prompt; the extra column is slack.
const EDGE_SLACK = 2;

// How far short of the edge a table or box may stop and still count as
// squeezed to fit. A narrower one was sized to its content, so a full
// cell is no sign of a cut. Claude Code's tables stop two short.
const BOX_SLACK = 4;

// A lower row that opens like this starts something new. The escapes are
// the bullets and prompt marks agents print (ui-lint bans the literals).
const NEW_ITEM =
  /^(?:(?:https?|file):\/\/|[A-Za-z]:[\\/]|\d+[.)]\s|[-*+>\u2022\u25cf\u276f\u23bf]\s)/i;

// Words that follow a link in prose. A URL that ends exactly at the edge
// looks the same as one cut there, so the next row's first word is the
// only clue. A real URL's tail is rarely exactly one of these.
const PROSE_WORD =
  /^(?:and|or|but|for|from|to|in|on|at|of|is|are|was|were|has|have|had|will|would|can|could|should|the|this|that|these|those|then|than|there|here|with|without|when|where|which|while|who|if|it|its|as|by|so|not|now|you|your|we|our|they|their|before|after|because|into|also|more|see|via)[.,;:!?)]*(?=\s|$)/i;

// Vertical borders of tables, boxes and quote bars.
const BORDER = /[│┃║▎▌▏]/;

// The widths a terminal had before its current one. A program's cuts
// stay where they were when the terminal is resized, so an old row has
// to be measured against the width it was written for.
interface PastWidth {
  cols: number;
  /** Row the cursor was on when the width ended; null when unknown. */
  until: IMarker | null;
}
const pastWidths = new WeakMap<Terminal, PastWidth[]>();
const MAX_PAST_WIDTHS = 8;
// Dragging a window edge passes through many widths. Only one that
// lasted this long had output worth remembering.
const SETTLED_MS = 1000;

/** Start remembering the widths `term` has had. Call once per terminal. */
export function trackWidths(term: Terminal): void {
  const past: PastWidth[] = [];
  pastWidths.set(term, past);
  let cols = term.cols;
  let since = Date.now();
  term.onResize((size) => {
    if (size.cols === cols) return;
    const now = Date.now();
    if (now - since >= SETTLED_MS) {
      // The alternate screen has no history to mark; the normal one
      // behind it still does, so keep the width without a position.
      const normal = term.buffer.active.type === 'normal';
      const until = normal ? (term.registerMarker(0) ?? null) : null;
      past.push({ cols, until });
      if (past.length > MAX_PAST_WIDTHS) past.shift()?.until?.dispose();
    }
    cols = size.cols;
    since = now;
  });
}

// The widths row `y` may have been written for. The current one always
// counts, because a program may have redrawn old rows since.
function widthsAt(term: Terminal, y: number): number[] {
  const widths = [term.cols];
  if (term.buffer.active.type === 'alternate') return widths;
  for (const { cols, until } of pastWidths.get(term) ?? []) {
    // A replay from the daemon wipes the buffer and its markers but
    // prints the same old rows again, so the position is lost and the
    // width is not.
    if (!until || until.isDisposed) widths.push(cols);
    else if (y < until.line) {
      widths.push(cols);
      break;
    }
  }
  return widths;
}

/** One line of output, or the part of it between two borders. */
interface Lane extends CellText {
  /** First and last buffer rows, 0-based: several if xterm wrapped it. */
  top: number;
  bottom: number;
  /** Columns of the borders on each side, or 0 for none. */
  left: number;
  right: number;
  /** Column of the row's last border, or 0 for none. */
  outer: number;
  /** Whether blanks separate words within the text. */
  hasGap: boolean;
}

function readLanes(term: Terminal, y: number): Lane[] {
  const buf = term.buffer.active;
  let top = y;
  let bottom = y;
  while (top > 0 && buf.getLine(top)?.isWrapped) {
    if (y - --top > MAX_WRAP_ROWS) return [];
  }
  while (buf.getLine(bottom + 1)?.isWrapped) {
    if (++bottom - y > MAX_WRAP_ROWS) return [];
  }
  const all: CellText = { text: '', cells: [] };
  for (let row = top; row <= bottom; row++) {
    const line = buf.getLine(row);
    if (!line) return [];
    appendRow(term, line, row, all);
    if (all.text.length > MAX_LOGICAL_CHARS) return [];
  }

  // A drawn row that xterm had to wrap has lost its columns.
  const borders: number[] = [];
  if (top === bottom) {
    for (let i = 0; i < all.text.length; i++) {
      if (BORDER.test(all.text[i])) borders.push(i);
    }
  }
  const column = (i: number | undefined) =>
    i === undefined ? 0 : all.cells[i].x;
  const lanes: Lane[] = [];
  for (let n = 0; n <= borders.length; n++) {
    const from = n === 0 ? 0 : borders[n - 1] + 1;
    const raw = all.text.slice(from, borders[n]);
    const text = raw.trim();
    const start = from + raw.length - raw.trimStart().length;
    lanes.push({
      text,
      cells: all.cells.slice(start, start + text.length),
      top,
      bottom,
      left: column(borders[n - 1]),
      right: column(borders[n]),
      outer: column(borders[borders.length - 1]),
      hasGap: /\s/.test(text),
    });
  }
  return lanes;
}

// Whether the text may run on from `upper` to `lower`: null when it
// does not, otherwise the room the program had.
function joint(
  term: Terminal,
  upper: Lane,
  lower: Lane,
  mode: JoinMode,
): number | null {
  if (!upper.text || !lower.text || NEW_ITEM.test(lower.text)) return null;
  if (mode === 'url' && PROSE_WORD.test(lower.text)) return null;
  const last = upper.cells[upper.cells.length - 1];
  const indent = lower.cells[0].x - 1;
  // Where the line ended before xterm rewrapped it, if it did.
  const end = (last.y - 1 - upper.top) * term.cols + last.x;
  if (mode === 'loose') return end - indent;

  const widths = widthsAt(term, upper.top);
  const near = (x: number, width: number, slack: number) =>
    x <= width && x >= width - slack;
  if (upper.right) {
    if (!widths.some((w) => near(upper.outer, w, BOX_SLACK))) return null;
    return near(last.x, upper.right - 1, EDGE_SLACK) ? last.x - indent : null;
  }
  if (near(last.x, term.cols, EDGE_SLACK)) return last.x - indent;
  return widths.some((w) => near(end, w, EDGE_SLACK)) ? end - indent : null;
}

/**
 * readJoinedRows gathers, for each column of the given 1-based row, the
 * rows a word touching it could span, dropping the indent at each break.
 * Empty when the program broke nothing here: the ordinary readers cover
 * that.
 *
 * Each walk stops at a row with a gap in it, since no single word passes
 * through one.
 */
export function readJoinedRows(
  term: Terminal,
  bufferLineNumber: number,
  mode: JoinMode,
): JoinedRows[] {
  // A loose walk has no edge to stop it in a plain column of names.
  const reach = mode === 'loose' ? 3 : MAX_WRAP_ROWS;
  const out: JoinedRows[] = [];
  for (const start of readLanes(term, bufferLineNumber - 1)) {
    if (!start.text) continue;
    const beside = (y: number) =>
      y < 0
        ? undefined
        : readLanes(term, y).find(
            (l) => l.left === start.left && l.right === start.right,
          );
    const rows = [start];
    const rooms: number[] = [];
    for (let n = 0; n < reach; n++) {
      const upper = beside(rows[0].top - 1);
      const room = upper ? joint(term, upper, rows[0], mode) : null;
      if (!upper || room === null) break;
      rows.unshift(upper);
      rooms.unshift(room);
      if (upper.hasGap) break;
    }
    for (let n = 0; n < reach; n++) {
      const lower = beside(rows[rows.length - 1].bottom + 1);
      const room = lower
        ? joint(term, rows[rows.length - 1], lower, mode)
        : null;
      if (!lower || room === null) break;
      rows.push(lower);
      rooms.push(room);
      if (lower.hasGap) break;
    }
    if (!rooms.length) continue;

    const joined: JoinedRows = {
      text: '',
      cells: [],
      breaks: [],
      boxed: !!(start.left || start.right),
    };
    rows.forEach((row, i) => {
      if (i > 0) {
        joined.breaks.push({ at: joined.text.length, room: rooms[i - 1] });
      }
      joined.text += row.text;
      for (const c of row.cells) joined.cells.push(c);
    });
    if (joined.text.length <= MAX_LOGICAL_CHARS) out.push(joined);
  }
  return out;
}

// Columns text[start, end) takes on screen. Characters sharing a cell
// count once and a wide glyph twice.
function columnsOf(from: CellText, start: number, end: number): number {
  let columns = 0;
  for (let i = start; i < end; i++) {
    const cell = from.cells[i];
    const next = from.cells[i + 1];
    columns += next && next.y === cell.y ? next.x - cell.x : 1;
  }
  return columns;
}

/** The program's row breaks that fall inside text[start, end). */
export function breaksWithin(
  joined: JoinedRows,
  start: number,
  end: number,
): HardBreak[] {
  return joined.breaks.filter((b) => b.at > start && b.at < end);
}

/**
 * The range to underline for text[start, end) while the given 1-based
 * row is hovered, or null when that row holds none of it.
 *
 * xterm fills a range that spans rows from edge to edge. Between borders
 * that would claim the neighbouring columns, so there the link covers
 * the hovered row's piece only.
 */
export function joinedRange(
  joined: JoinedRows,
  start: number,
  end: number,
  bufferLineNumber: number,
) {
  const piece = joined.cells
    .slice(start, end)
    .filter((c) => c.y === bufferLineNumber);
  if (!piece.length) return null;
  if (!joined.boxed) return rangeFor(joined, start, end);
  return { start: piece[0], end: piece[piece.length - 1] };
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
      const links: ILink[] = [];
      for (const joined of readJoinedRows(term, bufferLineNumber, 'url')) {
        for (const m of joined.text.matchAll(URL_PATTERN)) {
          const uri = m[0];
          const start = m.index ?? 0;
          const end = start + uri.length;
          const breaks = breaksWithin(joined, start, end);
          // Nothing can confirm a URL the way a stat confirms a path, so
          // ask for evidence: word wrap moves a word that fits on a row
          // down whole and cuts only one that does not. A URL that would
          // have fit just happened to end at the edge, and what follows
          // is the next word.
          const width = columnsOf(joined, start, end);
          if (!breaks.length || breaks.some((b) => width <= b.room)) {
            continue;
          }
          const range = joinedRange(joined, start, end, bufferLineNumber);
          if (!range || !parses(uri)) continue;
          links.push({ text: uri, range, activate: () => open(uri) });
        }
      }
      callback(links.length ? links : undefined);
    },
  };
}
