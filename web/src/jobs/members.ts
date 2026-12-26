import { memberName, orderedMembers, outcomeOf, stagesOf } from './outcome';
import type { MemberRun, Run } from './run';

// A run's members as its page shows them: a cell for each, a row for each that is at work, and the
// failed and the slow ones opened.

/** What a member's cell says. */
export type CellState = 'waiting' | 'running' | 'done' | 'failed' | 'cancelled';

export function cellState(member: MemberRun): CellState {
  if (member.state === 'failed' || member.diagnostics.length > 0) return 'failed';
  return member.state === 'success' || member.state === 'unchanged' ? 'done' : member.state;
}

/** `service · Test`: a member, and the stage it is in or the last it reached. */
export function cellLabel(member: MemberRun): string {
  if (member.state === 'waiting') return `${memberName(member)} · not started`;
  const stages = stagesOf(member);
  const stage = stages.findLast((s) => s.state === 'running') ?? stages.at(-1);
  return stage ? `${memberName(member)} · ${stage.label}` : memberName(member);
}

/** The most rows the members at work get, however many they are. */
export const MAX_LANES = 4;

/**
 * Who stands in each row of the members at work, from who stood there before. A row stays: it is
 * empty when its member is done, and a member keeps its row for as long as it works, so that the
 * page neither grows nor jumps during a run. There are as many as the run has members, up to {@link MAX_LANES}.
 */
export function lanesOf(run: Run, before: readonly (string | undefined)[] = []): (string | undefined)[] {
  if (outcomeOf(run) !== 'running') return [];
  const working = orderedMembers(run.members.filter((m) => m.state === 'running')).map((m) => m.member);
  const size = Math.min(MAX_LANES, Math.max(before.length, run.members.length, 1));
  const lanes = Array.from({ length: size }, (_, i) => {
    const member = before[i];
    return member !== undefined && working.includes(member) ? member : undefined;
  });
  for (const member of working) {
    const free = lanes.indexOf(undefined);
    if (free < 0) break;
    if (!lanes.includes(member)) lanes[free] = member;
  }
  return lanes;
}

/** A member is slow when it took this many times the median, and this long at least. */
const SLOW_FACTOR = 2;
export const SLOW_MIN_MS = 5000;
const SLOW_MAX = 3;

export interface OpenMember {
  member: MemberRun;
  why: 'failed' | 'slow';
}

/** The members a run's page opens, failed ones and then the slowest, and the others that did anything. */
export function openMembers(run: Run): { open: OpenMember[]; rest: MemberRun[] } {
  const failed = run.members.filter((m) => cellState(m) === 'failed');
  const timed = run.members.filter((m) => cellState(m) === 'done' && m.durationMs !== undefined);
  const time = (m: MemberRun) => m.durationMs ?? 0;
  const bar = Math.max(SLOW_MIN_MS, SLOW_FACTOR * median(timed.map(time)));
  const slow =
    run.members.length > 1
      ? timed
          .filter((m) => time(m) >= bar)
          .sort((a, b) => time(b) - time(a))
          .slice(0, SLOW_MAX)
      : [];
  return {
    open: [
      ...orderedMembers(failed).map((member) => ({ member, why: 'failed' as const })),
      ...slow.map((member) => ({ member, why: 'slow' as const })),
    ],
    rest: orderedMembers(run.members.filter((m) => m.state !== 'waiting' && !failed.includes(m) && !slow.includes(m))),
  };
}

function median(values: number[]): number {
  if (values.length === 0) return 0;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 === 1 ? (sorted[mid] ?? 0) : ((sorted[mid - 1] ?? 0) + (sorted[mid] ?? 0)) / 2;
}
