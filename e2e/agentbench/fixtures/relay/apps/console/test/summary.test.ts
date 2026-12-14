import { test } from "node:test";
import assert from "node:assert/strict";
import { summarize, type Attempt } from "../src/summary.ts";

const attempts: Attempt[] = [
  { subscription: "billing", eventId: "e1", outcome: "retrying", latencyMs: 0 },
  { subscription: "billing", eventId: "e1", outcome: "delivered", latencyMs: 120 },
  { subscription: "billing", eventId: "e2", outcome: "delivered", latencyMs: 80 },
  { subscription: "crm", eventId: "e1", outcome: "failed", latencyMs: 0 },
  { subscription: "crm", eventId: "e3", outcome: "retrying", latencyMs: 0 },
  { subscription: "audit", eventId: "e2", outcome: "delivered", latencyMs: 40 },
];

test("one row per subscription, failures first", () => {
  assert.deepEqual(summarize(attempts), [
    { subscription: "crm", delivered: 0, retrying: 1, failed: 1, p50Ms: 0 },
    { subscription: "audit", delivered: 1, retrying: 0, failed: 0, p50Ms: 40 },
    { subscription: "billing", delivered: 2, retrying: 0, failed: 0, p50Ms: 100 },
  ]);
});

test("nothing to summarize", () => {
  assert.deepEqual(summarize([]), []);
});
