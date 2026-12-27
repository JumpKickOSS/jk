import { flush } from 'solid-js';
import { afterEach, beforeEach, describe, expect, it, vi, onTestFinished } from 'vitest';
import type { JobEvent } from '../protocol/wire';
import { FakeDaemon } from '../testing/daemon';
import { record, runningRecord } from '../testing/runs';
import { createDashboard, type Dashboard } from './dashboard';
import { takeToken } from './token';

let daemon: FakeDaemon;
let page: Dashboard;
let seq = 0;

beforeEach(() => {
  daemon = new FakeDaemon();
  seq = 0;
});
afterEach(() => {
  page.dispose();
  vi.unstubAllGlobals();
});

const event = (job: number, fields: { type: JobEvent['type'] } & Record<string, unknown>) => {
  daemon.event({ job, seq: ++seq, ...fields } as JobEvent);
};
const start = (job: number) => {
  event(job, { type: 'job-started', verb: 'build', dir: '/w' });
};
const finish = (job: number) => {
  event(job, { type: 'job-finished', outcome: { job, status: 'succeeded', exitCode: 0 } });
};

async function open(token = 'tok') {
  page = createDashboard(token);
  await see(() => {
    expect(page.state.loaded || page.access().kind !== 'granted').toBe(true);
  });
}

/** Waits for the page to be as `check` says. */
const see = (check: () => void) =>
  vi.waitFor(
    () => {
      flush();
      check();
    },
    { timeout: 5000, interval: 5 },
  );

describe('opening', () => {
  it('asks for the stream, the history and the page it is of once each, and for no status', async () => {
    daemon.history = [record()];
    await open();
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(daemon.asked.map((a) => a.path)).toEqual(['/api/events', '/', '/api/history']);
    expect(page.connection()).toBe('live');
    expect(page.state.status?.version).toBe('0.75.0');
    expect(page.state.runs.map((r) => r.record)).toEqual(['4@/w']);
  });

  it('asks nothing without a token', async () => {
    await open('');
    expect(page.access()).toEqual({ kind: 'denied' });
    expect(daemon.asked).toEqual([]);
  });

  it('is denied with a token the daemon does not take, and opens with the next one', async () => {
    await open('old');
    await see(() => {
      expect(page.access()).toEqual({ kind: 'denied' });
    });
    page.signIn('tok');
    await see(() => {
      expect(page.state.loaded).toBe(true);
    });
    expect(page.access()).toEqual({ kind: 'granted' });
  });
});

describe('a run on the stream', () => {
  it('shows as it goes, and reads only what is new when it ends, in one request', async () => {
    daemon.history = [record({ buildNumber: 1, finishedAt: 200 })];
    await open();
    start(9);
    await see(() => {
      expect(page.state.runs[0]).toMatchObject({ job: 9, state: 'running' });
    });
    daemon.history = [record({ buildNumber: 2, status: 'succeeded' })];
    finish(9);
    await see(() => {
      expect(page.state.runs[0]).toMatchObject({ record: '2@/w', state: 'finished' });
    });
    expect(page.state.runs).toHaveLength(2);
    expect(daemon.requests('/api/history').map((a) => a.path)).toEqual(['/api/history', '/api/history?since=200']);
  });

  it('reads its record again when the daemon had not yet written its end', async () => {
    await open();
    event(9, { type: 'job-started', verb: 'build', dir: '/w', buildNumber: 2 });
    daemon.history = [runningRecord({ buildNumber: 2 })];
    await see(() => {
      expect(page.state.runs[0]).toMatchObject({ job: 9, state: 'running', record: '2@/w' });
    });
    finish(9); // its record is read before it is settled: one that goes on, with no tests
    await see(() => {
      expect(daemon.requests('/api/history').length).toBeGreaterThan(2);
    });
    const tests = { total: 3, passed: 3, failed: 0 };
    daemon.history = [record({ buildNumber: 2, job: 9, tests })];
    await see(() => {
      expect(page.state.runs[0]).toMatchObject({ state: 'finished', tests });
    });
  });

  it('touches its own row alone', async () => {
    await open();
    start(1);
    start(2);
    await see(() => {
      expect(page.state.runs).toHaveLength(2);
    });
    const [second, first] = page.state.runs;
    const before = first?.seq;
    event(2, { type: 'member-started', member: '.' });
    await see(() => {
      expect(second?.members).toHaveLength(1);
    });
    expect(page.state.runs[0]).toBe(second);
    expect(page.state.runs[1]).toBe(first);
    expect(first?.seq).toBe(before);
  });
});

describe('a daemon that restarts during a run', () => {
  it('is taken up with no reload: its runs from the history, and its job numbers its own', async () => {
    await open();
    start(1);
    await see(() => {
      expect(page.state.runs).toHaveLength(1);
    });
    // The new process has written what became of the run it found cut off.
    daemon.history = [record({ job: 1, status: 'cancelled', begunAt: 150 })];
    daemon.restart();
    await see(() => {
      expect(page.connection()).toBe('live');
      expect(page.state.runs.map((r) => [r.record, r.state])).toEqual([['4@/w', 'finished']]);
    });
    seq = 0;
    start(1);
    await see(() => {
      expect(page.state.runs.map((r) => [r.job, r.state])).toEqual([
        [1, 'running'],
        [undefined, 'finished'],
      ]);
    });
    const [run] = page.state.runs;
    event(1, { type: 'member-started', member: 'app' });
    await see(() => {
      expect(run?.members).toHaveLength(1);
    });
  });

  it('brings its own page when that is another one, which the token lives through', async () => {
    const style = document.createElement('link');
    style.setAttribute('href', '/assets/index-one.css');
    document.head.append(style);
    onTestFinished(() => {
      style.remove();
    });
    daemon.page = style.outerHTML;
    const reloadPage = vi.fn();
    page = createDashboard('tok', { reloadPage });
    await see(() => {
      expect(page.state.loaded).toBe(true);
    });
    daemon.restart();
    await see(() => {
      expect(daemon.requests('/')).toHaveLength(2);
    });
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(reloadPage).not.toHaveBeenCalled();
    daemon.page = '<link href="/assets/index-two.css">';
    daemon.restart();
    await see(() => {
      expect(reloadPage).toHaveBeenCalledOnce();
    });
    expect(takeToken()).toBe('tok');
  });

  it('says that it is gone while nothing answers', async () => {
    await open();
    daemon.stop();
    await see(() => {
      expect(page.connection()).toBe('offline');
    });
    daemon.up = true;
    await see(() => {
      expect(page.connection()).toBe('live');
    });
  });
});

describe('a history that cannot be read', () => {
  it('is said once, and the stream goes on', async () => {
    const problems: string[] = [];
    vi.stubGlobal('fetch', withBrokenHistory(fetch));
    page = createDashboard('tok', { onProblem: (text) => problems.push(text) });
    await see(() => {
      expect(problems).toEqual(['Cannot read the history: disk full']);
    });
    expect(page.connection()).toBe('live');
    expect(page.state.loaded).toBe(false);
  });

  const withBrokenHistory =
    (real: typeof fetch): typeof fetch =>
    (input, init) =>
      input === '/api/history'
        ? Promise.resolve(new Response('{"error":"disk full"}', { status: 500 }))
        : real(input, init);
});

describe('another daemon in its place', () => {
  it('is not shown until the person says so', async () => {
    daemon.history = [record()];
    await open();
    daemon.id = 'daemon-2';
    daemon.label = 'jk in the test home';
    daemon.restart();
    await see(() => {
      expect(page.access()).toEqual({ kind: 'other', was: 'jk on box', now: 'jk in the test home' });
    });
    expect(page.state.runs).toEqual([]);
    page.showThisDaemon();
    await see(() => {
      expect(page.state.runs).toHaveLength(1);
    });
    expect(page.access()).toEqual({ kind: 'granted' });
  });

  it('is told from a token that has gone stale', async () => {
    await open();
    daemon.token = 'theirs';
    daemon.id = 'daemon-2';
    daemon.label = 'theirs';
    daemon.restart();
    await see(() => {
      expect(page.access()).toEqual({ kind: 'other', was: 'jk on box', now: 'theirs' });
    });
  });
});

describe('a page that leaves', () => {
  it('lets go of its stream, and takes it up when it is brought back', async () => {
    await open();
    page.suspend();
    await see(() => {
      expect(daemon.openStreams).toBe(0);
    });
    page.resume();
    await see(() => {
      expect(daemon.openStreams).toBe(1);
    });
    page.resume();
    expect(daemon.requests('/api/events')).toHaveLength(2);
  });

  it('stays closed when it was denied', async () => {
    await open('');
    page.resume();
    expect(daemon.asked).toEqual([]);
  });
});
