import solid from '@solidjs/vite-plugin';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';
import { shipsDependenciesOnly } from './scripts/ships-dependencies.ts';

export default defineConfig({
  // Where jkd serves the application while the Vue dashboard still has "/" (internal/httpapi).
  base: '/next/',
  // A static single page (never `start: true`): jkd serves the files as they are.
  plugins: [tailwindcss(), solid(), shipsDependenciesOnly()],
  build: {
    // Files, never data: URLs: the page's policy (internal/httpapi/static) loads its own files alone.
    assetsInlineLimit: 0,
    target: 'es2023',
    // Every browser the target names preloads modules by itself.
    modulePreload: { polyfill: false },
  },
});
