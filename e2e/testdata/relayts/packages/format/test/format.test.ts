import test from "node:test";
import assert from "node:assert/strict";
import { label } from "../src/format.ts";

test("a label names the kind and the id", () => assert.equal(label("order", 7), "order#7"));
