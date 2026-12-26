import { Tooltip } from '@kobalte/core/tooltip';
import type { JSX } from '@solidjs/web';
import { createSignal } from 'solid-js';

/**
 * A word on what is under the pointer or has the keyboard's focus. `text` is on the page while it is
 * shown alone, so it never holds what a person has to know: the control's own name does that.
 */
export function Tip(props: { text: string | undefined; class?: string; children: JSX.Element }) {
  const [open, setOpen] = createSignal(false);
  // The trigger is a box around the control, which the library's own handlers do not see focused.
  const onFocusIn = (event: FocusEvent) => {
    if ((event.target as Element).matches(':focus-visible')) setOpen(true);
  };
  return (
    <Tooltip open={open()} onOpenChange={setOpen} disabled={!props.text} openDelay={300} closeDelay={80} gutter={6} overflowPadding={8}>
      <Tooltip.Trigger
        as="span"
        class={['inline-flex min-w-0', props.class]}
        onFocusIn={onFocusIn}
        onFocusOut={() => setOpen(false)}
      >
        {props.children}
      </Tooltip.Trigger>
      <Tooltip.Portal>
        <Tooltip.Content class="pointer-events-none z-70 max-w-[min(22rem,calc(100vw-16px))] rounded-sm border border-line bg-tip px-2.25 py-1.5 text-[11px]/[1.4] wrap-anywhere text-text shadow-tip">
          {props.text}
        </Tooltip.Content>
      </Tooltip.Portal>
    </Tooltip>
  );
}
