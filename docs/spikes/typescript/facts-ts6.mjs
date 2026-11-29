// Prototype (a1): whole-project graph facts from the TypeScript compiler API (JS, 6.0),
// as a Node harness host would compute them, then incremental facts after one-file edits.
// usage: node facts-ts6.mjs <tsdir> <tsconfig> <out.jsonl> [editFile]
import { createRequire } from "node:module";
import fs from "node:fs";
import path from "node:path";
const [tsdir, tsconfig, out, editFile] = process.argv.slice(2);
const ts = createRequire(path.join(tsdir, "x.js"))("typescript");
const root = path.dirname(path.resolve(tsconfig));
const t0 = performance.now();
const lap = (label, from) => { const ms = performance.now() - from; log[label] = Math.round(ms); return performance.now(); };
const log = { ts: ts.version };

const parsed = ts.getParsedCommandLineOfConfigFile(path.resolve(tsconfig), {}, { ...ts.sys, onUnRecoverableConfigFileDiagnostic: d => { throw new Error(ts.flattenDiagnosticMessageText(d.messageText, "\n")); } });
const versions = new Map(parsed.fileNames.map(f => [f, 0]));
const overrides = new Map();
const host = {
  getScriptFileNames: () => [...versions.keys()],
  getScriptVersion: f => String(versions.get(f) ?? 0),
  getScriptSnapshot: f => { const t = overrides.get(f) ?? (fs.existsSync(f) ? fs.readFileSync(f, "utf8") : undefined); return t === undefined ? undefined : ts.ScriptSnapshot.fromString(t); },
  getCurrentDirectory: () => root,
  getCompilationSettings: () => parsed.options,
  getDefaultLibFileName: o => ts.getDefaultLibFilePath(o),
  fileExists: ts.sys.fileExists, readFile: ts.sys.readFile, readDirectory: ts.sys.readDirectory,
  directoryExists: ts.sys.directoryExists, getDirectories: ts.sys.getDirectories,
  realpath: ts.sys.realpath, useCaseSensitiveFileNames: () => true, getProjectReferences: () => parsed.projectReferences,
};
const ls = ts.createLanguageService(host, ts.createDocumentRegistry());
let t = performance.now();
let program = ls.getProgram();
t = lap("programMs", t);
const own = sf => !sf.isDeclarationFile && !sf.fileName.includes("/node_modules/") && sf.fileName.startsWith(root + "/");
const rel = f => f.startsWith(root + "/") && !f.includes("/node_modules/") ? path.relative(root, f) : "ext:" + f.replace(/^.*\/node_modules\//, "").replace(/^.*\/(lib\.[^/]*\.d\.ts)$/, "$1");
const loc = (n) => { const sf = n.getSourceFile(); const p = sf.getLineAndCharacterOfPosition(n.getStart(sf)); return `${rel(sf.fileName)}:${p.line}:${p.character}`; };

function factsOf(sf, checker, emit) {
  const counts = { ids: 0, bound: 0, unbound: 0, defs: 0, calls: 0, overloadCalls: 0 };
  const visit = (n) => {
    if (ts.isIdentifier(n) || ts.isPrivateIdentifier(n)) {
      counts.ids++;
      const p = sf.getLineAndCharacterOfPosition(n.getStart(sf));
      const at = `${rel(sf.fileName)}:${p.line}:${p.character}`;
      const parentName = n.parent && ts.getNameOfDeclaration(n.parent);
      const isDef = parentName === n && !ts.isPropertyAccessExpression(n.parent) && !ts.isElementAccessExpression(n.parent);
      const pa = ts.isPropertyAccessExpression(n.parent) && n.parent.name === n ? 1 : 0;
      let sym = checker.getSymbolAtLocation(n);
      if (sym && (sym.flags & ts.SymbolFlags.Alias) && !isDef) { try { sym = checker.getAliasedSymbol(sym); } catch {} }
      if (!sym || !sym.declarations?.length) { counts.unbound++; if (!isDef) emit({ k: "u", at, n: n.text, pa }); }
      else {
        counts.bound++;
        const d = sym.declarations.map(d => loc(ts.getNameOfDeclaration(d) ?? d));
        if (isDef) counts.defs++;
        emit({ k: isDef ? "d" : "r", at, n: n.text, pa, to: d });
      }
    }
    if (ts.isCallExpression(n) || ts.isNewExpression(n) || ts.isDecorator(n)) {
      counts.calls++;
      const sig = checker.getResolvedSignature(n);
      const callee = ts.isDecorator(n) ? n.expression : n.expression;
      const s = callee && checker.getSymbolAtLocation(ts.isPropertyAccessExpression(callee) ? callee.name : callee);
      const target = s && (s.flags & ts.SymbolFlags.Alias) ? checker.getAliasedSymbol(s) : s;
      const sigDecls = target?.declarations?.filter(d => ts.isFunctionLike(d)) ?? [];
      if (sig?.declaration && sigDecls.length > 1) {
        counts.overloadCalls++;
        const nameNode = ts.isPropertyAccessExpression(callee) ? callee.name : callee; const p = sf.getLineAndCharacterOfPosition(nameNode.getStart(sf));
        emit({ k: "o", at: `${rel(sf.fileName)}:${p.line}:${p.character}`, to: loc(ts.getNameOfDeclaration(sig.declaration) ?? sig.declaration), of: sigDecls.length });
      }
    }
    if ((ts.isClassLike(n) || ts.isInterfaceDeclaration(n)) && n.heritageClauses) {
      for (const hc of n.heritageClauses) for (const ty of hc.types) {
        let s = checker.getSymbolAtLocation(ty.expression);
        if (s && (s.flags & ts.SymbolFlags.Alias)) s = checker.getAliasedSymbol(s);
        if (s?.declarations?.length) emit({ k: hc.token === ts.SyntaxKind.ImplementsKeyword ? "impl" : "ext", at: n.name ? loc(n.name) : loc(n), to: s.declarations.map(d => loc(ts.getNameOfDeclaration(d) ?? d)) });
      }
    }
    ts.forEachChild(n, visit);
  };
  visit(sf);
  return counts;
}

function allFacts(prog, files, sink) {
  const checker = prog.getTypeChecker();
  const tot = { files: 0, ids: 0, bound: 0, unbound: 0, defs: 0, calls: 0, overloadCalls: 0 };
  for (const sf of files) { tot.files++; const c = factsOf(sf, checker, sink); for (const k in c) tot[k] += c[k]; }
  return tot;
}

const lines = [];
const files = program.getSourceFiles().filter(own);
const totals = allFacts(program, files, f => lines.push(JSON.stringify(f)));
t = lap("factsMs", t);
log.totals = totals;
fs.writeFileSync(out, lines.join("\n") + "\n");
log.wholeMs = Math.round(performance.now() - t0);
log.rssAfterFactsMiB = Math.round(process.memoryUsage().rss / 1048576);
log.heapUsedMiB = Math.round(process.memoryUsage().heapUsed / 1048576);
const diagT = performance.now();
const diags = program.getSemanticDiagnostics().length + program.getSyntacticDiagnostics().length;
log.fullCheckAfterFactsMs = Math.round(performance.now() - diagT); log.diagnostics = diags;

if (editFile) {
  const ef = path.resolve(root, editFile);
  const orig = fs.readFileSync(ef, "utf8");
  // importers of the edited file, through the resolved modules of the previous program
  const importers = files.filter(sf => sf.fileName !== ef && (sf.resolvedModules ? [...sf.resolvedModules.values()].some(m => m?.resolvedModule?.resolvedFileName === ef) : program.getResolvedModuleFromModuleSpecifier ? false : false));
  const imp2 = files.filter(sf => sf.fileName !== ef && sf.imports.some(i => { const m = program.getResolvedModuleFromModuleSpecifier?.(i, sf); return m?.resolvedModule?.resolvedFileName === ef; }));
  const deps = imp2.length ? imp2 : importers;
  log.edit = { file: editFile, importers: deps.length };
  fs.writeFileSync(out + ".importers", deps.map(d => d.fileName).join("\n"));
  for (const [kind, text] of [["body", orig.replace(/\) \{\n/, ") {\n    void 0;\n")], ["export", orig + "\nexport const jkEditProbe = 1;\n"], ["revert", orig]]) {
    overrides.set(ef, text); versions.set(ef, (versions.get(ef) ?? 0) + 1);
    let e = performance.now();
    const p2 = ls.getProgram();
    const programMs = performance.now() - e; e = performance.now();
    const sf2 = p2.getSourceFile(ef);
    const one = allFacts(p2, [sf2], () => {});
    const oneMs = performance.now() - e; e = performance.now();
    allFacts(p2, deps.map(d => p2.getSourceFile(d.fileName)), () => {});
    const depMs = performance.now() - e; e = performance.now();
    const d1 = p2.getSemanticDiagnostics(sf2).length;
    const diagMs = performance.now() - e;
    log.edit[kind] = { programMs: Math.round(programMs), fileFactsMs: Math.round(oneMs), importersFactsMs: Math.round(depMs), fileDiagMs: Math.round(diagMs), ids: one.ids, diags: d1 };
  }
  log.rssAfterEditsMiB = Math.round(process.memoryUsage().rss / 1048576);
}
console.log(JSON.stringify(log));
