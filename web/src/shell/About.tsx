import { For, useContext } from 'solid-js';
import mark from '../assets/jk-logo.svg';
import { DashboardContext } from '../core/dashboard';
import { cpuPercent, loadAverage, versionLabel } from '../core/vitals';
import { gib } from '../lib/format';
import { IconButton } from '../ui/Button';
import { Modal } from '../ui/Modal';

/** Which daemon this is and what it runs on. */
export default function About(props: { onClose: () => void }) {
  const { state } = useContext(DashboardContext);
  const facts = () => {
    const status = state.status;
    const load = cpuPercent(status);
    return [
      ['Daemon URL', status?.http?.url],
      ['PID', status?.pid],
      ['Cores', status?.host.cores],
      ['Load', load === undefined ? undefined : `${load}%`],
      ['Load avg (1m)', loadAverage(status)],
      ['System RAM', gib(status?.host.totalMemoryBytes)],
      ['Available RAM', gib(status?.host.availableMemoryBytes)],
    ] as const;
  };

  return (
    <Modal
      open
      onClose={() => {
        props.onClose();
      }}
      mark={<img src={mark} alt="" width="40" height="40" class="size-10 rounded-md" />}
      title={
        <>
          JumpKick daemon (jkd)
          <span class="block text-[11px] font-semibold text-neon">{versionLabel(state.status)}</span>
        </>
      }
      closeButton={
        <IconButton
          icon="x"
          label="Close"
          onClick={() => {
            props.onClose();
          }}
        />
      }
    >
      <dl class="grid grid-cols-[max-content_1fr] gap-x-4.5 gap-y-2 p-4 text-sm">
        <For each={facts()} keyed={([name]) => name}>
          {(fact) => (
            <>
              <dt class="text-muted">{fact()[0]}</dt>
              <dd class="text-right wrap-anywhere text-bright">{fact()[1] ?? '—'}</dd>
            </>
          )}
        </For>
      </dl>
      <p class="px-4 py-3 text-xs text-dim">
        Builds show here as they run. Run <code>jk build</code> in any workspace, or let an agent call JumpKick.
      </p>
    </Modal>
  );
}
