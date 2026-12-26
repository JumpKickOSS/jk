import { createHash } from 'node:crypto';
import type { Plugin, Rolldown } from 'vite';
import type { Shell } from '../src/pwa/keep.ts';
import { sideScript } from './side-script.ts';

type Bundle = Record<string, Pick<Rolldown.OutputChunk, 'type' | 'fileName' | 'isEntry' | 'imports' | 'dynamicImports'> | Pick<Rolldown.OutputAsset, 'type' | 'fileName'>>;

/**
 * The files that the page needs to open with no daemon: the page, its first script and the screens
 * that this names, each with what it imports, the styles and the fonts. The rest (the grammars, the
 * previews) is of no use there.
 */
export function shellFiles(bundle: Bundle): string[] {
  const files = new Set<string>();
  const take = (name: string, screens: boolean) => {
    const chunk = bundle[name];
    if (chunk?.type !== 'chunk' || files.has(name)) return;
    files.add(name);
    for (const imported of chunk.imports) take(imported, false);
    if (screens) for (const screen of chunk.dynamicImports) take(screen, false);
  };
  for (const file of Object.values(bundle)) {
    if (file.type === 'chunk' && file.isEntry) take(file.fileName, true);
    else if (/^assets\/.*\.(css|woff2|svg|webp)$/.test(file.fileName)) files.add(file.fileName);
  }
  return ['/', ...[...files].sort().map((f) => `/${f}`)];
}

/** Writes the page's service worker, sw.js, which knows the files of this build by their names. */
export function shellWorker(): Plugin {
  return {
    name: 'jk:shell-worker',
    apply: 'build',
    enforce: 'post',
    async generateBundle(_, bundle) {
      const files = shellFiles(bundle);
      const page = bundle['index.html'];
      const hash = createHash('sha256').update(files.join('\n'));
      if (page?.type === 'asset') hash.update(page.source);
      const shell: Shell = { build: hash.digest('hex').slice(0, 16), files };
      this.emitFile({ type: 'asset', fileName: 'sw.js', source: await sideScript('pwa/worker.ts', { SHELL: JSON.stringify(shell) }) });
    },
  };
}
