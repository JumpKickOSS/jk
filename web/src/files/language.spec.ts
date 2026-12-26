import { expect, it } from 'vitest';
import { GRAMMARS, languageOf, type Language } from './language';
import { tokenizerOf } from './tokenizer';

it.each([
  ['src/main/java/App.java', 'java'],
  ['build.gradle.kts', 'kotlin'],
  ['Dockerfile', 'dockerfile'],
  ['docker/Dockerfile.dev', 'dockerfile'],
  ['api.Dockerfile', 'dockerfile'],
  ['.github/CODEOWNERS', 'codeowners'],
  ['.github/workflows/ci.yml', 'yaml'],
  ['infra/main.tf', 'terraform'],
  ['Makefile', 'makefile'],
  ['application.properties', 'properties'],
  ['schema.PROTO', 'proto'],
  ['LICENSE', undefined],
  ['data.xyz', undefined],
  ['notes.constructor', undefined],
  ['constructor', undefined],
])('%s is %s', (path, language) => {
  expect(languageOf(path)).toBe(language);
});

it.each(Object.keys(GRAMMARS) as Language[])('the grammar of %s runs on JavaScript alone, and loses no text', async (language) => {
  const code = 'class A { /* open\n still */ "text" }\n# x: 1\n<b>\n';
  const { lines } = (await tokenizerOf(language))(code, {});
  expect(lines.map((l) => l.map((t) => t.text).join('')).join('\n')).toBe(code);
});

it('a text goes on in the middle of what the lines before it opened', async () => {
  const tokenize = await tokenizerOf('java');
  const color = (from: Parameters<typeof tokenize>[1]) => tokenize('still a comment', from).lines[0]?.[0]?.color;
  const opened = tokenize('int a; /* open', {});
  expect(color({ state: opened.state })).toBe(opened.lines[0]?.at(-1)?.color);
  expect(color({ context: 'int a; /* open' })).toBe(color({ state: opened.state }));
  expect(color({})).not.toBe(color({ state: opened.state }));
});
