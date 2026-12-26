import { Match, Show, Switch, createMemo, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { barPercent, countdown, countdownText, elapsedMs, holdText, type Face } from '../jobs/countdown';
import { outcomeOf } from '../jobs/outcome';
import type { Run } from '../jobs/run';
import { clock, duration } from '../lib/format';
import { Icon } from '../ui/Icon';
import { OUTCOME } from '../ui/Outcome';
import { Spinner } from '../ui/Spinner';

const CHIP = {
  queued: 'bg-dim',
  running: 'bg-run',
  success: 'bg-ok-deep',
  failed: 'bg-error',
  cancelled: 'bg-dim',
  interrupted: 'bg-dim',
};
const FILL = { ...CHIP, success: '', running: '' };
const GRADIENT = 'bg-linear-90 from-bar-from to-bar-to';

/** The run's time so far, renewed each second while it goes on; once it is over, how long it took. */
export function RunTime(props: { run: Run }) {
  return (
    <Show when={props.run.state === 'running'} fallback={duration(props.run.durationMs)}>
      <Elapsed run={props.run} />
    </Show>
  );
}

function Elapsed(props: { run: Run }) {
  const now = useContext(DashboardContext).clock.every(1000);
  return <>{clock(elapsedMs(props.run, now()) / 1000)}</>;
}

/** The bar at the head of a run, as the terminal draws it: the verb, how far it is, and its clocks. */
export function BuildHead(props: { run: Run }) {
  return (
    <Show when={props.run.state === 'running'} fallback={<Bar run={props.run} percent={100} />}>
      <RunningHead run={props.run} />
    </Show>
  );
}

function RunningHead(props: { run: Run }) {
  const now = useContext(DashboardContext).clock.every(1000);
  const percent = createMemo<number>((shown) => barPercent(props.run, now(), shown));
  const face = createMemo<Face | undefined>((shown) => countdown(props.run, now(), shown));
  return <Bar run={props.run} percent={percent()} eta={countdownText(props.run, face())} hold={holdText(props.run, now())} />;
}

function Bar(props: { run: Run; percent: number; eta?: string; hold?: string }) {
  const outcome = () => outcomeOf(props.run);
  const verb = () => props.run.verb.charAt(0).toUpperCase() + props.run.verb.slice(1);
  return (
    <div class="mt-2 mb-1 flex h-5 items-center text-xs">
      <span
        class={[
          'relative z-1 inline-flex h-full shrink-0 items-center gap-1.75 rounded-l-sm pr-4 pl-2.25 font-bold text-white [clip-path:polygon(0_0,calc(100%-8px)_0,100%_50%,calc(100%-8px)_100%,0_100%)]',
          props.hold ? 'bg-dim' : CHIP[outcome()],
        ]}
      >
        <Switch fallback={<Icon name={OUTCOME[outcome()].icon} class="size-3.25" />}>
          <Match when={props.hold}>
            <span class="size-2.25 rounded-[1px] bg-white" />
          </Match>
          <Match when={outcome() === 'running'}>
            <Spinner class="size-2.75 text-white" />
          </Match>
        </Switch>
        {verb()}
      </span>
      <span
        role="progressbar"
        aria-label={`${verb()} progress`}
        aria-valuenow={props.percent}
        aria-valuemin={0}
        aria-valuemax={100}
        class="relative -ml-1.75 h-full min-w-0 flex-1 overflow-hidden rounded-r-sm bg-raised [clip-path:polygon(0_0,100%_0,100%_100%,0_100%,8px_50%)]"
      >
        <span
          class={[
            'absolute inset-y-0 left-0 transition-[width] duration-500',
            props.hold ? 'bg-linear-90 from-dim to-muted' : FILL[outcome()] || GRADIENT,
          ]}
          style={{ width: `${props.percent}%` }}
        />
        <span class="absolute inset-0 flex items-center justify-center text-[11px] font-bold text-white [paint-order:stroke_fill] [-webkit-text-stroke:2px_rgb(0_0_0/0.3)]">
          {props.percent}%
        </span>
      </span>
      <span class="ml-2.5 shrink-0 whitespace-nowrap text-dim">
        <Switch>
          <Match when={props.hold}>
            {' · '}
            <span class="text-text">On hold {props.hold}</span>
          </Match>
          <Match when={props.eta}>
            {' · '}
            <span class="italic">ETA</span> <span class="text-detail">{props.eta}</span>
          </Match>
        </Switch>
        {' · '}
        <RunTime run={props.run} />
      </span>
    </div>
  );
}
