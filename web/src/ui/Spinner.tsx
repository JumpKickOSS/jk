import { Show, createSignal, onSettled, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';

/** How often a spinner turns by an eighth. */
const STEP_MS = 125;

/**
 * Says that something goes on. It turns by the page's clock, eight times a second and in step with
 * every other: a CSS animation would have the browser draw every frame. One that is out of sight, or
 * whose reader asked for less motion, stands still and costs nothing.
 */
export function Spinner(props: { class?: string }) {
  const [seen, setSeen] = createSignal(false);
  let mark: HTMLSpanElement | undefined;
  onSettled(() => {
    if (!mark || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return undefined;
    const observer = new IntersectionObserver((entries) => {
      setSeen(entries.at(-1)?.isIntersecting ?? false);
    });
    observer.observe(mark);
    return () => {
      observer.disconnect();
    };
  });
  return (
    <span ref={(el) => (mark = el)} aria-hidden="true" class={['inline-flex shrink-0', props.class ?? 'size-3.25 text-run']}>
      <Show when={seen()} fallback={<Ring eighths={0} />}>
        <Turning />
      </Show>
    </span>
  );
}

function Turning() {
  const now = useContext(DashboardContext).clock.every(STEP_MS);
  return <Ring eighths={Math.floor(now() / STEP_MS) % 8} />;
}

function Ring(props: { eighths: number }) {
  return (
    <span
      class="size-full rounded-full border-2 border-current/35 border-t-current"
      style={{ transform: `rotate(${props.eighths * 45}deg)` }}
    />
  );
}
