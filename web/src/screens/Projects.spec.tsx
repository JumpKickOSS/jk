import { screen, waitFor, within } from '@solidjs/testing-library';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Dashboard } from '../core/dashboard';
import { projectId } from '../lib/project-id';
import { FakeDaemon } from '../testing/daemon';
import { openPage } from '../testing/page';
import { record } from '../testing/runs';

let daemon: FakeDaemon;
let page: Dashboard;

beforeEach(() => {
  daemon = new FakeDaemon();
});
afterEach(() => {
  page.dispose();
  vi.unstubAllGlobals();
});

const rows = () => screen.getAllByRole('link', { name: /reliability/ });

it('lists each workspace with its figures, the last at work first', async () => {
  daemon.history = [
    record({ workspace: '/home/me/src/shop', buildNumber: 12, status: 'failed', durationMs: 5000, finishedAt: Date.now() - 120_000 }),
    record({ workspace: '/home/me/src/shop', buildNumber: 11, durationMs: 1000, finishedAt: 4000 }),
    record({ workspace: '/ws/api', buildNumber: 3, durationMs: 800, finishedAt: 3000 }),
  ];
  page = openPage();
  await screen.findByText('shop');
  const [shop, api] = rows();
  expect(shop).toHaveAttribute('href', `#project/${projectId('/home/me/src/shop')}`);
  expect(shop).toHaveTextContent('…/src/shop');
  for (const text of ['12 builds', 'avg 3.0 s', '2m ago', '#12', '50%']) expect(shop).toHaveTextContent(text);
  expect(within(shop as HTMLElement).getByRole('img', { name: 'Failed' })).toBeVisible();
  const bars = within(shop as HTMLElement).getByRole('img', { name: 'The last 2 builds' });
  expect([...bars.querySelectorAll('title')].map((t) => t.textContent)).toEqual(['#11 · success · 1.0 s', '#12 · failed · 5.0 s']);
  for (const text of ['api', '3 builds', '100%']) expect(api).toHaveTextContent(text);
});

it('shows a build as it starts, above the rest', async () => {
  daemon.history = [record({ workspace: '/ws/a' }), record({ workspace: '/ws/b', finishedAt: 2000 })];
  page = openPage();
  await screen.findByText('b');
  expect(rows().map((r) => r.getAttribute('href'))).toEqual(['/ws/a', '/ws/b'].map((d) => `#project/${projectId(d)}`));
  daemon.event({ type: 'job-started', job: 1, seq: 1, verb: 'build', dir: '/ws/b', buildNumber: 5 });
  await waitFor(() => {
    expect(rows()[0]).toHaveAttribute('href', `#project/${projectId('/ws/b')}`);
  });
  expect(within(rows()[0] as HTMLElement).getByRole('img', { name: 'Running' })).toBeVisible();
  expect(rows()[0]).toHaveTextContent('#5');
});

it('says how to begin when nothing was built', async () => {
  page = openPage();
  expect(await screen.findByText(/No projects yet/)).toHaveTextContent('Run jk build in a workspace.');
});
