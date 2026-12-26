import { For, Show, createMemo } from 'solid-js';
import { duration } from '../lib/format';
import { cellLabel, cellState, lanesOf, openMembers, type CellState } from '../jobs/members';
import { liveDetail } from '../jobs/label';
import { memberName, stagesOf } from '../jobs/outcome';
import type { Project } from '../jobs/projects';
import type { MemberRun, MemberState, Run } from '../jobs/run';
import { Icon } from '../ui/Icon';
import { Tip } from '../ui/Tip';
import { Failures } from './FailReport';
import { Segments } from './Segments';
import { StageChain } from './StageChain';

const CELL: Record<CellState, string> = {
  waiting: 'bg-strong',
  running: 'bg-run shadow-[0_0_6px_--alpha(var(--color-run)/70%)]',
  done: 'bg-ok-deep/55',
  failed: 'bg-error',
  cancelled: 'bg-dim',
};

/** A cell for each member, in the plan's order. */
export function MemberCells(props: { run: Run }) {
  return (
    <ul aria-label="Modules" class="mt-2.5 mb-1.5 flex flex-wrap gap-0.75">
      <For each={props.run.members} keyed={(m) => m.member}>
        {(member) => (
          <li class="flex">
            <Tip text={cellLabel(member())}>
              <span role="img" aria-label={`${cellLabel(member())}, ${cellState(member())}`} class={['size-4.5 rounded-[3px]', CELL[cellState(member())]]} />
            </Tip>
          </li>
        )}
      </For>
    </ul>
  );
}

/** The members at work, each in a row that is its own for as long as it works. */
export function Lanes(props: { run: Run }) {
  const lanes = createMemo<(string | undefined)[]>((before) => lanesOf(props.run, before));
  return (
    <div role="group" aria-label="Workers" class="mt-1 mb-1.5 flex flex-col gap-px text-xs">
      <For each={lanes()} keyed={false}>
        {(name) => <Lane member={props.run.members.find((m) => m.member === name())} />}
      </For>
    </div>
  );
}

function Lane(props: { member: MemberRun | undefined }) {
  return (
    <div class="flex h-4.5 items-baseline gap-1.5 overflow-hidden leading-4.5 whitespace-nowrap">
      <Show
        when={props.member}
        fallback={
          <span class="text-dim">
            ◎ <i>idle</i>
          </span>
        }
      >
        {(member) => (
          <>
            <span class="text-run">◎</span>
            <span class="font-bold text-code">{memberName(member())}</span>
            <span class="text-dim">›</span>
            <span class="font-bold text-run">{stagesOf(member()).findLast((s) => s.state === 'running')?.label ?? 'Working'}</span>
            <Show when={liveDetail(member())}>
              {(detail) => (
                <>
                  <span class="text-dim">›</span>
                  <span class="min-w-0 truncate">
                    <Segments text={detail()} />
                  </span>
                </>
              )}
            </Show>
          </>
        )}
      </Show>
    </div>
  );
}

const DOT: Record<MemberState, string> = {
  waiting: 'bg-strong',
  running: 'bg-run',
  success: 'bg-ok',
  unchanged: 'bg-ok/55',
  failed: 'bg-error',
  cancelled: 'bg-dim',
};

/** The members that did anything: the failed and the slow ones open, every other one folded away. */
export function MemberList(props: { project: Project; run: Run }) {
  const parts = createMemo(() => openMembers(props.run));
  const alone = () => props.run.members.length === 1;
  const others = () => parts().rest.length;
  return (
    <>
      <For each={parts().open} keyed={(o) => o.member.member}>
        {(open) => <Member project={props.project} member={open().member} slow={open().why === 'slow'} alone={alone()} />}
      </For>
      <Show when={others() > 0}>
        <details class="group mt-3" open={alone() && props.run.state === 'running'}>
          <summary class="flex w-fit cursor-pointer list-none items-center gap-1 text-2xs/none font-semibold tracking-[0.06em] text-dim uppercase select-none hover:text-muted">
            <Icon name="chevron-right" class="size-3 transition-transform group-open:rotate-90" />
            {alone() ? 'phases' : `${others()} other module${others() === 1 ? '' : 's'}`}
          </summary>
          <For each={parts().rest} keyed={(m) => m.member}>
            {(member) => <Member project={props.project} member={member()} slow={false} alone={alone()} />}
          </For>
        </details>
      </Show>
    </>
  );
}

function Member(props: { project: Project; member: MemberRun; slow: boolean; alone: boolean }) {
  return (
    <div class="mt-3">
      <Show when={!props.alone}>
        <div class="flex items-center gap-2">
          <span class={['size-2 shrink-0 rounded-full', DOT[props.member.state]]} />
          <Tip text={props.member.member}>
            <span class="truncate text-xs font-medium text-path">{memberName(props.member)}</span>
          </Tip>
          <Show when={props.slow}>
            <span class="rounded-sm border border-warn/45 bg-warn/12 px-1.75 text-xs text-warn">slow</span>
          </Show>
          <span class="ml-auto text-xs text-muted">{duration(props.member.durationMs)}</span>
        </div>
      </Show>
      <Show when={props.member.steps.length > 0}>
        <StageChain member={props.member} />
      </Show>
      <Show when={props.member.diagnostics.length > 0}>
        <Failures project={props.project} member={props.member} />
      </Show>
    </div>
  );
}
