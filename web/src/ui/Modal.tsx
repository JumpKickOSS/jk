import { Dialog } from '@kobalte/core/dialog';
import type { JSX } from '@solidjs/web';
import { Show } from 'solid-js';

const SCRIM = 'fixed inset-0 z-50 bg-[rgb(4_8_11/0.66)] backdrop-blur-[3px]';
const PANEL =
  'framed fixed top-19.5 left-1/2 z-60 flex max-h-[min(calc(100dvh-110px),760px)] w-115 max-w-[92vw] -translate-x-1/2 animate-rise flex-col overflow-hidden rounded-xl border border-line bg-panel shadow-dialog';

interface ModalProps {
  open: boolean;
  /** Beside the title: a mark or a glyph. */
  mark: JSX.Element;
  title: JSX.Element;
  /** What it holds, which scrolls when the window is too low for it. */
  children: JSX.Element;
}

/** A dialog the person asked for: Escape, a press beside it and its button close it, and the focus goes back. */
export function Modal(props: ModalProps & { onClose: () => void; closeButton: JSX.Element }) {
  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!open) props.onClose();
      }}
    >
      <Dialog.Portal>
        <Dialog.Overlay class={SCRIM} />
        <Dialog.Content class={PANEL}>
          <header class="flex shrink-0 items-center gap-2.5 border-b border-line-soft px-4 py-3">
            {props.mark}
            <Dialog.Title as="h2" class="flex-1 text-lg font-bold text-bright">
              {props.title}
            </Dialog.Title>
            {props.closeButton}
          </header>
          <div class="min-h-0 overflow-y-auto overscroll-contain">{props.children}</div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog>
  );
}

/**
 * A dialog that stands in the way until what it says is settled: nothing the person presses closes it.
 * (Kobalte's own `alert-dialog` turns every dialog of the page into one: importing it changes `Dialog`.)
 */
export function Blocker(props: ModalProps) {
  return (
    <Show when={props.open}>
      <Dialog open>
        <Dialog.Portal>
          <Dialog.Overlay class={SCRIM} />
          <Dialog.Content role="alertdialog" class={PANEL}>
            <header class="flex shrink-0 items-center gap-2.5 border-b border-line-soft px-4 py-3">
              {props.mark}
              <Dialog.Title as="h2" class="flex-1 text-lg font-bold text-bright">
                {props.title}
              </Dialog.Title>
            </header>
            <Dialog.Description as="div" class="min-h-0 space-y-3 overflow-y-auto overscroll-contain px-4 py-3.5 text-[13px]/[1.45]">
              {props.children}
            </Dialog.Description>
          </Dialog.Content>
        </Dialog.Portal>
      </Dialog>
    </Show>
  );
}
