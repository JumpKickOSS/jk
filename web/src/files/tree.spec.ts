import { createRoot, flush } from 'solid-js';
import { expect, it, vi } from 'vitest';
import type { TreeResult } from '../core/api';
import { createFileTree } from './tree';

const FILES: Record<string, TreeResult['entries']> = {
  '': [{ name: 'README.md' }, { name: 'src', dir: true }, { name: 'empty', dir: true }],
  src: [{ name: 'app.go' }, { name: 'web', dir: true }],
  'src/web': [{ name: 'index.html' }],
  empty: [],
};

function tree() {
  const read = vi.fn((_: string, path: string): Promise<TreeResult> => {
    const entries = FILES[path];
    return entries ? Promise.resolve({ path, entries }) : Promise.reject(new Error('no such directory'));
  });
  const made = createRoot(() => createFileTree({ tree: read }, '/w', (e) => (e as Error).message));
  const lines = () => made.rows().map((r) => `${'  '.repeat(r.depth)}${r.name}`);
  const settle = async () => {
    await new Promise((resolve) => setTimeout(resolve));
    flush();
  };
  return { made, read, lines, settle };
}

it('reads a directory when it is opened, once', async () => {
  const { made, read, lines, settle } = tree();
  made.reveal('');
  await settle();
  expect(lines()).toEqual(['src', 'empty', 'README.md']);
  made.toggle('src');
  flush();
  expect(lines()).toEqual(['src', '  Loading…', 'empty', 'README.md']);
  await settle();
  expect(lines()).toEqual(['src', '  web', '  app.go', 'empty', 'README.md']);
  made.toggle('src');
  flush();
  expect(lines()).toEqual(['src', 'empty', 'README.md']);
  made.toggle('src');
  made.toggle('empty');
  await settle();
  expect(lines()).toEqual(['src', '  web', '  app.go', 'empty', '  Empty', 'README.md']);
  expect(read.mock.calls.map((c) => c[1])).toEqual(['', 'src', 'empty']);
});

it('opens the way to a file', async () => {
  const { made, lines, settle } = tree();
  made.reveal('src/web/index.html');
  await settle();
  expect(lines()).toEqual(['src', '  web', '    index.html', '  app.go', 'empty', 'README.md']);
});

it('says where it could not read', async () => {
  const { made, lines, settle } = tree();
  made.reveal('');
  await settle();
  const web = FILES.src;
  delete FILES.src;
  made.toggle('src');
  await settle();
  expect(lines()).toEqual(['src', '  no such directory', 'empty', 'README.md']);
  if (web) FILES.src = web;
});
