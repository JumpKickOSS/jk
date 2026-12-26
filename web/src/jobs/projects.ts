import { projectId } from '../lib/project-id';
import { outcomeOf } from './outcome';
import type { Run } from './run';

/** A workspace that has been built here, by its runs. */
export interface Project {
  id: string;
  /** The workspace's root. */
  dir: string;
  name: string;
  /** What goes on first, then the newest. */
  runs: Run[];
}

/** The last segment of a path, on any platform. */
export const pathTail = (path: string): string => path.split(/[\\/]/).filter(Boolean).at(-1) ?? path;

/** The last two segments of a path, `…/work/app`, for a row that has no room for all of it. */
export function shortPath(path: string): string {
  const segments = path.split(/[\\/]/).filter(Boolean);
  return segments.length > 2 ? `…/${segments.slice(-2).join('/')}` : path;
}

/**
 * The runs by their workspace, in the order in which the workspaces were last at work: `runs` has
 * what goes on first and then the newest. A run that no record has named the workspace of yet belongs
 * to the known one its directory is in. One that waits for its turn has told no directory, and is left out.
 */
export function projectsOf(runs: readonly Run[]): Project[] {
  const roots = new Set<string>();
  for (const run of runs) if (run.workspace) roots.add(run.workspace);
  const projects = new Map<string, Project>();
  for (const run of runs) {
    const dir = run.workspace || rootOf(run.dir, roots);
    if (!dir) continue;
    const project = projects.get(dir);
    if (project) project.runs.push(run);
    else projects.set(dir, { id: projectId(dir), dir, name: pathTail(dir), runs: [run] });
  }
  return [...projects.values()];
}

function rootOf(dir: string, roots: ReadonlySet<string>): string {
  let found = '';
  for (const root of roots) {
    const inside = dir === root || (dir.startsWith(root) && /[\\/]/.test(dir.charAt(root.length)));
    if (inside && root.length > found.length) found = root;
  }
  return found || dir;
}

/** The runs a project's figures and its chart are taken from. */
export const RECENT = 30;

export interface ProjectFigures {
  /** How many builds there have been, by the newest one's number. */
  builds: number;
  /** The share that passed, as a whole percentage, of those that ran to an end. */
  reliability?: number;
  avgMs?: number;
  minMs?: number;
  maxMs?: number;
  lastFinishedAt?: number;
}

export function figuresOf(project: Project): ProjectFigures {
  const recent = project.runs.slice(0, RECENT);
  const ended = recent.map(outcomeOf).filter((o) => o !== 'running' && o !== 'queued' && o !== 'cancelled');
  const times = recent.flatMap((r) => (r.durationMs ? [r.durationMs] : []));
  const last = project.runs.find((r) => r.finishedAt !== undefined)?.finishedAt;
  const numbered = project.runs.find((r) => r.buildNumber !== undefined)?.buildNumber;
  return {
    builds: numbered ?? project.runs.length,
    ...(ended.length > 0 && { reliability: Math.round((100 * ended.filter((o) => o === 'success').length) / ended.length) }),
    ...(times.length > 0 && {
      avgMs: Math.round(times.reduce((sum, t) => sum + t, 0) / times.length),
      minMs: Math.min(...times),
      maxMs: Math.max(...times),
    }),
    ...(last !== undefined && { lastFinishedAt: last }),
  };
}

/** The run a project's page shows: the one its address names, while there is one, else the newest. */
export function focusOf(runs: readonly Run[], build: number): { run: Run; pinned: boolean } | undefined {
  const pinned = build > 0 ? runs.find((r) => r.buildNumber === build) : undefined;
  const run = pinned ?? runs.find((r) => r.state !== 'finished') ?? runs[0];
  return run && { run, pinned: pinned !== undefined };
}

const TRIGGERS: Record<string, string> = { cli: 'CLI', mcp: 'MCP', web: 'Web', bsp: 'BSP', ci: 'CI' };

/** Who asked for a run: `MCP · claude-code 3f9a`; '' when its record does not say. */
export function originLabel(run: Pick<Run, 'trigger' | 'session'>): string {
  if (!run.trigger) return '';
  const trigger = TRIGGERS[run.trigger] ?? run.trigger;
  return run.session ? `${trigger} · ${run.session}` : trigger;
}
