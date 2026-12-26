import { readFile } from 'node:fs/promises';
import type { Plugin } from 'vite';

/** The jkd that `jk dev` runs beside this server, by the command in the repository's jk.toml. */
const DAEMON = 'http://127.0.0.1:8945';
const TOKEN = new URL('../../target/dev/daemon/jkd.http-token', import.meta.url);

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
}

/** Answers the page's requests to the API with that jkd, and says where to open the page, as `jk web` does. */
export function devDaemon(): Plugin {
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
              (proxy as unknown as ProxyEvents).on('proxyReq', (onward, { headers }) => {
                const own = originFor(headers.origin, headers.host);
                if (own !== undefined) onward.setHeader('Origin', own);
              });
            },
          },
        },
      },
    }),
    configureServer(server) {
      if (!server.httpServer) return; // a test run's server, which serves nobody
      let said = '';
      const say = async () => {
        const token = (await readFile(TOKEN, 'utf8').catch(() => '')).trim();
        if (!token || token === said) return;
        said = token;
        server.config.logger.info(`Open http://localhost:5173/#t=${token}`);
      };
      // jkd writes the token when it first starts, which may be after this server.
      const timer = setInterval(() => void say(), 1000);
      server.httpServer.on('close', () => {
        clearInterval(timer);
      });
    },
  };
}
