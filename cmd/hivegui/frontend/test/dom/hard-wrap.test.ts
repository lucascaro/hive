// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Links the running program broke across rows itself. The rows here are
// copied from Claude Code at 80 columns, which cuts the word, moves the
// cursor down and indents, so xterm never flags the row as wrapped.

import { type ILink, type ILinkProvider, Terminal } from '@xterm/xterm';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const files = new Set<string>();
vi.mock('../../src/bridge.js', () => ({
  OpenFile: vi.fn(async () => ''),
  ResolveFilePaths: vi.fn(async (_base: string, c: string[]) =>
    c.map((p) => (files.has(p) ? p : '')),
  ),
}));
vi.mock('../../src/app/dom.js', () => ({ reportFailure: () => () => {} }));

import { ResolveFilePaths } from '../../src/bridge.js';
import { createFileLinkProvider } from '../../src/app/file-link-provider.js';
import {
  createHardWrappedUrlProvider,
  trackWidths,
} from '../../src/app/hard-wrap.js';

const opened: string[] = [];

async function screen(rows: string[], cols = 80): Promise<Terminal> {
  const term = new Terminal({ cols, rows: 30, allowProposedApi: true });
  await new Promise<void>((r) => term.write(rows.join('\r\n'), r));
  return term;
}

function ask(p: ILinkProvider, row: number): Promise<ILink[]> {
  return new Promise((r) => p.provideLinks(row, (l) => r(l ?? [])));
}
const urls = (term: Terminal, row: number) =>
  ask(
    createHardWrappedUrlProvider(term, (u) => opened.push(u)),
    row,
  );
const paths = (term: Terminal, row: number) =>
  ask(
    createFileLinkProvider(term, () => '/base'),
    row,
  );

beforeEach(() => {
  files.clear();
  opened.length = 0;
});

const URL =
  'https://example.com/reports/segment00/segment01/segment02/segment03/segment04/segment05/segment06/segment07/segment08/segment09/segment10/segment11/segment12/segment13?q=end';
const URL_ROWS = [
  '● See https://example.com/reports/segment00/segment01/segment02/segment03/segmen',
  '  t04/segment05/segment06/segment07/segment08/segment09/segment10/segment11/segm',
  '  ent12/segment13?q=end for more details about it.',
];
const PATH =
  'D:/git/hive/cmd/hivegui/frontend/node_modules/@xterm/addon-web-links/src/WebLinkProvider.ts';
const PATH_ROWS = [
  '  File: D:/git/hive/cmd/hivegui/frontend/node_modules/@xterm/addon-web-links/src',
  '  /WebLinkProvider.ts:42 is the one to open now.',
];

describe('URLs broken by the program', () => {
  it.each([1, 2, 3])('links the whole URL from row %i', async (row) => {
    const links = await urls(await screen(URL_ROWS), row);
    expect(links.map((l) => l.text)).toEqual([URL]);
    expect(links[0].range).toEqual({
      start: { x: 7, y: 1 },
      end: { x: 23, y: 3 },
    });
    links[0].activate(new MouseEvent('click'), URL);
    expect(opened).toEqual([URL]);
  });

  it('joins under a list item, whose rest is indented further', async () => {
    const term = await screen([
      '  - item https://example.com/reports/segment00/segment01/segment02/segment03/seg',
      '    ment04/segment05/segment06/segment07/segment08/segment09/segment10/segment11',
      '    /segment12/segment13?q=end',
    ]);
    expect((await urls(term, 2)).map((l) => l.text)).toEqual([URL]);
  });

  it('joins when the row stops one column short of the edge', async () => {
    const term = await screen([
      '  https://example.com/reports/segment00/segment01/segment02/segment03/segment04 ',
      '  /segment05/segment06/segment07/segment08/segment09/segment10/segment11/segmen ',
      '  t12/segment13?q=end',
    ]);
    expect((await urls(term, 1)).map((l) => l.text)).toEqual([URL]);
  });

  it('does not swallow the next word after a URL that ends at the edge', async () => {
    const url = 'https://example.com/report';
    const term = await screen([url.padStart(80), 'and then more']);
    expect(await urls(term, 1)).toEqual([]);
    expect(await urls(term, 2)).toEqual([]);
  });

  it('does not join a URL that stops short of the edge', async () => {
    const term = await screen([
      `https://example.com/${'a'.repeat(50)}`,
      'next',
    ]);
    expect(await urls(term, 1)).toEqual([]);
  });

  it.each(['https://example.com/two', '- next', '2. next'])(
    'does not run on into a new item: %s',
    async (next) => {
      const url = `https://example.com/${'a'.repeat(60)}`;
      expect(await urls(await screen([url, next]), 1)).toEqual([]);
    },
  );

  it('leaves lines xterm wrapped to the web-links addon', async () => {
    expect(await urls(await screen([URL]), 1)).toEqual([]);
  });
});

it('measures a URL in columns, not characters', async () => {
  // 20 columns of ASCII and 36 wide glyphs: 56 characters, 92 columns.
  const url = `https://example.com/${'日'.repeat(36)}`;
  const term = await screen([url.slice(0, 50), url.slice(50)]);
  expect((await urls(term, 1)).map((l) => l.text)).toEqual([url]);
});

describe('paths broken by the program', () => {
  it("asks about the line's own paths before any joined one", async () => {
    await paths(await screen(PATH_ROWS), 1);
    const asked = vi.mocked(ResolveFilePaths).mock.lastCall?.[1];
    expect(asked?.[0]).toBe(PATH.slice(0, PATH.lastIndexOf('/')));
    expect(asked).toContain(PATH);
  });

  it.each([1, 2])('links the whole path from row %i', async (row) => {
    files.add(PATH);
    const links = await paths(await screen(PATH_ROWS), row);
    expect(links.map((l) => l.text)).toEqual([PATH]);
    expect(links[0].range).toEqual({
      start: { x: 9, y: 1 },
      end: { x: 24, y: 2 },
    });
  });

  it('prefers the whole path to a fragment that also exists', async () => {
    files.add(PATH);
    files.add(PATH.slice(0, PATH.lastIndexOf('/')));
    const links = await paths(await screen(PATH_ROWS), 1);
    expect(links.map((l) => l.text)).toEqual([PATH]);
  });

  it('keeps the plain link when the joined text names no file', async () => {
    files.add('src/foo.ts');
    const term = await screen(['src/foo.ts'.padStart(80), 'and then more']);
    expect((await paths(term, 1)).map((l) => l.text)).toEqual(['src/foo.ts']);
  });
});

// Claude Code at 90 columns: it cuts words inside a table column.
const TABLE = [
  '  ┌──────────┬────────────────────────────────────────────────────────────────┬────────┐',
  '  │          │                                                                │ the    │',
  '  │ provider │ D:/git/hive/cmd/hivegui/frontend/node_modules/@xterm/addon-web │ main   │',
  '  │          │ -links/src/WebLinkProvider.ts                                  │ one    │',
  '  ├──────────┼────────────────────────────────────────────────────────────────┼────────┤',
  '  │ url      │ https://example.com/part00/part01/part02/part03/part04/part05/ │ second │',
  '  │          │ part06/part07/part08/part09/part10/part11/part12/part13/pa     │        │',
  '  └──────────┴────────────────────────────────────────────────────────────────┴────────┘',
];
const TABLE_URL =
  'https://example.com/part00/part01/part02/part03/part04/part05/part06/part07/part08/part09/part10/part11/part12/part13/pa';

describe('links broken inside borders', () => {
  it('links a path within its table column only', async () => {
    files.add(PATH);
    const term = await screen(TABLE, 90);
    const [upper] = await paths(term, 3);
    const [lower] = await paths(term, 4);
    expect([upper.text, lower.text]).toEqual([PATH, PATH]);
    expect(upper.range).toEqual({
      start: { x: 16, y: 3 },
      end: { x: 77, y: 3 },
    });
    expect(lower.range).toEqual({
      start: { x: 16, y: 4 },
      end: { x: 44, y: 4 },
    });
  });

  it.each([6, 7])('links a URL in a table column from row %i', async (row) => {
    const links = await urls(await screen(TABLE, 90), row);
    expect(links.map((l) => l.text)).toEqual([TABLE_URL]);
    expect(links[0].range.start).toEqual({ x: 16, y: row });
  });

  it('links a path behind a quote bar', async () => {
    files.add(PATH);
    const term = await screen(
      [
        '  ▎ Open D:/git/hive/cmd/hivegui/frontend/node_modules/@xterm/addon-web-links/src/WebLinkP',
        '  ▎ rovider.ts now.',
      ],
      90,
    );
    expect((await paths(term, 2)).map((l) => l.text)).toEqual([PATH]);
  });

  it('does not join a URL in a box sized to its content', async () => {
    const term = await screen([
      '│ https://example.com/report │',
      '│ finished                   │',
    ]);
    expect(await urls(term, 1)).toEqual([]);
  });
});

describe('links that end exactly at the edge', () => {
  const url = 'https://example.com/'.padEnd(154, 'a');
  const rows = [`  ${url.slice(0, 77)}`, `  ${url.slice(77)}`];

  it.each(['and more', 'then', 'is, however'])(
    'does not add the next word: %s',
    async (next) => {
      const term = await screen([...rows, `  ${next}`]);
      expect((await urls(term, 1)).map((l) => l.text)).toEqual([url]);
      expect((await urls(term, 2)).map((l) => l.text)).toEqual([url]);
      expect(await urls(term, 3)).toEqual([]);
    },
  );

  it('does not add a word to a URL that fits on one row', async () => {
    const short = 'https://example.com/'.padEnd(78, 'a');
    expect(await urls(await screen([`  ${short}`, '  and']), 1)).toEqual([]);
  });

  it('lets the existing file decide for a path', async () => {
    const path = '/tmp/'.padEnd(154, 'b');
    files.add(path);
    const term = await screen([
      `  ${path.slice(0, 77)}`,
      `  ${path.slice(77)}`,
      '  finished',
    ]);
    expect((await paths(term, 1)).map((l) => l.text)).toEqual([path]);
    expect(await paths(term, 3)).toEqual([]);
  });

  it('finds a path that starts below a full row', async () => {
    files.add(`src/${'c'.repeat(100)}`);
    const path = `src/${'c'.repeat(100)}`;
    const term = await screen([
      'word'.padStart(80),
      `  ${path.slice(0, 78)}`,
      `  ${path.slice(78)}`,
    ]);
    expect((await paths(term, 2)).map((l) => l.text)).toEqual([path]);
  });
});

describe('text printed before a resize', () => {
  afterEach(() => vi.useRealTimers());

  async function resized(rows: string[], ...steps: [number, number][]) {
    vi.useFakeTimers({ toFake: ['Date'] });
    const term = await screen([]);
    trackWidths(term);
    await new Promise<void>((r) => term.write(`${rows.join('\r\n')}\r\n`, r));
    for (const [cols, wait] of steps) {
      vi.setSystemTime(Date.now() + wait);
      term.resize(cols, 30);
    }
    return term;
  }

  it('still joins a URL after widening', async () => {
    const term = await resized(URL_ROWS, [120, 5000]);
    expect((await urls(term, 2)).map((l) => l.text)).toEqual([URL]);
  });

  it('still joins after narrowing, when xterm wraps the cut rows', async () => {
    const term = await resized(URL_ROWS, [50, 5000]);
    expect(term.buffer.active.getLine(1)?.isWrapped).toBe(true);
    for (const row of [1, 2, 3, 4, 5]) {
      expect((await urls(term, row)).map((l) => l.text)).toEqual([URL]);
    }
  });

  it('forgets widths the window only passed through', async () => {
    const line = `https://example.com/${'a'.repeat(80)}`; // 100 wide
    const term = await resized([], [100, 5000], [140, 50]);
    await new Promise<void>((r) => term.write(`${line}\r\nfinished`, r));
    expect(await urls(term, 2)).toEqual([]);
  });

  it('measures rows printed since against the new width only', async () => {
    const term = await resized([], [120, 5000]);
    const line = `https://example.com/${'a'.repeat(60)}`; // 80 wide
    await new Promise<void>((r) => term.write(`${line}\r\nfinished`, r));
    expect(await urls(term, 2)).toEqual([]);
  });

  it('keeps old widths when a replay rewrites the buffer', async () => {
    const term = await resized(URL_ROWS, [120, 5000]);
    term.reset();
    await new Promise<void>((r) => term.write(URL_ROWS.join('\r\n'), r));
    expect((await urls(term, 1)).map((l) => l.text)).toEqual([URL]);
  });

  it('joins a path cut at a width it never saw', async () => {
    files.add(PATH);
    const term = await screen(PATH_ROWS, 120);
    expect((await paths(term, 1)).map((l) => l.text)).toEqual([PATH]);
  });

  it('keeps separate lines separate when one is a file itself', async () => {
    for (const f of ['src/', 'README.md', 'src/README.md']) files.add(f);
    const term = await screen(['src/', 'README.md'], 120);
    expect((await paths(term, 2)).map((l) => l.text)).toEqual(['README.md']);
  });
});
