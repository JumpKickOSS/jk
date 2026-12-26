import { For, Match, Show, Switch, createEffect, createMemo, createSignal, onSettled } from 'solid-js';
import { duration } from '../lib/format';
import { liveDetail } from '../jobs/label';
import { stagesOf, type Stage } from '../jobs/outcome';
import type { MemberRun, StepRun, StepState } from '../jobs/run';
import { Icon } from '../ui/Icon';
import { Spinner } from '../ui/Spinner';
import { Tip } from '../ui/Tip';
import { Segments } from './Segments';

const NODE: Record<StepState, string> = {
  running: 'border-run-line bg-run-deep text-run-text',
  success: 'border-ok/40 bg-ok-deep/14 text-ok',
  skipped: 'border-dashed border-ok/40 bg-ok-deep/14 text-ok',
  failed: 'border-error/50 bg-error/12 text-error',
  cancelled: 'border-line bg-raised text-muted opacity-55',
};
const EDGE: Record<StepState, string> = {
  running: 'bg-line',
  success: 'bg-ok/45',
  skipped: 'bg-ok/45',
  failed: 'bg-line',
  cancelled: 'bg-line',
};
const BOX = 'flex items-center gap-1.5 rounded-md border px-2.5 py-1.25 text-[11px]/none font-semibold whitespace-nowrap';

/** `compile-tests (212ms)`: a step and how long it took. */
function timed(step: StepRun): string {
  const time = duration(step.durationMs, { compact: true });
  return time ? `${step.step} (${time})` : step.step;
}

/** A step's name under its stage, without the stage's before it: `compile-java` is `java` under Compile. */
const shortStep = (step: StepRun): string =>
  step.stage && step.step.startsWith(`${step.stage}-`) ? step.step.slice(step.stage.length + 1) : step.step;

/**
 * A member's work as the chain of its stages, on one line: where that is longer than the page, it
 * stays at its newest end and is paged from there. A stage opens to its steps; a failed one is open.
 */
export function StageChain(props: { member: MemberRun }) {
  const stages = createMemo(() => stagesOf(props.member));
  /** What the reader opened: undefined until then, null when they closed it. */
  const [chosen, setChosen] = createSignal<string | null | undefined>(undefined);
  const openKey = () => {
    const choice = chosen();
    return choice === undefined ? stages().find((s) => s.state === 'failed')?.key : choice;
  };
  const open = () => stages().find((s) => s.key === openKey());
  const detail = () => liveDetail(props.member);

  const [start, setStart] = createSignal(true);
  const [end, setEnd] = createSignal(true);
  let track: HTMLDivElement | undefined;
  let follows = true;
  const look = () => {
    if (!track) return;
    const max = track.scrollWidth - track.clientWidth;
    if (follows) track.scrollLeft = max;
    setStart(track.scrollLeft <= 1);
    setEnd(track.scrollLeft >= max - 1);
  };
  onSettled(() => {
    if (!track) return undefined;
    const observer = new ResizeObserver(look);
    observer.observe(track);
    return () => {
      observer.disconnect();
    };
  });
  createEffect(() => stages().map((s) => s.label + s.state).join(), look);
  const page = (by: 1 | -1) => {
    if (!track) return;
    const max = track.scrollWidth - track.clientWidth;
    track.scrollLeft = Math.max(0, Math.min(max, track.scrollLeft + by * Math.max(90, track.clientWidth * 0.6)));
    follows = track.scrollLeft >= max - 1;
    look();
  };

  return (
    <div>
      <div class="mt-1.5 flex min-w-0 items-center gap-2">
        <div class="relative min-w-0 flex-[0_1_auto]">
          <Show when={!start()}>
            <PageButton side="left" onClick={() => { page(-1); }} />
          </Show>
          <div ref={(el) => (track = el)} class="flex items-center overflow-hidden">
            <For each={stages()} keyed={(s) => s.key}>
              {(stage, i) => (
                <>
                  <Show when={i() > 0}>
                    <Edge state={stages()[i() - 1]?.state} />
                  </Show>
                  <StageNode
                    stage={stage()}
                    open={openKey() === stage().key}
                    onToggle={() => setChosen(openKey() === stage().key ? null : stage().key)}
                  />
                </>
              )}
            </For>
          </div>
          <Show when={!end()}>
            <PageButton side="right" onClick={() => { page(1); }} />
          </Show>
        </div>
        <Show when={detail()}>
          <span class="min-w-0 flex-1 truncate text-xs/[1.2] font-medium">
            <span class="text-dim">· </span>
            <Segments text={detail()} worker />
          </span>
        </Show>
      </div>
      <Show when={open()}>
        {(stage) => (
          <div
            role="group"
            aria-label={`Steps of ${stage().label}`}
            class={['mt-2 flex flex-wrap items-center gap-y-1.5 rounded-md border px-2.5 py-2', NODE[stage().state], 'bg-console/20']}
          >
            <For each={stage().steps} keyed={(s) => s.step}>
              {(step, i) => (
                <>
                  <Show when={i() > 0}>
                    <Edge state={stage().steps[i() - 1]?.state} />
                  </Show>
                  <Tip text={step().state === 'running' && step().message ? step().message : timed(step())}>
                    <span class={[BOX, NODE[step().state]]}>
                      <Mark state={step().state} />
                      {shortStep(step())}
                    </span>
                  </Tip>
                </>
              )}
            </For>
          </div>
        )}
      </Show>
    </div>
  );
}

function StageNode(props: { stage: Stage; open: boolean; onToggle: () => void }) {
  const steps = () => props.stage.steps.map(timed).join(', ');
  return (
    <Tip text={`${props.stage.key}: ${steps()}`} class="shrink-0">
      <button
        type="button"
        aria-expanded={props.open ? 'true' : 'false'}
        onClick={() => {
          props.onToggle();
        }}
        class={[BOX, NODE[props.stage.state], { 'inset-ring inset-ring-current/60': props.open }]}
      >
        <Mark state={props.stage.state} />
        {props.stage.label}
      </button>
    </Tip>
  );
}

function Mark(props: { state: StepState }) {
  return (
    <Switch>
      <Match when={props.state === 'running'}>
        <Spinner class="size-2.5" />
      </Match>
      <Match when={props.state === 'success' || props.state === 'skipped'}>
        <Icon name="check" />
      </Match>
      <Match when={props.state === 'failed'}>
        <Icon name="x" />
      </Match>
    </Switch>
  );
}

function Edge(props: { state: StepState | undefined }) {
  return <span class={['h-0.5 w-4.5 shrink-0', EDGE[props.state ?? 'running']]} />;
}

function PageButton(props: { side: 'left' | 'right'; onClick: () => void }) {
  return (
    <span
      class={[
        'absolute inset-y-0 z-2 flex w-10 items-center from-panel to-transparent',
        props.side === 'left' ? 'left-0 bg-linear-to-r' : 'right-0 justify-end bg-linear-to-l',
      ]}
    >
      <button
        type="button"
        aria-label={props.side === 'left' ? 'Earlier stages' : 'Later stages'}
        onClick={() => {
          props.onClick();
        }}
        class="flex size-5.5 items-center justify-center rounded-sm border border-line bg-raised text-muted hover:border-neon/60 hover:text-neon"
      >
        <Icon name={props.side === 'left' ? 'chevron-left' : 'chevron-right'} class="size-3.5" />
      </button>
    </span>
  );
}
