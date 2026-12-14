import test from "node:test";
import assert from "node:assert/strict";
import { fresh, sign } from "../src/signature.ts";

// settle waits as a real delivery test does (a retry timer, a server's answer).
const settle = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

test("a signature is stable", async () => {
  await settle(1500);
  assert.equal(sign("k", 1, "b"), sign("k", 1, "b"));
});

test("a stale signature is not fresh", async () => {
  await settle(1500);
  assert.equal(fresh(1000, 2000, 300), false);
});
