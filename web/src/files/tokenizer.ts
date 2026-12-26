import { createHighlighterCore, type GrammarState, type HighlighterCore } from 'shiki/core';
import { createJavaScriptRegexEngine } from 'shiki/engine/javascript';
import darkPlus from 'shiki/themes/dark-plus.mjs';
import { GRAMMARS, type Language } from './language';

/** A piece of a line, in one colour. */
export interface Token {
  text: string;
  color?: string | undefined;
}

/**
 * Cuts some lines into tokens. It goes on from `state`, how the lines before them ended; without it,
 * it takes `context`, the lines just above, to find out what these are in the middle of.
 */
export type Tokenizer = (code: string, from: { state?: unknown; context?: string }) => { lines: Token[][]; state: unknown };

/** A line longer than this is a program's work: it stays in one colour. */
const MAX_LINE = 2000;

let shared: Promise<HighlighterCore> | undefined;

/** The tokenizer of a language. Its grammar is loaded once, with the first file in it. */
export async function tokenizerOf(language: Language): Promise<Tokenizer> {
  // The regular expressions are JavaScript's own: the page's policy runs no WebAssembly.
  shared ??= createHighlighterCore({ themes: [darkPlus], langs: [], engine: createJavaScriptRegexEngine({ forgiving: true }) });
  const highlighter = await shared;
  await highlighter.loadLanguage(GRAMMARS[language]());
  return (code, { state, context }) => {
    const result = highlighter.codeToTokens(code, {
      lang: language,
      theme: 'dark-plus',
      tokenizeMaxLineLength: MAX_LINE,
      ...(state !== undefined ? { grammarState: state as GrammarState } : context ? { grammarContextCode: context } : {}),
    });
    return {
      lines: result.tokens.map((line) => line.map((t) => ({ text: t.content, color: t.color }))),
      state: result.grammarState,
    };
  };
}
