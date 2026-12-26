import type { Token, Tokenizer } from './tokenizer';

/** Lines tokenized at once: few enough not to hold up a scroll. */
export const CHUNK = 200;
/** Lines above a chunk that say what it is in the middle of, when the chunk before it was not done. */
const CONTEXT = 40;
/** A file larger than these is shown in one colour. */
const MAX_CHARS = 1024 * 1024;
const MAX_LINES = 50_000;

/** Whether a text is small enough to colour. */
export const colorable = (chars: number, lines: number): boolean => chars <= MAX_CHARS && lines <= MAX_LINES;

/** The colours of a file's lines, worked out for the part in view. */
export interface Coloring {
  /** A line's tokens, once they are worked out. */
  tokens(line: number): Token[] | undefined;
  /** Asks for the lines from `first` to `last`, before any asked for earlier. */
  want(first: number, last: number): void;
  stop(): void;
}

/** Colours `lines` in chunks, each in a task of its own, so that the page answers in between. `changed` is called after each. */
export function createColoring(lines: readonly string[], tokenize: Tokenizer, changed: () => void): Coloring {
  const done = new Map<number, Token[][]>();
  const states = new Map<number, unknown>();
  let queue: number[] = [];
  let timer: ReturnType<typeof setTimeout> | undefined;

  const next = () => {
    timer = undefined;
    const chunk = queue.shift();
    if (chunk === undefined) return;
    const start = chunk * CHUNK;
    const own = lines.slice(start, start + CHUNK);
    const state = states.get(chunk - 1);
    try {
      const result = tokenize(own.join('\n'), {
        ...(state !== undefined && { state }),
        ...(chunk > 0 && { context: lines.slice(Math.max(0, start - CONTEXT), start).join('\n') }),
      });
      done.set(chunk, result.lines);
      states.set(chunk, result.state);
    } catch {
      // A grammar that fails on a text leaves it as it is.
      done.set(chunk, own.map((text) => [{ text }]));
    }
    changed();
    if (queue.length > 0) timer = setTimeout(next);
  };

  return {
    tokens: (line) => done.get(Math.floor(line / CHUNK))?.[line % CHUNK],
    want: (first, last) => {
      const wanted: number[] = [];
      for (let chunk = Math.floor(first / CHUNK); chunk * CHUNK <= last; chunk++) if (!done.has(chunk)) wanted.push(chunk);
      // What was asked for before is out of view by now.
      queue = wanted;
      if (queue.length > 0) timer ??= setTimeout(next);
    },
    stop: () => {
      clearTimeout(timer);
      queue = [];
    },
  };
}
