import { rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { edit, expect, dir, jk, open, openProject, row, run, submit, test } from '../page.ts';

const hold = join(dir, 'hold');
test.afterEach(() => {
  rmSync(hold, { force: true });
});

test('the list has the workspace that was built, and how it stands', async ({ page }) => {
  await open(page);
  await expect(page.getByRole('heading', { name: 'Projects' })).toBeVisible();
  await expect(row(page).getByRole('img', { name: 'Success' })).toBeVisible();
  // The token leaves the address at once.
  expect(new URL(page.url()).hash).toBe('');
});

test('without a token there is nothing but how to get one', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByText('Access Denied')).toBeVisible();
  await expect(page.getByRole('listitem')).toHaveCount(0);
});

test('a run shows as it goes on, and what became of it', async ({ page }) => {
  await openProject(page);
  writeFileSync(hold, '');
  edit();
  await submit('test');
  await expect(run(page).getByRole('img', { name: 'Running' })).toBeVisible();
  await expect(run(page).getByRole('progressbar')).toBeVisible();
  rmSync(hold, { force: true });
  await expect(run(page).getByText(/#\d+ Success/)).toBeVisible();
});

test('a run is cancelled from the page', async ({ page }) => {
  await openProject(page);
  writeFileSync(hold, '');
  edit();
  await submit('test');
  await run(page).getByRole('button', { name: 'Cancel this run' }).click();
  await expect(run(page).getByText(/#\d+ Cancelled/)).toBeVisible();
});

test('the Build button builds, and the page follows', async ({ page }) => {
  await openProject(page);
  const before = Number(/#(\d+)/.exec((await run(page).textContent()) ?? '')?.[1]);
  edit();
  await page.getByRole('button', { name: 'Build', exact: true }).click();
  await expect(run(page).getByText(`#${before + 1} Success`)).toBeVisible();
});

test('a failed test says what it expected, and leads to its line', async ({ page }) => {
  const source = join(dir, 'shop', 'shop.go');
  writeFileSync(source, 'package shop\n\n// Total is the price of all.\nfunc Total(a, b int) int { return a - b }\n');
  await jk('test');
  writeFileSync(source, 'package shop\n\n// Total is the price of all.\nfunc Total(a, b int) int { return a + b }\n');
  await openProject(page);
  await expect(run(page).getByText(/#\d+ Failed/)).toBeVisible();
  await expect(run(page).getByText('Total(2, 3) = -1, want 5')).toBeVisible();
  await run(page).getByRole('link', { name: /shop_test\.go:\d+/ }).click();
  const code = page.getByRole('region', { name: 'shop/shop_test.go' });
  await expect(code.locator('[aria-current=location]')).toContainText('t.Fatalf');
  await expect(code.getByRole('note')).toContainText('want 5');
  // In its colours, which come with the grammar.
  await expect(code.getByText('func', { exact: true }).first()).toHaveCSS('color', 'rgb(86, 156, 214)');
});

test('the files of a workspace open from its tree', async ({ page }) => {
  await openProject(page);
  await page.getByRole('link', { name: 'View this codebase' }).click();
  await page.getByRole('button', { name: 'shop' }).click();
  await page.getByRole('link', { name: 'shop.go' }).click();
  await expect(page.getByRole('region', { name: 'shop/shop.go' })).toContainText('func Total');
});

test('the machine and its settings show', async ({ page }) => {
  await open(page, '#status');
  await expect(page.getByRole('heading', { name: 'System administration' })).toBeVisible();
  await expect(page.getByText('daemon.http', { exact: true })).toBeVisible();
});

test.describe('a daemon that restarts', () => {
  test.use({ expected: /ERR_CONNECTION_REFUSED|ERR_INCOMPLETE_CHUNKED|ERR_EMPTY_RESPONSE|ERR_CONNECTION_RESET|503|NetworkError/ });

  test('is taken up again where the page is', async ({ page }) => {
    await openProject(page);
    await page.evaluate(() => Object.assign(window, { same: true }));
    await jk('daemon', 'stop');
    await expect(page.getByText(/offline/i).first()).toBeVisible();
    await jk('daemon', 'start');
    await expect(page.getByText(/offline/i)).toHaveCount(0);
    edit();
    await submit('build');
    await expect(run(page).getByText(/#\d+ Success/)).toBeVisible();
    // The same page, not a new one.
    expect(await page.evaluate(() => 'same' in window)).toBe(true);
  });
});
