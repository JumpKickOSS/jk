import '@testing-library/jest-dom/vitest';
import { cleanup } from '@solidjs/testing-library';
import { afterEach, beforeEach, vi } from 'vitest';
import { solidDiagnostics } from './diagnostics';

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
