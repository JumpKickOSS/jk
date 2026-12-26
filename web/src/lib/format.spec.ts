import { describe, expect, it } from 'vitest';
import { ago, agoInFull, bytes, clock, count, dateTime, duration, gib, mib } from './format';
import { projectId } from './project-id';

describe('figures', () => {
  it('writes a time taken one way everywhere', () => {
    expect([820, 5500, 65_500, 3_605_000].map((ms) => duration(ms))).toEqual(['820 ms', '5.5 s', '1m 05s', '1h 00m 05s']);
    expect(clock(3605)).toBe('1h 00m 05s');
    expect(duration(undefined)).toBe('');
    const compact = [0, 360, 1200, 12_000, 65_000].map((ms) => duration(ms, { compact: true }));
    expect(compact).toEqual(['0ms', '360ms', '1.2s', '12s', '1m 05s']);
  });

  it('writes how long ago', () => {
    const now = 10 * 86_400_000;
    expect([30 * 60, 90, 5, 0.01].map((minutes) => ago(now - minutes * 60_000, now))).toEqual(['1d ago', '1h ago', '5m ago', 'just now']);
    expect(ago(undefined, now)).toBe('');
    expect(agoInFull(now - (86_400_000 + 2 * 3_600_000 + 3 * 60_000 + 4000), now)).toBe('1d 2h 3m 4s ago');
    expect(agoInFull(now - 3_600_000, now)).toBe('1h 0m 0s ago');
    expect(agoInFull(now, now)).toBe('0s ago');
    expect(agoInFull(undefined, now)).toBe('never');
  });

  it('writes a moment in the zone of the page', () => {
    expect(dateTime(new Date(2026, 7, 16, 14, 3, 9).getTime())).toBe('2026-08-16 14:03:09');
    expect([dateTime(undefined), dateTime(0), dateTime(NaN)]).toEqual(['', '', '']);
  });

  it('writes sizes', () => {
    expect([0, 900, 4608, 812 * 1_048_576, 1.5 * 2 ** 30].map(bytes)).toEqual(['0 B', '900 B', '4.5 KiB', '812 MiB', '1.5 GiB']);
    expect([mib(281_018_368), mib(281_018_368, 1), mib(undefined), mib(-1)]).toEqual(['268 MiB', '268.0 MiB', '—', '—']);
    expect([gib(2 ** 34), gib(undefined)]).toEqual(['16.0 GiB', '—']);
    expect(count(undefined)).toBe('—');
  });
});

describe('a project\'s id', () => {
  it('is short, and the same for a path as ever: bookmarks hold it', () => {
    expect(['/w', '/home/me/src/demo'].map(projectId)).toEqual(['5ad1f58ba598', 'ad5fbfcd7a90']);
  });
});
