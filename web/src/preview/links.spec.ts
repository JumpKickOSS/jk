import { expect, it } from 'vitest';
import { previewOf } from './kinds';
import { fileOf, isWeb } from './links';

it.each([
  ['guide.md', 'README.md', 'guide.md'],
  ['guide.md', 'docs/a/README.md', 'docs/a/guide.md'],
  ['../img/a%20b.png?raw=true#top', 'docs/guide/x.md', 'docs/img/a b.png'],
  ['/LICENSE', 'docs/x.md', 'LICENSE'],
  ['./a//b/', 'x.md', 'a/b'],
  ['../../etc/passwd', 'docs/x.md', undefined],
  ['..', 'docs/x.md', undefined],
  ['#section', 'x.md', undefined],
  ['//evil.example/a', 'x.md', undefined],
  ['javascript:alert(1)', 'x.md', undefined],
  ['mailto:a@example.com', 'x.md', undefined],
  ['%zz', 'x.md', undefined],
])('%s in %s is the file %s', (href, document, file) => {
  expect(fileOf(href, document)).toBe(file);
});

it('knows an address of the web, and nothing else, for one', () => {
  expect(isWeb('HTTPS://example.com')).toBe(true);
  for (const other of ['javascript:https://x', 'data:text/html,x', 'http:x', '//example.com', 'file:///etc']) expect(isWeb(other)).toBe(false);
});

it.each([
  ['README.md', 'markdown'],
  ['a/B.MARKDOWN', 'markdown'],
  ['flow.mmd', 'diagram'],
  ['guide.adoc', undefined],
  ['graph.dot', undefined],
  ['x.constructor', undefined],
  ['md', undefined],
])('draws %s as %s', (path, kind) => {
  expect(previewOf(path)).toBe(kind);
});
