// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { expect, type Page, test } from '@playwright/test';
import type { SessionTerm } from '../../src/app/session-term.js';

const mod = process.platform === 'darwin' ? 'Meta' : 'Control';

async function boot(page: Page) {
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
  await page.waitForFunction(
    () => document.activeElement?.classList?.contains('xterm-helper-textarea'),
    null,
    { timeout: 3000 },
  );
}

test.describe('project editor hints', () => {
  test('shows [enter] save / [esc] cancel and they do what they say', async ({
    page,
  }) => {
    await boot(page);
    await page.keyboard.press(`${mod}+n`);
    const dialog = page.locator('#project-editor');
    await expect(dialog).toBeVisible();
    const hints = dialog.locator('.hv-dialog__hints');
    await expect(hints).toContainText('[enter]');
    await expect(hints).toContainText('save');
    await expect(hints).toContainText('[esc]');
    await expect(hints).toContainText('cancel');

    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();

    await page.keyboard.press(`${mod}+n`);
    await expect(dialog).toBeVisible();
    await dialog.locator('#project-editor-name').fill('hint-check');
    await page.keyboard.press('Enter');
    await expect(dialog).toBeHidden();
  });
});

test.describe('tile attention pulse', () => {
  // vitest cannot see CSS: read the computed style off a probe that
  // matches the real selector.
  async function pulseDuration(page: Page) {
    return page.evaluate(() => {
      const terms = document.getElementById('terms');
      if (!terms) throw new Error('no #terms');
      terms.classList.add('grid');
      const tile = document.createElement('div');
      tile.className = 'term-host in-grid attention';
      terms.appendChild(tile);
      const cs = getComputedStyle(tile);
      const out = { name: cs.animationName, duration: cs.animationDuration };
      tile.remove();
      terms.classList.remove('grid');
      return out;
    });
  }

  test('follows the shared pulse token', async ({ page }) => {
    await boot(page);
    expect(await pulseDuration(page)).toEqual({
      name: 'hive-tile-attention',
      duration: '1.6s',
    });
  });

  test('is off under reduced motion', async ({ page }) => {
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await boot(page);
    expect((await pulseDuration(page)).duration).toBe('0s');
  });
});

test.describe('OSC 8 links', () => {
  /** Draw `text` as a link to `uri`; returns its range for the handler. */
  async function drawLink(page: Page, text: string, uri: string) {
    return page.evaluate(
      async ({ text, uri }) => {
        const app = window.__hive_state;
        const st = app?.terms.get(app.activeId ?? '') as SessionTerm;
        const buf = st.term.buffer.active;
        const y = buf.baseY + buf.cursorY + 1;
        await new Promise<void>((r) =>
          st.term.write(`\x1b]8;;${uri}\x1b\\${text}\x1b]8;;\x1b\\\r\n`, r),
        );
        return {
          start: { x: 1, y },
          end: { x: text.length, y },
        };
      },
      { text, uri },
    );
  }

  async function activate(
    page: Page,
    uri: string,
    range: { start: { x: number; y: number }; end: { x: number; y: number } },
  ) {
    await page.evaluate(
      ({ uri, range }) => {
        const app = window.__hive_state;
        const st = app?.terms.get(app.activeId ?? '') as SessionTerm;
        st.term.options.linkHandler?.activate(
          new MouseEvent('click'),
          uri,
          range,
        );
      },
      { uri, range },
    );
  }

  const opened = (page: Page) =>
    page.evaluate(() => window.__hive.openedUrls?.() ?? []);

  test('hover shows the real target', async ({ page }) => {
    await boot(page);
    const uri = 'https://evil.example/x';
    const range = await drawLink(page, 'https://github.com/a/b', uri);
    await page.evaluate(
      ({ uri, range }) => {
        const app = window.__hive_state;
        const st = app?.terms.get(app.activeId ?? '') as SessionTerm;
        st.term.options.linkHandler?.hover?.(
          new MouseEvent('mousemove'),
          uri,
          range,
        );
      },
      { uri, range },
    );
    await expect(page.locator('#status-text')).toHaveText(uri);
  });

  test('a mismatched text and target asks first', async ({ page }) => {
    await boot(page);
    const uri = 'https://evil.example/x';
    const range = await drawLink(page, 'https://github.com/a/b', uri);
    await activate(page, uri, range);
    const dialog = page.locator('#choice-dialog');
    await expect(dialog).toBeVisible();
    await expect(dialog).toContainText('evil.example');
    expect(await opened(page)).toEqual([]);
    await page.keyboard.press('Escape');
    await expect(dialog).toBeHidden();
    expect(await opened(page)).toEqual([]);

    await activate(page, uri, range);
    await expect(dialog).toBeVisible();
    await page.keyboard.press('Enter');
    await expect.poll(() => opened(page)).toEqual([uri]);
  });

  test('a matching link opens directly', async ({ page }) => {
    await boot(page);
    const uri = 'https://github.com/a/b/pull/1';
    const range = await drawLink(page, 'https://github.com/a/b', uri);
    await activate(page, uri, range);
    await expect.poll(() => opened(page)).toEqual([uri]);
    await expect(page.locator('#choice-dialog')).toBeHidden();
  });

  test('a plain label opens directly', async ({ page }) => {
    await boot(page);
    const uri = 'https://example.com/docs';
    const range = await drawLink(page, 'docs', uri);
    await activate(page, uri, range);
    await expect.poll(() => opened(page)).toEqual([uri]);
  });
});
