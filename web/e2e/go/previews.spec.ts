import type { FrameLocator, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { projectId } from '../../src/lib/project-id.ts';
import { expect, dir, open, test } from '../page.ts';

const files = `#project/${projectId(dir)}/files/`;
const frameOf = (page: Page) => page.frameLocator('iframe[title^="Preview of"]');

/**
 * Presses a link of the document in the frame once the browser has drawn that document, as a person
 * does: until then Edge may hand the press to the page behind the frame.
 */
const follow = async (frame: FrameLocator, name: string) => {
  const link = frame.getByRole('link', { name });
  await expect.poll(() => link.evaluate(() => performance.getEntriesByName('first-contentful-paint').length)).toBe(1);
  await link.click();
};

/** What of the page a document in its frame could have touched. */
const pageItself = (page: Page) =>
  page.evaluate(() => ({
    title: document.title,
    address: window.location.href,
    elements: document.querySelectorAll('body > *').length,
    background: getComputedStyle(document.body).backgroundColor,
    header: document.querySelector('header')?.getBoundingClientRect().height,
    // What is at the corner of the window, over everything.
    top: document.elementFromPoint(3, 3)?.closest('header') !== null,
    owned: 'owned' in window,
  }));

// The browser says what it refused of the README, and that its picture is not there.
const REFUSED = /document's base URI|status of 404/;

test.describe('a README', () => {
test.use({ expected: REFUSED });

test('a hostile README changes nothing outside its frame', async ({ page }) => {
  await open(page, `${files}go.mod`);
  await expect(page.getByRole('region', { name: 'go.mod' })).toBeVisible();
  const before = await pageItself(page);

  await page.getByRole('link', { name: 'README.md' }).click();
  const frame = frameOf(page);
  await expect(frame.getByRole('heading', { name: 'A hostile README' })).toBeVisible();
  await expect(frame.locator('img.diagram')).toBeVisible();
  await expect(frame.getByText('the text after it all')).toBeVisible();
  const address = page.url();
  await follow(frame, 'to the end');
  await expect(frame.getByRole('heading', { name: 'The far end' })).toBeInViewport();
  expect(page.url()).toBe(address);
  expect(await pageItself(page)).toEqual({ ...before, address });

  // The markup that acts is gone; `owned` is what each of its scripts would have set.
  const acting = 'script, style, form, input, button, iframe, meta, base, link, [onerror], [onload], [style]';
  expect(await frame.getByRole('article').evaluate((b, what) => [...b.querySelectorAll(what)].map((e) => e.outerHTML), acting)).toEqual([]);
  expect(page.frames()).toHaveLength(2);
  expect(await page.frames()[1]?.evaluate(() => 'owned' in window)).toBe(false);
});

test('its links and pictures lead into the workspace', async ({ page }) => {
  await open(page, `${files}README.md`);
  const frame = frameOf(page);
  // Its real width: it was drawn, not only asked for.
  await expect.poll(() => frame.getByRole('img', { name: 'the logo' }).evaluate((i: HTMLImageElement) => i.naturalWidth)).toBe(40);
  await expect(frame.getByText('a badge')).toHaveAttribute('title', 'Not shown: https://evil.example/badge.png');
  await expect(frame.getByText('a missing picture')).toHaveClass('no-image');
  await follow(frame, 'the guide');
  await expect(frame.getByRole('heading', { name: 'The guide' })).toBeVisible();
  expect(page.url()).toContain(`/files/docs/guide.md?dir=${encodeURIComponent(dir)}`);
  await follow(frame, 'back up');
  await expect(frame.getByRole('heading', { name: 'A hostile README' })).toBeVisible();
});

});

test.describe('the walls behind the cleaning', () => {
  // Each of these is a refusal, which the browser reports.
  test.use({ expected: /content security policy|sandbox|cross-origin|Failed to fetch|Refused|chrome-error|CORS/i });

  test('hold for a script that got into the frame', async ({ page }) => {
    await open(page, `${files}docs/guide.md`);
    await expect(frameOf(page).getByRole('heading', { name: 'The guide' })).toBeVisible();
    const inside = page.frames()[1];
    const got = await inside?.evaluate(async () => {
      const tried = async (attempt: () => unknown) => {
        try {
          return `got ${String(await attempt())}`;
        } catch {
          return 'refused';
        }
      };
      document.body.insertAdjacentHTML('beforeend', '<img src="x" onerror="window.owned = 1"><b onclick="window.owned = 1" id="b">b</b>');
      document.getElementById('b')?.click();
      const script = document.createElement('script');
      script.textContent = 'window.owned = 1';
      document.body.append(script);
      await new Promise((resolve) => setTimeout(resolve, 200));
      return {
        origin: window.origin,
        owned: 'owned' in window,
        page: await tried(() => window.parent.document.title),
        storage: await tried(() => window.localStorage.length),
        cookie: await tried(() => document.cookie),
        api: await tried(() => fetch('/api/status')),
        web: await tried(() => fetch('https://evil.example/')),
        window: String(window.open('https://evil.example/')),
        top: await tried(() => {
          if (window.top) window.top.location.href = 'https://evil.example/';
        }),
      };
    });
    expect(got).toEqual({
      origin: 'null', owned: false, page: 'refused', storage: 'refused', cookie: 'refused',
      api: 'refused', web: 'refused', window: 'null', top: 'refused',
    });
    // It cannot take the frame elsewhere either: what it says there would be lost to another origin.
    await inside?.evaluate(() => {
      window.location.href = 'https://evil.example/?all-that-it-read';
    });
    await expect.poll(() => page.frames()[1]?.url()).not.toContain('/preview/frame.html');
    expect(page.url()).toContain('/files/docs/guide.md');
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
  });
});

test('a diagram that never finishes is dropped, its source shown, and the next one drawn', async ({ page }) => {
  // In the renderer's place, one that hangs on the first diagram: what mermaid does with a text it
  // never finishes.
  const real = await (await page.request.get('/preview/diagrams.js')).text();
  await page.route('**/preview/diagrams.js', (route) =>
    route.fulfill({
      contentType: 'text/javascript',
      body: `${real}\n{ const answer = onmessage; onmessage = (e) => { if (e.data.text.includes('forever')) for (;;); answer(e); }; }`,
    }),
  );
  await open(page, `${files}docs/diagrams.md`);
  const frame = frameOf(page);
  await expect(frame.getByText('the text between')).toBeVisible();
  // The page goes on meanwhile.
  await page.getByRole('link', { name: 'go.mod' }).hover();
  await expect(frame.getByRole('note').first()).toHaveText('This diagram could not be drawn: not finished after 5 seconds.');
  await expect(frame.getByText('forever --> and')).toBeVisible();
  await expect(frame.getByRole('img', { name: 'Diagram' })).toHaveCount(1);
  // A diagram that is wrong says so, over its source.
  await expect(frame.getByRole('note')).toHaveCount(2);
  await expect(frame.locator('code').getByText('flowchart nonsense ((')).toBeVisible();
});

test('a diagram file is drawn, and its source is a press away', async ({ page }) => {
  await open(page, `${files}docs/flow.mmd`);
  const picture = frameOf(page).getByRole('img', { name: 'Diagram' });
  await expect.poll(() => picture.evaluate((i: HTMLImageElement) => i.naturalWidth)).toBeGreaterThan(50);
  await page.getByRole('button', { name: 'Source' }).click();
  await expect(page.getByRole('region', { name: 'docs/flow.mmd' })).toContainText(await readFile(`${dir}/docs/flow.mmd`, 'utf8').then((t) => t.split('\n')[1] ?? ''));
  await page.getByRole('button', { name: 'Preview' }).click();
  await expect(picture).toBeVisible();
});
