// Prototype (a2): the same whole-project facts as facts-ts6.mjs, from TypeScript 7.1's native
// compiler through its API (a Go binary, `tsc --api`, msgpack over stdio), driven from Node.
// usage: node facts-ts71.mjs <tsdir> <tsconfig> <out.jsonl> [editFile]
import fs from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
const [tsdir, tsconfig, out, editFile] = process.argv.slice(2);
const pkg = path.join(tsdir, "node_modules/typescript/dist");
const { API, SymbolFlags } = await import(pathToFileURL(path.join(pkg, "api/sync/api.js")));
const is = await import(pathToFileURL(path.join(pkg, "ast/is.js")));
const utils = await import(pathToFileURL(path.join(pkg, "ast/utils.js")));
const cfg = path.resolve(tsconfig);
const root = path.dirname(cfg);
const log = { ts: "7.1.0-beta" };
const t0 = performance.now();
let t = t0;
const lap = (k) => { log[k] = Math.round(performance.now() - t); t = performance.now(); };

const api = new API({ cwd: root });
let snap = api.createSnapshot({ openProjects: [cfg] });
let project = snap.getConfiguredProject(cfg);
lap("programMs");
const rel = f => f.startsWith(root + "/") && !f.includes("/node_modules/") ? path.relative(root, f) : "ext:" + f.replace(/^.*\/node_modules\//, "").replace(/^.*\/(lib\.[^/]*\.d\.ts)$/, "$1");
const own = f => f.startsWith(root + "/") && !f.includes("/node_modules/") && !f.endsWith(".d.ts");
const ALIAS = SymbolFlags.Alias;
let herr = 0;

function locOfNode(n) { const sf = n.getSourceFile(); const p = sf.getLineAndCharacterOfPosition(n.getStart(sf)); return `${rel(sf.fileName)}:${p.line}:${p.character}`; }
const handleLoc = new Map();
function locOfHandle(h, proj) {
  const key = h.path + "#" + h.index;
  let v = handleLoc.get(key);
  if (v === undefined) { const n = h.resolve(proj); v = n ? locOfNode(utils.getNameOfDeclaration(n) ?? n) : "?"; handleLoc.set(key, v); }
  return v;
}

function factsOf(proj, file, emit) {
  const { program, checker } = proj;
  const sf = program.getSourceFile(file);
  const ids = [], calls = [], heritage = [];
  const walk = n => {
    if (is.isIdentifier(n) || is.isPrivateIdentifier(n)) ids.push(n);
    if (is.isCallExpression(n) || is.isNewExpression(n) || is.isDecorator(n)) calls.push(n);
    if ((is.isClassDeclaration(n) || is.isClassExpression(n) || is.isInterfaceDeclaration(n)) && n.heritageClauses) heritage.push(n);
    n.forEachChild(walk);
  };
  walk(sf);
  const c = { ids: ids.length, bound: 0, unbound: 0, defs: 0, calls: calls.length, overloadCalls: 0 };
  const syms = ids.length ? checker.getSymbolAtLocation(ids) : [];
  const isDef = ids.map(n => { const p = n.parent; if (!p || is.isPropertyAccessExpression(p) || is.isElementAccessExpression(p)) return false; const nm = utils.getNameOfDeclaration(p); return !!nm && nm.pos === n.pos && nm.end === n.end; });
  const aliasIdx = [];
  syms.forEach((s, i) => { if (s && (s.flags & ALIAS) && !isDef[i]) aliasIdx.push(i); });
  if (aliasIdx.length) { const r = api.batch(...aliasIdx.map(i => checker.getAliasedSymbol.gen(syms[i]))); aliasIdx.forEach((i, j) => { syms[i] = r[j]; }); }
  ids.forEach((n, i) => {
    const s = syms[i];
    const at = locOfNode(n);
    const pa = n.parent && is.isPropertyAccessExpression(n.parent) ? 1 : 0;
    if (!s || !s.declarations?.length) { c.unbound++; if (!isDef[i]) emit({ k: "u", at, n: n.text, pa }); return; }
    c.bound++; if (isDef[i]) c.defs++;
    emit({ k: isDef[i] ? "d" : "r", at, n: n.text, pa, to: s.declarations.map(h => locOfHandle(h, proj)) });
  });
  // overloads: callee symbols in one batch, then resolved signatures for the ambiguous ones
  const callees = calls.map(n => { const e = n.expression; return e && is.isPropertyAccessExpression(e) ? e.name : e; });
  const cs = callees.length ? checker.getSymbolAtLocation(callees) : [];
  const aIdx = []; cs.forEach((s, i) => { if (s && (s.flags & ALIAS)) aIdx.push(i); });
  if (aIdx.length) { const r = api.batch(...aIdx.map(i => checker.getAliasedSymbol.gen(cs[i]))); aIdx.forEach((i, j) => { cs[i] = r[j]; }); }
  const multi = [];
  cs.forEach((s, i) => { if (s?.declarations && s.declarations.filter(h => fnKinds.has(h.kind)).length > 1) multi.push(i); });
  if (multi.length) {
    const sigs = api.batch(...multi.map(i => checker.getResolvedSignature.gen(calls[i])));
    multi.forEach((i, j) => {
      const d = sigs[j]?.declaration; if (!d) return;
      c.overloadCalls++;
      emit({ k: "o", at: locOfNode(callees[i]), to: locOfHandle(d, proj), of: cs[i].declarations.filter(h => fnKinds.has(h.kind)).length });
    });
  }
  for (const n of heritage) for (const hc of n.heritageClauses) {
    const exprs = hc.types.map(ty => ty.expression ?? ty.typeName).filter(Boolean);
    let hs; try { hs = checker.getSymbolAtLocation(exprs); } catch { herr++; hs = checker.getSymbolAtPosition(file, exprs.map(e => { const x = is.isPropertyAccessExpression(e) ? e.name : e; return x.getStart(sf); })); }
    hs.forEach((s0) => {
      let s = s0; if (s && (s.flags & ALIAS)) s = checker.getAliasedSymbol(s);
      if (s?.declarations?.length) emit({ k: hc.token === SyntaxKindImplements ? "impl" : "ext", at: n.name ? locOfNode(n.name) : locOfNode(n), to: s.declarations.map(h => locOfHandle(h, proj)) });
    });
  }
  return c;
}
const { SyntaxKind } = await import(pathToFileURL(path.join(pkg, "ast/index.js")));
const SyntaxKindImplements = SyntaxKind.ImplementsKeyword;
const fnKinds = new Set([SyntaxKind.FunctionDeclaration, SyntaxKind.MethodDeclaration, SyntaxKind.MethodSignature, SyntaxKind.Constructor, SyntaxKind.CallSignature, SyntaxKind.ConstructSignature, SyntaxKind.FunctionExpression, SyntaxKind.ArrowFunction]);

const files = project.program.getSourceFileNames().filter(own);
const lines = [];
const tot = { files: files.length, ids: 0, bound: 0, unbound: 0, defs: 0, calls: 0, overloadCalls: 0 };
for (const f of files) { const c = factsOf(project, f, x => lines.push(JSON.stringify(x))); for (const k in c) tot[k] += c[k]; }
lap("factsMs");
log.totals = tot; log.heritageNotRemote = herr;
fs.writeFileSync(out, lines.join("\n") + "\n");
log.wholeMs = Math.round(performance.now() - t0);
log.nodeRssMiB = Math.round(process.memoryUsage().rss / 1048576);
const d0 = performance.now();
log.diagnostics = project.program.getSemanticDiagnostics().length;
log.fullCheckAfterFactsMs = Math.round(performance.now() - d0);

if (editFile) {
  const ef = path.resolve(root, editFile);
  const orig = fs.readFileSync(ef, "utf8");
  const impFile = out.replace(/ts71/, "ts6") + ".importers";
  const importers = fs.existsSync(impFile) ? fs.readFileSync(impFile, "utf8").split("\n").filter(Boolean) : [];
  log.edit = { file: editFile, candidates: importers.length };
  for (const [kind, text] of [["body", orig.replace(/\) \{\n/, ") {\n    void 0;\n")], ["export", orig + "\nexport const jkEditProbe = 1;\n"], ["revert", orig]]) {
    fs.writeFileSync(ef, text);
    let e = performance.now();
    const next = snap.update ? snap.update({ fileNotifications: { changed: [ef] }, openProjects: [cfg] }) : api.createSnapshot({ fileNotifications: { changed: [ef] }, openProjects: [cfg] });
    snap = next; project = snap.getConfiguredProject(cfg); handleLoc.clear();
    const programMs = performance.now() - e; e = performance.now();
    const one = factsOf(project, ef, () => {});
    const fileFactsMs = performance.now() - e; e = performance.now();
    for (const f of importers) factsOf(project, f, () => {});
    const importersFactsMs = performance.now() - e; e = performance.now();
    const d = project.program.getSemanticDiagnostics ? project.program.getSemanticDiagnostics(ef).length : -1;
    log.edit[kind] = { programMs: Math.round(programMs), fileFactsMs: Math.round(fileFactsMs), importersFactsMs: Math.round(importersFactsMs), fileDiagMs: Math.round(performance.now() - e), ids: one.ids, diags: d };
  }
  fs.writeFileSync(ef, orig);
}
const tm = api.getTimingInfo ? (() => { try { return api.getTimingInfo(); } catch { return undefined; } })() : undefined;
if (tm) log.timing = { requests: tm.requestCount ?? tm.totalRequests, };
api.close();
console.log(JSON.stringify(log));
