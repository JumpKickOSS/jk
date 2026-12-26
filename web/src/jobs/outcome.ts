import type { MemberRun, Run, StepRun, StepState } from './run';

/** What a run's badge says. `interrupted`: it was cut off, and its daemon never said how it ended. */
export type Outcome = 'queued' | 'running' | 'success' | 'failed' | 'cancelled' | 'interrupted';

/**
 * How a run stands. The daemon's word, but for a cancelled run in which something had failed by
 * then: that is a failed one, whatever stopped the rest.
 */
export function outcomeOf(run: Run): Outcome {
  if (run.state !== 'finished') return run.state;
  switch (run.status) {
    case 'succeeded':
      return 'success';
    case 'failed':
      return 'failed';
    default:
      if (run.members.some((m) => m.state === 'failed' || m.steps.some((s) => s.state === 'failed'))) return 'failed';
      return run.status === 'cancelled' ? 'cancelled' : 'interrupted';
  }
}

/** A stage of a member's work: the steps of one name in the plan, as one node of its chain. */
export interface Stage {
  key: string;
  label: string;
  state: StepState;
  steps: StepRun[];
}

/**
 * A member's steps as the chain of their stages, in the order they came up. The names are the
 * packs', so one never seen before is a node like any other. A step without a stage is a node of
 * its own. Resolving is noise when it went well, and is left out then.
 */
export function stagesOf(member: MemberRun): Stage[] {
  const nodes = new Map<string, Stage>();
  for (const step of member.steps) {
    const key = step.stage || step.step;
    const node = nodes.get(key);
    if (node) node.steps.push(step);
    else nodes.set(key, { key, label: capitalized(key), state: 'running', steps: [step] });
  }
  for (const node of nodes.values()) node.state = stageState(node.steps);
  return [...nodes.values()].filter((n) => n.key !== 'resolve' || !['success', 'skipped'].includes(n.state));
}

const capitalized = (word: string): string => word.charAt(0).toUpperCase() + word.slice(1);

function stageState(steps: readonly StepRun[]): StepState {
  if (steps.some((s) => s.state === 'failed')) return 'failed';
  if (steps.some((s) => s.state === 'running')) return 'running';
  // Copying a few files is not what a stage is for: it does not turn a skipped compile green.
  const work = steps.filter((s) => !isHousekeeping(s.step));
  const judged = work.length > 0 ? work : steps;
  if (judged.every((s) => s.state === 'skipped')) return 'skipped';
  if (judged.every((s) => s.state === 'skipped' || s.state === 'cancelled')) return 'cancelled';
  return 'success';
}

const isHousekeeping = (step: string): boolean =>
  step === 'copy-resources' || step.startsWith('write-stamp') || step.startsWith('build-logic-');

/** One line about a run's members, in the words of the terminal's last line; '' before any starts. */
export function memberSummary(run: Run): string {
  const count = (state: MemberRun['state']) => run.members.filter((m) => m.state === state).length;
  const n = run.members.length - count('waiting');
  const [failed, unchanged, built] = [count('failed'), count('unchanged'), count('success')];
  if (n === 0) return '';
  if (failed > 0) return `${modules(n)} · ${failed} failed`;
  if (built === 0 && unchanged > 0) return `Built before, same inputs (${modules(unchanged)} checked)`;
  if (built > 0 && unchanged > 0) return `Built ${modules(built)}, ${unchanged} unchanged`;
  if (built > 0) return `Built ${modules(built)}`;
  return modules(n);
}

const modules = (n: number): string => `${n} ${n === 1 ? 'module' : 'modules'}`;

/** The members as a run lists them: at work first, the latest to stir on top, then failed, then the rest. */
export function orderedMembers(members: readonly MemberRun[]): MemberRun[] {
  const rank = (m: MemberRun) => {
    if (m.state === 'running') return 0;
    return m.state === 'failed' || m.diagnostics.length > 0 ? 1 : 2;
  };
  return [...members].sort((a, b) => rank(a) - rank(b) || b.activeAt - a.activeAt);
}

/** A member's name: its manifest's (without a group before it), else its directory's. */
export function memberName(member: MemberRun): string {
  if (member.name) return member.name.slice(member.name.lastIndexOf(':') + 1);
  return member.member === '.' ? 'project' : member.member.slice(member.member.lastIndexOf('/') + 1);
}
