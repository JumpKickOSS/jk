import { reconcile, snapshot } from 'solid-js';
import type { MemberRecord, RunRecord, TestResult } from '../protocol/wire';
import { isBuild, startEarlier, trim } from './fold';
import { ROOT, addDiagnostic, addTestResult, awaitsRecord, memberState, stepState, type MemberRun, type MemberState, type Run } from './run';

/** One row of `GET /api/history`: a build record with the id its own route takes. */
export interface HistoryRow extends RunRecord {
  id: string;
}

/** A build record as a run. */
export function runOf(row: HistoryRow): Run {
  const slept = row.suspendedMs ?? 0;
  const run: Run = {
    id: row.id,
    record: row.id,
    verb: row.verb,
    dir: row.dir ?? row.workspace,
    workspace: row.workspace,
    buildNumber: row.buildNumber,
    state: row.state === 'running' ? 'running' : 'finished',
    startedAt: row.startedAt ?? row.begunAt,
    members: (row.members ?? []).map((m) => memberOf(m, row)),
    output: [],
    seq: 0,
    estimateSeq: 0,
  };
  for (const d of row.diagnostics ?? []) {
    if (d.diagnostic.severity !== 'error') continue;
    const name = d.member ?? ROOT;
    let member = run.members.find((m) => m.member === name);
    if (!member) {
      member = { member: name, state: 'failed', steps: [], diagnostics: [], activeAt: 0 };
      run.members.push(member);
    }
    addDiagnostic(member, d.step ?? '', d.diagnostic);
  }
  if (row.trigger) run.trigger = row.trigger;
  if (row.session) run.session = row.session;
  if (row.commit) run.commit = row.commit;
  if (row.tests) run.tests = row.tests;
  if (slept > 0) run.sleptMs = slept;
  if (run.state === 'running') {
    return run;
  }
  if (row.status) run.status = row.status;
  if (row.outputLines) run.outputLines = row.outputLines;
  if (row.outputDropped) run.outputDropped = row.outputDropped;
  if (row.finishedAt !== undefined) run.finishedAt = row.finishedAt;
  if (row.durationMs !== undefined) run.durationMs = Math.max(0, row.durationMs - slept);
  return run;
}

function memberOf(record: MemberRecord, row: HistoryRow): MemberRun {
  // A step with no status never started.
  const steps = (record.steps ?? []).flatMap((s) => {
    if (!s.status) return [];
    const step = {
      step: s.step,
      stage: s.stage ?? '',
      state: s.status === 'running' && row.state !== 'running' ? 'cancelled' : stepState(s.status, s.durationMs),
      message: '',
    } as const;
    return [s.durationMs === undefined ? step : { ...step, durationMs: s.durationMs }];
  });
  let state: MemberState;
  if (steps.some((s) => s.state === 'failed')) state = 'failed';
  else if (record.status) state = memberState(record.status);
  else if (steps.length === 0) state = 'waiting';
  else state = row.state === 'running' ? 'running' : 'cancelled'; // cut off with its run
  const member: MemberRun = {
    member: record.member,
    state,
    steps,
    diagnostics: [],
    activeAt: Math.max(0, ...(record.steps ?? []).map((s) => s.endMs ?? s.startMs ?? 0)),
  };
  if (record.name) member.name = record.name;
  if (record.durationMs !== undefined) member.durationMs = record.durationMs;
  return member;
}

/** The times of the daemon the records are of. */
export interface DaemonTime {
  startedAt: number;
  /** How far this page's clock is ahead of the daemon's. */
  behind: number;
}

/**
 * Merges records into the runs, in place (`runs` is a store's draft), newest first.
 *
 * The record of a finished run is the truth about it: its run takes everything from it, and keeps
 * its rows. A record of a run that goes on names its run's workspace, and stands in for it until
 * its first event arrives. Which run a record is: the one it named before, else that of the same
 * job, or while it goes on (when it names no job) of the same build.
 */
export function mergeRecords(runs: Run[], records: readonly HistoryRow[], daemon: DaemonTime): void {
  for (const row of records) {
    const run = runs.find((r) => r.record === row.id) ?? runs.find((r) => isRecordOf(row, r, daemon.startedAt));
    if (!run) {
      const made = runOf(row);
      if (row.state === 'running') made.startedAt = (row.startedAt ?? row.begunAt) + daemon.behind;
      runs.push(made);
      continue;
    }
    run.record = row.id;
    if (row.state !== 'running' || (run.seq === 0 && run.state === 'running')) {
      const { id, job, startedAt } = run;
      const made = runOf(row);
      made.id = id;
      if (job !== undefined) made.job = job;
      if (made.state === 'running' && startedAt !== undefined) made.startedAt = startedAt;
      keepTests(run, made);
      reconcile(made, rowKey)(run);
      continue;
    }
    run.workspace = row.workspace;
    run.buildNumber = row.buildNumber;
    if (row.trigger) run.trigger = row.trigger;
    if (row.session) run.session = row.session;
    if (row.commit) run.commit = row.commit;
    if (run.joinedLate) {
      delete run.joinedLate;
      startEarlier(run, (row.startedAt ?? row.begunAt) + daemon.behind);
    }
  }
  runs.sort(newestFirst);
  trim(runs);
}

/** A record counts the failed tests and does not name them: those the page knows by the events stay. */
function keepTests(run: Run, made: Run): void {
  if (run.testsRead) made.testsRead = true;
  for (const { member: name, diagnostics } of run.members) {
    const member = made.members.find((m) => m.member === name);
    if (!member || member.diagnostics.some((d) => d.diagnostic.test)) continue;
    for (const d of diagnostics) if (d.diagnostic.test) addDiagnostic(member, d.step, snapshot(d.diagnostic));
  }
}

/** One of a run's test results, as its transcript holds it. */
export interface TestEvent {
  member: string;
  step: string;
  result: TestResult;
}

/** Puts the results its transcript holds, oldest first, among a run's errors. */
export function addTests(run: Run, events: readonly TestEvent[]): void {
  run.testsRead = true;
  for (const { member: name, step, result } of events) {
    const member = run.members.find((m) => m.member === name);
    if (member) addTestResult(member, step, result);
  }
}

function isRecordOf(row: HistoryRow, run: Run, daemonStartedAt: number): boolean {
  if (run.job === undefined || run.record !== undefined || row.begunAt < daemonStartedAt) return false;
  return row.job === undefined ? isBuild(run, { ...row, dir: row.dir ?? row.workspace }) : row.job === run.job;
}

/** What keeps a member's, a step's and a diagnostic's row when a record replaces its run. */
function rowKey(item: unknown): unknown {
  const row = item as { member?: string; step?: string; id?: unknown };
  return row.id ?? row.member ?? row.step;
}

/** What goes on is above what finished, and the newest above the rest. */
function newestFirst(a: Run, b: Run): number {
  const live = Number(b.state !== 'finished') - Number(a.state !== 'finished');
  return live || when(b) - when(a);
}

const when = (run: Run): number => run.finishedAt ?? run.startedAt ?? Infinity;

/**
 * The `?since=` that brings the runs up to date: the newest finish, lowered to before the start of
 * any run still held as going, or whose end only its events said: the finish its record will have can
 * be the older one.
 * 0, the whole list, when no record has finished.
 */
export function historySince(runs: readonly Run[]): number {
  let since = 0;
  let open = Infinity;
  for (const run of runs) {
    if (run.record === undefined) continue;
    if (run.state !== 'finished' || awaitsRecord(run)) open = Math.min(open, run.startedAt ? run.startedAt - 1 : 0);
    else since = Math.max(since, run.finishedAt ?? 0);
  }
  return Math.max(0, Math.min(since, open));
}

/**
 * A daemon process went: its job numbers mean nothing any more, and what it ran without a record
 * will send no more events. The runs it finished stay.
 */
export function forgetJobs(runs: Run[]): void {
  for (let i = runs.length - 1; i >= 0; i--) {
    const run = runs[i] as Run;
    if (run.state !== 'finished') runs.splice(i, 1);
    else delete run.job;
  }
}
