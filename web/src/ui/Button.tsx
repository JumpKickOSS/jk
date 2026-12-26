import type { JSX } from '@solidjs/web';
import { Icon, type IconName } from './Icon';

/** What a control becomes under the pointer. */
export const LIT = 'hover:border-neon/45 hover:bg-neon/15 hover:text-neon hover:shadow-glow';

/** A button with a word on it: quiet until the pointer or the keyboard finds it. */
export function Button(props: { onClick: () => void; children: JSX.Element }) {
  return (
    <button
      type="button"
      onClick={() => {
        props.onClick();
      }}
      class={['sweep inline-flex items-center gap-1.5 rounded-md border border-line px-3.25 py-1.75 text-sm font-semibold text-muted transition-colors', LIT]}
    >
      {props.children}
    </button>
  );
}

/** The square that a glyph alone stands in. */
export const ICON_SQUARE = 'inline-flex size-8.5 shrink-0 items-center justify-center rounded-md border text-muted transition-colors';

/** A button that is a glyph. `label` is its name, which it does not show. */
export function IconButton(props: { icon: IconName; label: string; class?: string; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={props.label}
      onClick={() => {
        props.onClick();
      }}
      class={[ICON_SQUARE, props.class ?? ['sweep border-line bg-panel', LIT]]}
    >
      <Icon name={props.icon} class="size-4.25" />
    </button>
  );
}
