import { For, createMemo } from 'solid-js';
import { duration } from '../lib/format';
import { outcomeOf, type Outcome } from '../jobs/outcome';
import { RECENT } from '../jobs/projects';
import type { Run } from '../jobs/run';
import { OUTCOME } from '../ui/Outcome';

const FILL: Record<Outcome, string> = {
  queued: 'fill-dim',
  running: 'fill-run',
  success: 'fill-ok',
  failed: 'fill-error',
  cancelled: 'fill-dim',
  interrupted: 'fill-warn',
};

const SLOT = 10;
const WIDTH = 8;
const HEIGHT = 100;

/** `#12 · failed · 5.5 s`: a run in a word. */
function said(run: Run): string {
  const number = run.buildNumber ? `#${run.buildNumber}` : '';
  return [number, OUTCOME[outcomeOf(run)].word.toLowerCase(), duration(run.durationMs)].filter(Boolean).join(' · ');
}

/**
 * The last builds as bars, the oldest at the left: as tall as they took, in the colour of how they
 * ended. `runs` has the newest first. There is always room for {@link RECENT}, so that a bar is as
 * wide in every project.
 */
export function BuildBars(props: { runs: Run[] }) {
  const bars = createMemo(() => props.runs.toReversed());
  const longest = createMemo(() => Math.max(1, ...props.runs.map((r) => r.durationMs ?? 0)));
  const height = (run: Run) => Math.max(3, (HEIGHT * (run.durationMs ?? 0)) / longest());
  return (
    <svg
      role="img"
      aria-label={`The last ${props.runs.length} builds`}
      viewBox={`0 0 ${RECENT * SLOT} ${HEIGHT}`}
      preserveAspectRatio="none"
      class="block size-full"
    >
      <For each={bars()} keyed={(r) => r.id}>
        {(run, i) => (
          <g>
            <title>{said(run())}</title>
            {/* The whole slot is what the pointer finds, however short its bar. */}
            <rect x={i() * SLOT} y={0} width={SLOT} height={HEIGHT} fill="transparent" />
            <rect x={i() * SLOT + 1} y={HEIGHT - height(run())} width={WIDTH} height={height(run())} class={FILL[outcomeOf(run())]} />
          </g>
        )}
      </For>
    </svg>
  );
}
