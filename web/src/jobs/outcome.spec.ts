import { describe, expect, it } from 'vitest';
import { job } from '../testing/runs';
import { memberName, memberSummary, orderedMembers, outcomeOf, stagesOf } from './outcome';
import type { MemberRun, Run, StepRun, StepState } from './run';

const step = (name: string, stage: string, state: StepState): StepRun => ({ step: name, stage, state, message: '' });
const member = (...steps: StepRun[]): MemberRun => ({
  member: '.',
  state: 'running',
  steps,
  diagnostics: [],
  activeAt: 0,
});
const chain = (...steps: StepRun[]) => stagesOf(member(...steps)).map((s) => `${s.label} ${s.state}`);

describe('the chain of stages', () => {
  it('gathers the steps of one stage, in the order they came up', () => {
    const stages = stagesOf(
      member(
        step('resolve-deps', 'resolve', 'success'),
        step('compile-java', 'compile', 'success'),
        step('compile-kotlin', 'compile', 'success'),
        step('run-tests', 'test', 'success'),
      ),
    );
    expect(stages.map((s) => [s.label, s.state])).toEqual([
      ['Compile', 'success'],
      ['Test', 'success'],
    ]);
    expect(stages[0]?.steps.map((s) => s.step)).toEqual(['compile-java', 'compile-kotlin']);
  });

  it('names resolving only when it is all there is to see, or went wrong', () => {
    const resolve = (state: StepState) => step('resolve-deps', 'resolve', state);
    expect(chain(resolve('success'), step('ksp', 'generate', 'success'))).toEqual(['Generate success']);
    expect(chain(resolve('skipped'))).toEqual([]);
    for (const state of ['failed', 'running', 'cancelled'] as const) expect(chain(resolve(state))).toEqual([`Resolve ${state}`]);
  });

  it('is skipped when its work was, whatever the housekeeping beside it did', () => {
    expect(
      chain(
        step('compile-java', 'compile', 'skipped'),
        step('build-logic-after-compile', 'compile', 'success'),
        step('write-stamp', 'compile', 'success'),
        step('copy-resources', 'compile', 'success'),
      ),
    ).toEqual(['Compile skipped']);
    expect(chain(step('copy-resources', 'compile', 'success'))).toEqual(['Compile success']);
  });

  it('is failed before running, and running before done', () => {
    expect(chain(step('a', 'compile', 'success'), step('b', 'compile', 'running'))).toEqual(['Compile running']);
    expect(chain(step('a', 'test', 'running'), step('b', 'test', 'failed'))).toEqual(['Test failed']);
  });

  it('takes a stage it never heard of, and a step without one, as nodes like any other', () => {
    expect(chain(step('compile-java', 'compile', 'success'), step('k8s', 'deploy', 'running'))).toEqual([
      'Compile success',
      'Deploy running',
    ]);
    expect(stagesOf(member(step('lock', '', 'success')))).toMatchObject([{ key: 'lock', label: 'Lock' }]);
  });
});

describe('a run and its members', () => {
  it('are told apart: a stopped member is cancelled, the run it is in failed', () => {
    const runs: Run[] = [];
    const j = job(runs);
    const run = j.start();
    j.send({ type: 'step-finished', member: 'a', step: 't', status: 'failed', durationMs: 1 });
    j.finish('cancelled');
    expect(outcomeOf(run)).toBe('failed');
  });

  it('is cancelled when nothing failed, and interrupted when its daemon never said', () => {
    const run = { state: 'finished', status: 'cancelled', members: [] } as unknown as Run;
    expect(outcomeOf(run)).toBe('cancelled');
    expect(outcomeOf({ state: 'finished', members: [] } as unknown as Run)).toBe('interrupted');
  });

  it('lists what runs first, the latest to stir on top, then what failed, then the rest', () => {
    const of = (name: string, state: MemberRun['state'], activeAt: number): MemberRun => ({
      ...member(),
      member: name,
      state,
      activeAt,
    });
    const members = [of('done', 'success', 9), of('old', 'running', 1), of('bad', 'failed', 3), of('new', 'running', 5)];
    expect(orderedMembers(members).map((m) => m.member)).toEqual(['new', 'old', 'bad', 'done']);
  });

  it('sums the members up in one line', () => {
    const line = (...states: MemberRun['state'][]) =>
      memberSummary({ members: states.map((state) => ({ ...member(), state })) } as Run);
    expect(line()).toBe('');
    expect(line('waiting')).toBe('');
    expect(line('success')).toBe('Built 1 module');
    expect(line('success', 'success', 'waiting')).toBe('Built 2 modules');
    expect(line('success', 'success', 'failed')).toBe('3 modules · 1 failed');
    expect(line('unchanged', 'unchanged')).toBe('Built before, same inputs (2 modules checked)');
    expect(line('success', 'unchanged')).toBe('Built 1 module, 1 unchanged');
  });

  it('names a member by its manifest, else by its directory', () => {
    expect(memberName({ ...member(), name: 'dev.x:service' })).toBe('service');
    expect(memberName({ ...member(), member: 'backend/service' })).toBe('service');
    expect(memberName(member())).toBe('project');
  });
});
