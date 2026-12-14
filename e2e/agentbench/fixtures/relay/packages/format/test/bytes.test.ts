import { test } from "node:test";
import assert from "node:assert/strict";
import { bytes } from "../src/bytes.ts";

test("sizes", () => {
  for (const [n, want] of [[0, "0 B"], [512, "512 B"], [1536, "1.5 KiB"], [65_536, "64 KiB"], [3_355_443, "3.2 MiB"]] as const) {
    assert.equal(bytes(n), want, `${n}`);
  }
  assert.throws(() => bytes(1.5), RangeError);
});
