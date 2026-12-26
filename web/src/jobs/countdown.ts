import { clock } from '../lib/format';
import { outcomeOf } from './outcome';
import type { Run } from './run';

// A run's two clocks and its bar, from the run and the page's clock. Both faces count the same
// whole seconds since the run started, so that they change at the same moment.

/** How long a run has gone on, in milliseconds. */
export const elapsedMs = (run: Run, now: number): number => Math.max(0, now - (run.startedAt ?? now));

const wholeSeconds = (ms: number): number => Math.floor(ms / 1000);

/** The second, since the run started, at which the estimate has it end; undefined without one. */
function deadline(run: Run, now: number): number | undefined {
  if (run.state !== 'running' || !run.estimate) return undefined;
  // On hold the end moves away as fast as the clock runs.
  const held = run.hold ? Math.max(0, elapsedMs(run, now) - run.hold.since) : 0;
  return wholeSeconds(run.estimate.at + run.estimate.remainingMs + held);
}

/** The face of a countdown at one second of its run. */
export interface Face {
  second: number;
  /** Seconds to go; below zero, how far past the estimate the run is. */
  left: number;
}

/**
 * The countdown's next face. It changes once a second: a new estimate that falls between two ticks
 * waits for the next, so that the figure does not flicker. One that reaches zero shows at once.
 */
export function countdown(run: Run, now: number, shown?: Face): Face | undefined {
  const end = deadline(run, now);
  if (end === undefined) return undefined;
  const second = wholeSeconds(elapsedMs(run, now));
  const left = end - second;
  if (shown && shown.second === second && shown.left > 0 && left > 0) return shown;
  return { second, left };
}

/** `~1m 05s`, `1m 05s–2m 10s` for a wide range, `0s` on time and `+3s` past it; '' without an estimate. */
export function countdownText(run: Run, face: Face | undefined): string {
  if (!face) return '';
  const { left } = face;
  if (left <= 0) return left === 0 ? '0s' : `+${clock(-left)}`;
  const { belowMs = 0, aboveMs = 0 } = run.estimate ?? {};
  if (left >= 10 && belowMs + aboveMs > 0.4 * left * 1000) {
    // One figure would claim a precision that the estimate does not have.
    return `${clock(Math.max(0, Math.round(left - belowMs / 1000)))}–${clock(Math.round(left + aboveMs / 1000))}`;
  }
  return `~${clock(left)}`;
}

/** How long the run has been on hold, `12s`; '' when it is not. */
export function holdText(run: Run, now: number): string {
  if (!run.hold || run.state !== 'running') return '';
  return clock(wholeSeconds(elapsedMs(run, now) - run.hold.since));
}

/**
 * How full a run's bar is, from 0 to 100: its time against its estimate, or the plan's units done
 * when they are further. It never goes back from `shown`, stands still on hold, and is full only when the run is over.
 */
export function barPercent(run: Run, now: number, shown = 0): number {
  if (outcomeOf(run) === 'queued') return 0;
  if (run.state === 'finished') return 100;
  const { done, total } = run.progress ?? { done: 0, total: 0 };
  if (run.hold && shown > 0) return shown;
  let percent = total > 0 ? (100 * done) / total : 0;
  if (run.estimate) {
    const elapsed = elapsedMs(run, now);
    const left = Math.max(0, run.estimate.at + run.estimate.remainingMs - elapsed);
    if (elapsed > 0) percent = Math.max(percent, (100 * elapsed) / (elapsed + left));
  }
  return Math.max(shown, Math.min(99, Math.round(percent)));
}
