// The reporter jk gives node --test beside the one a person reads: a JUnit report, whole, in a file
// of its own in the directory place.cjs names (JK_NODE_TESTS for a test file run without --test).
//
// It is written from the events and not by Node's own junit reporter, which loses what jk needs: a
// case's file before Node 24, a legal document when a title holds a control character, a quote (written
// escaped twice), and the failure of a test that has subtests, all of which passed.
import { writeFileSync } from "node:fs";
import { join } from "node:path";
import { inspect, stripVTControlCharacters } from "node:util";

const text = (s) => stripVTControlCharacters(String(s ?? "")).replace(/[^\t\n\r\x20-\uD7FF\uE000-\uFFFD\u{10000}-\u{10FFFF}]/gu, "\uFFFD")
  .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
const attrs = (o) => Object.entries(o).filter(([, v]) => v).map(([k, v]) => ` ${k}="${text(v).replace(/"/g, "&quot;").replace(/[\t\n\r]/g, (c) => `&#${c.charCodeAt(0)};`)}"`).join("");

// element is a test or suite that ended, within its suite: kids are the elements of what it holds.
function element({ type, data }, kids) {
  const { name, details = {}, skip, todo } = data, error = details.error;
  const time = ((details.duration_ms ?? 0) / 1000).toFixed(6);
  const suite = kids.length ? `<testsuite${attrs({ name, time })}>\n${kids.join("")}</testsuite>\n` : "";
  // One that holds others is itself a case only when it failed by itself: an assertion, or a hook.
  const failed = type === "test:fail" && !skip && !todo && (!suite || error?.failureType !== "subtestsFailed");
  if (!failed && (suite || details.type === "suite")) return suite;
  const inner = failed
    ? `<failure${attrs({ type: error?.failureType || error?.code, message: error?.message?.trim() })}>${text(inspect(error, { colors: false, breakLength: Infinity }))}</failure>`
    : skip || todo ? "<skipped/>" : "";
  return `<testcase${attrs({ name, time, classname: "test", file: data.entryFile ?? data.file })}>${inner}</testcase>\n${suite}`;
}

export default async function* (source) {
  const dir = process.env.JK_NODE_TESTS;
  const file = globalThis[Symbol.for("jumpkick.report")] ?? (dir && join(dir, `${Date.now()}-${process.pid}.xml`));
  const ended = []; // by nesting, the elements whose parent has not ended
  for await (const event of source) {
    if (event.type !== "test:pass" && event.type !== "test:fail") continue;
    const at = event.data.nesting, kids = ended.splice(at + 1).flat();
    (ended[at] ??= []).push(element(event, kids));
  }
  if (file) writeFileSync(file, `<?xml version="1.0" encoding="utf-8"?>\n<testsuites>\n${ended.flat().join("")}</testsuites>\n`);
}
