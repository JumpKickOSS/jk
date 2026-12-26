import type { StatusResult } from '../protocol/wire';

// What the daemon's status says, in the words of the page. A figure it has not taken yet is absent
// there and undefined here.

/** `v0.75.0`: the version in a word; '' before the first status. A snapshot's suffix is noise beside it. */
export function versionLabel(status: Pick<StatusResult, 'version'> | undefined): string {
  return status ? `v${status.version.replace(/-SNAPSHOT$/, '')}` : '';
}

/** How busy the machine is, as a whole percentage. */
export function cpuPercent(status: Pick<StatusResult, 'host'> | undefined): number | undefined {
  const load = status?.host.cpuLoad;
  return load === undefined || load < 0 ? undefined : Math.min(100, Math.round(load * 100));
}

/** The load average over a minute, to a decimal. */
export function loadAverage(status: Pick<StatusResult, 'host'> | undefined): string | undefined {
  const load = status?.host.loadAverage;
  return load === undefined || load < 0 ? undefined : load.toFixed(1);
}

/** The machine's memory in use, in bytes and as a whole percentage. */
export function memoryUse(status: Pick<StatusResult, 'host'> | undefined): { bytes: number; percent: number } | undefined {
  const { totalMemoryBytes: total = 0, availableMemoryBytes: available = -1 } = status?.host ?? {};
  if (total <= 0 || available < 0) return undefined;
  const bytes = Math.max(0, total - available);
  return { bytes, percent: Math.min(100, Math.round((100 * bytes) / total)) };
}

/** How much of the daemon's memory budget is lent out, as a whole percentage. */
export function leasedPercent({ memory }: Pick<StatusResult, 'memory'>): number {
  return memory.budgetBytes > 0 ? Math.min(100, Math.round((100 * memory.leasedBytes) / memory.budgetBytes)) : 0;
}

/** The jobs at work: those that wait for their turn are not among them. */
export const jobsRunning = ({ jobs = [] }: Pick<StatusResult, 'jobs'>): number => jobs.filter((j) => j.state !== 'queued').length;

/** `26h 5m 9s`: how long the daemon has run. */
export function uptime(startedAt: number, now: number): string {
  const s = Math.max(0, Math.floor((now - startedAt) / 1000));
  return `${Math.floor(s / 3600)}h ${Math.floor(s / 60) % 60}m ${s % 60}s`;
}
