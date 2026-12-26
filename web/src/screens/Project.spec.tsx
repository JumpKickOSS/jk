import { fireEvent, screen, waitFor, within } from '@solidjs/testing-library';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Dashboard } from '../core/dashboard';
import { projectId } from '../lib/project-id';
import type { JobEvent } from '../protocol/wire';
import { FakeDaemon } from '../testing/daemon';
import { layOut } from '../testing/layout';
import { openPage } from '../testing/page';
import { record, type EventOf } from '../testing/runs';

let daemon: FakeDaemon;
let page: Dashboard;
const ID = projectId('/w');

beforeEach(() => {
  daemon = new FakeDaemon();
});
afterEach(() => {
  page.dispose();
  vi.unstubAllGlobals();
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const panel = (name: string) => screen.findByRole('region', { name });

/** A job's events, as they come. */
function live(job = 7) {
  let seq = 0;
  const send = (...events: EventOf[]) => {
    daemon.send(...events.map((e) => ({ job, seq: ++seq, ...e }) as JobEvent & Record<string, unknown>));
  };
  send({ type: 'job-started', verb: 'build', dir: '/w', buildNumber: 5 });
  return send;
}

const error = (over: object) => ({ step: 'test', member: 'core', diagnostic: { severity: 'error' as const, message: 'boom', ...over } });

describe('a running build', () => {
  it('shows what it does as it does it, and can be cancelled', async () => {
    const posted: string[] = [];
    daemon.answer = ({ method, path }) => {
      if (method !== 'POST') return undefined;
      posted.push(path);
      return json({ cancelled: true });
    };
    page = openPage(`#project/${ID}`);
    await screen.findByText('v0.75.0');
    const send = live();
    send(
      {
        type: 'plan',
        weight: 10,
        members: [
          { member: 'core', name: 'acme:core', weight: 5, steps: [{ step: 'compile-main', kind: 'k', stage: 'compile' }] },
          { member: 'web', name: 'acme:web', weight: 5 },
        ],
      },
      { type: 'member-started', member: 'core' },
      { type: 'step-started', member: 'core', step: 'compile-main', kind: 'k' },
      { type: 'step-label', member: 'core', step: 'compile-main', text: 'compiling 12 files' },
      { type: 'output', member: 'core', line: '\u001b[33mhello\u001b[0m <b>there</b>' },
      { type: 'progress', done: 4, total: 10 },
      { type: 'downloads', files: 5, settled: 1, bytes: 2048, rows: [{ name: 'lib.jar', bytes: 50, totalBytes: 200 }] },
    );
    const run = await panel('following newest run');
    await waitFor(() => {
      expect(within(run).getByRole('group', { name: 'Workers' })).toHaveTextContent('◎core›Compile›compiling 12 files◎ idle');
    });
    expect(within(run).getByRole('img', { name: 'Running' })).toBeInTheDocument();
    expect(within(run).getByRole('progressbar')).toHaveAttribute('aria-valuenow', '40');
    expect(within(run).getByRole('group', { name: 'Output' })).toHaveTextContent('core › hello <b>there</b>');
    const downloads = within(run).getByRole('group', { name: 'Downloads' });
    for (const text of ['1/5 · 2 KiB', '25%', 'lib.jar', '… 3 more in flight']) expect(downloads).toHaveTextContent(text);
    expect(within(run).getByRole('img', { name: 'core · Compile, running' })).toBeInTheDocument();
    expect(within(run).getByRole('img', { name: 'web · not started, waiting' })).toBeInTheDocument();

    fireEvent.click(within(run).getByRole('button', { name: 'Cancel this run' }));
    await waitFor(() => {
      expect(posted).toEqual(['/api/jobs/7/cancel']);
    });
    send({ type: 'job-finished', outcome: { job: 7, status: 'cancelled', exitCode: 130, durationMs: 4000 } });
    await waitFor(() => {
      expect(run).toHaveTextContent('#5 Cancelled');
    });
    expect(within(run).queryByRole('button', { name: 'Cancel this run' })).toBeNull();
    expect(within(run).queryByRole('group', { name: 'Workers' })).toBeNull();
  });

  it('says that it waits for memory', async () => {
    page = openPage(`#project/${ID}`);
    await screen.findByText('v0.75.0');
    const send = live();
    send({ type: 'hold-started', freeBytes: 1, needBytes: 2 });
    expect(await screen.findByText(/waiting for system memory/)).toBeVisible();
    expect(screen.getByText('On hold 0s')).toBeVisible();
    send({ type: 'hold-ended', heldMs: 5 });
    await waitFor(() => {
      expect(screen.queryByText(/waiting for system memory/)).toBeNull();
    });
  });

  it('says why it could not be cancelled', async () => {
    daemon.answer = () => json({ cancelled: false, note: 'job 7 has finished' });
    page = openPage(`#project/${ID}`);
    await screen.findByText('v0.75.0');
    live();
    fireEvent.click(await screen.findByRole('button', { name: 'Cancel this run' }));
    expect(await screen.findByText('job 7 has finished')).toBeInTheDocument();
  });
});

describe('a finished run', () => {
  const failed = record({
    buildNumber: 8,
    status: 'failed',
    trigger: 'mcp',
    session: 'claude-code 3f9a',
    durationMs: 5500,
    suspendedMs: 1500,
    members: [
      {
        member: 'core',
        name: 'acme:core',
        status: 'failed',
        durationMs: 5000,
        steps: [
          { step: 'compile-main', stage: 'compile', status: 'succeeded', durationMs: 212 },
          { step: 'test', stage: 'test', status: 'failed', durationMs: 1300 },
        ],
      },
      { member: 'web', name: 'acme:web', status: 'skipped', durationMs: 3 },
    ],
    diagnostics: [
      error({
        message: 'expected: "1" but was: "<b>2</b>"',
        test: { container: ['org.acme.CoreTest'], case: 'adds()' },
        exception: 'org.opentest4j.AssertionFailedError',
        location: { file: 'src/test/CoreTest.java', line: 12, col: 5 },
        snippet: { start: 11, lines: ['void adds() {', '  check(1);', '}'] },
      }),
      error({ message: 'the test step failed' }),
    ],
  });

  it('opens on what failed, with a link to the line', async () => {
    daemon.history = [failed];
    page = openPage(`#project/${ID}`);
    const run = await panel('following newest run');
    for (const text of ['#8 Failed', 'built', '2 modules · 1 failed', 'MCP · claude-code 3f9a', 'suspended 1.5 s']) expect(run).toHaveTextContent(text);
    expect(run).toHaveTextContent('4.0 s'); // without the time the machine slept
    for (const text of ['Test failure in core › 1 test failed', 'FAILED CoreTest.adds()', 'Expected: 1', 'But was: <b>2</b>', '12│ check(1);']) {
      expect(run).toHaveTextContent(text);
    }
    expect(run).toHaveTextContent('AssertionFailedError thrown at line 12');
    expect(run).toHaveTextContent('✘ test › test › the test step failed');
    const link = within(run).getByRole('link', { name: 'core/src/test/CoreTest.java:12:5' });
    const note = encodeURIComponent('Expected: 1\nBut was: <b>2</b>');
    expect(link).toHaveAttribute('href', `#project/${ID}/files/core/src/test/CoreTest.java?line=12&col=5&err=true&msg=${note}&dir=%2Fw`);
    // The failed stage is open, the other opens in its place.
    expect(within(run).getByRole('group', { name: 'Steps of Test' })).toBeVisible();
    fireEvent.click(within(run).getByRole('button', { name: 'Compile' }));
    expect(await within(run).findByRole('group', { name: 'Steps of Compile' })).toHaveTextContent('main');
    expect(within(run).queryByRole('group', { name: 'Steps of Test' })).toBeNull();
    expect(within(run).getByText('1 other module')).toBeInTheDocument();
  });

  it('names the tests that failed, which its record only counts', async () => {
    daemon.history = [
      record({ buildNumber: 8, status: 'failed', tests: { total: 3, passed: 2, failed: 1 }, members: [{ member: '.', name: 'shop', status: 'failed' }] }),
    ];
    const pages = [
      { next: 1, events: [] },
      {
        events: [
          { type: 'test-case', member: '.', step: 'test', result: { test: { container: ['shop'], case: 'TestTotal' }, outcome: 'failed', message: 'got 2, want 3', location: { file: 'shop_test.go', line: 7 } } },
        ],
      },
    ];
    daemon.answer = ({ path }) => (path.includes('/details?types=test-case') ? json({ path: '/d', types: ['test-case'], count: 1, ...pages.shift() }) : undefined);
    page = openPage(`#project/${ID}`);
    const run = await panel('following newest run');
    const link = await within(run).findByRole('link', { name: 'shop_test.go:7' });
    expect(link).toHaveAttribute('href', `#project/${ID}/files/shop_test.go?line=7&err=true&msg=got%202%2C%20want%203&dir=%2Fw`);
    expect(run).toHaveTextContent('got 2, want 3');
    expect(daemon.requests(`/api/history/${encodeURIComponent('8@/w')}/details`)).toHaveLength(2);
  });

  it('is pinned by its row, and let go again', async () => {
    daemon.history = [
      record({ buildNumber: 9, commit: 'abc1234', tests: { total: 10, passed: 9, skipped: 1 }, trigger: 'cli' }),
      failed,
    ];
    page = openPage(`#project/${ID}`);
    const table = await panel('build history');
    const [, first, second] = within(table).getAllByRole('row');
    for (const text of ['#9', 'CLI', 'abc1234', '9 / 10', '2.0 s']) expect(first).toHaveTextContent(text);
    expect(second).toHaveTextContent('—');
    fireEvent.click(within(second as HTMLElement).getByText('MCP · claude-code 3f9a'));
    expect(await panel('pinned run')).toHaveTextContent('#8 Failed');
    expect(window.location.hash).toBe(`#project/${ID}/run/8`);
    fireEvent.click(screen.getByRole('link', { name: 'Follow newest' }));
    expect(await panel('following newest run')).toHaveTextContent('#9 Success');
  });

  it('gives all that it printed to who asks', async () => {
    layOut(400);
    daemon.history = [record({ buildNumber: 9, outputLines: 3, outputDropped: 2, members: [{ member: '.', name: 'app', status: 'succeeded' }] })];
    daemon.answer = ({ path }) => {
      if (!path.startsWith(`/api/history/${encodeURIComponent('9@/w')}/details?`)) return undefined;
      const events = ['one', '\u001b[1mtwo\u001b[0m', '<i>three</i>'].map((line) => ({ type: 'output', member: '.', line }));
      return json({ path: '/d', types: ['output'], count: 3, events });
    };
    page = openPage(`#project/${ID}`);
    fireEvent.click(await screen.findByRole('button', { name: 'output · 3 lines' }));
    const log = await screen.findByRole('log', { name: 'Output' });
    await waitFor(() => {
      expect(log).toHaveTextContent('app › oneapp › twoapp › <i>three</i>');
    });
    expect(screen.getByText(/2 lines were not kept/)).toBeVisible();
  });
});

describe('the head of the page', () => {
  it('has the name of the manifest, read again after a build, and never another project’s', async () => {
    daemon.history = [record({ buildNumber: 4 }), record({ buildNumber: 2, workspace: '/other' })];
    let version = '1.0';
    daemon.answer = ({ path }) => (path === '/api/project?dir=%2Fw' ? json({ dir: '/w', name: 'shop', version, workspaceRoot: '/w' }) : undefined);
    page = openPage(`#project/${ID}`);
    expect(await screen.findByRole('heading', { name: 'shop 1.0' })).toBeVisible();
    version = '1.1';
    const send = live();
    send({ type: 'job-finished', outcome: { job: 7, status: 'succeeded', exitCode: 0 } });
    expect(await screen.findByRole('heading', { name: 'shop 1.1' })).toBeVisible();
    window.location.hash = `#project/${projectId('/other')}`;
    expect(await screen.findByRole('heading', { name: 'other' })).toBeVisible();
  });

  it('builds the project, and follows that build', async () => {
    daemon.history = [record({ buildNumber: 4 })];
    const asked = vi.fn(() => json({ job: 8, status: 'detached', exitCode: 0 }, 202));
    daemon.answer = ({ method, path }) => (method === 'POST' && path === '/api/jobs' ? asked() : undefined);
    page = openPage(`#project/${ID}/run/4`);
    await panel('pinned run');
    fireEvent.click(screen.getByRole('button', { name: 'Build' }));
    await waitFor(() => {
      expect(window.location.hash).toBe(`#project/${ID}`);
    });
    expect(asked).toHaveBeenCalledOnce();
  });

  it('says why a build could not start', async () => {
    daemon.history = [record()];
    daemon.answer = ({ method }) => (method === 'POST' ? json({ error: 'the daemon is draining' }, 503) : undefined);
    page = openPage(`#project/${ID}`);
    await panel('following newest run');
    fireEvent.click(screen.getByRole('button', { name: 'Build' }));
    expect(await screen.findByText('Cannot build: the daemon is draining')).toBeInTheDocument();
  });
});
