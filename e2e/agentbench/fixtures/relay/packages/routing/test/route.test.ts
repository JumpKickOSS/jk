import { test } from "node:test";
import assert from "node:assert/strict";
import { matches, subscriptionsFor } from "../src/route.ts";

test("patterns", () => {
  for (const [pattern, topic, want] of [
    ["orders.created", "orders.created", true], ["orders.created", "orders.cancelled", false],
    ["orders.*", "orders.created", true], ["orders.*", "orders.created.late", false],
    ["orders.#", "orders.created.late", true], ["orders.#", "orders", false],
    ["*", "billing", true], ["orders.created", "orders", false],
  ] as const) {
    assert.equal(matches(pattern, topic), want, `${pattern} ~ ${topic}`);
  }
});

test("subscriptions for a topic, by id", () => {
  const subs = [{ id: "s3", pattern: "orders.#", url: "" }, { id: "s1", pattern: "orders.created", url: "" },
    { id: "s2", pattern: "billing.*", url: "" }];
  assert.deepEqual(subscriptionsFor(subs, "orders.created").map((s) => s.id), ["s1", "s3"]);
});
