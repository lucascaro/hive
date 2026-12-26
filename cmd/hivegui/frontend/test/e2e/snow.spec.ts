// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

// Start from a fresh install, not the suite's stored 'off'.
test.use({ storageState: { cookies: [], origins: [] } });

const MOD = process.platform === 'darwin' ? 'Meta' : 'Control';

async function boot(page: Page, snow?: string, theme = 'hive-dark') {
  await page.addInitScript(
    ([s, t]) => {
      localStorage.setItem('hive.theme', t as string);
      if (s && !localStorage.getItem('hive.snow')) {
        localStorage.setItem('hive.snow', s);
      }
    },
    [snow, theme],
  );
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
}

const blend = (page: Page) =>
  page.locator('.snow').evaluate((el) => getComputedStyle(el).mixBlendMode);

// Sum of the drawn flakes' positions: changes whenever they move.
const drawn = (page: Page) =>
  page.locator('.snow').evaluate((el) => {
    const c = el as HTMLCanvasElement;
    const d = c.getContext('2d')?.getImageData(0, 0, c.width, c.height).data;
    let n = 0;
    if (d) for (let i = 3; i < d.length; i += 4) if (d[i]) n += i;
    return n;
  });

test.describe('festive snow', () => {
  test('is on for the holidays without being asked for', async ({ page }) => {
    await page.clock.install({ time: new Date(2026, 11, 25, 12) });
    await boot(page);
    await expect(page.locator('.snow')).toHaveCount(1);
  });

  test('applies a choice at once and remembers it', async ({ page }) => {
    await page.clock.install({ time: new Date(2026, 6, 1, 12) });
    await boot(page);
    await expect(page.locator('.snow')).toHaveCount(0);

    await page.keyboard.press(`${MOD}+,`);
    await page.locator('#settings-tab-appearance').click();
    await page.locator('#settings-snow').selectOption('always');
    await expect(page.locator('.snow')).toHaveCount(1);

    await page.reload();
    await expect(page.locator('.snow')).toHaveCount(1);

    await page.keyboard.press(`${MOD}+,`);
    await page.locator('#settings-tab-appearance').click();
    await page.locator('#settings-snow').selectOption('off');
    await expect(page.locator('.snow')).toHaveCount(0);
  });

  test('falls, and lets clicks through', async ({ page }) => {
    await boot(page, 'always');
    await expect.poll(() => drawn(page)).toBeGreaterThan(0);
    const before = await drawn(page);
    await expect.poll(() => drawn(page)).not.toBe(before);
    const hit = await page.evaluate(
      () =>
        document.elementFromPoint(innerWidth / 2, innerHeight / 2)?.className,
    );
    expect(hit).not.toBe('snow');
  });

  test('blends to match a dark or light theme', async ({ page }) => {
    await boot(page, 'always', 'hive-dark');
    expect(await blend(page)).toBe('lighten');
    await page.evaluate(() => {
      document.documentElement.dataset.theme = 'hive-light';
    });
    await expect.poll(() => blend(page)).toBe('darken');
  });

  test('starts by itself when the holidays begin', async ({ page }) => {
    await page.clock.install({ time: new Date(2026, 10, 30, 23, 55) });
    await boot(page);
    await expect(page.locator('.snow')).toHaveCount(0);
    await page.clock.fastForward('10:00');
    await expect(page.locator('.snow')).toHaveCount(1);
  });

  test('stops while another window is in front', async ({ page }) => {
    await boot(page, 'always');
    await expect(page.locator('.snow')).toHaveCount(1);
    await page.evaluate(() => {
      document.hasFocus = () => false;
      window.dispatchEvent(new Event('blur'));
    });
    await expect(page.locator('.snow')).toHaveCount(0);
    await page.evaluate(() => {
      document.hasFocus = () => true;
      window.dispatchEvent(new Event('focus'));
    });
    await expect(page.locator('.snow')).toHaveCount(1);
  });

  test('stays off when the system asks for less motion', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await boot(page, 'always');
    await expect(page.locator('.snow')).toHaveCount(0);
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await expect(page.locator('.snow')).toHaveCount(1);
  });

  test('stays inside each terminal, with its own flakes in a grid', async ({
    page,
  }) => {
    await boot(page, 'always');
    await page.evaluate(() => window.__hive.addSession?.('s2'));
    await page.waitForFunction(
      () => (window.__hive.state?.sessions.length ?? 0) >= 2,
    );
    await page.keyboard.press(`${MOD}+g`);
    await expect(page.locator('.term-host.in-grid')).toHaveCount(2);
    // Every canvas sits in a terminal and fills exactly that terminal.
    await expect
      .poll(() =>
        page.evaluate(() =>
          [...document.querySelectorAll<HTMLCanvasElement>('.snow')].map(
            (c) => {
              const b = c.parentElement as HTMLElement;
              return (
                b.matches('.in-grid > .term-body') &&
                c.width > 0 &&
                c.width === b.clientWidth &&
                c.height === b.clientHeight
              );
            },
          ),
        ),
      )
      .toEqual([true, true]);
    const pictures = () =>
      page.evaluate(() =>
        [...document.querySelectorAll<HTMLCanvasElement>('.snow')].map((c) =>
          c.toDataURL(),
        ),
      );
    await expect
      .poll(async () => {
        const [a, b] = await pictures();
        return a !== b;
      })
      .toBe(true);
  });
});
