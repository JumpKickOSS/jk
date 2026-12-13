import { test } from "node:test";
import assert from "node:assert/strict";
import { formatCents } from "../src/format.ts";

test("formatCents", () => {
  for (const [cents, currency, want] of [
    [0, "USD", "$0.00"], [1234, "USD", "$12.34"], [-50, "EUR", "-€0.50"], [700, "CHF", "7.00 CHF"],
  ] as const) {
    assert.equal(formatCents(cents, currency), want);
  }
});
