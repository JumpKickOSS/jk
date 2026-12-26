import { For } from 'solid-js';
import { segmentsOf, type SegmentKind } from '../jobs/label';

const COLOR: Record<SegmentKind, string> = {
  number: 'text-warn',
  path: 'text-path',
  coord: 'text-neon',
  name: 'text-neon',
  plain: 'text-detail',
  'bar-full': 'text-run',
  'bar-empty': 'text-dim',
};

/** What a step says it is doing, in the colours the terminal gives its parts. `worker` keeps the ` [w2]` at its end. */
export function Segments(props: { text: string; worker?: boolean }) {
  const segments = () => segmentsOf(props.text).filter((s) => props.worker || !s.text.startsWith('  [w'));
  return (
    <For each={segments()} keyed={false}>
      {(s) => <span class={COLOR[s().kind]}>{s().text}</span>}
    </For>
  );
}
