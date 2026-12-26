import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { CHUNK, createColoring } from './coloring';
import type { Tokenizer } from './tokenizer';

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

const lines = Array.from({ length: CHUNK * 5 }, (_, i) => `line ${i}`);
const plain: Tokenizer = (code) => ({ lines: code.split('\n').map((text) => [{ text, color: '#fff' }]), state: code.length });

it('colours the part in view first, one chunk in each task', () => {
  const tokenize = vi.fn(plain);
  const changed = vi.fn();
  const coloring = createColoring(lines, tokenize, changed);
  coloring.want(0, 10);
  coloring.want(CHUNK * 3 + 190, CHUNK * 4 + 5); // the reader has scrolled on
  vi.runOnlyPendingTimers();
  expect(tokenize).toHaveBeenCalledOnce();
  expect(coloring.tokens(CHUNK * 3)).toEqual([{ text: `line ${CHUNK * 3}`, color: '#fff' }]);
  vi.runAllTimers();
  expect(changed).toHaveBeenCalledTimes(2);
  expect(coloring.tokens(CHUNK * 4)).toBeDefined();
  expect(coloring.tokens(0)).toBeUndefined();
});

it('goes on from the chunk before, else from the lines above', () => {
  const tokenize = vi.fn(plain);
  const coloring = createColoring(lines, tokenize, () => undefined);
  coloring.want(CHUNK * 2, CHUNK * 3);
  vi.runAllTimers();
  const [first, second] = tokenize.mock.calls.map((c) => c[1]);
  expect(first).toMatchObject({ context: expect.stringMatching(/^line 360\n[^]*line 399$/) as string });
  expect(first).not.toHaveProperty('state');
  expect(second).toHaveProperty('state');
});

it('leaves a chunk as it is when its grammar fails', () => {
  const coloring = createColoring(['a', 'b'], () => {
    throw new Error('bad grammar');
  }, () => undefined);
  coloring.want(0, 1);
  vi.runAllTimers();
  expect(coloring.tokens(1)).toEqual([{ text: 'b' }]);
});
