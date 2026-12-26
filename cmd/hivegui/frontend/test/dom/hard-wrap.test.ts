// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

// Links the running program broke across rows itself. The rows here are
// copied from Claude Code at 80 columns, which cuts the word, moves the
// cursor down and indents, so xterm never flags the row as wrapped.

import { type ILink, type ILinkProvider, Terminal } from '@xterm/xterm';
import { beforeEach, describe, expect, it, vi } from 'vitest';

const files = new Set<string>();
vi.mock('../../src/bridge.js', () => ({
  OpenFile: vi.fn(async () => ''),
  ResolveFilePaths: vi.fn(async (_base: string, c: string[]) =>
    c.map((p) => (files.has(p) ? p : '')),
  ),
}));
vi.mock('../../src/app/dom.js', () => ({ reportFailure: () => () => {} }));

import { createFileLinkProvider } from '../../src/app/file-link-provider.js';
import { createHardWrappedUrlProvider } from '../../src/app/hard-wrap.js';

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

describe('paths broken by the program', () => {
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
