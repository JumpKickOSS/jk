import type { Token } from './tokenizer';

export interface MarkedToken extends Token {
  /** It is what the message is about. */
  marked?: boolean;
}

/**
 * A line's tokens with the word at `col` (1-based) marked: where a compiler points. A column past
 * the line's end, or 0, marks nothing.
 */
export function markWord(tokens: readonly Token[], col: number): MarkedToken[] {
  const text = tokens.map((t) => t.text).join('');
  if (col < 1 || col > text.length) return [...tokens];
  const from = col - 1;
  const to = from + Math.max(1, /^[\w$]*/.exec(text.slice(from))?.[0].length ?? 0);
  const marked: MarkedToken[] = [];
  let at = 0;
  for (const token of tokens) {
    const cut = (start: number, end: number) => token.text.slice(Math.max(0, start - at), Math.max(0, end - at));
    const [before, word, after] = [cut(at, Math.min(from, at + token.text.length)), cut(from, to), cut(to, Infinity)];
    if (before) marked.push({ ...token, text: before });
    if (word) marked.push({ ...token, text: word, marked: true });
    if (after) marked.push({ ...token, text: after });
    at += token.text.length;
  }
  return marked;
}
