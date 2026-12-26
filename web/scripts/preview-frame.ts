import { createHash } from 'node:crypto';
import { readFile } from 'node:fs/promises';
import type { Plugin } from 'vite';
import { sideScript } from './side-script.ts';

const FRAME = new URL('../src/preview/frame/', import.meta.url);

/** The document with its script inside, under a policy that runs that script and no other. */
export function framePage(template: string, code: string): string {
  // In a string or a pattern, `\x3C` is the `<` that would end or hide an inline script.
  const script = code.replace(/<(?=!--|\/?script)/gi, '\\x3C');
  const hash = createHash('sha256').update(script).digest('base64');
  // Under the header's policy as well (internal/httpapi/static, PreviewPolicy).
  const policy = `default-src 'none'; script-src 'sha256-${hash}'; worker-src blob:; style-src 'unsafe-inline'; img-src blob: data:`;
  // Functions: a `$&` in the script is no pattern.
  return template
    .replace('<!--policy-->', () => `<meta http-equiv="Content-Security-Policy" content="${policy}" />`)
    .replace('<!--script-->', () => `<script>${script}</script>`);
}

/** The preview's files, by the paths the page asks for them at. */
async function previewFiles(): Promise<Record<string, string>> {
  const [template, frame, markdown, diagrams] = await Promise.all([
    readFile(new URL('frame.html', FRAME), 'utf8'),
    sideScript('preview/frame/frame.ts'),
    sideScript('preview/frame/markdown.worker.ts'),
    sideScript('preview/frame/diagrams.worker.ts'),
  ]);
  return { 'preview/frame.html': framePage(template, frame), 'preview/markdown.js': markdown, 'preview/diagrams.js': diagrams };
}

/**
 * The document that previews are drawn in (src/preview). It has no origin, so it can load nothing
 * from the daemon: its script is inline, and the scripts of its workers come from the page.
 */
export function previewFrame(): Plugin {
  return {
    name: 'jk:preview-frame',
    async buildStart() {
      if (this.meta.watchMode || this.environment.config.command !== 'build') return;
      for (const [fileName, source] of Object.entries(await previewFiles())) this.emitFile({ type: 'asset', fileName, source });
    },
    configureServer(server) {
      let files: Promise<Record<string, string>> | undefined;
      server.watcher.on('change', (path) => {
        if (path.replaceAll('\\', '/').includes('/src/preview/')) files = undefined;
      });
      server.middlewares.use((request, response, next) => {
        const name = /^\/(preview\/[\w.]+)$/.exec((request as { url?: string }).url ?? '')?.[1];
        if (!name) {
          next();
          return;
        }
        (files ??= previewFiles()).then((all) => {
          response.setHeader('Content-Type', name.endsWith('.html') ? 'text/html; charset=utf-8' : 'text/javascript; charset=utf-8');
          response.statusCode = all[name] ? 200 : 404;
          response.end(all[name] ?? '');
        }, next);
      });
    },
  };
}
