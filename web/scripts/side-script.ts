import { fileURLToPath } from 'node:url';
import { build, type Rolldown } from 'vite';
import { shipsDependenciesOnly } from './ships-dependencies.ts';

/** A file under src/ built to one plain script, for where the page's modules cannot go: a worker, or a page with no origin. */
export async function sideScript(entry: string, define: Record<string, string> = {}): Promise<string> {
  const built = (await build({
    configFile: false,
    mode: 'production',
    logLevel: 'warn',
    define,
    plugins: [shipsDependenciesOnly()],
    build: {
      write: false,
      copyPublicDir: false,
      target: 'es2023',
      modulePreload: false,
      rolldownOptions: {
        input: fileURLToPath(new URL(`../src/${entry}`, import.meta.url)),
        // Only what loads the parts of a script asks where that came from, and this one is whole.
        transform: { define: { 'import.meta': '{}' } },
        output: { format: 'iife', codeSplitting: false },
      },
    },
  })) as Rolldown.RolldownOutput;
  return built.output[0].code;
}
