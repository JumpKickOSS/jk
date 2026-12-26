import { afterEach, describe, expect, it } from 'vitest';
import { leaveToken, splitToken, takeToken } from './token';

afterEach(() => {
  window.history.replaceState(null, '', '/');
});

describe('the token in the address', () => {
  it.each([
    ['#t=abc_-=', 'abc_-=', ''],
    ['#project/ab?t=tok', 'tok', '#project/ab'],
    ['#project/ab?dir=%2Fw&t=tok', 'tok', '#project/ab?dir=%2Fw'],
    ['#project/ab/run/7?t=tok&dir=%2Fw', 'tok', '#project/ab/run/7?dir=%2Fw'],
  ])('%s', (fragment, token, rest) => {
    expect(splitToken(fragment)).toEqual({ token, rest });
  });

  it.each(['', '#projects', '#project/ab?dir=t', '#project/ab?msg=t=x', '#t='])('is not in %j', (fragment) => {
    expect(splitToken(fragment)).toBeUndefined();
  });

  it('leaves it at once, and is kept nowhere', () => {
    window.history.replaceState(null, '', '/next/#project/ab?dir=%2Fw&t=secret');
    const length = window.history.length;
    expect(takeToken()).toBe('secret');
    expect(window.location.href).toMatch(/\/next\/#project\/ab\?dir=%2Fw$/);
    expect(window.history.length).toBe(length);
    expect([window.localStorage.length, window.sessionStorage.length, document.cookie]).toEqual([0, 0, '']);
    expect(takeToken()).toBe('');
  });

  it.each(['/next/', '/next/#project/ab', '/next/#project/ab?dir=%2Fw'])('lives through a reload of %s', (address) => {
    window.history.replaceState(null, '', address);
    leaveToken('secret');
    expect(window.location.hash).toContain('t=secret');
    expect(takeToken()).toBe('secret');
    expect(window.location.pathname + window.location.hash).toBe(address);
  });
});
