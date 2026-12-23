// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

// Only 8 terminals can have a WebGL context (lib/webgl-budget.ts). With
// more sessions than that, the one on screen must be among them.

const SESSIONS = 11;

async function boot(page: Page) {
  // Count contexts from creation until they are lost, like the browser's
  // own cap does.
  await page.addInitScript(() => {
    const live = new Set<WebGL2RenderingContext>();
    const real = HTMLCanvasElement.prototype.getContext;
    HTMLCanvasElement.prototype.getContext = function (
      this: HTMLCanvasElement,
      ...args: unknown[]
    ) {
      const ctx = (real as (...a: unknown[]) => unknown).apply(this, args);
      if (ctx instanceof WebGL2RenderingContext) live.add(ctx);
      return ctx;
    } as typeof real;
    (window as unknown as { liveGl(): number }).liveGl = () =>
      [...live].filter((gl) => !gl.isContextLost()).length;
  });
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
  for (let i = 2; i <= SESSIONS; i++)
    await page.evaluate((n) => window.__hive.addSession?.(n), `s${i}`);
  await page.waitForFunction(
    (n) => (window.__hive.state?.sessions.length ?? 0) >= n,
    SESSIONS,
  );
}

// The shown terminal's renderer. The DOM renderer's row container is
// created only by that renderer.
const shown = (page: Page) =>
  page.evaluate(() => {
    const hosts = [
      ...document.querySelectorAll<HTMLElement>('.term-host'),
    ].filter((h) => h.offsetWidth > 0);
    return hosts.map((h) => ({
      webgl: [...h.querySelectorAll('canvas')].some(
        (c) => c.getContext('webgl2') !== null,
      ),
      dom: h.querySelector('.xterm-rows') !== null,
    }));
  });

const liveGl = (page: Page) =>
  page.evaluate(() => (window as unknown as { liveGl(): number }).liveGl());

test('the terminal on screen gets a WebGL slot, however many are open', async ({
  page,
}) => {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await boot(page);
  const rows = page.locator('#projects .hv-session-row');
  await expect(rows).toHaveCount(SESSIONS);

  // Twice around: the second pass returns to terminals that lost theirs.
  for (let i = 0; i < SESSIONS * 2; i++) {
    await rows.nth(i % SESSIONS).click();
    await expect
      .poll(() => shown(page), { message: `switch ${i}` })
      .toEqual([{ webgl: true, dom: false }]);
    expect(
      await liveGl(page),
      `contexts after switch ${i}`,
    ).toBeLessThanOrEqual(8);
  }
  expect(errors).toEqual([]);
});
