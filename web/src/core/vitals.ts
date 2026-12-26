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
