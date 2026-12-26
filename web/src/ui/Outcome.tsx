import type { JSX } from '@solidjs/web';
import type { Outcome } from '../jobs/outcome';
import { Icon, type IconName } from './Icon';

/** How a run stands, as a colour and a glyph. The word for it is beside them, or in their name. */
export const OUTCOME: Record<Outcome, { icon: IconName; word: string; badge: string; orb: string }> = {
  queued: { icon: 'activity', word: 'Queued', badge: '[--badge:var(--color-dim)]', orb: 'bg-dim text-dim' },
  running: { icon: 'play', word: 'Running', badge: '[--badge:var(--color-run)]', orb: 'bg-run text-run' },
  success: { icon: 'check', word: 'Success', badge: '[--badge:var(--color-ok-deep)]', orb: 'bg-ok text-ok' },
  failed: { icon: 'x', word: 'Failed', badge: '[--badge:var(--color-error)]', orb: 'bg-error text-error' },
  cancelled: { icon: 'ban', word: 'Cancelled', badge: '[--badge:var(--color-dim)]', orb: 'bg-dim text-dim' },
  interrupted: { icon: 'alert', word: 'Interrupted', badge: '[--badge:var(--color-warn)]', orb: 'bg-warn text-warn' },
};

/** A run's outcome as a filled badge; what is inside says the rest. */
export function OutcomeBadge(props: { outcome: Outcome; children?: JSX.Element }) {
  return (
    <span
      class={[
        'inline-flex items-center gap-1 rounded-sm bg-[color-mix(in_srgb,var(--badge)_80%,#fff)] px-2 py-0.75 text-xs/none font-semibold whitespace-nowrap text-black',
        OUTCOME[props.outcome].badge,
      ]}
    >
      <Icon name={OUTCOME[props.outcome].icon} />
      {props.children}
    </span>
  );
}
