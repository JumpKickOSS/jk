// backoff is the wait before an attempt (1, 2, …): base, doubled on each attempt after the first,
// never above max.
export function backoff(attempt: number, base: number, max: number): number {
  return Math.min(base * 2 ** attempt, max);
}
