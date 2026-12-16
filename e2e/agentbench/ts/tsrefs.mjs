// The references of one declaration, by the project's own TypeScript language service: the truth
// of the TypeScript tasks and their grader (e2e/agentbench/tsbench).
//
//   node tsrefs.mjs <project dir> <file> <Container.member | name>          JSON lines {file,line,def}
//   node tsrefs.mjs --calls <project dir> <file> <Container.member | name>  JSON lines {file,line,args}:
//        each call whose callee is a reference, its arguments' text with white space removed
//   node tsrefs.mjs --has <project dir> <file> <Container.member | name>    exit 0 when declared, 3 when not
//   node tsrefs.mjs --callers <project dir> <file> <Container.member | name>  JSON lines {key,file,line,hop}:
//        every function or method that reaches the declaration through direct calls (the language
//        service's call hierarchy, followed to the top), keyed `Class.method` or `function`
//   node tsrefs.mjs --rename <project dir> <file> <Container.member> <new name>  applies the language
//        service's rename (the selfcheck's reference solution)
//   node tsrefs.mjs --move <project dir> <file> - <new path>  moves the file and applies the language
//        service's import edits (the same)
//
// The declaration is found by name in <file> (a class or interface member `Container.member`, or a
// top-level function, class, variable or type `name`). The program is the project's tsconfig.json.
import { createRequire } from "node:module";
import fs from "node:fs";
import path from "node:path";

const argv = process.argv.slice(2);
const mode = argv[0].startsWith("--") ? argv.shift() : "--refs";
const [dir, rel, address, target] = argv;
const root = path.resolve(dir);
const ts = createRequire(path.join(root, "package.json"))("typescript");
const cfgPath = ts.findConfigFile(root, ts.sys.fileExists, "tsconfig.json");
const cfg = ts.parseJsonConfigFileContent(ts.readConfigFile(cfgPath, ts.sys.readFile).config, ts.sys, path.dirname(cfgPath));
const versions = new Map();
const host = {
  getScriptFileNames: () => cfg.fileNames,
  getScriptVersion: (f) => String(versions.get(f) ?? 0),
  getScriptSnapshot: (f) => (fs.existsSync(f) ? ts.ScriptSnapshot.fromString(fs.readFileSync(f, "utf8")) : undefined),
  getCurrentDirectory: () => root,
  getCompilationSettings: () => cfg.options,
  getDefaultLibFileName: (o) => ts.getDefaultLibFilePath(o),
  fileExists: ts.sys.fileExists, readFile: ts.sys.readFile, readDirectory: ts.sys.readDirectory,
  directoryExists: ts.sys.directoryExists, getDirectories: ts.sys.getDirectories,
};
const ls = ts.createLanguageService(host, ts.createDocumentRegistry());
const file = path.resolve(root, rel);
const sf = ls.getProgram().getSourceFile(file);
if (!sf) { console.error(`not in the program: ${rel}`); process.exit(2); }
function apply(edits) {
  for (const fe of edits) {
    const name = fe.fileName;
    let text = fs.existsSync(name) ? fs.readFileSync(name, "utf8") : "";
    for (const c of [...fe.textChanges].sort((a, b) => b.span.start - a.span.start)) {
      text = text.slice(0, c.span.start) + c.newText + text.slice(c.span.start + c.span.length);
    }
    fs.writeFileSync(name, text);
  }
}
if (mode === "--move") {
  const dest = path.resolve(root, target);
  apply(ls.getEditsForFileRename(file, dest, {}, {}));
  fs.mkdirSync(path.dirname(dest), { recursive: true });
  fs.renameSync(file, dest);
  process.exit(0);
}
const [container, member] = address.includes(".") ? address.split(".") : [null, address];
let pos = -1;
function visit(n) {
  if (pos >= 0) return;
  const name = n.name && ts.isIdentifier(n.name) ? n.name.text : null;
  if (container === null && name === member && (ts.isFunctionDeclaration(n) || ts.isClassDeclaration(n) ||
      ts.isInterfaceDeclaration(n) || ts.isTypeAliasDeclaration(n) || ts.isVariableDeclaration(n))) {
    pos = n.name.getStart(sf);
    return;
  }
  if (container !== null && (ts.isClassDeclaration(n) || ts.isInterfaceDeclaration(n)) && n.name?.text === container) {
    for (const m of n.members) if (m.name && ts.isIdentifier(m.name) && m.name.text === member) { pos = m.name.getStart(sf); return; }
  }
  ts.forEachChild(n, visit);
}
visit(sf);
if (pos < 0) { console.error(`no declaration ${address} in ${rel}`); process.exit(3); }
if (mode === "--has") process.exit(0);
if (mode === "--rename") {
  const locs = ls.findRenameLocations(file, pos, false, false, {}) ?? [];
  const byFile = new Map();
  for (const l of locs) {
    if (!byFile.has(l.fileName)) byFile.set(l.fileName, { fileName: l.fileName, textChanges: [] });
    byFile.get(l.fileName).textChanges.push({ span: l.textSpan, newText: target });
  }
  apply([...byFile.values()]);
  process.exit(0);
}
if (mode === "--callers") {
  const seen = new Set();
  let todo = (ls.prepareCallHierarchy(file, pos) ?? []);
  todo = Array.isArray(todo) ? todo : [todo];
  for (let hop = 1; todo.length; hop++) {
    const next = [];
    for (const item of todo) {
      for (const c of ls.provideCallHierarchyIncomingCalls(item.file, item.selectionSpan.start) ?? []) {
        const f = c.from;
        const id = `${f.file}:${f.selectionSpan.start}`;
        if (seen.has(id) || (f.file === file && f.selectionSpan.start === pos)) continue;
        seen.add(id);
        next.push(f);
        const s = ls.getProgram().getSourceFile(f.file);
        const { line } = s.getLineAndCharacterOfPosition(f.selectionSpan.start);
        // A method's container is its class; a module's function stands alone.
        const owner = /^(method|constructor|getter|setter|property)$/.test(f.kind) && f.containerName ? f.containerName + "." : "";
        const name = f.kind === "constructor" ? "constructor" : f.name;
        console.log(JSON.stringify({ key: owner + name, kind: f.kind, file: path.relative(root, f.file), line: line + 1, hop }));
      }
    }
    todo = next;
  }
  process.exit(0);
}
const refs = ls.getReferencesAtPosition(file, pos) ?? [];
function nodeAt(s, start) {
  let found;
  (function walk(n) {
    if (start >= n.getStart(s) && start < n.getEnd()) { found = n; ts.forEachChild(n, walk); }
  })(s);
  return found;
}
for (const r of refs) {
  const s = ls.getProgram().getSourceFile(r.fileName);
  const { line } = s.getLineAndCharacterOfPosition(r.textSpan.start);
  // The declaration itself: the name this address was found at (getReferencesAtPosition leaves
  // isDefinition unset in TypeScript 6).
  const def = !!r.isDefinition || (r.fileName === file && r.textSpan.start === pos);
  const out = { file: path.relative(root, r.fileName), line: line + 1, def };
  if (mode === "--calls") {
    let n = nodeAt(s, r.textSpan.start);
    if (n && ts.isPropertyAccessExpression(n.parent) && n.parent.name === n) n = n.parent;
    if (!n || !ts.isCallExpression(n.parent) || n.parent.expression !== n) continue;
    delete out.def;
    out.args = n.parent.arguments.map((a) => a.getText(s).replace(/\s+/g, "").replace(/,([\])}])/g, "$1"));
    out.spans = n.parent.arguments.map((a) => [a.getStart(s), a.getEnd()]);
    out.raw = n.parent.arguments.map((a) => a.getText(s));
  }
  console.log(JSON.stringify(out));
}
