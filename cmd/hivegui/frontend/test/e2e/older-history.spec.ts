// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

// #257: an attach carries the newest 500 lines. Scrolling to the top of
// them loads the rest, and leaves the reader on the line they were on.

const emit = (page: Page, from: number, to: number, replay: boolean) =>
  page.evaluate(
    ([a, b, r]) => {
      const id = window.__hive.state?.sessions[0]?.id ?? '';
      const event = (kind: string) =>
        window.__hive.emit('pty:event', id, JSON.stringify({ kind }));
      let text = '';
      for (let i = a; i <= b; i++) text += `line ${i}${i < b ? '\r\n' : ''}`;
      if (r) event('scrollback_replay_begin');
      window.__hive.emit('pty:data', id, btoa(text));
      if (r) event('scrollback_replay_done');
    },
    [from, to, replay] as const,
  );

const topLine = (page: Page) =>
  page.evaluate(() => {
    const st = [
      ...(window.__hive_state?.terms?.values() ?? []),
    ][0] as unknown as {
      term: import('@xterm/xterm').Terminal;
    };
    const buf = st.term.buffer.active;
    return buf.getLine(buf.viewportY)?.translateToString(true);
  });

const requests = (page: Page) =>
  page.evaluate(() => window.__hive.replayLog?.length ?? 0);

async function boot(page: Page, lines: number) {
  await page.goto('/');
  await page.waitForSelector('#projects .hv-session-row');
  await page.waitForTimeout(300);
  await emit(page, 5000 - lines, 5000, true);
  await expect.poll(() => topLine(page)).toMatch(/^line 49/);
  await page.locator('.term-host.visible .xterm').click();
}

// One wheel tick to stop following the output, a jump to near the top, and
// the wheel again for the rest: only a real gesture loads older history.
async function wheelToTop(page: Page) {
  await page.mouse.wheel(0, -700);
  await page.waitForFunction(() => {
    const st = [
      ...(window.__hive_state?.terms?.values() ?? []),
    ][0] as unknown as { _followBottom: boolean };
    return !st._followBottom;
  });
  await page.evaluate(() => {
    const st = [
      ...(window.__hive_state?.terms?.values() ?? []),
    ][0] as unknown as { term: import('@xterm/xterm').Terminal };
    st.term.scrollToLine(12);
  });
  for (let i = 0; i < 4; i++) await page.mouse.wheel(0, -700);
}

test('scrolling to the top loads older history and keeps the place', async ({
  page,
}) => {
  await boot(page, 560);
  const before = await requests(page);
  await wheelToTop(page);
  await expect.poll(() => requests(page)).toBe(before + 1);
  const host = page.locator('.term-host.visible');
  await expect(host).toHaveClass(/loading-older/);
  await expect(host.locator('.term-body')).toHaveCSS('opacity', '0');
  const line = await topLine(page);
  expect(line).toMatch(/^line \d+$/);

  await emit(page, 1000, 5000, true);
  await expect(host).not.toHaveClass(/loading-older/);
  expect(await topLine(page)).toBe(line);
  // Covering the terminal must not take the keyboard away from it.
  expect(
    await page.evaluate(() => document.activeElement?.className),
  ).toContain('xterm-helper-textarea');

  // Further up is now the older output, and it is not fetched twice.
  await page.mouse.wheel(0, -700);
  await expect.poll(() => topLine(page)).not.toBe(line);
  const lineNo = async () => Number((await topLine(page))?.slice(5));
  expect(await lineNo()).toBeLessThan(Number(line?.slice(5)));
  await wheelToTop(page);
  await expect.poll(lineNo).toBeLessThanOrEqual(1001);
  expect(await requests(page)).toBe(before + 1);
});

test('a short session has nothing older to load', async ({ page }) => {
  await boot(page, 200);
  const before = await requests(page);
  await wheelToTop(page);
  await page.waitForTimeout(200);
  expect(await requests(page)).toBe(before);
});

// An attach is rendered at the size the session last had, so in a taller
// window part of its 500 lines is on screen and fewer are above it.
test('loads older history when the window shows part of an attach', async ({
  page,
}) => {
  await boot(page, 505);
  const before = await requests(page);
  await wheelToTop(page);
  await expect.poll(() => requests(page)).toBe(before + 1);
});

async function dragScrollbarToTop(page: Page) {
  // Let the click in boot() go stale: the drag has to count by itself.
  await page.waitForTimeout(600);
  await page.locator('.term-host.visible .xterm').hover();
  const box = await page
    .locator('.term-host.visible .scrollbar.vertical .slider')
    .boundingBox();
  if (!box) throw new Error('no scrollbar');
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width / 2, 0, { steps: 10 });
  await page.mouse.up();
}

test('dragging the scrollbar to the top loads older history', async ({
  page,
}) => {
  await boot(page, 560);
  const before = await requests(page);
  await dragScrollbarToTop(page);
  await expect.poll(() => requests(page)).toBe(before + 1);
});

test('new output does not undo a scrollbar drag', async ({ page }) => {
  await boot(page, 200);
  await dragScrollbarToTop(page);
  expect(await topLine(page)).toBe('line 4800');
  await page.waitForTimeout(600);
  await emit(page, 5001, 5020, false);
  await page.waitForTimeout(200);
  expect(await topLine(page)).toBe('line 4800');
});
