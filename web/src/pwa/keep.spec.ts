import { beforeEach, expect, it, vi } from 'vitest';
import { keepShell, type WorkerScope } from './keep';

const ORIGIN = 'http://127.0.0.1:8944';
let kept: Map<string, Map<string, string>>;
let listeners: Record<string, (event: never) => void>;
let online: boolean;

/** Starts the worker of a build in a browser that keeps what the ones before it left. */
async function install(build: string, files: string[]) {
  listeners = {};
  const scope: WorkerScope = {
    location: { origin: ORIGIN },
    clients: { claim: () => Promise.resolve() },
    skipWaiting: () => Promise.resolve(),
    fetch: () => (online ? Promise.resolve(new Response('from the daemon')) : Promise.reject(new TypeError('Failed to fetch'))),
    addEventListener: (type: string, listener: (event: never) => void) => (listeners[type] = listener),
    caches: {
      keys: () => Promise.resolve([...kept.keys()]),
      delete: (name) => Promise.resolve(kept.delete(name)),
      open: (name) => {
        const cache = kept.get(name) ?? new Map<string, string>();
        kept.set(name, cache);
        return Promise.resolve({
          addAll: (requests: Request[]) => {
            for (const { url } of requests) cache.set(new URL(url).pathname, `kept by ${build}`);
            return Promise.resolve();
          },
          match: (path: string) => Promise.resolve(cache.has(path) ? new Response(cache.get(path)) : undefined),
        } as unknown as Cache);
      },
    },
  };
  keepShell(scope, { build, files });
  await sent('install');
  await sent('activate');
}

async function sent(type: string) {
  let work: Promise<unknown> | undefined;
  listeners[type]?.({ waitUntil: (w: Promise<unknown>) => (work = w) } as never);
  await work;
}

/** What a request gets from the worker; undefined when it leaves it to the browser. */
async function answer(path: string, request: object = {}): Promise<string | undefined> {
  let given: Promise<Response> | undefined;
  const event = { request: { url: `${ORIGIN}${path}`, method: 'GET', mode: 'cors', destination: '', ...request }, respondWith: (r: Promise<Response>) => (given = r) };
  listeners.fetch?.(event as never);
  return given && (await given).text();
}
const PAGE = { mode: 'navigate', destination: 'document' };

beforeEach(async () => {
  kept = new Map();
  online = true;
  await install('one', ['/', '/assets/index-1.js']);
});

it('gives the page as the daemon has it, and the kept one when no daemon runs', async () => {
  expect(await answer('/', PAGE)).toBe('from the daemon');
  online = false;
  expect(await answer('/', PAGE)).toBe('kept by one');
  expect(await answer('/assets/index-1.js')).toBe('kept by one');
});

it('has no part in the API, in the previews, in another origin or in what is sent', async () => {
  const get = vi.fn(answer);
  expect(await get('/api/status')).toBeUndefined();
  expect(await get('/api/project/raw?path=a.png')).toBeUndefined();
  expect(await get('/preview/frame.html', { mode: 'navigate', destination: 'iframe' })).toBeUndefined();
  expect(await get('/assets/other-2.js')).toBeUndefined();
  expect(await get('/', { ...PAGE, url: 'http://elsewhere/' })).toBeUndefined();
  expect(await get('/', { ...PAGE, method: 'POST' })).toBeUndefined();
  expect([...(kept.get('shell-one')?.keys() ?? [])]).toEqual(['/', '/assets/index-1.js']);
});

it('lets go of what the build before kept', async () => {
  await install('two', ['/', '/assets/index-2.js']);
  expect([...kept.keys()]).toEqual(['shell-two']);
  online = false;
  expect(await answer('/', PAGE)).toBe('kept by two');
});
