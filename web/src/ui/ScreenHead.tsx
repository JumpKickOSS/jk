import type { JSX } from '@solidjs/web';
import { Icon } from './Icon';

/** The head of a screen that lies under another: the way back, its title, and what can be done. */
export function ScreenHead(props: { back: string; backTo: string; title: JSX.Element; children?: JSX.Element }) {
  return (
    <div class="mb-3.5 flex flex-wrap items-center gap-x-3.5 gap-y-2">
      <a
        href={props.back}
        aria-label={props.backTo}
        class="inline-flex items-center rounded-md border border-line bg-panel px-1 py-1.75 text-muted hover:border-neon/45 hover:bg-neon/10 hover:text-text"
      >
        <Icon name="chevron-left" class="size-4.5" />
      </a>
      <h1 class="min-w-0 text-lg font-bold wrap-anywhere text-bright">{props.title}</h1>
      <div class="ml-auto flex items-center gap-2">{props.children}</div>
    </div>
  );
}
