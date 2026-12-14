// Durations for people: 950 ms, 4.2 s, 3 min 5 s, 2 h 10 min.
export function duration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) {
    throw new RangeError(`not a duration: ${ms}`);
  }
  if (ms < 1000) {
    return `${Math.round(ms)} ms`;
  }
  if (ms < 60_000) {
    const s = ms / 1000;
    return `${s < 10 ? s.toFixed(1) : Math.round(s)} s`;
  }
  const totalSec = Math.round(ms / 1000);
  if (totalSec < 3600) {
    const m = Math.floor(totalSec / 60);
    const s = totalSec % 60;
    return s ? `${m} min ${s} s` : `${m} min`;
  }
  const totalMin = Math.round(totalSec / 60);
  const h = Math.floor(totalMin / 60);
  const m = totalMin % 60;
  return m ? `${h} h ${m} min` : `${h} h`;
}
