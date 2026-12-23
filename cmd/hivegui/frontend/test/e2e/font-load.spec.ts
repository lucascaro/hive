// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

const cell = (page: Page) =>
  page.evaluate(() => {
    const host = [...document.querySelectorAll<HTMLElement>('.term-host')].find(
      (h) => h.offsetWidth > 0,
    );
    const rows = host?.querySelector<HTMLElement>('.xterm-screen');
    return rows ? `${rows.style.width} ${rows.style.height}` : 'none';
  });

// The terminals restored at launch open before the bundled font has
// loaded, so they measure their cells in a fallback font.
test('a terminal opened before its font loads takes the font’s size', async ({
  page,
}) => {
  let release = () => {};
  const held = new Promise<void>((r) => {
    release = r;
  });
  await page.route('**/JetBrainsMono-*.woff2*', async (route) => {
    await held;
    await route.continue();
  });
  await page.goto('/', { waitUntil: 'domcontentloaded' });
  await expect.poll(() => cell(page)).not.toBe('none');
  await page.waitForTimeout(300);
  const before = await cell(page);
  release();
  await page.evaluate(() => document.fonts.ready);

  // A terminal opened now measures the real font from the start.
  await page.evaluate((n) => window.__hive.addSession?.(n), 's2');
  const rows = page.locator('#projects .hv-session-row');
  await rows.nth(1).click();
  // 640x432 is 80x24, the size before a terminal is fitted to its tile.
  await expect.poll(() => cell(page)).not.toBe('640px 432px');
  await page.waitForTimeout(300);
  const fresh = await cell(page);
  expect(before, 'the fallback must differ, or this proves nothing').not.toBe(
    fresh,
  );
  await rows.nth(0).click();
  await expect.poll(() => cell(page)).toBe(fresh);
});
