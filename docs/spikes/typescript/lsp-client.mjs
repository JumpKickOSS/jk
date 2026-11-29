// Prototype (b): ask a language server position by position, as an oracle would.
// usage: node lsp-client.mjs <server: tsls|tsgo> <repo> <facts.jsonl> <sampleRefs> <out.jsonl> [editFile]
// Reads reference positions from the compiler's facts, asks textDocument/definition at each,
// then implementation and references on a few symbols, then a one-file edit.
import { spawn } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
const [server, repo, factsFile, sampleN, out, editFile] = process.argv.slice(2);
const root = path.resolve(repo);
const T = "/var/tmp/q5/tools";
const cmd = server === "tsls"
  ? [process.execPath, [`${T}/lsp/node_modules/typescript-language-server/lib/cli.mjs`, "--stdio"]]
  : [`${T}/ts71/node_modules/@typescript/typescript-linux-x64/lib/tsc`, ["--lsp", "--stdio"]];
const t0 = performance.now();
const proc = spawn(cmd[0], cmd[1], { cwd: root, stdio: ["pipe", "pipe", "inherit"] });
let buf = Buffer.alloc(0), id = 0; const pending = new Map(); const diags = new Map();
proc.stdout.on("data", d => {
  buf = Buffer.concat([buf, d]);
  for (;;) {
    const h = buf.indexOf("\r\n\r\n"); if (h < 0) return;
    const len = +/Content-Length: (\d+)/i.exec(buf.subarray(0, h).toString())[1];
    if (buf.length < h + 4 + len) return;
    const msg = JSON.parse(buf.subarray(h + 4, h + 4 + len).toString()); buf = buf.subarray(h + 4 + len);
    if (msg.id !== undefined && pending.has(msg.id) && msg.method === undefined) { pending.get(msg.id)(msg); pending.delete(msg.id); }
    else if (msg.method === "textDocument/publishDiagnostics") diags.set(msg.params.uri, { n: msg.params.diagnostics.length, at: performance.now() });
    else if (msg.id !== undefined && msg.method) send({ jsonrpc: "2.0", id: msg.id, result: msg.method === "workspace/configuration" ? (msg.params.items ?? []).map(() => null) : null });
  }
});
const send = m => { const s = JSON.stringify(m); proc.stdin.write(`Content-Length: ${Buffer.byteLength(s)}\r\n\r\n${s}`); };
const req = (method, params) => new Promise(res => { const i = ++id; pending.set(i, res); send({ jsonrpc: "2.0", id: i, method, params }); });
const note = (method, params) => send({ jsonrpc: "2.0", method, params });
const uri = f => "file://" + path.join(root, f);
const opened = new Map();
const open = f => { if (opened.has(f)) return; const text = fs.readFileSync(path.join(root, f), "utf8"); opened.set(f, 1); note("textDocument/didOpen", { textDocument: { uri: uri(f), languageId: f.endsWith("x") ? "typescriptreact" : f.endsWith(".js") ? "javascript" : "typescript", version: 1, text } }); };
const close = f => { if (!opened.has(f)) return; opened.delete(f); note("textDocument/didClose", { textDocument: { uri: uri(f) } }); };
const locs = r => { const v = r.result; if (!v) return []; const a = Array.isArray(v) ? v : [v]; return a.map(l => { const u = l.targetUri ?? l.uri; const rg = l.targetSelectionRange ?? l.range; const f = decodeURIComponent(u.replace("file://", "")); const rel = f.startsWith(root + "/") && !f.includes("/node_modules/") ? path.relative(root, f) : "ext:" + f.replace(/^.*\/node_modules\//, ""); return `${rel}:${rg.start.line}:${rg.start.character}`; }); };
const log = { server };
const pct = (a, p) => a.length ? Math.round(a[Math.min(a.length - 1, Math.floor(p * a.length))] * 10) / 10 : null;
const stats = a => { const s = [...a].sort((x, y) => x - y); return { n: s.length, p50: pct(s, 0.5), p90: pct(s, 0.9), p99: pct(s, 0.99), max: pct(s, 1), sum: Math.round(s.reduce((x, y) => x + y, 0)) }; };

const init = await req("initialize", { processId: process.pid, rootUri: "file://" + root, workspaceFolders: [{ uri: "file://" + root, name: "w" }], capabilities: { textDocument: { definition: { linkSupport: true }, implementation: { linkSupport: true }, references: {}, publishDiagnostics: {}, diagnostic: {} }, workspace: { configuration: true, workspaceFolders: true } }, initializationOptions: { maxTsServerMemory: 8192 } });
note("initialized", {});
log.initializeMs = Math.round(performance.now() - t0);

// sample reference positions from the compiler's facts (refs only, with in-repo targets)
const all = [];
for (const line of fs.readFileSync(factsFile, "utf8").split("\n")) { if (!line.includes('"k":"r"')) continue; const x = JSON.parse(line); all.push(x); }
let seed = 42; const rnd = () => (seed = (seed * 1103515245 + 12345) % 2147483648) / 2147483648;
const N = Math.min(+sampleN, all.length);
const pick = N >= all.length ? all : Array.from({ length: N }, () => all[Math.floor(rnd() * all.length)]);
const byFile = new Map(); for (const x of pick) { const [f] = x.at.split(":"); (byFile.get(f) ?? byFile.set(f, []).get(f)).push(x); }
const lat = []; let agree = 0, compared = 0, empty = 0; let first = null;
const outLines = [];
for (const [f, xs] of byFile) {
  open(f);
  for (const x of xs) {
    const [, l, c] = x.at.split(":").map(Number);
    const s = performance.now();
    const r = await req("textDocument/definition", { textDocument: { uri: uri(f) }, position: { line: l, character: c } });
    const ms = performance.now() - s; lat.push(ms); if (first === null) { first = ms; log.firstDefinitionAfterStartMs = Math.round(performance.now() - t0); }
    const got = [...new Set(locs(r))].sort();
    const want = [...new Set(x.to)].sort();
    outLines.push(JSON.stringify({ at: x.at, want, got }));
    if (!got.length) empty++;
    const wi = want.filter(w => !w.startsWith("ext:")), gi = got.filter(w => !w.startsWith("ext:"));
    if (wi.length || gi.length) { compared++; if (wi.join("|") === gi.join("|") || (gi.length && gi.every(g => wi.includes(g)))) agree++; }
  }
  close(f);
}
log.definition = { ...stats(lat), firstMs: Math.round(first), files: byFile.size, compared, agree, agreePct: +(100 * agree / Math.max(compared, 1)).toFixed(2), empty };
fs.writeFileSync(out, outLines.join("\n") + "\n");

// implementation and references on interface names from the facts' heritage edges
const implTargets = [];
for (const line of fs.readFileSync(factsFile, "utf8").split("\n")) { if (!line.includes('"k":"impl"')) continue; const x = JSON.parse(line); for (const t of x.to) if (!t.startsWith("ext:")) implTargets.push(t); }
const ifaces = new Map(); for (const t of implTargets) ifaces.set(t, (ifaces.get(t) ?? 0) + 1);
const top = [...ifaces].sort((a, b) => b[1] - a[1]).slice(0, 15);
const il = [], rl = []; let implFound = 0, implWant = 0;
for (const [t, n] of top) {
  const [f, l, c] = t.split(":"); open(f);
  let s = performance.now();
  const r = await req("textDocument/implementation", { textDocument: { uri: uri(f) }, position: { line: +l, character: +c } });
  il.push(performance.now() - s); implWant += n; implFound += Math.min(n, locs(r).filter(x => !x.startsWith("ext:")).length);
  s = performance.now();
  const rr = await req("textDocument/references", { textDocument: { uri: uri(f) }, position: { line: +l, character: +c }, context: { includeDeclaration: true } });
  rl.push(performance.now() - s); close(f);
  void rr;
}
log.implementation = { ...stats(il), classesFromCompiler: implWant, found: implFound };
log.references = stats(rl);

if (editFile) {
  open(editFile);
  const orig = fs.readFileSync(path.join(root, editFile), "utf8");
  const firstRef = all.find(x => x.at.startsWith(editFile + ":"));
  const ed = {};
  let v = 1;
  for (const [kind, text] of [["body", orig.replace(/\) \{\n/, ") {\n    void 0;\n")], ["export", orig + "\nexport const jkEditProbe = 1;\n"], ["revert", orig]]) {
    note("textDocument/didChange", { textDocument: { uri: uri(editFile), version: ++v }, contentChanges: [{ text }] });
    const s = performance.now();
    const [, l, c] = firstRef.at.split(":").map(Number);
    await req("textDocument/definition", { textDocument: { uri: uri(editFile) }, position: { line: l, character: c } });
    const defMs = performance.now() - s;
    const s2 = performance.now();
    const d = await req("textDocument/diagnostic", { textDocument: { uri: uri(editFile) } });
    ed[kind] = { definitionMs: Math.round(defMs), diagnosticMs: Math.round(performance.now() - s2), pull: !d.error };
  }
  log.edit = ed;
}
const tree = (pid, key) => { let sum = 0; const kids = []; for (const p of fs.readdirSync("/proc")) { if (!/^\d+$/.test(p)) continue; try { const st = fs.readFileSync(`/proc/${p}/stat`, "utf8"); const pp = +st.slice(st.lastIndexOf(")") + 2).split(" ")[1]; if (pp === pid) kids.push(+p); } catch {} } try { const m = new RegExp(key + ":\\s+(\\d+)").exec(fs.readFileSync(`/proc/${pid}/status`, "utf8")); if (m) sum += +m[1]; } catch {} for (const k of kids) sum += tree(k, key); return sum; };
log.serverRssMiB = Math.round(tree(proc.pid, "VmRSS") / 1024); log.serverPeakMiB = Math.round(tree(proc.pid, "VmHWM") / 1024); log.clientRssMiB = Math.round(process.memoryUsage().rss / 1048576);
log.totalMs = Math.round(performance.now() - t0);
await req("shutdown", null); note("exit", null);
setTimeout(() => process.exit(0), 500);
console.log(JSON.stringify(log));
