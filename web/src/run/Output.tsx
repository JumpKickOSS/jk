import { For, Show, createEffect, createMemo, createSignal, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { count } from '../lib/format';
import { clipped, consoleText } from '../lib/console-text';
import { memberName } from '../jobs/outcome';
import type { Run } from '../jobs/run';
import { showProblem } from '../ui/notices';
import { createVirtualRows } from '../ui/virtual';
import { openTranscript, type Transcript } from './transcript';

/** The height of a line, which the class of a row says too. */
const ROW = 20;

/** Everything a finished run printed. It opens at its end, and a line is read as it comes into view. */
export default function Output(props: { run: Run }) {
  const { api, failed } = useContext(DashboardContext);
  const [arrived, setArrived] = createSignal(0);
  const record = createMemo(() => props.run.record ?? '');
  const problem = (e: unknown) => {
    const text = failed(e);
    if (text) showProblem(`Cannot read the output: ${text}`);
  };
  const transcript = createMemo(async (): Promise<Transcript | undefined> => {
    try {
      return await openTranscript(api, record(), { changed: () => setArrived((n) => n + 1), failed: problem });
    } catch (e) {
      problem(e);
      return undefined;
    }
  });
  return (
    <Show when={transcript()} fallback={<p class="mt-2 text-xs text-muted">The output cannot be read.</p>}>
      {(t) => <Lines transcript={t()} arrived={arrived()} run={props.run} />}
    </Show>
  );
}

function Lines(props: { transcript: Transcript; arrived: number; run: Run }) {
  let box: HTMLDivElement | undefined;
  const list = createVirtualRows(
    () => box,
    () => ({ count: props.transcript.count, rowHeight: () => ROW }),
  );
  const names = createMemo(() => new Map(props.run.members.map((m) => [m.member, memberName(m)])));
  const line = (index: number) => (props.arrived >= 0 ? props.transcript.line(index) : undefined);
  createEffect(
    () => ({ transcript: props.transcript, rows: list.rows() }),
    ({ transcript, rows }) => {
      const [first, last] = [rows[0], rows.at(-1)];
      if (!first || !last) return undefined;
      // Pages that are only passed on the way are not asked for.
      const timer = setTimeout(() => {
        transcript.want(first.index, last.index);
      }, 60);
      return () => {
        clearTimeout(timer);
      };
    },
  );
  let opened = false;
  createEffect(
    () => list.height(),
    (height) => {
      if (opened || height === 0 || !box) return;
      opened = true;
      box.scrollTop = height; // its end
    },
  );
  return (
    <>
      <Show when={props.transcript.before > 0 || props.run.outputDropped}>
        <p class="mt-2 text-xs text-dim">
          <Show when={props.transcript.before > 0}>The first {count(props.transcript.before)} lines are not shown here. </Show>
          <Show when={props.run.outputDropped}>{(dropped) => <>{count(dropped())} lines were not kept: the run printed more than its transcript holds.</>}</Show>
        </p>
      </Show>
      <div
        ref={(el) => (box = el)}
        role="log"
        aria-label="Output"
        aria-live="off"
        tabindex="0"
        class="mt-2 h-120 max-h-[70dvh] overflow-auto overscroll-contain rounded-md border border-line-soft bg-console text-xs text-muted"
      >
        <div class="relative min-w-full" style={{ height: `${list.height()}px` }}>
          <div class="absolute top-0 left-0 min-w-full" style={{ transform: `translateY(${list.rows()[0]?.start ?? 0}px)` }}>
            <For each={list.rows()} keyed={(row) => row.index}>
              {(row) => (
                <div class="h-5 px-3 leading-5 whitespace-pre">
                  <Show when={line(row().index)} fallback={<span class="text-dim">…</span>}>
                    {(printed) => (
                      <>
                        <Show when={printed().member}>
                          {(member) => (
                            <>
                              <span class="text-neon">{names().get(member()) ?? member()}</span>
                              <span class="text-dim"> › </span>
                            </>
                          )}
                        </Show>
                        {clipped(consoleText(printed().line))}
                      </>
                    )}
                  </Show>
                </div>
              )}
            </For>
          </div>
        </div>
      </div>
    </>
  );
}
