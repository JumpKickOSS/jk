import '@testing-library/jest-dom/vitest';
import { cleanup } from '@solidjs/testing-library';
import { afterEach, beforeEach, vi } from 'vitest';
import { solidDiagnostics } from './diagnostics';

/** jsdom lays nothing out: nothing in it changes size or comes into view, and it knows no media. */
class NoObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
Object.assign(window, {
  ResizeObserver: NoObserver,
  IntersectionObserver: NoObserver,
  matchMedia: () => ({ matches: false }),
});

/** A test in which Solid reports a mistake fails, whatever it asserts. */
let said: string[] = [];

beforeEach(() => {
  said = [];
  for (const level of ['warn', 'error'] as const) {
    const print = console[level].bind(console);
    vi.spyOn(console, level).mockImplementation((...args: unknown[]) => {
      said.push(...solidDiagnostics(args));
      print(...args);
    });
  }
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  if (said.length > 0) throw new Error(`Solid reported a mistake during the test:\n${said.join('\n')}`);
});
