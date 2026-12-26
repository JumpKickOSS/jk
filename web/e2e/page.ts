import { execFile } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { test as base, expect, type Page } from '@playwright/test';
import { given } from './given.ts';

export { expect };
export const { url, token, jk: executable, dir } = given();

/** Runs jk in the workspace. A run that fails is no error of the test's. */
export function jk(...args: string[]): Promise<string> {
  return new Promise((resolve) => {
    execFile(executable, args, { cwd: dir }, (_, stdout, stderr) => {
      resolve(`${stdout}\n${stderr}`);
    });
  });
}

let edits = 0;
/** Changes a file that the Go workspace's tests are built from, so that they run again. */
export function edit(): void {
  writeFileSync(join(dir, 'shop', 'edited.go'), `package shop\n\nconst edited = ${++edits}${Date.now() % 1000}\n`);
}

/** Starts a job as the page does. */
export async function submit(verb: string): Promise<void> {
  const answer = await fetch(`${url}/api/jobs`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ verb, dir }),
  });
  if (answer.status !== 202) throw new Error(`POST /api/jobs: ${answer.status} ${await answer.text()}`);
}

/**
 * A page that may do nothing wrong: a test fails when the console has an error, which a refusal by
 * the content policy is, when a script throws, or when anything asks another origin for something.
 * `expected` matches the errors that a test means to cause.
 */
export const test = base.extend<{ expected: RegExp | undefined; mistakes: string[]; watch: (page: Page) => void }>({
  expected: [undefined, { option: true }],
  mistakes: async ({ expected }, use) => {
    const mistakes: string[] = [];
    await use(mistakes);
    expect(mistakes.filter((m) => !expected?.test(m))).toEqual([]);
  },
  watch: async ({ mistakes }, use) => {
    await use((page) => {
      page.on('console', (message) => {
        if (message.type() === 'error' || /content security policy/i.test(message.text())) mistakes.push(message.text());
      });
      page.on('pageerror', (error) => mistakes.push(`uncaught: ${error.message}`));
      page.on('request', (request) => {
        if (!request.url().startsWith(`${url}/`) && !/^(data|blob):/.test(request.url())) mistakes.push(`asked another origin: ${request.url()}`);
      });
    });
  },
  page: async ({ page, watch }, use) => {
    watch(page);
    await use(page);
  },
});

/** Opens the page as `jk web` does, at an address of its own. */
export async function open(page: Page, fragment = ''): Promise<void> {
  await page.goto(fragment ? `/${fragment}${fragment.includes('?') ? '&' : '?'}t=${token}` : `/#t=${token}`);
}

/** Opens the workspace's page by its row in the list. */
export async function openProject(page: Page): Promise<void> {
  await open(page);
  await row(page).click();
  await expect(page.getByRole('button', { name: 'Build', exact: true })).toBeVisible();
}

export const row = (page: Page) => page.getByRole('listitem').filter({ hasText: dir.split(/[\\/]/).at(-1) ?? dir });

/** The run at the head of a project's page. */
export const run = (page: Page) => page.getByRole('region', { name: /run$/ });
