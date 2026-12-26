import { describe, expect, it } from 'vitest';
import { projectId } from '../lib/project-id';
import { record, runningRecord } from '../testing/runs';
import { runOf, type HistoryRow } from './history';
import { figuresOf, focusOf, originLabel, projectsOf, shortPath, type Project } from './projects';
import type { Run } from './run';

const runs = (...rows: Partial<HistoryRow>[]): Run[] => rows.map((r) => runOf(record(r)));
const project = (list: Run[]): Project => projectsOf(list)[0] as Project;

describe('the projects', () => {
  it('are the workspaces, the last at work first, with the newest run first', () => {
    const list = projectsOf(
      runs({ workspace: '/ws/b', buildNumber: 9 }, { workspace: '/ws/a', buildNumber: 3 }, { workspace: '/ws/b', buildNumber: 8 }),
    );
    expect(list.map((p) => [p.name, p.dir, p.id])).toEqual([
      ['b', '/ws/b', projectId('/ws/b')],
      ['a', '/ws/a', projectId('/ws/a')],
    ]);
    expect(list[0]?.runs.map((r) => r.buildNumber)).toEqual([9, 8]);
  });

  it('take a live run that no record has placed yet by its directory', () => {
    const live = (dir: string): Run => ({ ...runOf(runningRecord()), id: dir, dir, workspace: undefined }) as unknown as Run;
    const known = runs({ workspace: '/ws/app' }, { workspace: '/ws/app/nested' });
    const names = (run: Run) => projectsOf([run, ...known]).find((p) => p.runs.includes(run))?.dir;
    expect(names(live('/ws/app/core'))).toBe('/ws/app');
    expect(names(live('/ws/app/nested/core'))).toBe('/ws/app/nested');
    expect(names(live('/ws/apple'))).toBe('/ws/apple');
    expect(names(live(''))).toBeUndefined();
  });
});

describe('the figures', () => {
  it('count the runs that ended, leaving out the cancelled and what goes on', () => {
    const list = [
      runOf(runningRecord({ buildNumber: 5 })),
      ...runs(
        { buildNumber: 4, durationMs: 1000, finishedAt: 9000 },
        { buildNumber: 3, durationMs: 3000, status: 'failed' },
        { buildNumber: 2, durationMs: 2000, status: 'cancelled' },
      ),
    ];
    expect(figuresOf(project(list))).toEqual({
      builds: 5,
      reliability: 50,
      avgMs: 2000,
      minMs: 1000,
      maxMs: 3000,
      lastFinishedAt: 9000,
    });
  });

  it('are of the last thirty runs', () => {
    const rows = Array.from({ length: 40 }, (_, i) => ({ buildNumber: 40 - i, status: i < 30 ? ('succeeded' as const) : ('failed' as const) }));
    expect(figuresOf(project(runs(...rows))).reliability).toBe(100);
  });

  it('say nothing of a project whose first run goes on', () => {
    expect(figuresOf(project([runOf(runningRecord({ buildNumber: 1 }))]))).toEqual({ builds: 1 });
  });

  it('count a run as failed in which a step failed, whatever stopped the rest', () => {
    const members = [{ member: 'core', status: 'failed', steps: [{ step: 'compile', status: 'failed', durationMs: 5 }] }];
    expect(figuresOf(project(runs({ status: 'cancelled', members }))).reliability).toBe(0);
  });
});

describe('the run a page shows', () => {
  const list = runs({ buildNumber: 9 }, { buildNumber: 8, status: 'failed' });
  const live = runOf(runningRecord({ buildNumber: 10 }));

  it.each([
    ['the newest', list, 0, 9, false],
    ['what goes on before that', [live, ...list], 0, 10, false],
    ['the one the address names', [live, ...list], 8, 8, true],
    ['the newest when that one is gone', [live, ...list], 77, 10, false],
  ])('is %s', (_, from, build, number, pinned) => {
    const focus = focusOf(from, build);
    expect([focus?.run.buildNumber, focus?.pinned]).toEqual([number, pinned]);
  });

  it('is none without runs', () => {
    expect(focusOf([], 3)).toBeUndefined();
  });
});

describe('who asked', () => {
  it.each([
    [{ trigger: 'mcp', session: 'claude-code 3f9a' }, 'MCP · claude-code 3f9a'],
    [{ trigger: 'bsp', session: 'IntelliJ-BSP 7b2c' }, 'BSP · IntelliJ-BSP 7b2c'],
    [{ trigger: 'cli' }, 'CLI'],
    [{ trigger: 'cron' }, 'cron'],
    [{}, ''],
  ])('%o is %s', (run, label) => {
    expect(originLabel(run)).toBe(label);
  });
});

it('a path is shortened to its last two segments', () => {
  expect(shortPath('/home/me/src/app')).toBe('…/src/app');
  expect(shortPath('C:\\work\\src\\app')).toBe('…/src/app');
  expect(shortPath('/ws/app')).toBe('/ws/app');
});
