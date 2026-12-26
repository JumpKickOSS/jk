import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { FakeDaemon } from '../testing/daemon';
import { ApiError, createApi } from './api';

let daemon: FakeDaemon;
beforeEach(() => {
  daemon = new FakeDaemon();
});
afterEach(() => {
  vi.unstubAllGlobals();
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

describe('a request', () => {
  it('has the token in its header, and never in its address', async () => {
    const api = createApi({ token: 'tok' });
    await api.history({ dir: '/w', since: 5 });
    await api.events('41', new AbortController().signal);
    expect(daemon.asked.map((a) => a.path)).toEqual(['/api/history?dir=%2Fw&since=5', '/api/events']);
    expect(daemon.asked.every((a) => a.headers.Authorization === 'Bearer tok')).toBe(true);
    expect(daemon.asked[1]?.headers['Last-Event-ID']).toBe('41');
  });

  it('that is refused carries the daemon\'s whole reply', async () => {
    const reply = { error: 'stale', problems: [{ key: 'name', message: 'taken' }] };
    daemon.answer = () => json(reply, 409);
    const e: unknown = await createApi({ token: 'tok' }).cancel(3).catch((x: unknown) => x);
    expect(e).toBeInstanceOf(ApiError);
    expect(e).toMatchObject({ status: 409, message: 'stale', body: reply });
  });

  it('tells how far the daemon\'s clock is from the page\'s, when they are two', async () => {
    const api = createApi({ token: 'tok' });
    for (const [apart, behind] of [[1000, 0], [90_000, 90_000], [-90_000, -90_000]] as const) {
      const date = new Date(Date.now() - apart).toUTCString();
      daemon.answer = () => new Response('{}', { headers: { Date: date } });
      await api.config();
      expect(Math.abs(api.behind() - behind)).toBeLessThan(1500);
    }
    daemon.answer = () => new Response('{}');
    await api.config();
    expect(api.behind()).toBe(0);
  });

  it('names a run, a directory and a file in the address, whatever is in their names', async () => {
    const api = createApi({ token: 'tok' });
    daemon.answer = () => json({});
    await api.details('4@/w & x', { types: 'output', tail: 200, next: 0 });
    await api.tree('/w & x', '');
    await api.tree('/w', 'src/a b');
    await api.file('/w', 'src/A+B#1.java');
    expect(daemon.asked.slice(-4).map((a) => a.path)).toEqual([
      '/api/history/4%40%2Fw%20%26%20x/details?types=output&tail=200&next=0',
      '/api/project/tree?dir=%2Fw+%26+x',
      '/api/project/tree?dir=%2Fw&path=src%2Fa+b',
      '/api/project/file?dir=%2Fw&path=src%2FA%2BB%231.java',
    ]);
  });

  it('that reaches nobody says so', async () => {
    daemon.stop();
    await expect(createApi().status()).rejects.toMatchObject({ status: 0, message: 'Cannot reach the daemon' });
  });
});

describe('a daemon that restarted', () => {
  it('is read from again, once, and the page told of it', async () => {
    const onEpoch = vi.fn();
    const api = createApi({ token: 'tok', onEpoch });
    await api.status();
    expect(onEpoch).not.toHaveBeenCalled();
    daemon.restart();
    await expect(api.history()).resolves.toEqual([]);
    expect(onEpoch).toHaveBeenCalledExactlyOnceWith('0.75.0@1100', '0.75.0@100');
    expect(daemon.requests('/api/history')).toHaveLength(2);
  });

  it('does not get an action that was meant for the process before it', async () => {
    const api = createApi({ token: 'tok' });
    await api.status();
    daemon.restart();
    await expect(api.cancel(3)).rejects.toMatchObject({ status: 409, message: 'The daemon restarted. Try again.' });
    expect(daemon.requests('/api/jobs/3/cancel')).toHaveLength(1);
    daemon.answer = () => json({ job: 3 });
    await expect(api.cancel(3)).resolves.toEqual({ job: 3 });
  });
});
