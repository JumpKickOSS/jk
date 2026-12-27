// The reporter jk gives node --test beside the one a person reads: its JUnit report, whole, in a file
// of its own in the directory place.cjs names (JK_NODE_TESTS for a test file run without --test).
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { junit } from "node:test/reporters";

export default async function* (source) {
  const dir = globalThis[Symbol.for("jumpkick.tests")] ?? process.env.JK_NODE_TESTS;
  let text = "";
  for await (const chunk of junit(source)) text += chunk;
  if (dir) writeFileSync(join(dir, `${Date.now()}-${process.pid}.xml`), text);
}
