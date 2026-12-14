// The operator console's view of recent deliveries: per subscription, how many went through,
// how many are retrying and how many gave up.
export type Outcome = "delivered" | "retrying" | "failed";

export interface Attempt {
  subscription: string;
  eventId: string;
  outcome: Outcome;
  latencyMs: number;
}

export interface Row {
  subscription: string;
  delivered: number;
  retrying: number;
  failed: number;
  p50Ms: number;
}

function median(xs: number[]): number {
  if (xs.length === 0) {
    return 0;
  }
  const s = [...xs].sort((a, b) => a - b);
  const mid = s.length >> 1;
  return s.length % 2 ? s[mid]! : (s[mid - 1]! + s[mid]!) / 2;
}

// One row per subscription, the most failures first, then by name. An event counts once, by its
// latest attempt.
export function summarize(attempts: Attempt[]): Row[] {
  const latest = new Map<string, Attempt>();
  for (const a of attempts) {
    latest.set(`${a.subscription}\u0000${a.eventId}`, a);
  }
  const bySub = new Map<string, Attempt[]>();
  for (const a of latest.values()) {
    bySub.set(a.subscription, [...(bySub.get(a.subscription) ?? []), a]);
  }
  const rows = [...bySub].map(([subscription, as]): Row => ({
    subscription,
    delivered: as.filter((a) => a.outcome === "delivered").length,
    retrying: as.filter((a) => a.outcome === "retrying").length,
    failed: as.filter((a) => a.outcome === "failed").length,
    p50Ms: median(as.filter((a) => a.outcome === "delivered").map((a) => a.latencyMs)),
  }));
  return rows.sort((a, b) => b.failed - a.failed || a.subscription.localeCompare(b.subscription));
}
