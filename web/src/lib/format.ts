// One formatter for each kind of figure, for the whole dashboard: a build that took an hour reads
// the same on its row, in a tooltip and on its running clock. `now` is an argument, so that what is
// shown follows the page's one clock.

/** `42s`, `1m 02s`, `1h 05m 09s`: whole seconds, as the terminal writes them. */
export function clock(seconds: number): string {
  const s = Math.max(0, Math.trunc(seconds));
  const pad = (n: number) => String(n).padStart(2, '0');
  const m = Math.floor(s / 60);
  if (m === 0) return `${s}s`;
  if (m < 60) return `${m}m ${pad(s % 60)}s`;
  return `${Math.floor(m / 60)}h ${pad(m % 60)}m ${pad(s % 60)}s`;
}

/**
 * How long something took: `820 ms`, `5.5 s`, and from ten seconds the {@link clock}. `compact`
 * leaves out the space, for the dense chain of steps. '' when it is not known.
 */
export function duration(ms: number | undefined, { compact = false } = {}): string {
  if (ms === undefined || !Number.isFinite(ms)) return '';
  const gap = compact ? '' : ' ';
  const t = Math.max(0, ms);
  if (t < 1000) return `${Math.round(t)}${gap}ms`;
  if (t < 10_000) return `${(t / 1000).toFixed(1)}${gap}s`;
  return clock(t / 1000);
}

/** `just now`, `5m ago`, `3h ago`, `2d ago`; '' for no time. */
export function ago(at: number | undefined, now: number): string {
  if (!at) return '';
  const s = Math.max(0, Math.floor((now - at) / 1000));
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86_400) return `${Math.floor(s / 3600)}h ago`;
  return `${Math.floor(s / 86_400)}d ago`;
}

/** The same to the second, `1d 2h 3m 4s ago`, from the largest unit that is not zero; `never` for no time. */
export function agoInFull(at: number | undefined, now: number): string {
  if (!at) return 'never';
  const s = Math.max(0, Math.floor((now - at) / 1000));
  const units = [`${Math.floor(s / 86_400)}d`, `${Math.floor(s / 3600) % 24}h`, `${Math.floor(s / 60) % 60}m`];
  const first = units.findIndex((u) => !u.startsWith('0'));
  return [...(first < 0 ? [] : units.slice(first)), `${s % 60}s`, 'ago'].join(' ');
}

/** The wall clock behind a relative time, `yyyy-MM-dd hh:mm:ss` where the page is; '' for no time. */
export function dateTime(at: number | undefined): string {
  if (!at || !Number.isFinite(at)) return '';
  const d = new Date(at);
  const pad = (n: number) => String(n).padStart(2, '0');
  const day = [d.getFullYear(), pad(d.getMonth() + 1), pad(d.getDate())].join('-');
  return `${day} ${[d.getHours(), d.getMinutes(), d.getSeconds()].map(pad).join(':')}`;
}

/** `0 B`, `4.5 KiB`, `812 MiB`: one decimal below a hundred. */
export function bytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  if (n < 1024) return `${Math.round(n)} B`;
  let v = n / 1024;
  let unit = 0;
  while (v >= 1024 && unit < 4) {
    v /= 1024;
    unit++;
  }
  const figure = v >= 100 ? String(Math.round(v)) : v.toFixed(1).replace(/\.0$/, '');
  return `${figure} ${['KiB', 'MiB', 'GiB', 'TiB', 'PiB'][unit]}`;
}

/** Bytes in MiB whatever their size, for a column measured in them; a dash when not known. */
export function mib(n: number | undefined, decimals = 0): string {
  return n === undefined || n < 0 ? '—' : `${(n / 1_048_576).toFixed(decimals)} MiB`;
}

/** Bytes in GiB, for a machine's memory; a dash when not known. */
export function gib(n: number | undefined): string {
  return n === undefined || n < 0 ? '—' : `${(n / 1_073_741_824).toFixed(1)} GiB`;
}

/** A whole number with its thousands apart; a dash when not known. */
export function count(n: number | undefined): string {
  return n === undefined ? '—' : n.toLocaleString();
}
