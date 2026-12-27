import type { Diagnostic, JobEvent, JobStatus, TestResult, TestTotals } from '../protocol/wire';

/** How a step stands. `skipped` did no work. */
export type StepState = 'running' | 'success' | 'skipped' | 'failed' | 'cancelled';
/** How a member stands. `waiting` has not started; `unchanged` had no work, its inputs being the same. */
export type MemberState = 'waiting' | 'running' | 'success' | 'unchanged' | 'failed' | 'cancelled';

/** One step of a member. */
export interface StepRun {
  step: string;
  /** The coarse part of the build it belongs to (compile, test); '' when the pack names none. */
  stage: string;
  state: StepState;
  /** What the step says it is doing now; '' before it says anything. */
  message: string;
  durationMs?: number;
}

export interface RunDiagnostic {
  id: number;
  /** The step that reported it; '' for the member's or the run's own. */
  step: string;
  diagnostic: Diagnostic;
}

export interface MemberRun {
  /** The member's directory in the workspace, `.` for its root. */
  member: string;
  /** The name its manifest gives it. */
  name?: string;
  state: MemberState;
  durationMs?: number;
  /** The steps that have started, in that order. */
  steps: StepRun[];
  /** The stage of each step the plan names, for when it starts. */
  stages?: Record<string, string>;
  /** Its errors, bounded ({@link MAX_DIAGNOSTICS}); warnings stay in the record and the terminal. */
  diagnostics: RunDiagnostic[];
  /** When it last did something, in milliseconds since the run started. */
  activeAt: number;
}

/** What remains of a run, as the daemon last said, and when it said so. */
export interface Estimate {
  remainingMs: number;
  /** Milliseconds since the run started. */
  at: number;
  /** The likely range, as distances from `remainingMs`, so that it moves with the countdown. */
  belowMs?: number;
  aboveMs?: number;
}

export interface Transfer {
  name: string;
  bytes: number;
  totalBytes?: number;
}

/** What a run is downloading. */
export interface Transfers {
  files: number;
  settled: number;
  bytes: number;
  rows: Transfer[];
}

export interface OutputLine {
  id: number;
  member: string;
  line: string;
}

/**
 * One job, folded from its events while it lives (fold.ts) and from its build record after
 * (history.ts): the same shape either way, so a screen draws one thing.
 */
export interface Run {
  /** The row's identity in this page. It never changes, so a list keyed on it keeps the row. */
  id: string;
  /** The daemon's job, while that daemon process lives: a restarted one counts from 1 again. */
  job?: number;
  /** The build record's id, once it is known: `<build>@<workspace>`. */
  record?: string;
  verb: string;
  /** Where the run was asked for: the workspace's directory or one inside it. */
  dir: string;
  /** The workspace's root, once a record has named it. */
  workspace?: string;
  buildNumber?: number;
  trigger?: string;
  session?: string;
  commit?: string;
  state: 'queued' | 'running' | 'finished';
  /** How it ended, by the daemon's word. Absent on a finished run: it was cut off without an outcome. */
  status?: JobStatus;
  /** Queued: the jobs ahead of it, and what it waits for. */
  ahead?: number;
  waitsFor?: 'memory' | 'cache';
  /** When it started, by this page's clock: a daemon elsewhere may have another. */
  startedAt?: number;
  /** The page came when it was under way, and has the time it came for its start until a record says better. */
  joinedLate?: boolean;
  /** When it finished, by the daemon's clock once the record is here. */
  finishedAt?: number;
  /** How long it worked: the time the machine slept is not in it. */
  durationMs?: number;
  /** The time the machine slept, or the daemon was stopped, while it ran. */
  sleptMs?: number;
  members: MemberRun[];
  /** Done and total, in the plan's weight units. */
  progress?: { done: number; total: number };
  estimate?: Estimate;
  /** On hold since then (milliseconds since the run started): for memory, or by a person's suspend. */
  hold?: { since: number; by: 'memory' | 'person' };
  transfers?: Transfers;
  /** The console's last lines, while it runs. */
  output: OutputLine[];
  /** Finished: the console lines its transcript holds, and those it had no room for. */
  outputLines?: number;
  outputDropped?: number;
  tests?: TestTotals;
  /** Its failed tests are all read: its record counts them, and its transcript names them. */
  testsRead?: boolean;
  /** The newest event folded, by the job's own count: an event a reconnect repeats is not folded twice. */
  seq: number;
  /** The same for its progress and estimate, which a snapshot sends after events that are newer. */
  estimateSeq: number;
}

/** The root member. */
export const ROOT = '.';

/** The verbs whose jobs are builds to the dashboard. Its live list leaves out the rest: format, lock, clean. */
const BUILD_VERBS: ReadonlySet<string> = new Set(['build', 'test', 'compile', 'native', 'image']);

export const isBuildVerb = (verb: string): boolean => BUILD_VERBS.has(verb);

/** The runs a page holds: as many as the daemon answers of its history. */
export const MAX_RUNS = 200;

/** Console lines kept of a running run. */
export const MAX_OUTPUT_LINES = 8;

/** Errors kept of a member: failed tests and the rest are counted apart, so that neither crowds out the other. */
export const MAX_DIAGNOSTICS = { test: 120, other: 12 } as const;

/** Adds an error to a member, unless it holds enough of its sort. */
export function addDiagnostic(member: MemberRun, step: string, diagnostic: Diagnostic): void {
  const sort = diagnostic.test ? 'test' : 'other';
  let held = 0;
  for (const d of member.diagnostics) if (!d.diagnostic.test === !diagnostic.test) held++;
  const id = (member.diagnostics.at(-1)?.id ?? -1) + 1;
  if (held < MAX_DIAGNOSTICS[sort]) member.diagnostics.push({ id, step, diagnostic });
}

/**
 * Takes one test's result. A failure is one of the member's errors, until the test passes when it
 * is run again; a pack may have reported it as an error too, and that one stands.
 */
export function addTestResult(member: MemberRun, step: string, result: TestResult): void {
  const same = (d: Diagnostic) => JSON.stringify(d.test) === JSON.stringify(result.test);
  const failed = result.outcome === 'failed' || result.outcome === 'aborted';
  const held = member.diagnostics.findIndex((d) => d.diagnostic.test && same(d.diagnostic));
  if (held >= 0) {
    if (!failed) member.diagnostics.splice(held, 1);
    return;
  }
  if (!failed) return;
  const { test, exception, location, stack } = result;
  const message = result.message || result.output?.split('\n').find((l) => l.trim())?.trim() || '';
  addDiagnostic(member, step, {
    severity: 'error',
    message,
    test,
    ...(exception && { exception }),
    ...(location && { location }),
    ...(stack && { stack }),
  });
}

/**
 * Whether a run finished by its events alone: its record, which counts its tests, is yet to be read. One
 * read just before the daemon wrote its end still says that it goes on.
 */
export const awaitsRecord = (run: Run): boolean => run.state === 'finished' && run.job !== undefined && run.seq > 0;

/** Whether the page has yet to read which tests of a finished run failed. */
export const wantsTests = (run: Run): boolean =>
  run.state === 'finished' && run.record !== undefined && !run.testsRead && (run.tests?.failed ?? 0) + (run.tests?.aborted ?? 0) > 0;

/**
 * A step's state from the wire's word for it: an event's, or a record's (which also has `running`
 * and `interrupted`). One that took no time did nothing, whatever it is called.
 */
export function stepState(status: string, durationMs: number | undefined): StepState {
  switch (status) {
    case 'succeeded':
    case 'cached':
      return durationMs === 0 ? 'skipped' : 'success';
    case 'failed':
    case 'interrupted':
      return 'failed';
    case 'cancelled':
    case 'skipped':
      return status;
    default:
      return 'running';
  }
}

/** A finished member's state: `skipped` on the wire is a member whose inputs had not changed. */
export function memberState(status: string): MemberState {
  switch (status) {
    case 'succeeded':
      return 'success';
    case 'skipped':
      return 'unchanged';
    case 'cancelled':
      return 'cancelled';
    default:
      return 'failed';
  }
}

/** Every job event's type: the frames of the dashboard's stream that {@link JobEvent} describes. */
const JOB_EVENTS: Record<JobEvent['type'], true> = {
  'job-queued': true,
  'job-started': true,
  'job-suspended': true,
  'job-resumed': true,
  'job-finished': true,
  phase: true,
  note: true,
  plan: true,
  'member-started': true,
  'member-finished': true,
  'step-started': true,
  'step-progress': true,
  'step-label': true,
  'step-waiting': true,
  'step-finished': true,
  output: true,
  diagnostic: true,
  'test-container': true,
  'test-case': true,
  progress: true,
  eta: true,
  'hold-started': true,
  'hold-ended': true,
  'clock-gap': true,
  downloads: true,
  'sidecar-started': true,
  'sidecar-output': true,
  'sidecar-ready': true,
  'sidecar-exited': true,
  'app-started': true,
  'app-output': true,
  'app-exited': true,
  'dev-ready': true,
};

export const isJobEvent = (type: string): type is JobEvent['type'] => Object.hasOwn(JOB_EVENTS, type);
