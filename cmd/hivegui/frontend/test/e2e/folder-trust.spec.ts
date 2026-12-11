// SPDX-License-Identifier: GPL-3.0-only
// Copyright (C) 2026 Lucas Caro
// See LICENSE and ADDITIONAL-TERMS.md.

import { test, expect, type Page } from '@playwright/test';

// Spec explicit-folder-trust against the Wails mock: an ACP start in an
// untrusted project shows the once-per-project banner, laid out in the
// viewport, and its Trust action grants the project.

const mod = process.platform === 'darwin' ? 'Meta' : 'Control';

async function boot(page: Page) {
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
}

async function startClaudeAcp(page: Page) {
  await page.keyboard.press(`${mod}+t`);
  const launcher = page.locator('#launcher');
  await expect(launcher).toBeVisible();
  await launcher.locator('.launcher-kind input[value="acp"]').click();
  await launcher.locator('.launcher-item', { hasText: 'Claude' }).click();
}

test('an untrusted ACP start shows the trust banner once, and Trust grants the folder', async ({
  page,
}) => {
  await boot(page);
  await startClaudeAcp(page);

  const banner = page.locator('#folder-trust-banner');
  await expect(banner).toBeVisible();
  await expect(banner).toContainText("isn't trusted");
  // Laid out on screen, and the Trust action is the element actually
  // under the pointer (not covered by a tile or another banner).
  const vp = page.viewportSize();
  const box = await banner.boundingBox();
  expect(box).not.toBeNull();
  expect((box?.y ?? -1) >= 0).toBe(true);
  expect((box?.y ?? 0) + (box?.height ?? 0)).toBeLessThanOrEqual(
    vp?.height ?? 0,
  );
  const trust = banner.getByRole('button', { name: 'Trust folder' });
  const hit = await trust.evaluate((b) => {
    const r = b.getBoundingClientRect();
    const at = document.elementFromPoint(
      r.left + r.width / 2,
      r.top + r.height / 2,
    );
    return !!at && (at === b || b.contains(at));
  });
  expect(hit).toBe(true);

  await trust.click();
  await expect(banner).toBeHidden();
  const calls = await page.evaluate(
    () => window.__hive.bridgeCalls?.('SetProjectFolderTrust') ?? [],
  );
  expect(calls.length).toBe(1);
  expect(calls[0].args[1]).toBe(true);

  // Once per project: a second start in it says nothing more.
  await startClaudeAcp(page);
  await page.waitForTimeout(200);
  await expect(banner).toBeHidden();
});

test('the project editor offers the trust choice, off for a new project', async ({
  page,
}) => {
  await boot(page);
  await page.locator('#new-project-btn').click();
  const box = page.locator('#project-editor-folder-trust');
  await expect(box).toBeVisible();
  await expect(box).not.toBeChecked();
});
