import { test } from "node:test";
import assert from "node:assert/strict";
import { duration } from "../src/duration.ts";

test("durations", () => {
  for (const [ms, want] of [[0, "0 ms"], [950, "950 ms"], [4200, "4.2 s"], [42_000, "42 s"], [185_000, "3 min 5 s"],
    [120_000, "2 min"], [7_800_000, "2 h 10 min"], [7_200_000, "2 h"]] as const) {
    assert.equal(duration(ms), want, `${ms}`);
  }
  assert.throws(() => duration(-1), RangeError);
});
