// Which subscriptions an event goes to. A pattern is a topic whose parts may be "*" (any one
// part) and whose last part may be "#" (one or more parts): "orders.*", "billing.#".
export interface Subscription {
  id: string;
  pattern: string;
  url: string;
}

export function matches(pattern: string, topic: string): boolean {
  const p = pattern.split(".");
  const t = topic.split(".");
  for (let i = 0; i < p.length; i++) {
    if (p[i] === "#") {
      return i === p.length - 1 && t.length > i;
    }
    if (i >= t.length || (p[i] !== "*" && p[i] !== t[i])) {
      return false;
    }
  }
  return p.length === t.length;
}

// The subscriptions for topic, by id.
export function subscriptionsFor(subs: Subscription[], topic: string): Subscription[] {
  return subs.filter((s) => matches(s.pattern, topic)).sort((a, b) => a.id.localeCompare(b.id));
}
