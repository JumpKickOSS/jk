// Loaded by every Node process of a member's test script (NODE_OPTIONS --require), so the script runs
// exactly as it is written, whatever it chains: the process that is a test runner gives itself jk's
// reporter and jk test -S's selection. The other processes only pass the environment on.
//
// JK_NODE_TESTS     the directory a runner writes its report in, one file a run, beside a file that says
//                   the runner started: with no report of its name, its cases are unknown (.run), or it
//                   did not run to its end (.owed: it writes one whatever its tests do, when it ends)
// JK_NODE_OPTIONS   what jk added to NODE_OPTIONS
// JK_NODE_RUNNERS   by runner, the arguments it is given (JSON); ng is a runner only when named here, and
//                   react-scripts stands for the tools that start Jest themselves
"use strict";
const fs = require("fs"), path = require("path");
const { isMainThread } = require("worker_threads");
const env = process.env, dir = env.JK_NODE_TESTS, given = dir ? JSON.parse(env.JK_NODE_RUNNERS || "{}") : {};

// packageOf is the name of the package the program belongs to ("" for none).
function packageOf(program) {
  let at = program;
  try { at = fs.realpathSync(program); } catch { /* inside an archive: its path as it is */ }
  for (let d = path.dirname(at); ; d = path.dirname(d)) {
    try {
      const name = JSON.parse(fs.readFileSync(path.join(d, "package.json"), "utf8")).name;
      if (name) return name;
    } catch { /* none here */ }
    if (d === path.dirname(d)) return "";
  }
}

const pkg = dir && process.argv[1] ? packageOf(process.argv[1]) : "";

// What Jest is asked for in place of a run.
const asked = /^(-v|--version|-h|--help|--init|--clearCache|--showConfig|--listTests)$/;

function runner() {
  if (process.execArgv.includes("--test")) return "node";
  const first = process.argv[2] || "";
  switch (pkg) {
    case "vitest": return ["bench", "init", "list"].includes(first) ? "" : "vitest";
    case "jest": case "jest-cli": return process.argv.some((a) => asked.test(a)) ? "" : "jest";
    case "mocha": return "mocha"; // has no reporter that writes a file beside what it shows
    case "@angular/cli": return given.ng && (first === "test" || first === "t") ? "ng" : "";
  }
  return "";
}

// The arguments that make a runner write its report to file, beside what it shows; none when its own
// command line names a report file, which it keeps.
const reporting = {
  vitest: (own) => own("--outputFile") ? [] : [...(own("--reporter") ? [] : ["--reporter=default"]), "--reporter=junit", "--outputFile.junit=" + report("xml")],
  ng: (own) => own("--output-file") || own("--outputFile") ? [] : [...(own("--reporters") ? [] : ["--reporters=default"]), "--reporters=junit", "--output-file=" + report("xml")],
  jest: (own) => own("--outputFile") ? [] : [...(own("--json") ? [] : ["--json"]), "--outputFile=" + report("json")],
};
const at = dir && path.join(dir, Date.now() + "-" + process.pid), report = (ext) => at + "." + ext;

if (dir && isMainThread) {
  // These run Jest in CI's way for jk (else they would watch), but for the snapshots of new tests.
  if (["react-scripts", "react-app-rewired", "@craco/craco", "razzle"].includes(pkg) && process.argv.includes("test") && !process.argv.some((a) => a.startsWith("--ci"))) {
    process.argv.push(...(given["react-scripts"] || []));
  }
  const name = runner();
  if (name) {
    const args = given[name] || [];
    fs.mkdirSync(dir, { recursive: true });
    const own = (flag) => process.argv.slice(2).some((a) => a === flag || a.startsWith(flag + "=") || a.startsWith(flag + "."));
    // Vitest's own configuration may name its file; Jest's cannot, and node's is reporter.mjs.
    fs.writeFileSync(report(name === "node" || (name === "jest" && !own("--outputFile")) ? "owed" : "run"), name);
    // What the runner starts, and what its tests start, runs in the environment the script gave it.
    const options = (env.NODE_OPTIONS || "").replace(env.JK_NODE_OPTIONS, "").trim();
    if (options) env.NODE_OPTIONS = options; else delete env.NODE_OPTIONS;
    delete env.JK_NODE_TESTS, delete env.JK_NODE_OPTIONS, delete env.JK_NODE_RUNNERS;
    const argv = process.argv;
    if (name === "node") {
      globalThis[Symbol.for("jumpkick.report")] = report("xml"); // reporter.mjs, in this process
      // The files, in place of the script's; the options as the processes of the test files take them.
      const files = args.filter((a) => !a.startsWith("--"));
      if (files.length) argv.splice(1, argv.length, ...files);
      process.execArgv.push(...args.filter((a) => a.startsWith("--")));
    } else if (reporting[name]) {
      const end = argv.indexOf("--", 2);
      argv.splice(end < 0 ? argv.length : end, 0, ...reporting[name](own), ...args);
    }
  }
}
