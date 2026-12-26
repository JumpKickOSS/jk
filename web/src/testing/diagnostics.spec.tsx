import { render } from '@solidjs/testing-library';
import { createSignal } from 'solid-js';
import { expect, it, vi } from 'vitest';
import { solidDiagnostics } from './diagnostics';

it('names the read of a signal outside a tracked scope, and nothing of an ordinary message', () => {
  const said: string[] = [];
  for (const level of ['warn', 'error'] as const) {
    vi.spyOn(console, level).mockImplementation((...args: unknown[]) => {
      said.push(...solidDiagnostics(args));
    });
  }
  // eslint-disable-next-line solid/no-unused-signal -- only its read matters here
  const [count] = createSignal(1);
  function Mistaken() {
    const once = count();
    return <p>{once}</p>;
  }
  render(() => <Mistaken />);
  expect(said).toEqual([expect.stringContaining('[STRICT_READ_UNTRACKED]')]);
  expect(solidDiagnostics(['[vite] hot updated', new Error('[E404] NOT_FOUND')])).toEqual([]);
});
