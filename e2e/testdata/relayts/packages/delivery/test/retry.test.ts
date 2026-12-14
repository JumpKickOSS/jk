import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { backoff } from "../src/retry.ts";

// settle waits as a real delivery test does (a retry timer, a server's answer).
const settle = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

describe("backoff", () => {
  it("doubles each attempt", () => {
    assert.deepEqual([1, 2, 3].map((a) => backoff(a, 100, 10_000)), [100, 200, 400]);
  });
  it("stops at the maximum", async () => {
    await settle(1500);
    assert.equal(backoff(20, 100, 10_000), 10_000);
  });
});
