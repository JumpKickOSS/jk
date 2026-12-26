import { describe, expect, it } from 'vitest';
import { filePlace, placeLabel, positive, projectHref, shortNote } from './routes';

describe('a project\'s addresses', () => {
  it.each([
    [{ id: 'ab' }, '#project/ab'],
    [{ id: 'ab', dir: '/ws/wt-b' }, '#project/ab?dir=%2Fws%2Fwt-b'],
    [{ id: 'ab', dir: '/ws/wt-b', run: 7 }, '#project/ab/run/7?dir=%2Fws%2Fwt-b'],
    [{ id: 'ab', file: {} }, '#project/ab/files'],
    [{ id: 'ab', dir: '/ws', file: {} }, '#project/ab/files?dir=%2Fws'],
    [{ id: 'ab', file: { path: 'src/A+B.java', line: 3 } }, '#project/ab/files/src/A%2BB.java?line=3'],
    [
      { id: 'ab', dir: '/ws/my app', file: { path: 'src/Main.java', line: 12, col: 7, error: true, note: 'error: no symbol' } },
      '#project/ab/files/src/Main.java?line=12&col=7&err=true&msg=error%3A%20no%20symbol&dir=%2Fws%2Fmy%20app',
    ],
  ])('%j', (address, href) => {
    expect(projectHref(address)).toBe(href);
  });
});

describe('a place in a file', () => {
  it('is read from the path and the query', () => {
    expect(filePlace('src/Main.java', { line: '2', col: '5', err: 'true', msg: 'error: x' })).toEqual({
      path: 'src/Main.java',
      line: 2,
      col: 5,
      error: true,
      note: 'error: x',
    });
    expect(filePlace('src/A%2BB.java', { line: '42' })).toEqual({ path: 'src/A+B.java', line: 42, col: 0, error: false, note: '' });
  });

  it('names no file outside the checkout, nor one that cannot be read', () => {
    for (const path of [undefined, '', '../etc/passwd', 'src/%2e%2e/x', './x', 'src/%zz']) {
      expect(filePlace(path, {})).not.toHaveProperty('path');
    }
  });

  it('takes only numbers for a line or a run', () => {
    expect(['7', '0', '-3', 'x', undefined].map(positive)).toEqual([7, 0, 0, 0, 0]);
  });

  it('is written as text that can be copied', () => {
    expect(placeLabel({})).toBe('');
    expect(placeLabel({ path: 'src/Main.java' })).toBe('src/Main.java');
    expect(placeLabel({ path: 'src/Main.java', line: 12 })).toBe('src/Main.java:12');
    expect(placeLabel({ path: 'src/Main.java', line: 12, col: 7 })).toBe('src/Main.java:12:7');
  });

  it('carries a note of bounded length', () => {
    expect(shortNote('  hi  ')).toBe('hi');
    expect(shortNote('x'.repeat(801))).toBe(`${'x'.repeat(799)}…`);
  });
});
