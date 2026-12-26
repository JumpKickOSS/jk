import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { BrowserContext, Page } from '@playwright/test';
import { edit, expect, jk, open, openProject, run, submit, test, token, url } from '../page.ts';
import { given } from '../given.ts';

const GONE = /ERR_CONNECTION_REFUSED|ERR_INCOMPLETE_CHUNKED|ERR_EMPTY_RESPONSE|ERR_CONNECTION_RESET|503|NetworkError/;
test.use({ expected: GONE });

test('an open tab moves to the new page after an update, and keeps its place and its token', async ({ page }) => {
  // The page of the jk before: its stylesheet has another name, which this jk does not serve.
  const now = await (await page.request.get('/')).text();
  const style = /\/assets\/index-[\w-]+\.css/.exec(now)?.[0] ?? '';
  const before = style.replace('index-', 'index-before-');
  await page.route(`${url}/`, (route) => route.fulfill({ contentType: 'text/html', body: now.replace(style, before) }), { times: 1 });
  await page.route(`**${before}`, async (route) => route.fulfill({ contentType: 'text/css', body: await (await page.request.get(style)).text() }));
  const stylesheet = page.locator('link[rel=stylesheet][href^="/assets/index-"]');

  // While the old jk runs, its page is the one it serves.
  await page.route(`${url}/`, (route) => (route.request().isNavigationRequest() ? route.fallback() : route.fulfill({ body: now.replace(style, before) })));
  await openProject(page);
  await expect(stylesheet).toHaveAttribute('href', before);
  await jk('daemon', 'stop');
  await page.unroute(`${url}/`);
  await jk('daemon', 'start');

  await expect(stylesheet).toHaveAttribute('href', style);
  edit();
  await submit('build');
  await expect(run(page).getByText(/#\d+ Success/)).toBeVisible();
  expect(page.url()).toMatch(/#project\//);
  expect(page.url()).not.toContain(token);
});

test.describe('installed', () => {
  let context: BrowserContext;
  let page: Page;
  let profile: string;
  test.beforeEach(async ({ playwright, watch }) => {
    // A profile on disk: a private window installs nothing.
    profile = await mkdtemp(join(tmpdir(), 'jk-web-profile-'));
    const { name, path } = given().browser;
    context = await playwright[name].launchPersistentContext(profile, { executablePath: path, baseURL: url, serviceWorkers: 'allow' });
    page = context.pages()[0] ?? (await context.newPage());
    watch(page);
  });
  test.afterEach(async () => {
    await context.close();
    await rm(profile, { recursive: true, force: true });
  });

  /** Everything the page's worker keeps, as addresses and as text. */
  const kept = () =>
    page.evaluate(async () => {
      const all: { url: string; text: string }[] = [];
      for (const name of await caches.keys()) {
        const cache = await caches.open(name);
        for (const request of await cache.keys()) all.push({ url: request.url, text: (await (await cache.match(request))?.text()) ?? '' });
      }
      return all;
    });
  const workerReady = () => page.evaluate(async () => (await navigator.serviceWorker.ready).active?.scriptURL);

  test('the browser finds nothing against installing it', async ({ browserName }) => {
    test.skip(browserName !== 'chromium', 'only Chromium says');
    await open(page);
    expect(await workerReady()).toBe(`${url}/sw.js`);
    const devtools = await context.newCDPSession(page);
    const { errors } = await devtools.send('Page.getAppManifest');
    expect(errors).toEqual([]);
    const { installabilityErrors } = await devtools.send('Page.getInstallabilityErrors');
    expect(installabilityErrors).toEqual([]);
  });

  test('it keeps its own files alone, never an answer or the token, and opens while no daemon runs', async () => {
    await openProject(page);
    await workerReady();
    // Once more, now through the worker: everything the page reads passes it by.
    await openProject(page);
    await page.getByRole('link', { name: 'Admin' }).click();
    await expect(page.getByText('daemon.http', { exact: true })).toBeVisible();
    const files = await kept();
    expect(files.length).toBeGreaterThan(5);
    for (const { url: address, text } of files) {
      expect(address).toMatch(new RegExp(`^${url}/(assets/[\\w.-]+)?$`));
      expect(text.includes(token), address).toBe(false);
    }

    await jk('daemon', 'stop');
    await page.goto('about:blank');
    await open(page);
    await expect(page.getByRole('navigation', { name: 'Main' })).toBeVisible();
    await jk('daemon', 'start');
    await open(page);
    await expect(page.getByRole('listitem').first()).toBeVisible();
  });
});
