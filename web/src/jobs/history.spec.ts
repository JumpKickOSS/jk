import { createStore, flush } from 'solid-js';
import { describe, expect, it } from 'vitest';
import type { EventOf } from '../testing/runs';
import { job, record, runningRecord } from '../testing/runs';
import { addTests, forgetJobs, historySince, mergeRecords, runOf, type HistoryRow, type TestEvent } from './history';
import { outcomeOf } from './outcome';
import { MAX_DIAGNOSTICS, MAX_RUNS, wantsTests, type Run } from './run';

const DAEMON_START = 100;

/** Runs in a store, as the page holds them. */
function held(behind = 0) {
  const [state, setState] = createStore<{ runs: Run[] }>({ runs: [] });
  return {
    state,
    merge: (...rows: HistoryRow[]) => {
      setState((s) => {
        mergeRecords(s.runs, rows, { startedAt: DAEMON_START, behind });
      });
      flush();
    },
    live: (act: (runs: Run[]) => void) => {
      setState((s) => {
        act(s.runs);
      });
      flush();
    },
  };
}

const failed = (over: object = {}): EventOf => ({
  type: 'step-finished',
  member: '.',
  step: 'test',
  status: 'failed',
  durationMs: 9,
  ...over,
});

describe('a build record as a run', () => {
  it('gives each member its steps, with their stage and time', () => {
    const run = runOf(
      record({
        dir: '/w/app',
        trigger: 'cli',
        session: 's1',
        commit: 'abc',
        tests: { total: 4, passed: 3, failed: 0, skipped: 1 },
        members: [
          {
            member: 'app',
            name: 'app',
            status: 'succeeded',
            durationMs: 900,
            steps: [
              { step: 'compile', stage: 'compile', status: 'succeeded', durationMs: 400, startMs: 0, endMs: 400 },
              { step: 'stamp', stage: 'compile', status: 'succeeded', durationMs: 0, startMs: 400, endMs: 400 },
              { step: 'later' },
            ],
          },
          { member: 'lib', status: 'skipped' },
        ],
      }),
    );
    expect(run).toMatchObject({
      id: '4@/w',
      record: '4@/w',
      workspace: '/w',
      dir: '/w/app',
      buildNumber: 4,
      trigger: 'cli',
      session: 's1',
      commit: 'abc',
      startedAt: 1000,
      finishedAt: 3000,
      durationMs: 2000,
      tests: { passed: 3, skipped: 1 },
    });
    expect(run.members.map((m) => [m.member, m.state, m.activeAt])).toEqual([
      ['app', 'success', 400],
      ['lib', 'cancelled', 0],
    ]);
    // The step that never started is not a row.
    expect(run.members[0]?.steps).toEqual([
      { step: 'compile', stage: 'compile', state: 'success', message: '', durationMs: 400 },
      { step: 'stamp', stage: 'compile', state: 'skipped', message: '', durationMs: 0 },
    ]);
  });

  it('shows no test counts for a run that had none, and no job once it is over', () => {
    const run = runOf(record());
    expect(run).not.toHaveProperty('tests');
    expect(run).not.toHaveProperty('job');
  });

  it('keeps a member failed, and the run with it, when the run was cancelled after the failure', () => {
    const run = runOf(
      record({
        status: 'cancelled',
        members: [
          { member: 'a', status: 'cancelled', steps: [{ step: 'test', status: 'failed', durationMs: 9 }] },
          { member: 'b', steps: [{ step: 'compile', status: 'running' }] },
        ],
      }),
    );
    expect(run.members.map((m) => m.state)).toEqual(['failed', 'cancelled']);
    expect(run.members[1]?.steps[0]?.state).toBe('cancelled');
    expect(outcomeOf(run)).toBe('failed');
  });

  it('nests its errors with their source, bounds them, and leaves warnings out', () => {
    const test = { container: ['T'], case: 'one' };
    const snippet = { start: 3, lines: ['x'] };
    const diagnostics = [
      { member: 'a', diagnostic: { severity: 'warning', message: 'w' } },
      { member: 'a', step: 'test', diagnostic: { severity: 'error', message: 'first', test, snippet } },
      { diagnostic: { severity: 'error', message: 'the run' } },
      ...Array.from({ length: 200 }, () => ({ member: 'a', diagnostic: { severity: 'error', message: 't', test } })),
      ...Array.from({ length: 200 }, () => ({ member: 'a', diagnostic: { severity: 'error', message: 'c' } })),
    ] as HistoryRow['diagnostics'] & object;
    const run = runOf(record({ status: 'failed', members: [{ member: 'a', status: 'failed' }], diagnostics }));
    expect(run.members.map((m) => [m.member, m.diagnostics.length])).toEqual([
      ['a', MAX_DIAGNOSTICS.test + MAX_DIAGNOSTICS.other],
      ['.', 1],
    ]);
    expect(run.members[0]?.diagnostics[0]).toMatchObject({ step: 'test', diagnostic: { message: 'first', snippet } });
  });

  it('takes the time the machine slept off what it took', () => {
    expect(runOf(record({ durationMs: 9000, suspendedMs: 7000 }))).toMatchObject({ durationMs: 2000, sleptMs: 7000 });
  });
});

describe('records beside what the page folded', () => {
  it('adds finished runs newest first, once however often they come, and a bounded number', () => {
    const { state, merge } = held();
    const rows = [record({ buildNumber: 1, finishedAt: 100 }), record({ buildNumber: 2, finishedAt: 200 })];
    merge(...rows);
    merge(...rows);
    expect(state.runs.map((r) => r.buildNumber)).toEqual([2, 1]);
    merge(record({ buildNumber: 1, finishedAt: 100, verb: 'test' }));
    expect(state.runs.map((r) => r.verb)).toEqual(['build', 'test']);
    merge(...Array.from({ length: MAX_RUNS + 9 }, (_, i) => record({ buildNumber: i + 10, finishedAt: 1000 + i })));
    expect(state.runs).toHaveLength(MAX_RUNS);
    expect(state.runs[0]?.buildNumber).toBe(MAX_RUNS + 18);
  });

  it('settles the run it folded live with its record, whatever the clocks say, and keeps its rows', () => {
    const { state, merge, live } = held();
    live((runs) => {
      const j = job(runs, 9);
      j.start({ dir: '/w/app' }, 5_000_000);
      j.send(failed());
      j.send({ type: 'output', member: '.', line: 'x' });
      j.finish('failed', 2000, 5_002_000);
    });
    const [run, member, step] = [state.runs[0], state.runs[0]?.members[0], state.runs[0]?.members[0]?.steps[0]];
    const steps = [{ step: 'test', stage: 'test', status: 'failed', durationMs: 9 }];
    merge(record({ status: 'failed', trigger: 'cli', members: [{ member: '.', status: 'failed', steps }] }));
    expect(state.runs).toHaveLength(1);
    expect(state.runs[0]).toBe(run);
    expect(state.runs[0]?.members[0]).toBe(member);
    expect(state.runs[0]?.members[0]?.steps[0]).toBe(step);
    expect(run).toMatchObject({ id: '9@a', record: '4@/w', workspace: '/w', trigger: 'cli', finishedAt: 3000 });
    expect(step?.stage).toBe('test');
  });

  it('names the workspace of a run that goes on, and leaves what its events said', () => {
    const { state, merge, live } = held();
    live((runs) => {
      const j = job(runs, 9);
      j.start({ dir: '/w/app', buildNumber: 4 });
      j.send({ type: 'member-started', member: 'app' });
    });
    merge(runningRecord({ dir: '/w/app', trigger: 'mcp', members: [] }));
    expect(state.runs).toHaveLength(1);
    expect(state.runs[0]).toMatchObject({ workspace: '/w', trigger: 'mcp', buildNumber: 4, members: [{ member: 'app' }] });
  });

  it('never reopens a finished run with a record read too early', () => {
    const { state, merge, live } = held();
    live((runs) => {
      const j = job(runs, 9);
      j.start({ buildNumber: 4 });
      j.finish();
    });
    merge(runningRecord());
    expect(state.runs.map((r) => r.state)).toEqual(['finished']);
  });

  it('finishes a run whose end the stream never brought', () => {
    const { state, merge, live } = held();
    live((runs) => {
      job(runs, 9).start({ etaMs: 5 });
    });
    merge(record());
    expect(state.runs).toHaveLength(1);
    expect(state.runs[0]).toMatchObject({ state: 'finished', status: 'succeeded' });
    expect(state.runs[0]).not.toHaveProperty('estimate');
  });

  it('stands in for a run that goes on until its events come', () => {
    const { state, merge, live } = held();
    const steps = [{ step: 'compile', stage: 'compile', status: 'succeeded', durationMs: 5, startMs: 0, endMs: 5 }];
    merge(runningRecord({ members: [{ member: 'app', steps }] }));
    expect(state.runs[0]).toMatchObject({ state: 'running', startedAt: 900, members: [{ state: 'running' }] });
    live((runs) => {
      const j = job(runs, 9);
      j.start({ buildNumber: 4 });
      j.send({ type: 'member-finished', member: 'app', status: 'succeeded', durationMs: 7 });
      j.finish();
    });
    expect(state.runs).toHaveLength(1);
    expect(state.runs[0]).toMatchObject({ job: 9, state: 'finished', members: [{ state: 'success', steps: [{ step: 'compile' }] }] });
  });

  it('does not take another run of the same job number for it', () => {
    const { state, merge, live } = held();
    live((runs) => {
      job(runs, 9).start({ buildNumber: 5 });
    });
    merge(
      runningRecord({ buildNumber: 4 }),
      runningRecord({ buildNumber: 5, workspace: '/other' }),
      record({ begunAt: DAEMON_START - 1, buildNumber: 5, workspace: '/before' }),
    );
    expect(state.runs).toHaveLength(4);
    expect(state.runs.filter((r) => r.job === 9)).toHaveLength(1);
  });
});

describe('a page that comes while a run goes on', () => {
  const join = (behind = 0) => {
    const page = held(behind);
    page.live((runs) => {
      const j = job(runs, 9);
      j.send({ type: 'job-started', verb: 'build', dir: '/w', buildNumber: 4 }, 60_000, true);
      j.send({ type: 'progress', done: 1, total: 2, remainingMs: 5000 }, 60_000, true);
    });
    page.merge(runningRecord({ begunAt: 20_000 }));
    return page.state.runs[0];
  };

  it('has its start from its record, and the countdown it was given', () => {
    expect(join()).toMatchObject({ startedAt: 20_000, estimate: { remainingMs: 5000, at: 40_000 } });
    expect(join()).not.toHaveProperty('joinedLate');
  });

  it('counts by its own clock when the daemon has another', () => {
    expect(join(30_000)?.startedAt).toBe(50_000);
  });

  it('leaves the start it saw itself alone, which a wait in the queue came before', () => {
    const { state, merge, live } = held();
    live((runs) => {
      job(runs, 9).start({ buildNumber: 4 }, 60_000);
    });
    merge(runningRecord({ begunAt: 20_000 }));
    expect(state.runs[0]?.startedAt).toBe(60_000);
  });
});

describe('reading only what is new', () => {
  it('asks from the newest finish on', () => {
    const { state, merge } = held();
    expect(historySince(state.runs)).toBe(0);
    merge(record({ buildNumber: 1, finishedAt: 100 }), record({ buildNumber: 2, finishedAt: 200 }));
    expect(historySince(state.runs)).toBe(200);
  });

  it('asks again for a run whose end only its events said', () => {
    const { state, merge, live } = held();
    merge(record({ buildNumber: 1, finishedAt: 5000 }));
    live((runs) => {
      const run = job(runs, 9);
      run.start({ buildNumber: 2 }, 1000);
      run.finish('succeeded', 10, 1010);
    });
    merge(runningRecord({ buildNumber: 2, begunAt: 900 })); // written before its end was
    expect(historySince(state.runs)).toBe(999);
    merge(record({ buildNumber: 2, job: 9, finishedAt: 1010, tests: { total: 3, passed: 3 } }));
    expect(state.runs.find((r) => r.buildNumber === 2)?.tests?.total).toBe(3);
    expect(historySince(state.runs)).toBe(5000);
  });

  it('asks again for a run it holds as going, however early that one finishes', () => {
    const { state, merge } = held();
    merge(record({ buildNumber: 2, finishedAt: 200 }), runningRecord({ buildNumber: 1, begunAt: 50 }));
    expect(historySince(state.runs)).toBe(49);
  });
});

describe('a daemon that went', () => {
  it('takes its live runs with it, and the job numbers of the rest', () => {
    const { state, live } = held();
    live((runs) => {
      const done = job(runs, 1);
      done.start();
      done.finish();
      job(runs, 2).start();
      forgetJobs(runs);
    });
    expect(state.runs).toHaveLength(1);
    expect(state.runs[0]).not.toHaveProperty('job');
    // The new process's job 1 is a run of its own.
    live((runs) => {
      job(runs, 1, 'b').start();
    });
    expect(state.runs.map((r) => r.id)).toEqual(['1@b', '1@a']);
  });
});

describe('the failed tests of a run', () => {
  const failed: TestEvent = { member: 'core', step: 'test', result: { test: { container: ['p'], case: 'one' }, outcome: 'failed', message: 'boom' } };
  const row = record({ status: 'failed', job: 7, begunAt: 5000, tests: { total: 1, passed: 0, failed: 1 }, members: [{ member: 'core', status: 'failed' }] });
  const names = (run: Run | undefined) => run?.members.flatMap((m) => m.diagnostics.map((d) => d.diagnostic.test?.case));

  it('stay when its record comes, which only counts them', () => {
    const { state, merge, live } = held();
    live((runs) => {
      const j = job(runs);
      j.start({ dir: '/w' });
      j.send({ type: 'test-case', ...failed });
      j.finish('failed');
    });
    merge(row);
    expect(state.runs).toHaveLength(1);
    expect(names(state.runs[0])).toEqual(['one']);
    expect(wantsTests(state.runs[0] as Run)).toBe(true);
  });

  it('are read from its transcript, once', () => {
    const { state, merge, live } = held();
    merge(row);
    expect(names(state.runs[0])).toEqual([]);
    live((runs) => {
      addTests(runs[0] as Run, [failed, { ...failed, member: 'gone' }]);
    });
    merge(row);
    expect(names(state.runs[0])).toEqual(['one']);
    expect(wantsTests(state.runs[0] as Run)).toBe(false);
  });
});
