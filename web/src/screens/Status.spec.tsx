import { screen, waitFor, within } from '@solidjs/testing-library';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { Dashboard } from '../core/dashboard';
import { FakeDaemon } from '../testing/daemon';
import { openPage } from '../testing/page';

let daemon: FakeDaemon;
let page: Dashboard;
const MIB = 1 << 20;

beforeEach(() => {
  daemon = new FakeDaemon();
  daemon.answer = ({ path }) =>
    path === '/api/config'
      ? new Response(
          JSON.stringify({
            path: '/home/me/.jk/config.toml',
            rows: [
              { key: 'daemon.http', default: 'true', value: 'false', overridden: true },
              { key: 'build.jobs', default: 'auto', value: 'auto', overridden: false },
            ],
          }),
        )
      : undefined;
});
afterEach(() => {
  page.dispose();
  vi.unstubAllGlobals();
});

const panel = (name: string) => screen.findByRole('region', { name });
const figure = (label: string) => screen.getByText(label).closest('div')?.querySelector('dd');

it('shows the machine and the daemon, and follows the stream without asking', async () => {
  page = openPage('#status');
  expect(await panel('host cpu')).toHaveTextContent('25% · 1.3 load');
  expect(await panel('host ram')).toHaveTextContent('50% · 8.0 GiB used');
  expect(figure('version')).toHaveTextContent('0.75.0');
  expect(figure('pid')).toHaveTextContent('4711');
  expect(await panel('memory budget')).toHaveTextContent('0 MiB leased / 4096 MiB budget');
  expect(await panel('daemon rss')).toHaveTextContent('128 MiB');
  expect(screen.queryByRole('region', { name: 'pack hosts' })).toBeNull();
  await panel('configuration');

  const asked = daemon.asked.length;
  const status = daemon.status();
  daemon.send({
    type: 'status',
    ...status,
    activeRequests: 3,
    host: { ...status.host, cpuLoad: 0.98, availableMemoryBytes: 2 ** 34 * 0.08 },
    memory: { ...status.memory, leasedBytes: 2 ** 30 },
    jobs: [
      { dir: '/w', job: 1, since: 0, state: 'live', verb: 'build' },
      { dir: '/w', job: 2, since: 0, state: 'queued', verb: 'test' },
    ],
    workers: { busy: 2, idle: 1, rssBytes: 300 * MIB },
    packs: [{ pack: 'java', state: 'busy', pid: 99, rssBytes: 200 * MIB }],
  });
  await waitFor(() => {
    expect(figure('connections')).toHaveTextContent('3');
  });
  expect(figure('builds running')).toHaveTextContent('1');
  expect(screen.getByRole('meter', { name: 'Host CPU' })).toHaveAttribute('aria-valuenow', '98');
  expect(screen.getByRole('meter', { name: 'Host CPU' }).firstElementChild).toHaveClass('bg-error');
  expect(screen.getByRole('meter', { name: 'Host RAM' }).firstElementChild).toHaveClass('bg-warn');
  expect(screen.getByRole('meter', { name: 'Memory leased' })).toHaveAttribute('aria-valuenow', '25');
  const hosts = await panel('pack hosts');
  expect(hosts).toHaveTextContent('workers 2 busy · 1 idle · 300 MiB');
  expect(hosts).toHaveTextContent('java · busy · pid 99 · 200 MiB');
  expect(daemon.asked).toHaveLength(asked);
});

it('lists the settings, and what the file sets of them', async () => {
  page = openPage('#status');
  const settings = await screen.findByRole('region', { name: 'Configuration values' });
  const [, set, unset] = within(settings).getAllByRole('row');
  expect([...(set?.children ?? [])].map((c) => c.textContent)).toEqual(['daemon.http', 'true', 'false']);
  expect([...(unset?.children ?? [])].map((c) => c.textContent)).toEqual(['build.jobs', 'auto', '']);
  expect(await panel('configuration')).toHaveTextContent('/home/me/.jk/config.toml');
});

it('says why the file of settings cannot be read', async () => {
  daemon.answer = () => new Response(JSON.stringify({ path: '/c.toml', parseError: 'line 3: no value', rows: [] }));
  page = openPage('#status');
  expect(await screen.findByText('line 3: no value')).toBeVisible();
});
