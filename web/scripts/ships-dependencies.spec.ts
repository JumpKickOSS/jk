import { expect, it } from 'vitest';
import { developmentModules } from './ships-dependencies';

it('finds the modules of development packages, nested ones and Windows paths included', () => {
  const packages = {
    'node_modules/solid-js': {},
    'node_modules/@solidjs/web': {},
    'node_modules/jsdom': { dev: true },
    'node_modules/@eslint/js': { dev: true },
    'node_modules/solid-js/node_modules/inner': {},
    'node_modules/jsdom/node_modules/inner': { dev: true },
  };
  const shipped = [
    '\0rolldown/runtime.js',
    '/p/src/main.tsx',
    '/p/node_modules/solid-js/dist/solid.js',
    '/p/node_modules/@solidjs/web/dist/web.js?v=1',
    '/p/node_modules/solid-js/node_modules/inner/index.js',
  ];
  const not = [
    '/p/node_modules/jsdom/lib/api.js',
    'C:\\p\\node_modules\\@eslint\\js\\index.js',
    '/p/node_modules/jsdom/node_modules/inner/index.js',
    '/p/node_modules/unlisted/index.js',
  ];
  expect(developmentModules([...shipped, ...not], packages)).toEqual(not);
});
