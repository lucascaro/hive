import { test, expect, type Page } from '@playwright/test';
import { bridgeCalls, registerSessionCleanup } from './bridge-sessions.js';

// Spec 609 against a real hived: typing into a session goes GUI →
// NOTE_INTERACTION → the daemon's stamp → SESSION_EVENT(interaction) →
// the Recent list, and focusing it alone moves nothing.

const WS_URL = process.env.WS_BRIDGE_URL;
const createdSessionIds = new Set<string>();
registerSessionCleanup(createdSessionIds);

test.beforeEach(async ({ page }) => {
  await page.addInitScript((url) => {
    window.__WS_BRIDGE_URL = url;
    localStorage.setItem('hive.sidebarSort', 'recent');
  }, WS_URL);
});

const NAMES = ['recent-a', 'recent-b', 'recent-c'];

// The order of this spec's own rows: the daemon is shared across files.
const ownOrder = (page: Page) =>
  page.$$eval(
    '#projects .hv-session-row',
    (els, names) =>
      els
        .map(
          (el) => el.querySelector('.hv-session-row__name')?.textContent ?? '',
        )
        .filter((n) => names.includes(n)),
    NAMES,
  );

test('typing moves a session to the top of the Recent list; focus does not', async ({
  page,
}) => {
  test.skip(!WS_URL, 'WS_BRIDGE_URL not set — globalSetup did not run');
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li.hv-session-row').length >= 1,
    null,
    { timeout: 10000 },
  );
  for (const name of NAMES) {
    await bridgeCalls([
      ['CreateSession', { name, shell: '/bin/bash', cols: 80, rows: 24 }],
    ]);
    // Distinct creation seconds, so the fallback order is defined.
    await page.waitForTimeout(1100);
  }
  await page.waitForFunction(
    (names) =>
      names.every((n) =>
        (window.__hive_state?.sessions ?? []).some((s) => s.name === n),
      ),
    NAMES,
    { timeout: 10000 },
  );
  for (const s of await page.evaluate(
    () => window.__hive_state?.sessions ?? [],
  ))
    if (NAMES.includes(s.name ?? '')) createdSessionIds.add(s.id);

  await expect(page.locator('.recent-list')).toBeVisible();
  await expect
    .poll(() => ownOrder(page))
    .toEqual(['recent-c', 'recent-b', 'recent-a']);

  // Focus alone moves nothing.
  const bottom = page.locator('.hv-session-row').filter({
    has: page.locator('.hv-session-row__name', { hasText: 'recent-a' }),
  });
  await bottom.click();
  await page.waitForTimeout(500);
  expect(await ownOrder(page)).toEqual(['recent-c', 'recent-b', 'recent-a']);

  // Typing does.
  await page.keyboard.type('echo hi');
  await expect
    .poll(() => ownOrder(page), { timeout: 10000 })
    .toEqual(['recent-a', 'recent-c', 'recent-b']);
  const stamp = await page.evaluate(
    () =>
      (window.__hive_state?.sessions ?? []).find((s) => s.name === 'recent-a')
        ?.last_interaction ?? 0,
  );
  expect(stamp).toBeGreaterThan(0);

  // Criterion 6: a GUI reload rebuilds the same order and headings from
  // the daemon's stamps.
  const headingOf = (name: string) =>
    page
      .locator('.recent-list__section')
      .filter({
        has: page.locator('.hv-session-row__name', { hasText: name }),
      })
      .getAttribute('data-bucket');
  const headingsBefore = await Promise.all(NAMES.map(headingOf));
  await page.reload();
  await expect(page.locator('.recent-list')).toBeVisible();
  await expect
    .poll(() => ownOrder(page), { timeout: 10000 })
    .toEqual(['recent-a', 'recent-c', 'recent-b']);
  expect(await Promise.all(NAMES.map(headingOf))).toEqual(headingsBefore);
});
