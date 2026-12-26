import type { HistoryRow } from '../jobs/history';
import { foldEvents } from '../jobs/fold';
import type { Run } from '../jobs/run';
import type { EventBase, JobEvent } from '../protocol/wire';

/** A job event without what every one has: `send` fills that in. */
export type EventOf<T extends JobEvent = JobEvent> = T extends JobEvent ? Omit<T, keyof EventBase> & Pick<T, 'type'> : never;

/** A job whose events a test sends, folded into `runs` as the stream's would be. */
export function job(runs: Run[], number = 7, epoch = 'a') {
  let seq = 0;
  const send = (event: EventOf, at = 1000, snapshot = false) => {
    foldEvents(runs, [{ job: number, seq: ++seq, ...event } as JobEvent], { at, epoch, snapshot });
  };
  return {
    send,
    start: (fields: Partial<EventOf<Extract<JobEvent, { type: 'job-started' }>>> = {}, at = 1000) => {
      send({ type: 'job-started', verb: 'build', dir: '/w', ...fields }, at);
      return runs.find((r) => r.job === number) as Run;
    },
    finish: (status: 'succeeded' | 'failed' | 'cancelled' = 'succeeded', durationMs?: number, at = 2000) => {
      const outcome = { job: number, status, exitCode: status === 'succeeded' ? 0 : 1 };
      send({ type: 'job-finished', outcome: durationMs === undefined ? outcome : { ...outcome, durationMs } }, at);
    },
  };
}

/** The record of a build that goes on: it names neither its job nor when it left the queue. */
export function runningRecord(fields: Partial<HistoryRow> = {}): HistoryRow {
  const settled = ['job', 'status', 'startedAt', 'finishedAt', 'durationMs'];
  const kept = Object.entries(record(fields)).filter(([field]) => !settled.includes(field));
  return { ...(Object.fromEntries(kept) as unknown as HistoryRow), state: 'running' };
}

/** A finished, successful build's record, with what a test says of it instead. */
export function record(fields: Partial<HistoryRow> = {}): HistoryRow {
  const buildNumber = fields.buildNumber ?? 4;
  const workspace = fields.workspace ?? '/w';
  return {
    id: `${buildNumber}@${workspace}`,
    workspace,
    buildNumber,
    job: 9,
    verb: 'build',
    state: 'finished',
    status: 'succeeded',
    begunAt: 900,
    startedAt: 1000,
    finishedAt: 3000,
    durationMs: 2000,
    ...fields,
  };
}
