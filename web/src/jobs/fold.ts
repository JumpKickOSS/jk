import type { JobEvent } from '../protocol/wire';
import {
  MAX_OUTPUT_LINES,
  MAX_RUNS,
  ROOT,
  addDiagnostic, addTestResult,
  isBuildVerb,
  memberState,
  stepState,
  type MemberRun,
  type Run,
  type StepRun,
} from './run';

/** What a live run is keyed on beside its job's number, which a restarted daemon uses again. */
export interface FoldContext {
  /** This page's clock when the events arrived. */
  at: number;
  /** The daemon process they came from. */
  epoch: string;
  /** They are of the snapshot that opens a stream, so they tell of what may be long past. */
  snapshot?: boolean;
}

/**
 * Folds job events into the runs, newest first, in place: `runs` is a store's draft (or a plain
 * array in a test), and an event writes to its own run, member and step alone.
 *
 * An event of a job this page has no run for is dropped: its job is not a build, or the page came
 * after its `job-started` and the stream's snapshot starts with that.
 */
export function foldEvents(runs: Run[], events: readonly JobEvent[], context: FoldContext): void {
  for (const event of events) foldEvent(runs, event, context);
}

function foldEvent(runs: Run[], event: JobEvent, context: FoldContext): void {
  let run = runs.find((r) => r.job === event.job);
  if (event.type === 'job-queued' || event.type === 'job-started') {
    if (event.type === 'job-started' && !isBuildVerb(event.verb)) {
      if (run) runs.splice(runs.indexOf(run), 1); // it queued before it said what it was
      return;
    }
    // Its record can be here before its first event, and does not name the job.
    run ??= runs.find((r) => event.type === 'job-started' && r.state === 'running' && r.job === undefined && isBuild(r, event));
    if (!run) {
      runs.unshift(newRun(event.job, context.epoch));
      trim(runs);
      run = runs[0];
    }
    if (run) run.job = event.job;
  }
  if (!run || run.state === 'finished') return;
  // The snapshot a reconnect gets repeats what the page has.
  const clock = event.type === 'progress' || event.type === 'eta' ? 'estimateSeq' : 'seq';
  if (event.seq <= run[clock]) return;
  run[clock] = event.seq;
  if (event.type === 'job-started' && run.startedAt === undefined) {
    run.startedAt = context.at;
    if (context.snapshot) run.joinedLate = true;
  }
  apply(run, event, Math.max(0, context.at - (run.startedAt ?? context.at)), context.at);
}

/** Whether a run is this build of the workspace that `dir` is in. */
export function isBuild(run: Run, build: { buildNumber?: number; dir?: string }): boolean {
  return run.buildNumber !== undefined && run.buildNumber === build.buildNumber && run.dir === build.dir;
}

/** Moves a run's start to an earlier time, with all that is counted from it. */
export function startEarlier(run: Run, startedAt: number): void {
  const by = (run.startedAt ?? startedAt) - startedAt;
  if (by <= 0) return;
  run.startedAt = startedAt;
  if (run.estimate) run.estimate.at += by;
  if (run.hold) run.hold.since += by;
  for (const member of run.members) member.activeAt += by;
}

/** Applies one event to its run; `t` is when, in milliseconds since the run started. */
function apply(run: Run, event: JobEvent, t: number, at: number): void {
  switch (event.type) {
    case 'job-queued':
      run.ahead = event.ahead;
      run.waitsFor = event.reason;
      break;
    case 'job-started':
      run.state = 'running';
      run.verb = event.verb;
      run.dir = event.dir;
      delete run.ahead;
      delete run.waitsFor;
      if (event.buildNumber !== undefined) run.buildNumber = event.buildNumber;
      if (event.etaMs) run.estimate = { remainingMs: event.etaMs, at: t };
      break;
    case 'plan':
      // Every member at once, waiting; the stage of a step is said here alone.
      for (const m of event.members ?? []) {
        const member = memberOf(run, m.member);
        member.name = m.name;
        member.stages = Object.fromEntries((m.steps ?? []).flatMap((s) => (s.stage ? [[s.step, s.stage]] : [])));
      }
      break;
    case 'member-started':
      active(run, event.member, t);
      break;
    case 'member-finished': {
      const member = active(run, event.member, t);
      member.state = memberState(event.status);
      member.durationMs = event.durationMs;
      break;
    }
    case 'step-started': {
      const step = stepOf(run, event, t);
      step.state = 'running';
      step.message = '';
      break;
    }
    case 'step-label':
      stepOf(run, event, t).message = event.text;
      break;
    case 'step-waiting':
      stepOf(run, event, t).message = `waiting for ${event.for}`;
      break;
    case 'step-progress':
      active(run, event.member, t);
      break;
    case 'step-finished': {
      const step = stepOf(run, event, t);
      step.state = stepState(event.status, event.durationMs);
      step.durationMs = event.durationMs;
      break;
    }
    case 'output':
      run.output.push({ id: event.seq, member: event.member ?? ROOT, line: event.line });
      if (run.output.length > MAX_OUTPUT_LINES) run.output.splice(0, run.output.length - MAX_OUTPUT_LINES);
      if (event.member) active(run, event.member, t);
      break;
    case 'diagnostic':
      if (event.diagnostic.severity === 'error') {
        addDiagnostic(active(run, event.member ?? ROOT, t), event.step ?? '', event.diagnostic);
      }
      break;
    case 'test-case':
      addTestResult(active(run, event.member, t), event.step, event.result);
      break;
    case 'progress':
      run.progress = { done: event.done, total: event.total };
      if (event.remainingMs !== undefined) estimate(run, event.remainingMs, t);
      break;
    case 'eta':
      estimate(run, event.remainingMs, t);
      if (run.estimate && event.lowMs !== undefined && event.highMs !== undefined) {
        run.estimate.belowMs = Math.max(0, event.remainingMs - event.lowMs);
        run.estimate.aboveMs = Math.max(0, event.highMs - event.remainingMs);
      }
      break;
    case 'hold-started':
      run.hold ??= { since: t, by: 'memory' };
      break;
    case 'job-suspended':
      run.hold ??= { since: t, by: 'person' };
      break;
    case 'hold-ended':
    case 'job-resumed':
      // The countdown goes on from where it stood.
      if (run.hold && run.estimate) run.estimate.at += Math.max(0, t - run.hold.since);
      delete run.hold;
      break;
    case 'clock-gap':
      // The daemon did not run: its clock moved by monoMs at most, this page's by the whole gap.
      if (run.startedAt !== undefined) run.startedAt += Math.max(0, event.gapMs - event.monoMs);
      if (run.estimate) run.estimate.at += event.monoMs;
      run.sleptMs = (run.sleptMs ?? 0) + event.gapMs;
      break;
    case 'downloads':
      if (event.bytes > 0 && event.settled < event.files) {
        run.transfers = { files: event.files, settled: event.settled, bytes: event.bytes, rows: event.rows ?? [] };
      } else {
        delete run.transfers;
      }
      break;
    case 'job-finished': {
      const { status, durationMs, buildNumber } = event.outcome;
      run.state = 'finished';
      run.status = status;
      run.finishedAt = at;
      if (durationMs !== undefined) run.durationMs = Math.max(0, durationMs - (run.sleptMs ?? 0));
      if (buildNumber !== undefined) run.buildNumber = buildNumber;
      // What only a live run shows.
      run.output = [];
      delete run.transfers;
      delete run.estimate;
      delete run.hold;
      break;
    }
    // The rest says nothing the dashboard draws: a phase, a note, test counts (they come with the
    // record), and the servers and application of jk dev.
    case 'phase':
    case 'note':
    case 'test-container':
    case 'sidecar-started':
    case 'sidecar-output':
    case 'sidecar-ready':
    case 'sidecar-exited':
    case 'app-started':
    case 'app-output':
    case 'app-exited':
    case 'dev-ready':
      break;
  }
}

/** What remains, as of `t`. On hold the countdown stands where the hold began, and goes on from there. */
function estimate(run: Run, remainingMs: number, t: number): void {
  const at = run.hold ? run.hold.since : t;
  if (run.estimate) Object.assign(run.estimate, { remainingMs, at });
  else run.estimate = { remainingMs, at };
}

function newRun(job: number, epoch: string): Run {
  return { id: `${job}@${epoch}`, job, verb: '', dir: '', state: 'queued', members: [], output: [], seq: 0, estimateSeq: 0 };
}

/** Drops the oldest finished runs past the cap; one that lives is never dropped. */
export function trim(runs: Run[]): void {
  for (let i = runs.length - 1; i >= 0 && runs.length > MAX_RUNS; i--) {
    if (runs[i]?.state === 'finished') runs.splice(i, 1);
  }
}

function memberOf(run: Run, name: string): MemberRun {
  const held = run.members.find((m) => m.member === name);
  if (held) return held;
  run.members.push({ member: name, state: 'waiting', steps: [], diagnostics: [], activeAt: 0 });
  return run.members[run.members.length - 1] as MemberRun;
}

/** The member an event is about, which is at work. */
function active(run: Run, name: string, t: number): MemberRun {
  const member = memberOf(run, name);
  if (member.state === 'waiting') member.state = 'running';
  member.activeAt = t;
  return member;
}

function stepOf(run: Run, event: { member: string; step: string }, t: number): StepRun {
  const member = active(run, event.member, t);
  const held = member.steps.find((s) => s.step === event.step);
  if (held) return held;
  member.steps.push({ step: event.step, stage: member.stages?.[event.step] ?? '', state: 'running', message: '' });
  return member.steps[member.steps.length - 1] as StepRun;
}
