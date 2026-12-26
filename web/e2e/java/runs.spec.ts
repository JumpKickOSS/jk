import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { dir, expect, jk, open, openProject, row, run, test } from '../page.ts';

test('the list has the Java workspace', async ({ page }) => {
  await open(page);
  await expect(row(page).getByRole('img', { name: 'Success' })).toBeVisible();
});

test('a failed Java test says what it expected', async ({ page }) => {
  const source = join(dir, 'src/main/java/com/example/Greeter.java');
  const good = readFileSync(source, 'utf8');
  writeFileSync(source, good.replace('Hello', 'Goodbye'));
  await jk('test');
  writeFileSync(source, good);
  await openProject(page);
  await expect(run(page).getByText(/#\d+ Failed/)).toBeVisible();
  await expect(run(page).getByText('Test failure in').first()).toBeVisible();
  await expect(run(page).getByText('Expected:').first()).toBeVisible();
  await expect(run(page).getByText('Hello, World!').first()).toBeVisible();
});
