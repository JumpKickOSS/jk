import { describe, expect, it } from 'vitest';
import type { HostVitals } from '../protocol/wire';
import { cpuPercent, jobsRunning, leasedPercent, memoryUse, uptime } from './vitals';

const host = (fields: Partial<HostVitals>) => ({ host: { cores: 8, totalMemoryBytes: 1000, availableMemoryBytes: 250, ...fields } });

describe('the vitals', () => {
  it('give the memory in use, or nothing before it is known', () => {
    expect(memoryUse(host({}))).toEqual({ bytes: 750, percent: 75 });
    expect(memoryUse(host({ availableMemoryBytes: 2000 }))).toEqual({ bytes: 0, percent: 0 });
    expect(memoryUse(host({ totalMemoryBytes: 0 }))).toBeUndefined();
    expect(memoryUse(undefined)).toBeUndefined();
  });

  it('give no load before the first sample', () => {
    expect(cpuPercent(host({ cpuLoad: -1 }))).toBeUndefined();
    expect(cpuPercent(host({ cpuLoad: 1.2 }))).toBe(100);
  });

  it('give the share of the budget that is lent out', () => {
    expect(leasedPercent({ memory: { budgetBytes: 400, leasedBytes: 100, rssBytes: 0 } })).toBe(25);
    expect(leasedPercent({ memory: { budgetBytes: 0, leasedBytes: 0, rssBytes: 0 } })).toBe(0);
  });

  it('count the jobs at work, not those that wait', () => {
    const job = { dir: '/w', job: 1, since: 0, verb: 'build' };
    expect(jobsRunning({ jobs: [{ ...job, state: 'live' }, { ...job, state: 'queued' }, { ...job, state: 'suspended' }] })).toBe(2);
    expect(jobsRunning({})).toBe(0);
  });

  it('give the uptime in hours, minutes and seconds', () => {
    expect(uptime(1000, 1000 + 26 * 3_600_000 + 5 * 60_000 + 9000)).toBe('26h 5m 9s');
    expect(uptime(5000, 1000)).toBe('0h 0m 0s');
  });
});
