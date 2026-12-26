import type { JSX } from '@solidjs/web';
import { Show } from 'solid-js';
import { Tip } from './Tip';

/** The small capitals that name a figure or a panel. */
const LABEL = 'text-2xs/none font-semibold tracking-[0.06em] text-dim uppercase';

/** A box of the page: what it is about, a figure or a control across from that, and its content. */
export function Panel(props: { label: string; tip?: string; aside?: JSX.Element; class?: string; children?: JSX.Element }) {
  return (
    <section aria-label={props.label} class={['min-w-0 rounded-lg border border-line-soft bg-panel px-4 py-3.5', props.class]}>
      <div class="mb-2.75 flex flex-wrap items-baseline gap-x-2.5 gap-y-1">
        <Tip text={props.tip}>
          <span class={LABEL}>{props.label}</span>
        </Tip>
        <div class="ml-auto text-[11px] wrap-anywhere text-dim">{props.aside}</div>
      </div>
      {props.children}
    </section>
  );
}

/** Panels side by side where there is room. */
export function Panels(props: { children: JSX.Element }) {
  return <div class="mb-3.5 grid grid-cols-1 gap-3 min-[861px]:grid-cols-[repeat(auto-fit,minmax(240px,1fr))]">{props.children}</div>;
}

/** A row of figures. */
export function Tiles(props: { children: JSX.Element }) {
  return <dl class="mb-3.5 grid grid-cols-[repeat(auto-fit,minmax(140px,1fr))] gap-3">{props.children}</dl>;
}

/** One figure and its name. `small` is for a text that is longer than a number. */
export function Tile(props: { label: string; tip?: string; small?: boolean; class?: string; children: JSX.Element }) {
  return (
    <div class="flex flex-col gap-1.75 rounded-lg border border-line-soft bg-linear-135 from-panel to-raised px-3.75 py-3">
      <dt class="flex">
        <Tip text={props.tip}>
          <span class={LABEL}>{props.label}</span>
        </Tip>
      </dt>
      <dd class={['font-bold wrap-anywhere', props.small ? 'text-base/[1.3]' : 'text-xl/[1.2]', props.class ?? 'text-bright']}>{props.children}</dd>
    </div>
  );
}

/** How full something is, from 0 to 100; undefined while it is not known. */
export function Meter(props: { percent: number | undefined; label: string; class?: string }) {
  return (
    <div
      role="meter"
      aria-label={props.label}
      aria-valuenow={props.percent}
      aria-valuemin={0}
      aria-valuemax={100}
      class="h-2.5 overflow-hidden rounded-full bg-strong"
    >
      <Show when={props.percent}>
        {(percent) => <div class={['h-full rounded-full', props.class ?? 'bg-code']} style={{ width: `${percent()}%` }} />}
      </Show>
    </div>
  );
}
