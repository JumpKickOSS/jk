import { test } from "node:test";
import assert from "node:assert/strict";
import { discountCents } from "../src/cart.ts";
import { formatCents } from "../src/format.ts";

test("hidden: half a cent rounds up", () => {
  for (const [cents, pct, want] of [[1, 50, 1], [3, 50, 2], [333, 15, 50], [1999, 25, 500], [10, 33, 3]]) {
    assert.equal(discountCents(cents, pct), want, `${pct}% of ${cents}`);
  }
});

test("hidden: symbols and the fallback", () => {
  assert.equal(formatCents(105, "GBP"), "£1.05");
  assert.equal(formatCents(-105, "USD"), "-$1.05");
  assert.equal(formatCents(105, "JPY"), "1.05 JPY");
});
