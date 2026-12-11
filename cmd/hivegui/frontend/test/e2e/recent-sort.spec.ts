import { test, expect, type Page } from '@playwright/test';

// Spec 609: the Recent sidebar sort, end to end against the Wails mock.
// The mock's NoteInteraction stamps with a strictly increasing clock and
// broadcasts SESSION_EVENT(interaction), as the daemon does.

const mod = process.platform === 'darwin' ? 'Meta' : 'Control';
const sortChord =
  process.platform === 'darwin' ? 'Meta+Shift+KeyR' : 'Control+Alt+Shift+KeyR';

async function boot(page: Page) {
  await page.goto('/');
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
}

const rowIds = (page: Page) =>
  page.$$eval('#projects .hv-session-row', (els) =>
    els.map((el) => (el as HTMLElement).dataset.sid ?? ''),
  );

test('Recent sort: toggles, reorders on typing only, and persists', async ({
  page,
}) => {
  await boot(page);
  await page.evaluate(() => {
    window.__hive.addSession?.('second');
    window.__hive.addSession?.('third');
  });
  await page.waitForFunction(
    () => document.querySelectorAll('#projects .hv-session-row').length >= 3,
  );

  // Toggle from the palette.
  await page.locator('#app').click({ position: { x: 4, y: 4 } });
  await page.keyboard.press(`${mod}+Shift+p`);
  await page.locator('#command-palette-input').fill('Toggle Sidebar Sort');
  await page.keyboard.press('Enter');
  await expect(page.locator('.recent-list')).toBeVisible();
  await expect(page.locator('#sidebar-sort-btn')).toHaveAttribute(
    'aria-pressed',
    'true',
  );

  // Newest first: the oldest session is the bottom row.
  const before = await rowIds(page);
  const bottom = before.at(-1) ?? '';
  // Clicking (focusing) it does not move it.
  await page.locator(`.hv-session-row[data-sid="${bottom}"]`).click();
  await page.waitForTimeout(150);
  expect(await rowIds(page)).toEqual(before);
  // Typing into it does.
  await page
    .locator('.term-tile.active .xterm-helper-textarea, .xterm-helper-textarea')
    .first()
    .focus();
  await page.keyboard.type('hi');
  await expect.poll(async () => (await rowIds(page))[0]).toBe(bottom);
  await expect(page.locator('.recent-list__heading').first()).toHaveText(
    'Today',
  );

  // The mode survives a reload.
  await page.reload();
  await page.waitForFunction(
    () => document.querySelectorAll('#projects li').length > 0,
  );
  await expect(page.locator('.recent-list')).toBeVisible();

  // ⇧⌘R (Ctrl+Alt+Shift+R elsewhere) switches back.
  await page.locator('#app').click({ position: { x: 4, y: 4 } });
  await page.keyboard.press(sortChord);
  await expect(page.locator('.recent-list')).toHaveCount(0);
  await expect(page.locator('.hv-project-card').first()).toBeVisible();
});

// Criterion 11: the #608 Archived section stays at the bottom of the
// sidebar in Recent, below every Recent row.
test('Recent sort keeps the Archived section at the bottom', async ({
  page,
}) => {
  await page.addInitScript(() =>
    localStorage.setItem('hive.sidebarSort', 'recent'),
  );
  await boot(page);
  await page.evaluate(() => {
    window.__hive.addSession?.('keep-1');
    window.__hive.addSession?.('keep-2');
  });
  await page.waitForFunction(
    () => document.querySelectorAll('#projects .hv-session-row').length >= 3,
  );
  // Archive one, from the palette, so the section has a row to show.
  await page.locator('#projects .hv-session-row').first().click();
  await page.locator('#app').click({ position: { x: 4, y: 4 } });
  await page.keyboard.press(`${mod}+Shift+p`);
  await page.locator('#command-palette-input').fill('Archive Session');
  await page.keyboard.press('Enter');
  const section = page.locator('#archived-sessions-sidebar');
  await expect(section).not.toBeEmpty();
  await expect(page.locator('.recent-list')).toBeVisible();
  const lastRow = await page
    .locator('.recent-list .hv-session-row')
    .last()
    .boundingBox();
  const box = await section.boundingBox();
  if (!lastRow || !box) throw new Error('not laid out');
  expect(box.y).toBeGreaterThanOrEqual(lastRow.y + lastRow.height - 1);
});
