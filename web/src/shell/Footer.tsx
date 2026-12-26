import { useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import type { Connection } from '../core/stream';
import { Icon } from '../ui/Icon';
import { Tip } from '../ui/Tip';

const CONNECTIONS: Record<Connection, { label: string; means: string }> = {
  live: { label: 'Live', means: 'Live' },
  connecting: { label: 'Connecting', means: 'Connecting…' },
  offline: { label: 'Offline', means: 'Daemon stopped; run any jk command to restart it' },
  refused: { label: 'Unauthorized', means: 'Access denied; run `jk web` and follow the instructions' },
};

/** The bar at the foot of every screen: what runs, and how the page stands to the daemon. */
export function Footer() {
  const { state, connection } = useContext(DashboardContext);
  const running = () => state.runs.filter((r) => r.state === 'running').length;
  const live = () => connection() === 'live';
  return (
    <footer class="fixed inset-x-0 bottom-0 z-10 flex h-footer items-center gap-3.5 border-t border-neon/18 bg-bar px-4 text-[11px] font-semibold shadow-[0_-8px_24px_-14px_rgb(0_0_0/0.9)]">
      <span class="inline-flex items-center gap-1.5 whitespace-nowrap text-dim">
        <Icon name="activity" class="size-3.5 text-muted" />
        <span>
          Builds Running <b class="text-bright">{running()}</b>
        </span>
      </span>
      <Tip text={CONNECTIONS[connection()].means} class="ml-auto">
        <span role="status" class="flex items-center gap-2 tracking-[0.08em] uppercase">
          <span
            class={[
              'size-2 rounded-full',
              live() ? 'bg-ok shadow-[0_0_8px_--alpha(var(--color-ok)/90%)] ring-2 ring-ok/25 ring-offset-1 ring-offset-bar' : 'bg-warn',
            ]}
          />
          <span class={live() ? 'text-ok' : 'text-warn'}>{CONNECTIONS[connection()].label}</span>
        </span>
      </Tip>
    </footer>
  );
}
