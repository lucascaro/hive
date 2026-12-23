// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

// Layer C: integration smoke for the WebGL context-loss recovery
// path (#190 / #198). The recovery helpers themselves are unit-
// tested in test/unit/renderer-recovery.test.ts — this spec covers
// the missing piece: that a real WEBGL_lose_context event on a real
// xterm canvas, in a real DOM, doesn't throw, doesn't leave the
// terminal mute, and doesn't surface console errors.
//
// We can't meaningfully assert "the pixels look right" in headless
// Chromium without an image diff stack, so we lean on behavioural
// invariants: typing still routes to stdin after the context loss.

async function bootWithSessions(page: Page, count = 2) {
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
  for (let i = 1; i < count; i++) {
    await page.evaluate((n) => window.__hive.addSession?.(n), `s${i + 1}`);
  }
  await page.waitForFunction(
    (n) => (window.__hive.state?.sessions.length ?? 0) >= n,
    count,
  );
  await page.evaluate(() => window.__hive.resetStdin());
}

async function waitForHelperFocus(page: Page, timeout = 2000) {
  await page.waitForFunction(
    () => {
      const ae = document.activeElement;
      return !!ae?.classList?.contains('xterm-helper-textarea');
    },
    null,
    { timeout },
  );
}

// How many pixels of a screenshot stand out from its background (the
// bottom-right pixel). Not an exact comparison: macOS smooths the edges of
// redrawn text slightly differently.
async function ink(
  page: Page,
  png: { toString(encoding: string): string },
): Promise<number> {
  return page.evaluate(async (b64) => {
    const img = new Image();
    img.src = `data:image/png;base64,${b64}`;
    await img.decode();
    const ctx = new OffscreenCanvas(img.width, img.height).getContext('2d');
    if (!ctx) throw new Error('no 2d context');
    ctx.drawImage(img, 0, 0);
    const { data } = ctx.getImageData(0, 0, img.width, img.height);
    const bg = data.slice(-4);
    let n = 0;
    for (let i = 0; i < data.length; i += 4)
      if ([0, 1, 2].some((c) => Math.abs(data[i + c] - bg[c]) > 80)) n++;
    return n;
  }, png.toString('base64'));
}

test.describe('renderer context-loss recovery', () => {
  test('simulated WebGL context loss does not break input or surface errors', async ({
    page,
  }) => {
    const consoleErrors: string[] = [];
    page.on('console', (msg) => {
      if (msg.type() === 'error') consoleErrors.push(msg.text());
    });
    page.on('pageerror', (err) =>
      consoleErrors.push(`pageerror: ${err.message}`),
    );

    await bootWithSessions(page, 1);
    await waitForHelperFocus(page);

    // Try to fire WEBGL_lose_context against the active term's canvas.
    // Headless Chromium DOES expose this extension; if for some reason
    // it isn't available (skipped renderer init, DOM fallback path),
    // skip the test rather than failing — the unit tests still cover
    // the recovery helper's contract.
    const lost = await page.evaluate(() => {
      const canvas =
        document.querySelector<HTMLCanvasElement>(
          '.term-host.active .xterm canvas',
        ) ||
        document.querySelector<HTMLCanvasElement>('.term-host .xterm canvas');
      if (!canvas) return false;
      const gl = canvas.getContext('webgl2') || canvas.getContext('webgl');
      if (!gl) return false;
      const ext = gl.getExtension('WEBGL_lose_context');
      if (!ext) return false;
      ext.loseContext();
      // Restore later so the recovery cycle (dispose → reattach →
      // refresh) has a chance to land cleanly.
      setTimeout(() => {
        try {
          ext.restoreContext();
        } catch {}
      }, 50);
      return true;
    });
    test.skip(!lost, 'WEBGL_lose_context not available in this Chromium build');

    // Give the recovery cycle a moment to settle.
    await page.waitForTimeout(300);
    await waitForHelperFocus(page);

    // Typing still routes — the integration didn't go mute.
    await page.evaluate(() => window.__hive.resetStdin());
    await page.keyboard.type('recover');
    await expect
      .poll(() => page.evaluate(() => window.__hive.stdinText()), {
        timeout: 2000,
      })
      .toContain('recover');

    expect(
      consoleErrors,
      `console errors:\n${consoleErrors.join('\n')}`,
    ).toEqual([]);
  });

  // A GPU process death (driver reset) restores every context by itself,
  // but blanks the glyph atlas the terminals share. Headless Chromium
  // can't lose the process on demand, so do both halves by hand: lose and
  // restore the contexts, and wipe every 2D canvas in between.
  test('text comes back after a GPU reset with several sessions open', async ({
    page,
  }) => {
    await page.addInitScript(() => {
      const seen = new Set<HTMLCanvasElement>();
      const orig = HTMLCanvasElement.prototype.getContext;
      HTMLCanvasElement.prototype.getContext = function (
        this: HTMLCanvasElement,
        ...args: unknown[]
      ) {
        if (args[0] === '2d') seen.add(this);
        return Reflect.apply(orig, this, args);
      } as typeof orig;
      (window as unknown as { __canvases2d: typeof seen }).__canvases2d = seen;
    });
    // Three, because the first terminal can be built before the web font
    // loads and then has an atlas of its own; s2 and s3 share one.
    await bootWithSessions(page, 3);
    await waitForHelperFocus(page);
    for (const name of ['s2', 's3'])
      await page.locator('#projects').getByText(name, { exact: true }).click();
    await page.evaluate(() => {
      for (const s of window.__hive.state?.sessions ?? [])
        window.__hive.emit(
          'pty:data',
          s.id,
          btoa('The quick brown fox jumps over the lazy dog'),
        );
    });
    await page.waitForTimeout(500);

    const tile = page.locator('.term-host.visible .xterm-screen').first();
    const terms = await page.locator('.term-host .xterm canvas').count();
    test.skip(terms < 3, 'WebGL renderer not active in this Chromium build');

    const before = await ink(page, await tile.screenshot());
    const lost = await page.evaluate(async () => {
      const exts = [
        ...document.querySelectorAll<HTMLCanvasElement>(
          '.term-host .xterm canvas',
        ),
      ]
        .map((c) => c.getContext('webgl2')?.getExtension('WEBGL_lose_context'))
        .filter((e) => !!e);
      for (const e of exts) e.loseContext();
      await new Promise((r) => setTimeout(r, 50));
      const all = (
        window as unknown as { __canvases2d: Set<HTMLCanvasElement> }
      ).__canvases2d;
      for (const c of all)
        c.getContext('2d')?.clearRect(0, 0, c.width, c.height);
      let restored = 0;
      document.addEventListener('webglcontextrestored', () => restored++, true);
      for (const e of exts) e.restoreContext();
      while (restored < exts.length)
        await new Promise((r) => setTimeout(r, 20));
      // Long enough for the repaint to reach the screen: comparing sooner
      // can match the frame from before the reset.
      await new Promise((r) => setTimeout(r, 500));
      return exts.length;
    });
    expect(lost).toBeGreaterThanOrEqual(3);

    const after = await ink(page, await tile.screenshot());
    expect(Math.abs(after - before) / before).toBeLessThan(0.1);
  });
});
