import { For, Loading, Show, createDeferred, createMemo, useContext } from 'solid-js';
import type { ConfigResult } from '../core/api';
import { DashboardContext } from '../core/dashboard';
import { cpuPercent, jobsRunning, leasedPercent, loadAverage, memoryUse, uptime } from '../core/vitals';
import { gib, mib } from '../lib/format';
import type { StatusResult } from '../protocol/wire';
import { Meter, Panel, Panels, Tile, Tiles } from '../ui/Panel';
import { Tip } from '../ui/Tip';

/** The machine, the daemon and its settings. The figures come with the page's stream, every two seconds. */
export default function Status() {
  const { state } = useContext(DashboardContext);
  return (
    <>
      <h1 class="mb-3.5 text-lg font-bold text-bright">System administration</h1>
      <Show when={state.status} fallback={<p class="text-muted">No status yet; the daemon has not answered.</p>}>
        {(status) => (
          <>
            <Host status={status()} />
            <Daemon status={status()} />
            <Memory status={status()} />
            <PackHosts status={status()} />
          </>
        )}
      </Show>
      <Configuration />
    </>
  );
}

/** A meter turns to a warning as what it measures runs out. */
function meterColor(percent: number | undefined): string {
  if (percent !== undefined && percent > 97) return 'bg-error';
  return percent !== undefined && percent > 90 ? 'bg-warn' : 'bg-code';
}

const percentLabel = (percent: number | undefined): string => (percent === undefined ? '—' : `${percent}%`);

function Host(props: { status: StatusResult }) {
  const cpu = () => cpuPercent(props.status);
  const load = () => loadAverage(props.status);
  const memory = () => memoryUse(props.status);
  return (
    <Panels>
      <Panel
        label="host cpu"
        aside={
          <Tip text={`${props.status.host.cores} cores. ${load() ?? '—'} cores used recently`}>
            <span>
              {percentLabel(cpu())}
              <Show when={load()}>{(l) => <> · {l()} load</>}</Show>
            </span>
          </Tip>
        }
      >
        <Meter percent={cpu()} label="Host CPU" class={meterColor(cpu())} />
      </Panel>
      <Panel
        label="host ram"
        aside={
          <Tip text={`${gib(props.status.host.totalMemoryBytes)} total RAM. ${gib(memory()?.bytes)} used.`}>
            <span>
              {percentLabel(memory()?.percent)}
              <Show when={memory()}>{(m) => <> · {gib(m().bytes)} used</>}</Show>
            </span>
          </Tip>
        }
      >
        <Meter percent={memory()?.percent} label="Host RAM" class={meterColor(memory()?.percent)} />
      </Panel>
    </Panels>
  );
}

function Daemon(props: { status: StatusResult }) {
  const now = useContext(DashboardContext).clock.every(1000);
  return (
    <Tiles>
      <Tile label="version">{props.status.version}</Tile>
      <Tile label="pid">{props.status.pid}</Tile>
      <Tile label="uptime">{uptime(props.status.startedAt, now())}</Tile>
      <Tile label="connections" tip="Open CLI, dashboard and MCP connections">
        {props.status.activeRequests}
      </Tile>
      <Tile label="builds running" tip="Build, test and lock jobs running now" class={jobsRunning(props.status) > 0 ? 'text-ok' : 'text-bright'}>
        {jobsRunning(props.status)}
      </Tile>
    </Tiles>
  );
}

function Memory(props: { status: StatusResult }) {
  return (
    <Panels>
      <Panel
        label="memory budget"
        tip="Memory jkd lets pack hosts and workers lease"
        aside={`${mib(props.status.memory.leasedBytes)} leased / ${mib(props.status.memory.budgetBytes)} budget`}
      >
        <Meter percent={leasedPercent(props.status)} label="Memory leased" />
      </Panel>
      <Panel label="daemon rss" aside={mib(props.status.memory.rssBytes)}>
        <p class="text-xs text-dim">Pack hosts and workers run as their own processes, each under a lease</p>
      </Panel>
    </Panels>
  );
}

function PackHosts(props: { status: StatusResult }) {
  const hosts = () => props.status.packs ?? [];
  return (
    <Show when={hosts().length > 0 || props.status.workers}>
      <Panel
        label="pack hosts"
        class="mb-3.5"
        aside={
          <Show when={props.status.workers}>
            {(workers) => (
              <>
                workers {workers().busy} busy · {workers().idle} idle
                <Show when={workers().rssBytes}>{(rss) => <> · {mib(rss())}</>}</Show>
              </>
            )}
          </Show>
        }
      >
        <Show when={hosts().length > 0} fallback={<p class="text-xs text-dim">No pack host is running</p>}>
          <ul class="text-xs">
            {/* A pack can have a host for each workspace, and one that has no process yet. */}
            <For each={hosts()} keyed={(h) => `${h.pack} ${h.pid ?? h.workspace ?? ''}`}>
              {(host) => (
                <li>
                  {host().pack} · {host().state}
                  <Show when={host().pid}>{(pid) => <> · pid {pid()}</>}</Show>
                  <Show when={host().rssBytes}>{(rss) => <> · {mib(rss())}</>}</Show>
                </li>
              )}
            </For>
          </ul>
        </Show>
      </Panel>
    </Show>
  );
}

/** The machine's configuration file, read when the screen opens and again when another daemon process answers. */
function Configuration() {
  const { api, state, failed } = useContext(DashboardContext);
  const started = createMemo(() => state.status?.startedAt);
  const config = createDeferred(async (): Promise<ConfigResult | { problem: string }> => {
    started();
    try {
      return await api.config();
    } catch (e) {
      return { problem: failed(e) ?? '' };
    }
  });
  return (
    <Loading fallback={<Panel label="configuration"><p class="text-xs text-dim">Configuration loading…</p></Panel>}>
      <Settings config={config()} />
    </Loading>
  );
}

function Settings(props: { config: ConfigResult | { problem: string } }) {
  const read = () => ('rows' in props.config ? props.config : undefined);
  const problem = () => ('rows' in props.config ? props.config.parseError : props.config.problem);
  return (
    <Panel label="configuration" aside={read()?.path}>
      <Show when={problem()}>{(text) => <p class="mb-2 text-xs wrap-anywhere text-error">{text()}</p>}</Show>
      <Show when={read()?.rows.length}>
        <div
          tabindex="0"
          role="region"
          aria-label="Configuration values"
          class="max-h-65 overflow-auto rounded-md border border-line-soft bg-console px-2.5 pb-1.5"
        >
          <table class="w-full border-collapse text-left text-xs">
            <thead>
              <tr>
                <For each={['Key', 'Default', 'Override']}>
                  {(name) => <th class="sticky top-0 bg-console pt-2 pr-3.5 pb-1.5 font-medium text-muted shadow-[0_1px_0_var(--color-line-soft)]">{name}</th>}
                </For>
              </tr>
            </thead>
            <tbody>
              <For each={read()?.rows ?? []} keyed={(r) => r.key}>
                {(row) => (
                  <tr class="border-t border-line-soft">
                    <td class="py-0.75 pr-3.5">{row().key}</td>
                    <td class="py-0.75 pr-3.5 text-dim">{row().default}</td>
                    <td class="py-0.75 font-medium text-neon">{row().overridden ? row().value : ''}</td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </div>
      </Show>
    </Panel>
  );
}
