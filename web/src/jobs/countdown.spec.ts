import { describe, expect, it } from 'vitest';
import { job } from '../testing/runs';
import { barPercent, countdown, countdownText, elapsedMs, holdText } from './countdown';
import type { Run } from './run';

/** A run that started at 1000 by the page's clock, with this estimate. */
function running(etaMs?: number) {
  const runs: Run[] = [];
  const j = job(runs);
  return { ...j, run: j.start(etaMs === undefined ? {} : { etaMs }) };
}

describe('the countdown', () => {
  it('counts whole seconds with the elapsed time', () => {
    const { run } = running(65_000);
    expect(elapsedMs(run, 3500)).toBe(2500);
    expect(countdown(run, 3500)).toEqual({ second: 2, left: 63 });
    expect(countdownText(run, countdown(run, 3500))).toBe('~1m 03s');
  });

  it('takes a new estimate at the next second, and one that is up at once', () => {
    const { run, send } = running(60_000);
    const face = countdown(run, 3100);
    send({ type: 'eta', remainingMs: 40_000 }, 3200);
    expect(countdown(run, 3300, face)).toBe(face);
    expect(countdown(run, 4000, face)).toEqual({ second: 3, left: 39 });
    send({ type: 'eta', remainingMs: 0 }, 3400);
    expect(countdown(run, 3500, face)?.left).toBe(0);
  });

  it('says when the run is past it', () => {
    const { run } = running(5000);
    expect(countdownText(run, countdown(run, 6000))).toBe('0s');
    expect(countdownText(run, countdown(run, 9000))).toBe('+3s');
  });

  it('gives a wide range as one, while it is worth it', () => {
    const { run, send } = running();
    send({ type: 'eta', remainingMs: 100_000, lowMs: 65_000, highMs: 130_000 });
    expect(countdownText(run, countdown(run, 1000))).toBe('1m 05s–2m 10s');
    send({ type: 'eta', remainingMs: 100_000, lowMs: 90_000, highMs: 110_000 });
    expect(countdownText(run, countdown(run, 1000))).toBe('~1m 40s');
  });

  it('stands still on hold', () => {
    const { run, send } = running(60_000);
    send({ type: 'hold-started', needBytes: 1, freeBytes: 0 }, 11_000);
    expect(countdown(run, 11_000)?.left).toBe(50);
    expect(countdown(run, 31_000)?.left).toBe(50);
    expect(holdText(run, 31_000)).toBe('20s');
    send({ type: 'hold-ended', heldMs: 20_000 }, 31_000);
    expect(countdown(run, 32_000)?.left).toBe(49);
    expect(holdText(run, 32_000)).toBe('');
  });

  it('is not there without an estimate, or once the run is over', () => {
    const { run, finish } = running();
    expect(countdown(run, 2000)).toBeUndefined();
    expect(countdownText(run, undefined)).toBe('');
    const other = running(5000);
    other.finish();
    finish();
    expect(countdown(other.run, 2000)).toBeUndefined();
  });
});

describe('the bar', () => {
  it('is the time against the estimate, never back and never full while the run goes', () => {
    const { run, send, finish } = running(10_000);
    expect(barPercent(run, 3500)).toBe(25);
    send({ type: 'eta', remainingMs: 100_000 }, 3500);
    expect(barPercent(run, 3500, 25)).toBe(25);
    expect(barPercent(run, 900_000, 25)).toBe(99);
    finish();
    expect(barPercent(run, 900_000, 99)).toBe(100);
  });

  it('is the plan\'s units when those are further, or all there is', () => {
    const { run, send } = running();
    expect(barPercent(run, 5000)).toBe(0);
    send({ type: 'progress', done: 40, total: 100 });
    expect(barPercent(run, 5000)).toBe(40);
  });

  it('stands still on hold, and is empty while the job queues', () => {
    const { run, send } = running(10_000);
    send({ type: 'hold-started', needBytes: 1, freeBytes: 0 }, 2000);
    expect(barPercent(run, 9000, 10)).toBe(10);
    const runs: Run[] = [];
    job(runs).send({ type: 'job-queued', reason: 'memory', ahead: 1, waitedMs: 0 });
    expect(barPercent(runs[0] as Run, 9000)).toBe(0);
  });
});
