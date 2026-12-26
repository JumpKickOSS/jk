import { describe, expect, it } from 'vitest';
import { detail, liveDetail, segmentsOf, shortLabel, shortParameters, simpleName, testLabel } from './label';
import type { MemberRun } from './run';

const pieces = (text: string) => segmentsOf(text).map((s) => [s.kind, s.text]);

describe('a step\'s detail', () => {
  it('drops the member\'s name before it', () => {
    expect(detail('g:a', 'g:a :: FooTest.t()')).toBe('FooTest.t()');
    expect(detail('g:a', 'g:a :: cc.jumpkick.Foo.bar(java.util.List)')).toBe('Foo.bar(List)');
    expect(detail('g:a', 'g:a :: shrinking jar')).toBe('shrinking jar');
    expect(detail(undefined, 'shrinking jar')).toBe('shrinking jar');
    expect(detail('g:a', '')).toBe('');
  });

  it('is what the latest stage at work says', () => {
    const base: Omit<MemberRun, 'steps'> = { member: 'a', name: 'a', state: 'running', diagnostics: [], activeAt: 0 };
    const step = (name: string, state: 'running' | 'success', message: string) => ({ step: name, stage: name, state, message });
    expect(liveDetail({ ...base, steps: [step('compile', 'running', 'old'), step('test', 'running', 'a :: TestAdd')] })).toBe('TestAdd');
    expect(liveDetail({ ...base, steps: [step('compile', 'running', 'x'), step('test', 'success', 'y')] })).toBe('x');
    expect(liveDetail({ ...base, steps: [] })).toBe('');
  });

  it('is cut into numbers, paths and the rest', () => {
    expect(pieces('VariantSwitchTest.switching_variants(Path)')).toEqual([['plain', 'VariantSwitchTest.switching_variants(Path)']]);
    const prose = pieces('compiling 12 test sources in ./src/main');
    expect(prose).toContainEqual(['number', '12']);
    expect(prose).toContainEqual(['plain', 'compiling']);
    expect(prose).toContainEqual(['path', './src/main']);
    expect(pieces('FooTest.bar()  [w2]').at(-1)).toEqual(['plain', '  [w2]']);
    expect(pieces('cc.jumpkick.Foo.bar(java.nio.file.Path)').map((p) => p[1]).join('')).toBe('Foo.bar(Path)');
  });

  it('draws a download with its bar, and one of unknown size without', () => {
    expect(pieces('downloading toolchain:go:1.25 ▰▰▰▰▰▱▱▱▱▱ 50%')).toEqual([
      ['plain', 'downloading '],
      ['name', 'toolchain:go:1.25'],
      ['plain', ' '],
      ['bar-full', '▰▰▰▰▰'],
      ['bar-empty', '▱▱▱▱▱'],
      ['plain', ' 50%'],
    ]);
    expect(pieces('installing toolchain:go:1.25 ▰▰▰▰▰▰▰▰▰▰ 100%').map((p) => p[0])).not.toContain('bar-empty');
    expect(pieces('downloading toolchain:go:1.25')).toEqual([
      ['plain', 'downloading '],
      ['name', 'toolchain:go:1.25'],
    ]);
  });
});

describe('names without their packages', () => {
  it('shortens types, methods and parameters', () => {
    expect(simpleName('org.opentest4j.AssertionFailedError')).toBe('AssertionFailedError');
    expect(shortLabel('cc.jumpkick.runtime.FooTest.bar(java.nio.file.Path)')).toBe('FooTest.bar(Path)');
    expect(shortLabel('FooTest.bar(Path)  [w2]')).toBe('FooTest.bar(Path)  [w2]');
    expect(shortParameters('m(java.lang.String[])')).toBe('m(String[])');
    expect(shortParameters('foo(java.lang.String)[#2]')).toBe('foo(String)[#2]');
  });

  it('leaves prose, versions and files alone', () => {
    for (const text of ['package jk-engine-0.12.0.jar', 'compiling 12 sources', 'shrinking jar']) {
      expect(shortLabel(text)).toBe(text);
    }
  });

  it('labels a failed test', () => {
    const label = (container: string[], name?: string, worker?: number) =>
      testLabel(name === undefined ? { container } : { container, case: name }, worker);
    expect(label(['cc.jumpkick.runtime.DogfoodTest'], 'deliberately_fails()')).toBe('DogfoodTest.deliberately_fails()');
    expect(label(['cc.jumpkick.Foo'], 'bar(java.nio.file.Path)')).toBe('Foo.bar(Path)');
    expect(label([], 'cc.jumpkick.FooTest.freshen(java.nio.file.Path, java.lang.String)')).toBe('FooTest.freshen(Path, String)');
    expect(label(['demo.FooTest'], 'bar(java.lang.String[])')).toBe('FooTest.bar(String[])');
    expect(label(['demo.FooTest'], 'bar', 2)).toBe('FooTest.bar()  [w2]');
    expect(label(['example.com/shop/store'], 'TestAdd/empty')).toBe('store > TestAdd/empty');
    expect(label([])).toBe('?');
  });
});
