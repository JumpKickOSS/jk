import { describe, expect, it } from 'vitest';
import { record } from '../testing/runs';
import { runOf } from './history';
import { MAX_LANES, SLOW_MIN_MS, cellLabel, cellState, lanesOf, openMembers } from './members';
import { addDiagnostic, type MemberRun, type MemberState, type Run, type StepRun } from './run';

const step = (name: string, stage: string, state: StepRun['state'] = 'success'): StepRun => ({ step: name, stage, state, message: '' });
const member = (name: string, state: MemberState, over: Partial<MemberRun> = {}): MemberRun => ({
  member: name,
  state,
  durationMs: 1000,
  steps: [],
  diagnostics: [],
  activeAt: 0,
  ...over,
});
const run = (members: MemberRun[], state: Run['state'] = 'finished', over: Partial<Run> = {}): Run => ({ ...runOf(record()), state, members, ...over });
const names = (members: MemberRun[]) => members.map((m) => m.member).sort();

describe('a cell', () => {
  it('says how its member stands, and where it is', () => {
    const broken = member('web', 'success');
    addDiagnostic(broken, '', { severity: 'error', message: 'x' });
    const testing = member('backend/service', 'running', { steps: [step('compile-main', 'compile'), step('test', 'test', 'running')] });
    const cells = [member('core', 'success'), member('api', 'unchanged'), testing, broken, member('cli', 'waiting'), member('old', 'cancelled')];
    expect(cells.map(cellState)).toEqual(['done', 'done', 'running', 'failed', 'waiting', 'cancelled']);
    expect(cellLabel(testing)).toBe('service · Test');
    expect(cellLabel(member('cli', 'waiting'))).toBe('cli · not started');
    expect(cellLabel(member('core', 'success'))).toBe('core');
  });
});

describe('the rows of the members at work', () => {
  it('stay where they are, and stay as many', () => {
    const others = ['a', 'b', 'c'].map((m) => member(m, 'waiting'));
    const first = lanesOf(run([member('rest', 'running', { activeAt: 2 }), member('core', 'running'), ...others], 'running'));
    expect(first).toEqual(['rest', 'core', undefined, undefined]);
    expect(first).toHaveLength(MAX_LANES);
    const second = lanesOf(run([member('rest', 'success'), member('core', 'running'), ...others], 'running'), first);
    expect(second).toEqual([undefined, 'core', undefined, undefined]);
    const third = lanesOf(run([member('a', 'running', { activeAt: 9 }), member('core', 'running'), ...others.slice(1)], 'running'), second);
    expect(third).toEqual(['a', 'core', undefined, undefined]);
  });

  it('are one for a run of one member, and none once it is over', () => {
    expect(lanesOf(run([member('.', 'running')], 'running'))).toEqual(['.']);
    expect(lanesOf(run([], 'running'))).toEqual([undefined]);
    expect(lanesOf(run([member('.', 'success')]), ['.'])).toEqual([]);
  });
});

describe('the members a page opens', () => {
  it('are the failed ones, and then the slow', () => {
    const { open, rest } = openMembers(
      run([
        member('a', 'success'),
        member('b', 'success', { durationMs: 1200 }),
        member('c', 'success', { durationMs: 900 }),
        member('slow', 'success', { durationMs: 40_000 }),
        member('broken', 'failed'),
        member('never', 'waiting'),
      ]),
    );
    expect(open.map((o) => [o.member.member, o.why])).toEqual([['broken', 'failed'], ['slow', 'slow']]);
    expect(names(rest)).toEqual(['a', 'b', 'c']);
  });

  it('are not the slowest of a quick run, nor the only one', () => {
    expect(openMembers(run([member('a', 'success', { durationMs: 10 }), member('b', 'success', { durationMs: SLOW_MIN_MS - 1 })])).open).toEqual([]);
    expect(openMembers(run([member('a', 'success', { durationMs: 90_000 })])).open).toEqual([]);
    expect(openMembers(run([member('a', 'failed')])).open).toHaveLength(1);
  });

  it('are none of a cancelled run', () => {
    const { open, rest } = openMembers(run([member('a', 'success'), member('b', 'cancelled')]));
    expect(open).toEqual([]);
    expect(names(rest)).toEqual(['a', 'b']);
  });
});
