import { fireEvent, screen, waitFor, within } from '@solidjs/testing-library';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Dashboard } from '../core/dashboard';
import { projectId } from '../lib/project-id';
import { FakeDaemon } from '../testing/daemon';
import { layOut } from '../testing/layout';
import { openPage } from '../testing/page';
import { record } from '../testing/runs';

let daemon: FakeDaemon;
let page: Dashboard;
const ID = projectId('/w');

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const TREE: Record<string, object[]> = { '': [{ name: 'src', dir: true }, { name: 'README.md' }], src: [{ name: 'App.java' }, { name: 'data.xyz' }] };
const TEXT: Record<string, string> = {
  'src/App.java': Array.from({ length: 20_000 }, (_, i) => (i === 14_999 ? '  int total = <b>count</b>;' : `// line ${i + 1}`)).join('\n'),
  'src/data.xyz': 'plain <script>alert(1)</script>\nsecond',
};

beforeEach(() => {
  layOut(400);
  daemon = new FakeDaemon();
  daemon.history = [record()];
  daemon.answer = ({ path }) => {
    const url = new URL(path, 'http://x');
    const file = url.searchParams.get('path') ?? '';
    if (url.searchParams.get('dir') !== '/w') return undefined;
    if (url.pathname === '/api/project/tree') return json({ path: file, entries: TREE[file] ?? [] });
    if (url.pathname !== '/api/project/file') return undefined;
    if (file === 'logo.png') return json({ error: 'not text', data: { reason: 'binary', size: 2048 } }, 415);
    const content = TEXT[file];
    return content === undefined
      ? json({ error: 'no such file', data: { reason: 'not-found' } }, 404)
      : json({ path: file, size: content.length, modifiedAt: 1, encoding: 'utf-8', content });
  };
});
afterEach(() => {
  page.dispose();
  vi.unstubAllGlobals();
});

it('opens a file at the line of a failure, with what was said of it', async () => {
  const note = encodeURIComponent('expected: 1\n<img src=x>');
  page = openPage(`#project/${ID}/files/src/App.java?line=15000&col=7&err=true&msg=${note}`);
  const code = await screen.findByRole('region', { name: 'src/App.java' });
  await waitFor(() => {
    expect(code.querySelector('[aria-current=location]')).toHaveTextContent('15000 int total = <b>count</b>;');
  });
  expect(within(code).getByRole('note')).toHaveTextContent('expected: 1 <img src=x>');
  await waitFor(() => {
    expect([...code.querySelectorAll('.decoration-error')].map((e) => e.textContent).join('')).toBe('total');
  });
  // A few of its lines are on the page, whatever its length.
  expect(code.querySelectorAll('[data-index]').length).toBeLessThan(80);
  const files = screen.getByRole('navigation', { name: 'Files' });
  await waitFor(() => {
    expect(within(files).getByRole('link', { name: 'App.java' })).toHaveAttribute('aria-current', 'page');
  });
});

it('colours a file in a language it knows, and shows any other as plain text', async () => {
  page = openPage(`#project/${ID}/files/src/App.java`);
  const code = await screen.findByRole('region', { name: 'src/App.java' });
  await waitFor(() => {
    expect(within(code).getByText('// line 1')).toHaveStyle({ color: '#6A9955' });
  });
  fireEvent.click(await screen.findByRole('link', { name: 'data.xyz' }));
  const plain = await screen.findByRole('region', { name: 'src/data.xyz' });
  expect(within(plain).getByText('plain <script>alert(1)</script>')).not.toHaveAttribute('style', expect.stringContaining('color') as string);
});

it.each([
  ['logo.png', 'This file is not text (2 KiB).'],
  ['gone.txt', /There is no such file/],
])('says why it does not show %s', async (path, says) => {
  page = openPage(`#project/${ID}/files/${path}`);
  expect(await screen.findByText(says)).toBeVisible();
});

it('copies what it shows', async () => {
  const writeText = vi.fn(() => Promise.resolve());
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
  page = openPage(`#project/${ID}/files/src/data.xyz`);
  fireEvent.click(await screen.findByRole('button', { name: 'Copy' }));
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeVisible();
  expect(writeText).toHaveBeenCalledWith(TEXT['src/data.xyz']);
});

it('says so when the line of a link is past the end', async () => {
  page = openPage(`#project/${ID}/files/src/data.xyz?line=9&err=true&msg=boom`);
  expect(await screen.findByText(/Line 9 is no longer there/)).toHaveTextContent('It said: boom');
});

it('draws a document in a frame of no origin, and shows its source on demand or at a line', async () => {
  TEXT['README.md'] = '# Hello';
  page = openPage(`#project/${ID}/files/README.md`);
  const frame = await screen.findByTitle('Preview of README.md');
  expect(frame).toHaveAttribute('sandbox', 'allow-scripts');
  expect(frame).toHaveAttribute('src', '/preview/frame.html');
  fireEvent.click(screen.getByRole('button', { name: 'Source' }));
  expect(await screen.findByRole('region', { name: 'README.md' })).toHaveTextContent('# Hello');
  expect(screen.queryByTitle('Preview of README.md')).toBeNull();
  window.location.hash = `#project/${ID}/files/README.md?line=1`;
  await waitFor(() => {
    expect(screen.getByRole('region', { name: 'README.md' }).querySelector('[aria-current=location]')).toHaveTextContent('# Hello');
  });
});
