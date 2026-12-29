// Loaded by every Node process of a member's test script (NODE_OPTIONS --require), so the script runs
// exactly as it is written, whatever it chains: the process that is a test runner gives itself jk's
// reporter and jk test -S's selection. The other processes only pass the environment on.
//
// JK_NODE_TESTS     the directory a runner writes its report in, one file a run, beside a file that says
//                   the runner started: with no report of its name, its cases are unknown (.run), or it
//                   did not run to its end (.owed: it writes one whatever its tests do, when it ends;
//                   a second line names the file that ended its process, when the project's code did)
// JK_NODE_OPTIONS   what jk added to NODE_OPTIONS
// JK_NODE_RUNNERS   by runner, the arguments it is given (JSON); ng is a runner only when named here, and
//                   react-scripts stands for the tools that start Jest themselves
//
// A runner ends when its tests do: jk has no terminal, and nobody would edit the file it waits for. Older
// Vitest (before 3.1) watches wherever CI is not set, and any runner when its script or its configuration
// says so. So each is told not to, in its own words, and CI stays as the person has it.
"use strict";
const fs = require("fs"), path = require("path");
const { isMainThread } = require("worker_threads");
const env = process.env, dir = env.JK_NODE_TESTS, given = dir ? JSON.parse(env.JK_NODE_RUNNERS || "{}") : {};

// packageOf is the manifest of the package the program belongs to ({} for none).
function packageOf(program) {
  let at = program;
  try { at = fs.realpathSync(program); } catch { /* inside an archive: its path as it is */ }
  for (let d = path.dirname(at); ; d = path.dirname(d)) {
    try {
      const manifest = JSON.parse(fs.readFileSync(path.join(d, "package.json"), "utf8"));
      if (manifest.name) return manifest;
    } catch { /* none here */ }
    if (d === path.dirname(d)) return {};
  }
}

const { name: pkg = "", version = "" } = isMainThread && process.argv[1] ? packageOf(process.argv[1]) : {};
// own reports whether the command line gives the flag, with a value or without.
const own = (...flags) => process.argv.slice(2).some((a) => flags.some((f) => a === f || a.startsWith(f + "=") || a.startsWith(f + ".")));
// give adds arguments to the program's, before any "--" of its own.
const give = (args) => {
  const end = process.argv.indexOf("--", 2);
  process.argv.splice(end < 0 ? process.argv.length : end, 0, ...args);
};

// What Jest is asked for in place of a run.
const asked = /^(-v|--version|-h|--help|--init|--clearCache|--showConfig|--listTests)$/;

// endWatching tells the runner this process is to end after one run.
function endWatching() {
  const argv = process.argv, first = argv[2] || "";
  switch (pkg) {
    case "vitest":
      if (first === "init" || first === "list") return;
      for (let i = argv.length - 1; i > 1; i--) if (/^(-w|--watch(=true)?)$/.test(argv[i])) argv.splice(i, 1);
      if (first !== "run" && !own("--run")) give(["--run"]);
      return;
    case "jest": case "jest-cli":
      return argv.some((a) => asked.test(a)) ? undefined : give(["--watch=false", "--watchAll=false"]);
    case "mocha": // an older one refuses the option, and has no configuration that could ask for it
      return parseInt(version) >= 6 ? give(["--no-watch"]) : undefined;
    case "@angular/cli": // Karma's builder watches unless told, terminal or not
      return given.ng === false && (first === "test" || first === "t") && !own("--watch", "--no-watch") ? give(["--watch=false"]) : undefined;
  }
}

// node --test --watch decides before this file is read, so it is started again without the option.
if (isMainThread && process.execArgv.includes("--test") && process.execArgv.includes("--watch")) {
  const options = process.execArgv.filter((a) => !/^--watch(-preserve-output)?$/.test(a));
  const run = require("child_process").spawnSync(process.execPath, [...options, ...process.argv.slice(1)], { stdio: "inherit" });
  process.exit(run.status ?? 1);
}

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
  vitest: () => own("--outputFile") ? [] : [...(own("--reporter") ? [] : ["--reporter=default"]), "--reporter=junit", "--outputFile.junit=" + report("xml")],
  ng: () => own("--output-file") || own("--outputFile") ? [] : [...(own("--reporters") ? [] : ["--reporters=default"]), "--reporters=junit", "--output-file=" + report("xml")],
  jest: () => own("--outputFile") ? [] : [...(own("--json") ? [] : ["--json"]), "--outputFile=" + report("json")],
};
const at = dir && path.join(dir, Date.now() + "-" + process.pid), report = (ext) => at + "." + ext;

// tellExit has the file that says a report is owed name the project's file that ends the process, if one
// does: a runner that ends itself, because it cannot start, has said why.
function tellExit(file, name) {
  const exit = process.exit;
  process.exit = function (...code) {
    const limit = Error.stackTraceLimit;
    Error.stackTraceLimit = 200;
    const from = new Error().stack.split("\n").slice(2)
      .map((l) => /[\s(]((?:file:\/\/)?(?:\/|[A-Za-z]:[\\/]).*?):\d+:\d+\)?$/.exec(l)?.[1].replace(/^file:\/\/(\/(?=[A-Za-z]:))?/, ""))
      .find((f) => f && f !== __filename && !/[\\/]node_modules[\\/]|[\\/]\.pnp\.[\w.]+$/.test(f));
    Error.stackTraceLimit = limit;
    if (from) try { fs.writeFileSync(file, name + "\n" + path.relative(process.cwd(), from)); } catch { /* the run's folder went */ }
    return exit.apply(process, code);
  };
}

if (isMainThread) endWatching();
if (dir && isMainThread) {
  // These run Jest in CI's way for jk (else they would watch), but for the snapshots of new tests.
  if (["react-scripts", "react-app-rewired", "@craco/craco", "razzle"].includes(pkg) && process.argv.includes("test") && !process.argv.some((a) => a.startsWith("--ci"))) {
    process.argv.push(...(given["react-scripts"] || []));
  }
  const name = runner();
  if (name) {
    const args = given[name] || [];
    fs.mkdirSync(dir, { recursive: true });
    // Vitest's own configuration may name its file; Jest's cannot, and node's is reporter.mjs.
    const owed = name === "node" || (name === "jest" && !own("--outputFile"));
    fs.writeFileSync(report(owed ? "owed" : "run"), name);
    if (owed) tellExit(report("owed"), name);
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
      give([...reporting[name](), ...args]);
    }
  }
}
