import { test } from "node:test";
import assert from "node:assert/strict";
import { discountCents, subtotalCents, summary } from "../src/cart.ts";

const items = [
  { sku: "tea", qty: 2, unitCents: 450 },
  { sku: "cup", qty: 1, unitCents: 1205 },
];

test("subtotal", () => {
  assert.equal(subtotalCents(items), 2105);
  assert.equal(subtotalCents([]), 0);
});

test("discount rounds to the nearest cent", () => {
  for (const [cents, pct, want] of [[2105, 10, 211], [999, 50, 500], [1000, 0, 0], [1000, 100, 1000], [333, 15, 50]]) {
    assert.equal(discountCents(cents, pct), want, `${pct}% of ${cents}`);
  }
  assert.throws(() => discountCents(100, 101), RangeError);
});

test("summary", () => {
  assert.equal(summary(items, "USD", 10), "2 x tea @ $4.50\n1 x cup @ $12.05\ndiscount -$2.11\ntotal $18.94");
});
