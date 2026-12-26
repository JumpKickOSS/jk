import { expect, it } from 'vitest';
import { markWord } from './marked';

const line = [{ text: 'int ', color: 'a' }, { text: 'count', color: 'b' }, { text: ' = "x";', color: 'c' }];
const marked = (col: number) => markWord(line, col).filter((t) => t.marked).map((t) => t.text);

it.each([
  [5, ['count']],
  [7, ['unt']],
  [1, ['int']],
  [10, [' ']],
  [0, []],
  [99, []],
])('column %i marks %j', (col, words) => {
  expect(marked(col)).toEqual(words);
  expect(markWord(line, col).map((t) => t.text).join('')).toBe('int count = "x";');
});

it('a word cut in two by its colours is marked in both', () => {
  const pieces = markWord([{ text: 'foo', color: 'a' }, { text: 'Bar()', color: 'b' }], 1);
  expect(pieces).toEqual([
    { text: 'foo', color: 'a', marked: true },
    { text: 'Bar', color: 'b', marked: true },
    { text: '()', color: 'b' },
  ]);
});
