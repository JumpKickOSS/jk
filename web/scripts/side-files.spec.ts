import { createHash } from 'node:crypto';
import { expect, it } from 'vitest';
import { framePage } from './preview-frame';
import { shellFiles } from './shell-worker';

it('puts a script into the document whole, under the one hash that runs it', () => {
  const page = framePage('<head><!--policy--></head><body><!--script--></body>', "say('</script><!--<script>$&')");
  const script = /<script>(.*)<\/script><\/body>$/s.exec(page)?.[1] ?? '';
  expect(script).toBe("say('\\x3C/script>\\x3C!--\\x3Cscript>$&')");
  expect(page).toContain(`script-src 'sha256-${createHash('sha256').update(script).digest('base64')}'`);
  expect(page).not.toMatch(/script-src[^;]*unsafe/);
});

it('keeps the page, its screens and what they import, and not what a screen loads later', () => {
  const chunk = (fileName: string, imports: string[], dynamicImports: string[] = [], isEntry = false) => ({
    [fileName]: { type: 'chunk' as const, fileName, imports, dynamicImports, isEntry },
  });
  const asset = (fileName: string) => ({ [fileName]: { type: 'asset' as const, fileName } });
  const bundle = {
    ...chunk('assets/index.js', ['assets/core.js'], ['assets/Files.js'], true),
    ...chunk('assets/core.js', []),
    ...chunk('assets/Files.js', ['assets/core.js', 'assets/view.js'], ['assets/grammar.js']),
    ...chunk('assets/view.js', []),
    ...chunk('assets/grammar.js', []),
    ...asset('assets/index.css'),
    ...asset('assets/mono.woff2'),
    ...asset('preview/diagrams.js'),
    ...asset('index.html'),
  };
  expect(shellFiles(bundle)).toEqual(['/', '/assets/Files.js', '/assets/core.js', '/assets/index.css', '/assets/index.js', '/assets/mono.woff2', '/assets/view.js']);
});
