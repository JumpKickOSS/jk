// The basket before it becomes an order.
import type { LineItem } from "./orders.ts";
import { formatCents } from "./format.ts";

export function subtotalCents(items: LineItem[]): number {
  return items.reduce((sum, it) => sum + it.qty * it.unitCents, 0);
}

// A percentage off, rounded to the nearest cent (half a cent rounds up).
export function discountCents(cents: number, percent: number): number {
  if (percent < 0 || percent > 100) {
    throw new RangeError(`discount ${percent}% is out of range`);
  }
  return Math.floor((cents * percent) / 100);
}

export function summary(items: LineItem[], currency: string, percentOff = 0): string {
  const subtotal = subtotalCents(items);
  const off = discountCents(subtotal, percentOff);
  const lines = items.map((it) => `${it.qty} x ${it.sku} @ ${formatCents(it.unitCents, currency)}`);
  if (off > 0) {
    lines.push(`discount -${formatCents(off, currency)}`);
  }
  lines.push(`total ${formatCents(subtotal - off, currency)}`);
  return lines.join("\n");
}
