import { expect, it } from 'vitest';
import { clipped, consoleText } from './console-text';

it.each([
  ['\u001b[31mred\u001b[0m text', 'red text'],
  ['\u001b]8;;http://x/\u0007link\u001b]8;;\u0007', 'link'],
  ['\u001b]0;title\u001b\\after', 'after'],
  ['progress\r', 'progress'],
  ['a\tb', 'a\tb'],
  ['<b>not markup</b>', '<b>not markup</b>'],
  ['an open one \u001b]8;;http://x', 'an open one '],
])('%j reads %j', (line, text) => {
  expect(consoleText(line)).toBe(text);
});

it('a line too long to lay out says how much is left out', () => {
  expect(clipped('x'.repeat(12), 10)).toBe(`${'x'.repeat(10)}… 2 more characters`);
  expect(clipped('x'.repeat(10), 10)).toBe('x'.repeat(10));
});
