import { describe, expect, it } from 'vitest';
import { job } from '../testing/runs';
import { outcomeOf } from './outcome';
import { MAX_DIAGNOSTICS, MAX_OUTPUT_LINES, MAX_RUNS, isJobEvent, stepState, type Run } from './run';

const failure = (message: string) => ({ severity: 'error', message }) as const;

describe('a job as it goes', () => {
  it('opens a running run, newest first', () => {
    const runs: Run[] = [];
    job(runs, 1).start({ dir: '/a' });
    const run = job(runs, 2).start({ verb: 'test', dir: '/b', buildNumber: 12 }, 5000);
    expect(runs.map((r) => r.job)).toEqual([2, 1]);
    expect(run).toMatchObject({ verb: 'test', dir: '/b', buildNumber: 12, state: 'running', startedAt: 5000 });
    expect(outcomeOf(run)).toBe('running');
  });

  it('leaves out the jobs that build nothing', () => {
    const runs: Run[] = [];
    for (const [i, verb] of ['format', 'lock', 'clean'].entries()) {
      job(runs, i).send({ type: 'job-started', verb, dir: '/w' });
    }
    const queued = job(runs, 9);
    queued.send({ type: 'job-queued', reason: 'memory', ahead: 1, waitedMs: 0 });
    expect(runs).toHaveLength(1);
    queued.send({ type: 'job-started', verb: 'format', dir: '/w' });
    expect(runs).toHaveLength(0);
  });

  it('shows a queued job, with its place in line, that its start turns live', () => {
    const runs: Run[] = [];
    const j = job(runs);
    j.send({ type: 'job-queued', reason: 'memory', ahead: 2, waitedMs: 5 });
    expect(runs[0]).toMatchObject({ state: 'queued', ahead: 2, waitsFor: 'memory' });
    expect(runs[0]?.startedAt).toBeUndefined();
    j.send({ type: 'job-queued', reason: 'memory', ahead: 1, waitedMs: 900 });
    expect(runs[0]?.ahead).toBe(1);
    const id = runs[0]?.id;
    j.start({}, 8000);
    expect(runs).toHaveLength(1);
    expect(runs[0]).toMatchObject({ id, state: 'running', startedAt: 8000 });
    expect(runs[0]).not.toHaveProperty('ahead');
  });

  it('names a test as it fails, once, until it passes when it is run again', () => {
    const runs: Run[] = [];
    const j = job(runs);
    j.start();
    const at = { type: 'test-case', member: 'core', step: 'test' } as const;
    const [one, two] = [{ container: ['p'], case: 'one' }, { container: ['p'], case: 'two' }];
    j.send({ ...at, result: { test: one, outcome: 'failed', message: 'boom', location: { file: 'a_test.go', line: 7 } } });
    j.send({ ...at, result: { test: one, outcome: 'failed', message: 'boom again' } });
    j.send({ ...at, result: { test: two, outcome: 'aborted', output: '\n  cut off\n' } });
    j.send({ ...at, result: { test: { container: ['p'], case: 'three' }, outcome: 'skipped' } });
    const said = () => runs[0]?.members[0]?.diagnostics.map((d) => [d.diagnostic.test?.case, d.diagnostic.message, d.diagnostic.location?.line]);
    expect(said()).toEqual([['one', 'boom', 7], ['two', 'cut off', undefined]]);
    j.send({ ...at, result: { test: one, outcome: 'passed', attempt: 2 } });
    expect(said()).toEqual([['two', 'cut off', undefined]]);
  });

  it('resolves a queued job that was cancelled before it ran', () => {
    const runs: Run[] = [];
    const j = job(runs);
    j.send({ type: 'job-queued', reason: 'memory', ahead: 1, waitedMs: 0 });
    j.finish('cancelled');
    expect(outcomeOf(runs[0] as Run)).toBe('cancelled');
  });

  it('ends as the daemon says, with what it took', () => {
    const runs: Run[] = [];
    for (const [i, status] of (['succeeded', 'failed', 'cancelled'] as const).entries()) {
      const j = job(runs, i);
      j.start();
      j.finish(status, 1200, 9000);
    }
    expect(runs.map((r) => [outcomeOf(r), r.durationMs, r.finishedAt])).toEqual([
      ['cancelled', 1200, 9000],
      ['failed', 1200, 9000],
      ['success', 1200, 9000],
    ]);
  });

  it('ignores the events of a job it does not have, and the types it draws nothing of', () => {
    const runs: Run[] = [];
    job(runs, 1).send({ type: 'member-started', member: '.' });
    expect(runs).toEqual([]);
    const j = job(runs, 2);
    const run = j.start();
    const before = structuredClone(run);
    j.send({ type: 'note', text: 'n' });
    j.send({ type: 'phase', phase: 'resolve', status: 'started' });
    expect({ ...run, seq: 0 }).toEqual({ ...before, seq: 0 });
  });

  it('holds a bounded list, and never drops a run that goes on', () => {
    const runs: Run[] = [];
    job(runs, 0).start();
    for (let i = 1; i <= MAX_RUNS + 5; i++) {
      const j = job(runs, i);
      j.start();
      j.finish();
    }
    expect(runs).toHaveLength(MAX_RUNS);
    expect(runs.at(-1)?.job).toBe(0);
  });

  it('knows every type of job event, and no other frame of the stream', () => {
    for (const type of ['job-started', 'step-finished', 'dev-ready', 'phase']) expect(isJobEvent(type)).toBe(true);
    for (const type of ['status', 'presence', 'toString', 'error']) expect(isJobEvent(type)).toBe(false);
  });
});

describe('members and steps', () => {
  it('gives each member its own chain, with the stages the plan named', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({
      type: 'plan',
      weight: 2,
      members: [
        { member: 'core', name: 'core', weight: 1, steps: [{ step: 'compile', kind: 'go:compile', stage: 'build' }] },
        { member: 'app', name: 'the app', weight: 1, steps: [{ step: 'test', kind: 'go:test', stage: 'test' }] },
      ],
    });
    expect(run.members.map((m) => [m.member, m.name, m.state])).toEqual([
      ['core', 'core', 'waiting'],
      ['app', 'the app', 'waiting'],
    ]);
    j.send({ type: 'member-started', member: 'core' });
    j.send({ type: 'step-started', member: 'core', step: 'compile', kind: 'go:compile' });
    j.send({ type: 'step-finished', member: 'core', step: 'compile', status: 'succeeded', durationMs: 120 });
    j.send({ type: 'member-finished', member: 'core', status: 'succeeded', durationMs: 130 });
    j.send({ type: 'step-started', member: 'app', step: 'test', kind: 'go:test' });
    const [core, app] = run.members;
    expect(core).toMatchObject({ state: 'success', durationMs: 130 });
    expect(core?.steps).toEqual([{ step: 'compile', stage: 'build', state: 'success', message: '', durationMs: 120 }]);
    expect(app).toMatchObject({ state: 'running', steps: [{ step: 'test', stage: 'test', state: 'running' }] });
  });

  it('makes a row for a member and a step that no plan named, without a stage', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'step-started', member: '.', step: 'compile', kind: 'go:compile' });
    expect(run.members).toMatchObject([{ member: '.', state: 'running', steps: [{ step: 'compile', stage: '' }] }]);
  });

  it('takes a member with nothing to do for unchanged, and one that another failure stopped for cancelled', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'member-finished', member: 'a', status: 'skipped', durationMs: 3 });
    j.send({ type: 'member-finished', member: 'b', status: 'failed', durationMs: 3 });
    j.send({ type: 'member-finished', member: 'c', status: 'cancelled', durationMs: 3 });
    expect(run.members.map((m) => m.state)).toEqual(['unchanged', 'failed', 'cancelled']);
    j.finish('failed');
    expect(outcomeOf(run)).toBe('failed');
  });

  it('paints a step that took no time as skipped, and keeps what the daemon timed', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'step-finished', member: '.', step: 'stamp', status: 'succeeded', durationMs: 0 });
    j.send({ type: 'step-finished', member: '.', step: 'compile', status: 'cached', durationMs: 340 });
    expect(run.members[0]?.steps.map((s) => [s.step, s.state, s.durationMs])).toEqual([
      ['stamp', 'skipped', 0],
      ['compile', 'success', 340],
    ]);
  });

  it('reads each of the wire\'s words for a step', () => {
    const words = ['succeeded', 'cached', 'failed', 'interrupted', 'cancelled', 'skipped', 'running'];
    expect(words.map((w) => stepState(w, 5))).toEqual([
      'success',
      'success',
      'failed',
      'failed',
      'cancelled',
      'skipped',
      'running',
    ]);
  });

  it('keeps what a running step says of itself', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'step-started', member: '.', step: 'test', kind: 'go:test' });
    j.send({ type: 'step-label', member: '.', step: 'test', text: 'TestAdd' });
    expect(run.members[0]?.steps[0]?.message).toBe('TestAdd');
    j.send({ type: 'step-waiting', member: '.', step: 'test', for: 'memory' });
    expect(run.members[0]?.steps[0]?.message).toBe('waiting for memory');
  });

  it('notes when each member last did something', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'member-started', member: 'a' }, 1010);
    j.send({ type: 'member-started', member: 'b' }, 1020);
    j.send({ type: 'step-progress', member: 'a', step: 'test', done: 1, total: 2 }, 1030);
    j.send({ type: 'output', member: 'b', line: 'x' }, 1040);
    expect(run.members.map((m) => m.activeAt)).toEqual([30, 40]);
  });
});

describe('what a run shows only while it goes', () => {
  it('keeps the last lines of output, and drops them at the end', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    for (let i = 0; i < 20; i++) j.send({ type: 'output', member: 'app', line: `line ${i}` });
    expect(run.output).toHaveLength(MAX_OUTPUT_LINES);
    expect(run.output.at(-1)).toMatchObject({ member: 'app', line: 'line 19' });
    j.finish();
    expect(run.output).toEqual([]);
  });

  it('shows downloads while bytes move', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'downloads', files: 3, settled: 0, bytes: 0 });
    expect(run.transfers).toBeUndefined();
    const rows = [{ name: 'x.zip', bytes: 50, totalBytes: 80 }];
    j.send({ type: 'downloads', files: 3, settled: 1, bytes: 100, rows });
    expect(run.transfers).toEqual({ files: 3, settled: 1, bytes: 100, rows });
    j.send({ type: 'downloads', files: 3, settled: 3, bytes: 240 });
    expect(run.transfers).toBeUndefined();
  });

  it('drops the downloads, the estimate and a hold at the end, whether or not their last event came', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start({ etaMs: 9000 });
    j.send({ type: 'downloads', files: 3, settled: 1, bytes: 100 });
    j.send({ type: 'hold-started', needBytes: 1, freeBytes: 0 });
    expect(run).toMatchObject({ transfers: { files: 3 }, estimate: { remainingMs: 9000 }, hold: { by: 'memory' } });
    j.finish();
    for (const field of ['transfers', 'estimate', 'hold']) expect(run).not.toHaveProperty(field);
  });
});

describe('errors', () => {
  it('nests each under its member, keeps them past the end, and leaves warnings out', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    const diagnostic = {
      ...failure('want 2, got 3'),
      test: { container: ['example.com/app'], case: 'TestAdd' },
      location: { file: 'add_test.go', line: 4 },
      snippet: { start: 3, lines: ['x', 'y'] },
    };
    j.send({ type: 'diagnostic', member: 'app', step: 'test', diagnostic });
    j.send({ type: 'diagnostic', member: 'app', diagnostic: { severity: 'warning', message: 'w' } });
    j.send({ type: 'diagnostic', diagnostic: failure('the run') });
    j.finish('failed');
    expect(run.members.map((m) => [m.member, m.diagnostics])).toEqual([
      ['app', [{ id: 0, step: 'test', diagnostic }]],
      ['.', [{ id: 0, step: '', diagnostic: failure('the run') }]],
    ]);
  });

  it('bounds them for each member, failed tests apart from the rest', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    for (let i = 0; i < MAX_DIAGNOSTICS.test + 30; i++) {
      j.send({ type: 'diagnostic', member: 'a', diagnostic: { ...failure('t'), test: { container: ['T'] } } });
    }
    for (let i = 0; i < MAX_DIAGNOSTICS.other + 30; i++) {
      j.send({ type: 'diagnostic', member: 'a', diagnostic: failure('c') });
    }
    j.send({ type: 'diagnostic', member: 'b', diagnostic: failure('c') });
    expect(run.members.map((m) => m.diagnostics.length)).toEqual([MAX_DIAGNOSTICS.test + MAX_DIAGNOSTICS.other, 1]);
  });
});

describe('the time of a run', () => {
  it('seeds the estimate from the start and moves it with each word of what remains', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start({ etaMs: 9000 });
    expect(run.estimate).toEqual({ remainingMs: 9000, at: 0 });
    j.send({ type: 'eta', remainingMs: 7000, lowMs: 6000, highMs: 9500 }, 2000);
    expect(run.estimate).toEqual({ remainingMs: 7000, at: 1000, belowMs: 1000, aboveMs: 2500 });
    j.send({ type: 'progress', done: 1, total: 4, remainingMs: 5000 }, 4000);
    expect(run).toMatchObject({ progress: { done: 1, total: 4 }, estimate: { remainingMs: 5000, at: 3000, belowMs: 1000 } });
  });

  it('holds the countdown for as long as the run is on hold', () => {
    for (const [on, off] of [
      [{ type: 'hold-started', needBytes: 1, freeBytes: 0 }, { type: 'hold-ended', heldMs: 5 }],
      [{ type: 'job-suspended' }, { type: 'job-resumed', suspendedMs: 5 }],
    ] as const) {
      const runs: Run[] = [];
      const j = job(runs);
      const run = j.start({ etaMs: 9000 });
      j.send(on, 3000);
      j.send(on, 3500);
      expect(run.hold?.since).toBe(2000);
      j.send({ type: 'progress', done: 1, total: 4, remainingMs: 6000 }, 4000);
      expect(run.estimate).toMatchObject({ remainingMs: 6000, at: 2000 });
      j.send(off, 6000);
      expect(run.hold).toBeUndefined();
      expect(run.estimate?.at).toBe(5000);
      j.send(off, 8000);
      expect(run.estimate?.at, 'an end without a hold').toBe(5000);
    }
  });

  it('takes the time the machine slept off the run', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start({ etaMs: 9000 }, 1000);
    j.send({ type: 'clock-gap', gapMs: 60_000, monoMs: 0 }, 62_000);
    expect(run).toMatchObject({ startedAt: 61_000, sleptMs: 60_000, estimate: { at: 0 } });
    j.finish('succeeded', 65_000);
    expect(run.durationMs).toBe(5000);
  });
});

describe('a stream that was lost', () => {
  it('repeats what the page has without doubling it, and brings what it missed', () => {
    const runs: Run[] = [];
    const first = job(runs);
    const run = first.start();
    first.send({ type: 'diagnostic', member: 'a', diagnostic: failure('once') });
    first.send({ type: 'member-finished', member: 'a', status: 'failed', durationMs: 5 });
    first.send({ type: 'output', member: 'b', line: 'kept' });
    // The snapshot starts from the job's beginning.
    const again = job(runs);
    again.start({}, 3000);
    again.send({ type: 'diagnostic', member: 'a', diagnostic: failure('once') });
    again.send({ type: 'member-started', member: 'a' });
    again.send({ type: 'member-finished', member: 'b', status: 'skipped', durationMs: 5 });
    expect(run.members.map((m) => [m.state, m.diagnostics.length])).toEqual([
      ['failed', 1],
      ['running', 0],
    ]);
    again.send({ type: 'member-finished', member: 'b', status: 'skipped', durationMs: 5 });
    expect(run.members[1]?.state).toBe('unchanged');
    expect(runs).toHaveLength(1);
  });

  it('takes a snapshot\'s newest progress, though older than its other events, and not twice', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    run.seq = 50;
    j.send({ type: 'progress', done: 3, total: 4, remainingMs: 900 });
    expect(run).toMatchObject({ progress: { done: 3 }, estimate: { remainingMs: 900, at: 0 }, seq: 50 });
    const again = job(runs);
    again.start({}, 1500);
    again.send({ type: 'progress', done: 3, total: 4, remainingMs: 900 }, 1500);
    expect(run.estimate?.at, 'the countdown does not begin again').toBe(0);
  });

  it('never brings a finished run back', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.finish();
    j.send({ type: 'progress', done: 1, total: 4 });
    j.send({ type: 'member-started', member: 'late' });
    expect(run).toMatchObject({ state: 'finished', members: [] });
  });
});
