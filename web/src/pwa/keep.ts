/** The page's own files, by the build that wrote the worker (scripts/shell-worker.ts). */
export interface Shell {
  /** Names the build: another one keeps its files apart. */
  build: string;
  /** What the page and its screens are made of, as paths of this origin. '/' is the page. */
  files: string[];
}

interface ExtendableEvent {
  waitUntil(work: Promise<unknown>): void;
}
interface FetchEvent extends ExtendableEvent {
  request: Request;
  respondWith(answer: Promise<Response>): void;
}

/** What is used here of a service worker's global scope, which the DOM's types do not have. */
export interface WorkerScope {
  caches: Pick<CacheStorage, 'open' | 'keys' | 'delete'>;
  clients: { claim(): Promise<void> };
  location: { origin: string };
  fetch(request: Request): Promise<Response>;
  skipWaiting(): Promise<void>;
  addEventListener(type: 'install' | 'activate', listener: (event: ExtendableEvent) => void): void;
  addEventListener(type: 'fetch', listener: (event: FetchEvent) => void): void;
}

/**
 * Keeps the page's own files, so that an installed page opens, and says that it is offline, while no
 * daemon runs. The cache is written once, on installing, from the list the build made: nothing that
 * the page asks for goes into it, so no answer of the API and no address with a token can.
 *
 * The page itself comes from the daemon whenever one answers: the kept one is only for when none
 * does. So a daemon that was updated is never shown through the page of the one before it. The other
 * files carry a hash in their names, and what is kept under a name is what the daemon has there.
 */
export function keepShell(scope: WorkerScope, shell: Shell): void {
  const cacheName = `shell-${shell.build}`;
  const assets = new Set(shell.files.filter((f) => f.startsWith('/assets/')));

  scope.addEventListener('install', (event) => {
    event.waitUntil(
      (async () => {
        const cache = await scope.caches.open(cacheName);
        await cache.addAll(shell.files.map((file) => new Request(new URL(file, scope.location.origin), { cache: 'reload' })));
        await scope.skipWaiting();
      })(),
    );
  });

  scope.addEventListener('activate', (event) => {
    event.waitUntil(
      (async () => {
        for (const name of await scope.caches.keys()) if (name !== cacheName) await scope.caches.delete(name);
        await scope.clients.claim();
      })(),
    );
  });

  const kept = async (file: string) => (await scope.caches.open(cacheName)).match(file);

  scope.addEventListener('fetch', (event) => {
    const { request } = event;
    const { origin, pathname } = new URL(request.url);
    if (request.method !== 'GET' || origin !== scope.location.origin) return;
    if (request.mode === 'navigate' && request.destination === 'document' && pathname === '/') {
      event.respondWith(
        scope.fetch(request).catch(async (e: unknown) => {
          const page = await kept('/');
          if (page) return page;
          throw e;
        }),
      );
    } else if (assets.has(pathname)) {
      event.respondWith(kept(pathname).then((file) => file ?? scope.fetch(request)));
    }
  });
}
