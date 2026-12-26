import { For, Loading, Match, Show, Switch, createEffect, createSignal, lazy, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { projectHref } from '../core/routes';
import { ago, bytes, count, dateTime, duration } from '../lib/format';
import { clipped, consoleText } from '../lib/console-text';
import { memberName, memberSummary, outcomeOf } from '../jobs/outcome';
import { originLabel, type Project } from '../jobs/projects';
import { wantsTests, type Run, type Transfers } from '../jobs/run';
import { ICON_SQUARE } from '../ui/Button';
import { Icon } from '../ui/Icon';
import { OUTCOME, OutcomeBadge } from '../ui/Outcome';
import { Panel } from '../ui/Panel';
import { Spinner } from '../ui/Spinner';
import { Tip } from '../ui/Tip';
import { showProblem } from '../ui/notices';
import { BuildHead, RunTime } from './BuildHead';
import { Lanes, MemberCells, MemberList } from './Members';

const Output = lazy(() => import('./Output'));

/** One run: how it stands, what it is doing or did, and what went wrong. */
export function RunPanel(props: { project: Project; run: Run; pinned: boolean }) {
  const { readTests } = useContext(DashboardContext);
  createEffect(
    () => (wantsTests(props.run) ? props.run.record : undefined),
    (record) => {
      if (record) void readTests(record);
    },
  );
  const running = () => props.run.state === 'running';
  const several = () => props.run.members.length > 1;
  return (
    <Panel
      label={props.pinned ? 'pinned run' : 'following newest run'}
      class="mb-3.5"
      aside={
        <Show when={props.pinned}>
          <a
            href={projectHref({ id: props.project.id })}
            class="rounded-md border border-line px-2.25 py-1 text-xs font-semibold text-muted hover:text-neon"
          >
            Follow newest
          </a>
        </Show>
      }
    >
      <Facts run={props.run} />
      <Show when={props.run.state !== 'queued'}>
        <BuildHead run={props.run} />
      </Show>
      <Show when={running()}>
        <Switch fallback={<Lanes run={props.run} />}>
          <Match when={props.run.hold?.by === 'memory'}>
            <p class="my-1 text-xs text-dim">JumpKick is waiting for system memory to become available…</p>
          </Match>
          <Match when={props.run.hold}>
            <p class="my-1 text-xs text-dim">This run is suspended.</p>
          </Match>
        </Switch>
        <Show when={props.run.transfers}>{(transfers) => <Downloads transfers={transfers()} />}</Show>
      </Show>
      <Show when={several() && !running()}>
        <MemberCells run={props.run} />
      </Show>
      <MemberList project={props.project} run={props.run} />
      <Show when={props.run.output.length > 0}>
        <LastLines run={props.run} />
      </Show>
      <Show when={several() && running()}>
        <MemberCells run={props.run} />
      </Show>
      <Show when={props.run.state === 'finished' && props.run.record !== undefined && props.run.outputLines}>
        {(lines) => <OutputPart run={props.run} lines={lines()} />}
      </Show>
    </Panel>
  );
}

/** The line at the head: how the run stands, which it is, who asked for it, and when. */
function Facts(props: { run: Run }) {
  const { clock } = useContext(DashboardContext);
  const now = clock.every(60_000);
  const outcome = () => outcomeOf(props.run);
  const word = () => {
    if (outcome() !== 'queued') return `${props.run.buildNumber ? `#${props.run.buildNumber} ` : ''}${OUTCOME[outcome()].word}`;
    return `Queued for ${props.run.waitsFor ?? 'memory'}${props.run.ahead ? ` (${props.run.ahead} ahead)` : ''}`;
  };
  return (
    <div class="mt-1 flex flex-wrap items-center gap-x-2.5 gap-y-1.5 text-xs text-muted">
      <Show when={outcome() === 'running'} fallback={<OutcomeBadge outcome={outcome()}>{word()}</OutcomeBadge>}>
        <span role="img" aria-label="Running" class="inline-flex">
          <Spinner />
        </span>
      </Show>
      <Show when={props.run.buildNumber}>
        <span class="text-base text-text">#{props.run.buildNumber}</span>
      </Show>
      <span>{props.run.verb === 'build' && outcome() !== 'running' ? 'built' : props.run.verb}</span>
      <Show when={props.run.members.length > 1}>
        <span>{memberSummary(props.run)}</span>
      </Show>
      <Show when={originLabel(props.run)}>
        {(origin) => (
          <span
            class={[
              'rounded-sm border px-1.75 text-[11px]',
              props.run.trigger === 'mcp' ? 'border-neon/45 text-neon' : 'border-line',
            ]}
          >
            {origin()}
          </span>
        )}
      </Show>
      <span class="ml-auto inline-flex items-center gap-2.5">
        <Show when={props.run.state !== 'finished' && props.run.job}>{(job) => <Cancel job={job()} />}</Show>
        <span>
          <RunTime run={props.run} />
        </span>
        <Show when={props.run.sleptMs}>
          <Tip text="The machine slept or jk was stopped while this ran; the time is not counted">
            <span class="rounded-sm border border-warn/45 bg-warn/12 px-1.75 text-warn">suspended {duration(props.run.sleptMs)}</span>
          </Tip>
        </Show>
        <Show when={props.run.finishedAt}>
          <Tip text={dateTime(props.run.finishedAt)}>
            <span class="text-dim">{ago(props.run.finishedAt, now())}</span>
          </Tip>
        </Show>
      </span>
    </div>
  );
}

function Cancel(props: { job: number }) {
  const { api, failed } = useContext(DashboardContext);
  const [asked, setAsked] = createSignal(false);
  const cancel = async () => {
    setAsked(true);
    try {
      const { cancelled, note } = await api.cancel(props.job);
      if (!cancelled) showProblem(note ?? 'The run could not be cancelled');
    } catch (e) {
      const problem = failed(e);
      if (problem) showProblem(`Cannot cancel the run: ${problem}`);
    }
    setAsked(false);
  };
  return (
    <Tip text="Cancel this run">
      <button
        type="button"
        aria-label="Cancel this run"
        disabled={asked()}
        onClick={() => void cancel()}
        class={[ICON_SQUARE, 'border-line bg-raised hover:border-error/70 hover:bg-error/20 hover:text-error disabled:opacity-45']}
      >
        <Icon name="ban" class="size-4" />
      </button>
    </Tip>
  );
}

/** What is being fetched, while bytes move. */
function Downloads(props: { transfers: Transfers }) {
  const more = () => Math.max(0, props.transfers.files - props.transfers.settled - props.transfers.rows.length);
  return (
    <div role="group" aria-label="Downloads" class="mt-2.25 text-xs/[1.7]">
      <div>
        Download <span class="text-dim">›</span> {props.transfers.settled}/{props.transfers.files} · {bytes(props.transfers.bytes)}
      </div>
      <For each={props.transfers.rows} keyed={(r) => r.name}>
        {(row) => {
          const percent = () => {
            const { totalBytes } = row();
            return totalBytes ? Math.min(100, Math.round((100 * row().bytes) / totalBytes)) : undefined;
          };
          return (
            <div class="flex items-center gap-2 pl-3.5 text-muted">
              <span class="h-1.25 w-20 shrink-0 overflow-hidden rounded-full bg-line">
                <span class="block h-full bg-run" style={{ width: `${percent() ?? 0}%` }} />
              </span>
              <span class="w-[3.2em] shrink-0 text-right">{percent() === undefined ? '' : `${percent()}%`}</span>
              <span class="truncate">{row().name}</span>
            </div>
          );
        }}
      </For>
      <Show when={more() > 0}>
        <div class="pl-3.5 text-dim">… {more()} more in flight</div>
      </Show>
    </div>
  );
}

/** The console's last lines, while the run goes on. */
function LastLines(props: { run: Run }) {
  const nameOf = (id: string) => {
    const member = props.run.members.find((m) => m.member === id);
    return member ? memberName(member) : id;
  };
  return (
    <div
      role="group"
      aria-label="Output"
      class="mt-2.75 overflow-x-auto rounded-md border border-line-soft bg-console px-3 py-2.25 text-xs/[1.8] wrap-anywhere whitespace-pre-wrap text-muted"
    >
      <For each={props.run.output} keyed={(o) => o.id}>
        {(o) => (
          <div>
            <span class="text-neon">{nameOf(o().member)}</span> <span class="text-dim">›</span> {clipped(consoleText(o().line))}
          </div>
        )}
      </For>
    </div>
  );
}

/** All that a finished run printed, for who opens it. */
function OutputPart(props: { run: Run; lines: number }) {
  const [open, setOpen] = createSignal(false);
  return (
    <div class="mt-3">
      <button
        type="button"
        aria-expanded={open() ? 'true' : 'false'}
        onClick={() => setOpen(!open())}
        class="flex items-center gap-1 text-2xs/none font-semibold tracking-[0.06em] text-dim uppercase hover:text-muted"
      >
        <Icon name={open() ? 'chevron-down' : 'chevron-right'} class="size-3" />
        output · {count(props.lines)} {props.lines === 1 ? 'line' : 'lines'}
      </button>
      <Show when={open()}>
        <Loading fallback={<p class="mt-2 text-xs text-muted">Loading…</p>}>
          <Output run={props.run} />
        </Loading>
      </Show>
    </div>
  );
}
