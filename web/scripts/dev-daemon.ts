import { readdir, readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import type { Plugin } from 'vite';

/** The jkd that `jk dev` runs beside this server, by the command in the repository's jk.toml. */
const DAEMON = 'http://127.0.0.1:8945';
const files = () => fileURLToPath(new URL('../../target/dev/daemon', import.meta.url));
const PAGE = 'http://localhost:5173/';

/** A little less than how long jkd takes a sign-in code (internal/httpapi/signin.go). */
const CODE_LIVES_MS = 110_000;

/**
 * The Origin that a request of the page goes on to jkd with. jkd takes only its own, which the
 * page's is when jkd serves it; here that is this server's. Any other stays, for jkd to refuse.
 */
export const originFor = (origin: string | undefined, host: string | undefined): string | undefined =>
  origin !== undefined && origin === `http://${host}` ? DAEMON : origin;

/** What is used here of Node's request events, whose types are not installed. */
interface ProxyEvents {
  on(
    event: 'proxyReq',
    listener: (onward: { setHeader(name: string, value: string): void }, request: { headers: { origin?: string; host?: string } }) => void,
  ): void;
  on(event: 'proxyRes', listener: (answer: { statusCode?: number }, request: { url?: string }) => void): void;
}

/**
 * The tokens of the daemons that share a home's folder dir: this machine's own, and one in each
 * container's folder. Which of them is the one beside this server, only that daemon says.
 */
async function tokens(dir: string): Promise<string[]> {
  const names = await readdir(dir).catch(() => []);
  const folders = [dir, ...names.filter((name) => name.startsWith('container-')).map((name) => join(dir, name))];
  const read = folders.map((folder) => readFile(join(folder, 'jkd.http-token'), 'utf8').catch(() => ''));
  return (await Promise.all(read)).map((token) => token.trim()).filter(Boolean);
}

/** An address that signs one page in, once, as `jk web` prints; undefined until that jkd gives a code. */
export async function signInAddress(dir = files()): Promise<string | undefined> {
  for (const token of await tokens(dir)) {
    const answer = await fetch(`${DAEMON}/api/signin/codes`, { method: 'POST', headers: { Authorization: `Bearer ${token}` } }).catch(() => undefined);
    if (!answer?.ok) continue;
    const { code } = (await answer.json()) as { code: string };
    return `${PAGE}#c=${encodeURIComponent(code)}`;
  }
  return undefined;
}

/**
 * Says an address when none that it said is still good: offer() asks for that, spent() notes that a
 * page tried the last one, which is good for one try.
 */
export function signInOffers(address: () => Promise<string | undefined>, say: (address: string) => void) {
  let until = 0;
  let asking = false;
  return {
    async offer(): Promise<void> {
      if (asking || Date.now() < until) return;
      asking = true;
      const next = await address().finally(() => {
        asking = false;
      });
      if (next === undefined) return;
      until = Date.now() + CODE_LIVES_MS;
      say(next);
    },
    spent(): void {
      until = 0;
    },
    /** Whether an address was said that is good still. */
    open: () => Date.now() < until,
  };
}

/** Answers the page's requests to the API with that jkd, and says where to open the page, as `jk web` does. */
export function devDaemon(): Plugin {
  let say: (address: string) => void = () => undefined;
  const offers = signInOffers(() => signInAddress(), (address) => { say(address); });
  return {
    name: 'jk:dev-daemon',
    apply: 'serve',
    config: () => ({
      server: {
        port: 5173,
        // The address in jk.toml: another one would be nobody's.
        strictPort: true,
        proxy: {
          '/api': {
            target: DAEMON,
            changeOrigin: true,
            configure: (proxy) => {
              const events = proxy as unknown as ProxyEvents;
              events.on('proxyReq', (onward, { headers }) => {
                const own = originFor(headers.origin, headers.host);
                if (own !== undefined) onward.setHeader('Origin', own);
              });
              events.on('proxyRes', ({ statusCode = 0 }, { url }) => {
                if (url !== '/api/signin') return;
                offers.spent();
                // Too old, or another jkd's than now runs: the page waits for a good one.
                if (statusCode >= 400) void offers.offer();
              });
            },
          },
        },
      },
    }),
    configureServer(server) {
      if (!server.httpServer) return; // a test run's server, which serves nobody
      say = (address) => { server.config.logger.info(`Open ${address} (it signs one page in, once)`); };
      // A page opened again has no token: it needs another address.
      server.middlewares.use((request: { url?: string }, _, next) => {
        if (request.url === '/') void offers.offer();
        next();
      });
      // jkd answers when it has started, which may be after this server.
      const timer = setInterval(() => {
        if (offers.open()) clearInterval(timer);
        else void offers.offer();
      }, 1000);
      server.httpServer.on('close', () => {
        clearInterval(timer);
      });
    },
  };
}
