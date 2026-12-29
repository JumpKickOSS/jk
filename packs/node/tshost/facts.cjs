'use strict';
// jk's TypeScript host: exact graph facts (worker/extract), read from the compiler's own program
// through its JavaScript API: the program the host's check keeps warm for the same tsconfig
// project, so a pass after a check, or a check after a pass, reparses only what changed.
//
// One fragment per file (internal/graph's fragment, JSON form): declarations with the symbol ids
// the syntactic tier gives them (internal/graph/extract/ids: "ts <manager> <package> <version>
// `<module>`/<descriptors>", the module the workspace-relative path without its extension, the
// package fields empty for the workspace's own files), references the checker resolved (through
// import and export aliases to the declaration), calls, type uses, reads and writes, imports and
// re-exports, and between types inherits, implements and overrides (a member to the member of the
// same name it implements or overrides in a base type).
//
// Grades. A TypeScript file, and a JavaScript file the compiler checks (checkJs, or a
// `// @ts-check` comment), is exact: every reference the checker resolved is bound. A JavaScript
// file it does not check is read by the same binder: names bound through scopes and imports are
// bound, but a property access resolves only as far as inference reaches, so those references
// are inferred (leads, not facts) and the file carries a gap saying so: no answer over it calls
// itself complete. Which program reads a file is the host's: the member's project, the projects
// it references, the nearest project that includes the file, else an inferred program (host.cjs).

const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');

const { Contextual, propertyName } = require('./contextual.cjs');
const { StandIns, standsIn } = require('./mocks.cjs');
const { Component, isDefault, member } = require('./components.cjs');
const { Conventions } = require('./conventions.cjs');

const EXTRACTOR = 'ts-exact';
const CODE_FILE = /\.((d\.)?[cm]?[jt]sx?|vue)$/;
const JS_FILE = /\.[cm]?jsx?$/;

// facts answers one worker/extract for the member at cwd: the fragments (each as its JSON text)
// of the files asked that the project's program holds, and the compiler's errors in them as
// diagnostics (each makes its file's facts partial in the graph). ts is the compiler in the
// JavaScript API's names: TypeScript 6's own, or the native compiler's API as native.cjs shows
// it. builder gives the project's program, whose checker binds the names, and each file's
// errors: TypeScript 6's builder program (from the host), which keeps them across programs for
// the files an edit did not affect, or the native view's program. A file's errors are asked
// before its names: resolving a name the check never resolves (a JSDoc link) can add an error
// tsc does not report to a file not yet checked. options are the project's compiler options and
// epoch what else the cache's entries hold for (a new one when everything was read again).
//
// A fragment whose digest jkd says it holds (req.held) is answered by that digest (out.same).
//
// maps (vue.cjs's Maps, when the program was built through the project's Vue tooling) maps a
// component's generated code back to the component: its facts are those whose names map to the
// same names in it (its script blocks and its template's expressions), and a declaration in a
// component's generated code that maps nowhere is no declaration of the graph's. out.read names
// the components answered, out.answered every file answered.
//
// cache (the project's, kept by the host between passes) holds each file's fragment and errors,
// reused while the file is the same source file the last pass read and nothing it can read has
// changed (cacheFor): a body edit reads the edited file again, not the files that import it.
//
// dts is the compiler's own word on what a file exposes, when it has one (TypeScript 6's
// JavaScript API): before, the declaration signature of each file that changed since the last
// pass as the program before the change saw it (the host notes it while that program is at hand),
// and now(sf), the signature of sf in this program; undefined on the native compiler.
//
// basis (protocol FactBasis), when the host can name one: id, this program's identity (host.cjs,
// basisOf), which the answer names for every file it answers (out.basis); and first, the first
// program the host made of the project, when no pass has read it yet (a host that has just
// started), from which dts's notes start. A cache that holds nothing yet is then seeded with the
// fragments jkd holds under first's identity (req.heldBases), each its file's facts in that
// program; from there the cache reads again what any pass after a change would (seed).
//
// sources (sources.cjs) traces the built declarations of the workspace's other packages to their
// sources; read is what it says of this program (Sources.read), part of what the cache's entries
// hold for. out.beside names the files this answer was read from that the graph may not see change:
// those declarations, and the ones a build of a sibling has yet to write.
function facts(ts, version, builder, options, epoch, req, cancelled, cache, dts, maps, basis, sources, read) {
  const program = builder.getProgram();
  const root = path.resolve(req.root);
  const checker = program.getTypeChecker();
  const byPath = new Map();
  const now = new Set(program.getSourceFiles());
  for (const sf of now) byPath.set(fileKey(sf), sf);
  const out = { fragments: [], same: [], diagnostics: [], reused: 0, read: [], answered: [] };
  // held: the fragments jkd holds (sha256 of their bytes, hex), answered by digest when ours is
  // the same text.
  const held = new Set(req.held || []);
  const answer = (e, rel) => {
    if (held.has(e.sum)) out.same.push(e.sum);
    else out.fragments.push(e.text);
    out.answered.push(rel);
  };
  const k = version + '\0' + root + '\0' + epoch + '\0' + JSON.stringify(options) + '\0' + read.stamp;
  const beside = new Set(read.files);
  const awaited = new Set();
  const awaits = (rel, missing) => {
    for (const m of missing) for (const f of sources.awaited(m, path.dirname(path.join(root, rel)))) {
      beside.add(f);
      awaited.add(f);
    }
  };
  const first = basis && basis.first;
  out.seeded = first ? seed(cache, k, first, req, held, root, options) : 0;
  const entries = cacheFor(ts, program, checker, cache, k, now, dts, first);
  const ids = new Ids(ts, checker, root, version, program, sources);
  ids.maps = maps;
  ids.conventions = new Conventions(root);
  for (const rel of req.files) {
    if (cancelled()) return null;
    if (!CODE_FILE.test(rel)) continue;
    const abs = path.join(root, ...rel.split('/'));
    const sf = byPath.get(key(abs));
    if (!sf || program.isSourceFileFromExternalLibrary(sf)) continue;
    let bytes;
    try {
      bytes = fs.readFileSync(abs);
    } catch {
      continue; // deleted since: it is pending again
    }
    const vm = maps && maps.of(sf);
    if (rel.endsWith('.vue') && !vm) continue;
    if (stripBom(bytes.toString('utf8')) !== (vm ? vm.src : sf.text)) continue; // changed since the program read it
    if (vm) out.read.push(rel);
    const kept = entries.get(key(abs));
    // A seeded entry has no text: answered only by the digest jkd holds.
    if (kept && kept.sf === sf && (kept.text !== undefined || held.has(kept.sum))) {
      answer(kept, rel);
      out.diagnostics.push(...kept.diags);
      awaits(rel, kept.missing || []);
      out.reused++;
      continue;
    }
    const diags = [];
    const missing = []; // the modules no declaration was found of
    const js = vm ? vm.js : JS_FILE.test(rel);
    const checked = !js || checkJs(sf, options);
    if (checked) {
      const ds = builder.getSyntacticDiagnostics(sf).concat(builder.getSemanticDiagnostics(sf));
      for (const d of ds) {
        if (d.category !== ts.DiagnosticCategory.Error || !d.file || d.start === undefined) continue;
        if (!maps && componentImport(d, options, root)) continue;
        if ((d.code === 2307 || d.code === 7016) && d.length !== undefined) missing.push(d.file.text.slice(d.start, d.start + d.length).replace(/^['"`]|['"`]$/g, ''));
        // A component's errors are located in the component already (the tooling maps them).
        const [line, col] = vm && d.file === sf ? vm.lineCol(d.start) : [d.file.getLineAndCharacterOfPosition(d.start).line, byteCol(sf, d.start)];
        diags.push({
          severity: 'error', code: 'tsc', message: ts.flattenDiagnosticMessageText(d.messageText, '\n  '),
          location: { file: rel, line: line + 1, col },
        });
      }
    }
    // A built declaration file a member holds is a file as it is written: its own names.
    ids.own = sources.output(sf);
    const f = new FileFacts(ts, checker, ids, sf, rel, checked, maps);
    f.walk();
    const frag = f.fragment(digest(bytes), version);
    if (js && !checked) {
      frag.files[0].gaps = [{ line: 1, text: firstLine(vm ? vm.src : sf.text), why: 'plain JavaScript the compiler does not check (no checkJs, no // @ts-check): property accesses are inferred, not bound' }];
    }
    if (vm) {
      const gaps = (frag.files[0].gaps || []).concat(f.component.gaps(new Set(f.decls.map((d) => d.name))));
      if (gaps.length > 0) frag.files[0].gaps = gaps;
    }
    // Kept as its text: a reused fragment is not written again, and the text holds a tenth of
    // the memory its objects do.
    // Its digest is of the bytes jkd receives (the text in UTF-8), which Held names.
    const text = JSON.stringify(frag);
    const e = { sf, imports: importsOf(checker, sf), text, sum: crypto.createHash('sha256').update(text, 'utf8').digest('hex'), diags, missing, mocks: f.mocks };
    answer(e, rel);
    awaits(rel, missing);
    out.diagnostics.push(...diags);
    entries.set(key(abs), e);
  }
  // A seeded entry's imports are as this program resolves them, as a read entry's are.
  const unread = [...entries.values()].filter((e) => e.imports === undefined && now.has(e.sf));
  const theirs = importsOfAll(checker, unread.map((e) => e.sf.imports || []));
  unread.forEach((e, i) => {
    e.imports = theirs[i];
  });
  if (basis && basis.id) out.basis = { id: basis.id, files: out.answered.slice() };
  out.awaited = [...awaited];
  out.beside = [...beside].map((f) => slash(path.relative(root, f))).sort();
  return out;
}

// seed fills cache, when it holds nothing yet, with the fragments jkd holds of files under the
// identity of the project's first program (first.basis; req.heldBases): equal identities mean
// equal inputs, so each such fragment is its file's facts in first. It answers how many it took.
// cacheFor then weighs every change from first to this program as it weighs one between two
// passes: the edited files and what their change of shape reaches are read again, everything
// once a script, a global or an augmentation changed or the options did. The fragments' errors
// are none: jkd holds a file with problems under no basis.
function seed(cache, k, first, req, held, root, options) {
  if (!cache || cache.seen) return 0;
  const group = (req.heldBases || []).find((b) => b.id === first.basis);
  if (!group || first.options !== optionsKey(options)) return 0;
  const byKey = new Map();
  for (const sf of first.files) byKey.set(fileKey(sf), sf);
  cache.key = k;
  cache.entries = new Map();
  cache.seen = first.files;
  for (const [rel, sum] of Object.entries(group.files || {})) {
    if (!held.has(sum)) continue;
    const sf = byKey.get(key(path.join(root, ...rel.split('/'))));
    if (!sf || standsIn(sf.fileName, sf.text)) continue; // no basis says which modules a mock names
    cache.entries.set(fileKey(sf), { sf, sum, diags: [], imports: undefined, resolved: first.resolved.get(fileKey(sf)) });
  }
  return cache.entries.size;
}

// optionsKey is compiler options as text, less the parsed configuration file they carry (as the
// host's basis has them).
function optionsKey(o) {
  return JSON.stringify(Object.keys(o).filter((k) => k !== 'configFile').sort().map((k) => [k, o[k]]));
}

// resolvedOf is where each of sf's module specifiers resolves in program (a file name; null for
// none), in the order the file holds them; undefined when the compiler does not say. An import the
// compiler made (tslib's) is left out.
function resolvedOf(program, sf) {
  const out = [];
  for (const lit of sf.imports || []) {
    if (lit.pos < 0 || lit.end < 0) continue;
    let r;
    if (typeof program.getResolvedModuleFromModuleSpecifier === 'function') {
      r = program.getResolvedModuleFromModuleSpecifier(lit, sf);
    } else if (typeof program.getResolvedModule === 'function') {
      // 5.3 does not say by which mode it reads a specifier: undefined, CommonJS (1) or ESNext (99)
      const modes = typeof program.getModeForUsageLocation === 'function' ? [program.getModeForUsageLocation(sf, lit)] : [undefined, 1, 99];
      for (const m of modes) r = r || program.getResolvedModule(sf, lit.text, m);
    } else {
      return undefined;
    }
    out.push(r && r.resolvedModule && r.resolvedModule.resolvedFileName ? r.resolvedModule.resolvedFileName : null);
  }
  return out;
}

// unresolved are, for each file of program (by its resolved path) with an import that found no
// module, or only JavaScript the program does not read, the files that would answer it once a build
// writes them (sources.awaited): the compiler does not look again while the file is the same.
function unresolved(program, sources) {
  const out = new Map();
  for (const sf of program.getSourceFiles()) {
    if (sf.isDeclarationFile || !sf.imports || sf.imports.length === 0) continue;
    const waits = [];
    const look = (spec, to) => {
      if (!to || /\.[cm]?jsx?$/.test(to) && !program.getSourceFile(to)) waits.push(...sources.awaited(spec, path.dirname(sf.fileName)));
    };
    if (sf.resolvedModules && typeof sf.resolvedModules.forEach === 'function') { // before 5.3 a file held its own
      sf.resolvedModules.forEach((r, spec) => {
        const m = r && (r.resolvedModule || r);
        look(spec, m && m.resolvedFileName);
      });
    } else {
      const to = resolvedOf(program, sf) || [];
      (sf.imports || []).filter((l) => l.pos >= 0 && l.end >= 0).forEach((l, i) => look(l.text, i < to.length ? to[i] : '-'));
    }
    if (waits.length > 0) out.set(sf.resolvedPath, waits);
  }
  return out;
}

// resolvedAll is resolvedOf for every source file of program, by file key, joined as text; a
// file the compiler does not say for is left out.
function resolvedAll(program) {
  const out = new Map();
  for (const sf of program.getSourceFiles()) {
    if (sf.isDeclarationFile) continue;
    const r = resolvedOf(program, sf);
    if (r) out.set(fileKey(sf), r.join('\n'));
  }
  return out;
}

// cacheFor is cache's entries (by file) for the options k and the program's source files now,
// less those whose facts may differ since the last pass:
//
//   - every entry, when the options differ, or a file that changed (edited, new or gone) can
//     change what any other file's names bind to: a script (no import or export) or a module
//     declaring globals or augmenting another module;
//   - an edited file's own;
//   - the files that import a file whose shape changed (what another file can read of it:
//     sameShape), and those importing them as far as their declaration files carry the change
//     (dts.reach, the host's: a file reads of another's exports what its declaration file says);
//     without declaration files, or for a file that is gone, every file importing it directly or
//     through others: a type reaches a file only through the files it imports (a type an imported
//     file names from a third reaches it unnamed);
//   - when a file is new or gone, the files whose imports now resolve elsewhere, and theirs.
//
// Only the program's source files count: the native compiler's view lists its own files, not
// those of node_modules or the default library (a change there is a new epoch).
function cacheFor(ts, program, checker, cache, k, now, dts, first) {
  if (!cache) return new Map();
  const before = cache.seen;
  let global = cache.key !== k || !before;
  const edited = [];
  const created = [];
  const gone = [];
  if (!global) {
    const was = new Map();
    for (const sf of before) if (!now.has(sf)) was.set(fileKey(sf), sf);
    for (const sf of now) {
      if (before.has(sf)) continue;
      const o = was.get(fileKey(sf));
      if (o) {
        edited.push([o, sf]);
        was.delete(fileKey(sf));
      } else {
        created.push(sf);
      }
    }
    gone.push(...was.values());
    global = [...edited.flat(), ...created, ...gone].some((sf) => !ts.isExternalModule(sf) || (sf.moduleAugmentations && sf.moduleAugmentations.length > 0));
  }
  if (global) {
    cache.key = k;
    cache.entries = new Map();
  } else if (edited.length + created.length + gone.length > 0) {
    invalidate(ts, program, checker, cache.entries, now, edited, created, gone, dts, first);
  }
  if (dts) dts.before.clear();
  cache.seen = now;
  return cache.entries;
}

// invalidate drops from entries what an edit, a new file or a gone one may have changed
// (cacheFor).
function invalidate(ts, program, checker, entries, now, edited, created, gone, dts, first) {
  const roots = [];
  let shape = created.length + gone.length > 0;
  for (const [o, sf] of edited) {
    entries.delete(fileKey(sf));
    if (sameShape(ts, o, sf, dts)) continue;
    shape = true;
    // The host followed the change of a source through the files importing it as far as their
    // declaration files carry it (dts.reach); without that, and of a declaration file, it is
    // followed here, through every importer at any depth.
    if (dts && dts.reach && !sf.isDeclarationFile) for (const k of dts.reach) entries.delete(k);
    else roots.push(fileKey(sf));
  }
  for (const sf of gone) {
    entries.delete(fileKey(sf));
    roots.push(fileKey(sf));
  }
  if (created.length + gone.length > 0) {
    // What an import resolves to may change with the files there are (a module made where an
    // import found none, or found an index file); a referenced file by path is not followed.
    // A seeded entry (no imports read) compares where its specifiers resolve in the first
    // program and in this one: a resolution that changed is an import that may now bind elsewhere
    // (an ambient module comes or goes only with a script or an augmentation, which reads
    // everything again).
    const kept = [...entries].filter(([, e]) => now.has(e.sf));
    const read = kept.filter(([, e]) => e.imports !== undefined);
    const again = importsOfAll(checker, read.map(([, e]) => e.sf.imports || []));
    const moved = (e, i) => {
      if (e.imports !== undefined) return again[i].join('\n') !== e.imports.join('\n');
      const r = resolvedOf(program, e.sf);
      return e.resolved === undefined || r === undefined || r.join('\n') !== e.resolved;
    };
    let i = 0;
    for (const [k, e] of kept) {
      const changed = moved(e, e.imports !== undefined ? i++ : -1);
      if ((e.sf.referencedFiles && e.sf.referencedFiles.length > 0) || changed) {
        entries.delete(k);
        roots.push(k);
      }
    }
  }
  // The module a file mocks may be one it does not import, and may export another's names.
  if (shape) for (const [k, e] of entries) if (e.mocks) entries.delete(k);
  if (roots.length === 0) return;
  // Who imports whom, in this program: each file's imports (a kept entry's are what they were).
  const importers = new Map();
  const unread = [];
  for (const sf of now) {
    const e = entries.get(fileKey(sf));
    if (e && e.sf === sf && e.imports !== undefined) addImporter(importers, fileKey(sf), e.imports);
    else unread.push(sf);
  }
  const theirs = importsOfAll(checker, unread.map((sf) => sf.imports || []));
  unread.forEach((sf, i) => addImporter(importers, fileKey(sf), theirs[i]));
  const seen = new Set(roots);
  for (let i = 0; i < roots.length; i++) {
    for (const by of importers.get(roots[i]) || []) {
      if (seen.has(by)) continue;
      seen.add(by);
      roots.push(by);
      entries.delete(by);
    }
  }
}

function addImporter(importers, by, imports) {
  for (const targets of imports) {
    for (const t of targets ? targets.split('\n') : []) {
      let s = importers.get(t);
      if (!s) importers.set(t, (s = []));
      s.push(by);
    }
  }
}

// importsOf is what each of sf's imports (import and export declarations, import types, dynamic
// imports and requires, JSDoc imports: the compiler's list) resolves to: the files declaring the
// module, joined by newlines, or '' when it resolves to none.
function importsOf(checker, sf) {
  return importsOfAll(checker, [sf.imports || []])[0];
}

// importsOfAll is importsOf for the import nodes of several files, asked of the native compiler in
// one request (symbolsAt) where it can.
function importsOfAll(checker, lists) {
  const flat = lists.flat();
  let syms;
  if (checker.symbolsAt) {
    syms = checker.symbolsAt(flat);
  } else {
    syms = flat.map((n) => {
      try {
        return checker.getSymbolAtLocation(n);
      } catch {
        return undefined;
      }
    });
  }
  const out = [];
  let i = 0;
  for (const l of lists) {
    out.push(l.map(() => {
      const s = syms[i++];
      const files = new Set(((s && s.declarations) || []).map((d) => fileKey(d.getSourceFile())));
      return [...files].sort().join('\n');
    }));
  }
  return out;
}

// sameShape is whether a file edited from o to sf exposes the same to other files: its text less
// the bodies no other file can see into is the same (shapeText), or the compiler's declaration
// signature of it is (dts: the declaration file it would emit, with that emit's errors).
function sameShape(ts, o, sf, dts) {
  if (shapeText(ts, o) === shapeText(ts, sf)) return true;
  if (!dts) return false;
  const a = dts.before.get(fileKey(sf));
  if (a === undefined) return false;
  const b = dts.now(sf);
  return b !== undefined && a === b;
}

// shapeText is a file's text less the bodies of its functions, methods and getters that declare
// their return type: what such a body says changes no type outside it, nor any name another file
// can name. Constructors keep theirs (an assignment there can give an unannotated property its
// type); a JavaScript file and a declaration file are their whole text (the compiler infers a
// JavaScript file's types from bodies too: `this.x =` in a method, a function's properties).
function shapeText(ts, sf) {
  if (JS_FILE.test(sf.fileName) || sf.isDeclarationFile) return sf.text;
  const cut = [];
  const visit = (n) => {
    if (n.body && n.type && (ts.isFunctionDeclaration(n) || ts.isMethodDeclaration(n) || ts.isGetAccessorDeclaration(n) ||
        ts.isFunctionExpression(n) || ts.isArrowFunction(n))) {
      cut.push([n.body.pos, n.body.end]);
      return;
    }
    ts.forEachChild(n, visit);
  };
  ts.forEachChild(sf, visit);
  let out = '';
  let at = 0;
  for (const [a, b] of cut) {
    out += sf.text.slice(at, a) + '{}';
    at = b;
  }
  return out + sf.text.slice(at);
}

function fileKey(sf) {
  return key(path.resolve(sf.fileName));
}

function key(p) {
  return process.platform === 'win32' ? p.toLowerCase() : p;
}

function stripBom(s) {
  return s.charCodeAt(0) === 0xfeff ? s.slice(1) : s;
}

function digest(bytes) {
  return 'sha256:' + crypto.createHash('sha256').update(bytes).digest('hex');
}

function firstLine(text) {
  const l = text.split('\n', 1)[0].trim();
  return l.length > 60 ? l.slice(0, 60) : l;
}

// componentImport says whether d is the compiler's "Cannot find module" for an import of a
// component (*.vue) that is there, as a program without the project's Vue tooling reports every
// one: not the project's error (its vue-tsc resolves them), so not the pass's. Resolved as the
// specifier says: relative to the importing file, or through the options' paths.
function componentImport(d, options, root) {
  if (d.code !== 2307 || !d.file || d.length === undefined) return false;
  const spec = d.file.text.slice(d.start, d.start + d.length).replace(/^['"`]|['"`]$/g, '');
  if (!spec.endsWith('.vue')) return false;
  const exists = (p) => {
    try {
      return fs.statSync(p).isFile();
    } catch {
      return false;
    }
  };
  if (spec.startsWith('./') || spec.startsWith('../')) return exists(path.resolve(path.dirname(d.file.fileName), spec));
  const base = options.pathsBasePath || options.baseUrl || (options.configFilePath ? path.dirname(options.configFilePath) : root);
  for (const [pattern, targets] of Object.entries(options.paths || {})) {
    const star = pattern.indexOf('*');
    let rest;
    if (star < 0) {
      if (spec !== pattern) continue;
      rest = '';
    } else {
      const pre = pattern.slice(0, star);
      const post = pattern.slice(star + 1);
      if (!spec.startsWith(pre) || !spec.endsWith(post) || spec.length < pre.length + post.length) continue;
      rest = spec.slice(pre.length, spec.length - post.length);
    }
    for (const t of targets || []) {
      if (exists(path.resolve(base, t.replace('*', rest)))) return true;
    }
  }
  return false;
}

function checkJs(sf, options) {
  const d = 'checkJsDirective' in sf ? sf.checkJsDirective && sf.checkJsDirective.enabled : leadingDirective(sf.text);
  if (d !== undefined) return !!d;
  return !!options.checkJs;
}

// leadingDirective is what a `// @ts-check` or `// @ts-nocheck` in the comments before a file's
// first token says (the last one wins), undefined when there is none.
function leadingDirective(text) {
  let d;
  const re = /\s*(?:\/\/([^\n]*)|\/\*([\s\S]*?)\*\/)/y;
  let m;
  if (text.startsWith('#!')) re.lastIndex = text.indexOf('\n') < 0 ? text.length : text.indexOf('\n');
  while ((m = re.exec(text)) !== null) {
    const c = m[1] !== undefined ? m[1] : m[2];
    const k = /@ts-(no)?check\b/.exec(c);
    if (k) d = !k[1];
  }
  return d;
}

// byteCol is the 1-based UTF-8 byte column of the UTF-16 position pos in sf.
function byteCol(sf, pos) {
  const lc = sf.getLineAndCharacterOfPosition(pos);
  const start = pos - lc.character;
  return Buffer.byteLength(sf.text.slice(start, pos), 'utf8') + 1;
}

// span is [line, col, endCol] or [line, col, endLine, endCol] of [pos, end) in sf.
function span(sf, pos, end) {
  const a = sf.getLineAndCharacterOfPosition(pos);
  const b = sf.getLineAndCharacterOfPosition(end);
  const ca = byteCol(sf, pos);
  const cb = byteCol(sf, end);
  return a.line === b.line ? [a.line + 1, ca, cb] : [a.line + 1, ca, b.line + 1, cb];
}

// ---- symbol ids

// writeName is a descriptor's name as internal/graph writes it: plain when every byte is one of
// [A-Za-z0-9_+$-], else in backticks with backticks doubled.
function writeName(n) {
  return /^[A-Za-z0-9_+$-]+$/.test(n) ? n : '`' + n.replace(/`/g, '``') + '`';
}

function field(f) {
  return f ? f.replace(/ /g, '  ') : '.';
}

const NS = '/';
const TYPE = '#';
const TERM = '.';
const METHOD = '().';
const PARAM = ')';

function symbolText(pkg, module, descs) {
  let s = `ts ${field(pkg.manager)} ${field(pkg.name)} ${field(pkg.version)} ` + writeName(module) + NS;
  for (const [name, suffix] of descs) s += (suffix === PARAM ? '(' : '') + writeName(name) + suffix;
  return s;
}

// moduleName is a path relative to its package root without its script extension
// (ids.TSModule).
const EXTS = ['.d.ts', '.d.mts', '.d.cts', '.tsx', '.ts', '.mts', '.cts', '.jsx', '.js', '.mjs', '.cjs'];
function moduleName(rel) {
  for (const e of EXTS) if (rel.endsWith(e) && rel.length > e.length) return rel.slice(0, -e.length);
  return rel;
}

function slash(p) {
  return p.split(path.sep).join('/');
}

// Ids gives the global id of a declaration: its file's package and module, then its containers.
class Ids {
  constructor(ts, checker, root, version, program, sources) {
    this.ts = ts;
    this.checker = checker;
    this.root = root;
    this.version = version;
    this.program = program;
    this.mods = new Map(); // file name -> {pkg, module}
    this.pkgs = new Map(); // directory -> package fields of the package.json there, or null
    this.sources = sources;
    this.conventions = undefined; // what a framework uses by its name (conventions.cjs), set by facts
    this.maps = undefined; // a Vue project's components (vue.cjs), set by facts
    this.own = false; // whether a built declaration is named as the file it is in, not as its source
    this.built = new Set(); // the ids of declarations a build wrote, as their sources' when they could be traced
  }

  // moduleOf is the package fields and module name of a source file.
  moduleOf(sf) {
    let m = this.mods.get(sf.fileName);
    if (m) return m;
    const abs = this.sources.links.place(sf.fileName);
    if (this.program.isSourceFileDefaultLibrary(sf)) {
      m = { pkg: { manager: 'npm', name: 'typescript', version: this.version }, module: 'lib/' + moduleName(path.basename(abs)) };
    } else if (abs.split(path.sep).includes('node_modules')) {
      const p = this.packageOf(path.dirname(abs));
      m = p ? { pkg: p.fields, module: moduleName(slash(path.relative(p.dir, abs))) } : { pkg: {}, module: moduleName(slash(path.relative(this.root, abs))) };
    } else {
      m = { pkg: {}, module: moduleName(slash(path.relative(this.root, abs))) };
    }
    this.mods.set(sf.fileName, m);
    return m;
  }

  // moduleFile is the program's file that spec names in the file from, undefined for none.
  moduleFile(spec, from) {
    if (this.ts.sys && typeof this.ts.resolveModuleName === 'function') {
      const r = this.ts.resolveModuleName(spec, from.fileName, this.program.getCompilerOptions(), this.ts.sys).resolvedModule;
      return r && this.program.getSourceFile(r.resolvedFileName);
    }
    // The native compiler has no such question: a relative path is one of its files'.
    if (!/^\.\.?(\/|$)/.test(spec)) return undefined;
    if (!this.files) this.files = new Map(this.program.getSourceFiles().map((sf) => [fileKey(sf), sf]));
    const at = path.resolve(path.dirname(from.fileName), spec);
    const bare = at.replace(/\.([cm]?)jsx?$/, '');
    for (const f of [at, ...['.ts', '.tsx', '.mts', '.cts', '.d.ts', '.js', '.jsx', '.mjs', '.cjs'].flatMap((x) => [bare + x, at + x]), path.join(at, 'index.ts'), path.join(at, 'index.tsx'), path.join(at, 'index.js')]) {
      const sf = this.files.get(key(f));
      if (sf) return sf;
    }
    return undefined;
  }

  // ours is whether a file is the project's own.
  ours(sf) {
    return Object.keys(this.moduleOf(sf).pkg).length === 0;
  }

  // packageOf is the nearest package.json at or above dir inside node_modules, with its fields.
  packageOf(dir) {
    for (let d = dir; ; d = path.dirname(d)) {
      if (this.pkgs.has(d)) {
        const p = this.pkgs.get(d);
        if (p) return p;
      } else {
        let p = null;
        try {
          const j = JSON.parse(fs.readFileSync(path.join(d, 'package.json'), 'utf8'));
          if (j && j.name) p = { dir: d, fields: { manager: 'npm', name: String(j.name), version: String(j.version || '') } };
        } catch {
          // none here
        }
        this.pkgs.set(d, p);
        if (p) return p;
      }
      if (path.basename(d) === 'node_modules' || path.dirname(d) === d) return null;
    }
  }

  // globalOf is the id of decl when it is declared at a file's top, in a namespace or as a member
  // of a type or of an object at a file's top, or of a type written in a parameter of a function
  // there (Badge's `props: { kind: string }`: other files set it, so it is its function's); null for
  // a local one (in a body, a parameter itself) or one with no name the id scheme can write.
  globalOf(decl, sym) {
    const ts = this.ts;
    const descs = [];
    const own = descriptorOf(ts, decl, sym);
    if (!own) return null;
    descs.push(own);
    let top = decl; // the outermost declaration named so far
    // A parameter property is its class's member.
    const start = ts.isParameter(decl) && isParameterProperty(ts, decl) ? decl.parent.parent : decl.parent;
    if (start !== decl.parent) {
      const d = descriptorOf(ts, start);
      if (!d) return null;
      descs.push(d);
      top = start;
    }
    for (let n = start === decl.parent ? decl.parent : start.parent; n; n = n.parent) {
      if (ts.isSourceFile(n)) {
        descs.reverse();
        if (!this.own && this.sources.output(n)) return this.builtOf(n, top, descs);
        const m = this.moduleOf(n);
        return symbolText(m.pkg, m.module, descs);
      }
      if (ts.isModuleBlock(n) || ts.isClassLike(n) || ts.isInterfaceDeclaration(n) || ts.isEnumDeclaration(n) || ts.isTypeLiteralNode(n) ||
          ts.isObjectLiteralExpression(n) || ts.isVariableDeclarationList(n) || ts.isVariableStatement(n) || ts.isExpressionStatement(n) ||
          ts.isBinaryExpression(n) || ts.isParenthesizedExpression(n) || ts.isExportAssignment(n)) {
        if (ts.isClassLike(n) || ts.isInterfaceDeclaration(n) || ts.isEnumDeclaration(n)) {
          const d = descriptorOf(ts, n);
          if (!d) return null;
          descs.push(d);
          top = n;
        }
        continue;
      }
      if (ts.isModuleDeclaration(n)) {
        // declare module "x": an ambient module's, or what a file adds to another's types.
        const name = nameText(ts, n.name);
        if (name === null) return null;
        descs.push([name, NS]);
        top = n;
        continue;
      }
      if (ts.isTypeAliasDeclaration(n)) {
        descs.push([n.name.text, TYPE]);
        top = n;
        continue;
      }
      if (isTypeAround(ts, n)) continue;
      if (ts.isParameter(n)) {
        if (!inTypeOf(n, decl)) return null; // its default value
        const f = n.parent;
        // By its place when it is a pattern: ({ kind }: { kind: string }).
        descs.push([ts.isIdentifier(n.name) ? n.name.text : String(f.parameters.indexOf(n)), PARAM]);
        if (ts.isFunctionDeclaration(f) || ts.isMethodDeclaration(f) || ts.isMethodSignature(f) || ts.isConstructorDeclaration(f)) {
          const part = this.maps && this.maps.of(f.getSourceFile()) && member(ts, f);
          if (part) {
            const m = this.moduleOf(f.getSourceFile());
            return symbolText(m.pkg, m.module, [...memberDescs(part), ...descs.reverse()]);
          }
          const d = descriptorOf(ts, f);
          if (!d) return null;
          descs.push(d);
          top = f;
        } else if (!ts.isArrowFunction(f) && !ts.isFunctionExpression(f) && f.kind !== ts.SyntaxKind.FunctionType) {
          return null;
        }
        n = f;
        continue;
      }
      if (ts.isVariableDeclaration(n)) {
        if (!ts.isIdentifier(n.name)) return null;
        descs.push([n.name.text, TERM]);
        top = n;
        continue;
      }
      // An object's own object, which the declaration of a built one writes as a type.
      if ((ts.isPropertySignature(n) || ts.isPropertyDeclaration(n)) && inTypeOf(n, decl) && this.sources.output(n.getSourceFile())) {
        const d = descriptorOf(ts, n);
        if (!d) return null;
        descs.push(d);
        continue;
      }
      if (ts.isPropertyAssignment(n) && n.parent && ts.isObjectLiteralExpression(n.parent)) {
        const name = nameText(ts, n.name);
        if (name === null) return null;
        descs.push([name, TERM]);
        continue;
      }
      return null; // a body, a parameter, a type's own scope: local
    }
    return null;
  }

  // builtOf is the id of a declaration in sf, a declaration file a build may have written: that of
  // the source it was made from (sources.cjs), else its own.
  builtOf(sf, top, descs) {
    const p = this.sources.links.place(sf.fileName);
    const name = descs[0][0];
    const from = this.sources.of(p, name, this.lineOf(sf, top));
    const id = from
      ? symbolText({}, moduleName(slash(path.relative(this.root, from.file))), [[from.name, descs[0][1]], ...descs.slice(1)])
      : symbolText({}, moduleName(slash(path.relative(this.root, p))), descs);
    this.built.add(id);
    return id;
  }

  // lineOf is the line of a declaration's name in sf, from 0.
  lineOf(sf, decl) {
    return sf.getLineAndCharacterOfPosition((decl.name || decl).getStart(sf)).line;
  }
}

// memberDescs are the descriptors of what a component declares in place (components.cjs, member).
function memberDescs([container, name, suffix]) {
  return [['default', TERM], ...(container ? [[container, TERM]] : []), [name, suffix]];
}

// isTypeAround is whether n is a type whose properties are those of a type written in it: a
// parenthesized one, a union, an intersection, or a generic's one argument (ParentProps<{ … }>;
// with two, one name could be a property of each).
function isTypeAround(ts, n) {
  const SK = ts.SyntaxKind;
  return n.kind === SK.ParenthesizedType || n.kind === SK.UnionType || n.kind === SK.IntersectionType ||
    (n.kind === SK.TypeReference && !!n.typeArguments && n.typeArguments.length === 1);
}

// inTypeOf is whether decl is written in parameter p's type.
function inTypeOf(p, decl) {
  return !!p.type && decl.pos >= p.type.pos && decl.end <= p.type.end;
}

// nameText is a declaration name's text as source spells it (a private name with its #), null for
// a computed one, and for the empty one ({'': 1}), which no symbol id can spell.
function nameText(ts, name) {
  if (!name) return null;
  if (ts.isIdentifier(name) || ts.isPrivateIdentifier(name)) return name.text;
  if (ts.isStringLiteral(name) || ts.isNumericLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) return name.text || null;
  return null;
}

// descriptorOf is decl's own descriptor ([name, suffix]), null when it has none.
function descriptorOf(ts, decl, sym) {
  if (ts.isConstructorDeclaration(decl)) return ['constructor', METHOD];
  let name = nameText(ts, decl.name);
  if (name === null && (ts.isClassDeclaration(decl) || ts.isFunctionDeclaration(decl)) && hasDefault(ts, decl)) name = 'default';
  if (name === null && sym && (ts.isPropertyAccessExpression(decl) || ts.isBinaryExpression(decl))) name = sym.name; // exports.x = …
  if (name === null) return null;
  if (ts.isClassLike(decl) || ts.isInterfaceDeclaration(decl) || ts.isTypeAliasDeclaration(decl) || ts.isEnumDeclaration(decl)) return [name, TYPE];
  if (ts.isFunctionDeclaration(decl) || ts.isMethodDeclaration(decl) || ts.isMethodSignature(decl)) return [name, METHOD];
  if (ts.isModuleDeclaration(decl)) return [name, NS];
  return [name, TERM];
}

// modifiersOf is a declaration's modifier keywords. Before TypeScript 4.8, which has no functions for
// the two, a node held its modifiers and its decorators apart.
function modifiersOf(ts, n) {
  if (!ts.getModifiers) return n.modifiers;
  return ts.canHaveModifiers(n) ? ts.getModifiers(n) : undefined;
}

function decoratorsOf(ts, n) {
  if (!ts.getDecorators) return n.decorators;
  return ts.canHaveDecorators(n) ? ts.getDecorators(n) : undefined;
}

function hasDefault(ts, n) {
  const mods = modifiersOf(ts, n);
  return !!(mods && mods.some((m) => m.kind === ts.SyntaxKind.DefaultKeyword));
}

// ---- one file

class FileFacts {
  constructor(ts, checker, ids, sf, rel, checked, maps) {
    if (checker.prepare) checker.prepare(sf);
    this.ts = ts;
    this.checker = checker;
    this.ids = ids;
    this.sf = sf;
    this.rel = rel;
    this.checked = checked;
    this.decls = []; // symbol ids as text: fragment() indexes them
    this.maps = maps;
    this.vm = maps ? maps.of(sf) : null; // a component's map, null for a file of code
    this.component = maps ? new Component(this) : null;

    this.refs = [];
    this.locals = new Map(); // a local's declaration -> "local <n>"
    this.idCache = new Map(); // ts.Symbol -> id or null
    this.from = []; // the enclosing declarations' ids
    this.free = new Map(); // an object literal's property -> its declaration, until a type is found to name it
    this.mocks = standsIn(sf.fileName, sf.text); // whether it puts something in a module's place
    this.stand = undefined; // what (mocks.cjs), when it does
    this.exported = exportedSymbols(ts, checker, sf);
    this.mays = new Set(); // what may recorded
    this.contextual = new Contextual(ts, checker);
    this.sigs = new Map(); // ts.Symbol -> its declarations with parameters
    this.generics = new Map(); // ts.Symbol -> how each type parameter's keys are taken
    this.visitor = (c) => this.visit(c);
    this.documented = new Set(); // the comments docTypes has read
  }

  // resolve follows an import or export alias to what it names.
  resolve(s) {
    const ts = this.ts;
    if (s && s.flags & ts.SymbolFlags.Alias) {
      try {
        const t = this.checker.getAliasedSymbol(s);
        if (t && t !== s && !(t.flags & ts.SymbolFlags.Alias && t === s)) return t;
      } catch {
        return s;
      }
    }
    return s;
  }

  // at is the span of [pos, end) of this file: in the component it was generated from, for a
  // component, and null where that is generated code.
  at(pos, end) {
    if (!this.vm) return span(this.sf, pos, end);
    const r = this.vm.range(pos, end);
    return r ? this.vm.span(r[0], r[1]) : null;
  }

  // written is whether a declaration is one a file spells: any of a file of code, one of a
  // component whose name maps into the component, and so do the names of the declarations around
  // it that its global id names (a property of a props type the tooling names is not one).
  written(decl) {
    const m = this.maps && this.maps.of(decl.getSourceFile());
    if (!m) return true;
    const ts = this.ts;
    const mapped = (n) => !!n && m.range(n.getStart(m.sf), n.getEnd()) !== null;
    if (!mapped(decl.name)) return false;
    for (let n = decl.parent; n && !ts.isSourceFile(n); n = n.parent) {
      if (ts.isParameter(n) && inTypeOf(n, decl)) { // its id names the parameter and its function
        const f = n.parent;
        if (!mapped(n.name) || (f.name && !mapped(f.name))) return false;
        if (member(ts, f)) return true;
        n = f;
        continue;
      }
      if (ts.isFunctionLike(n) || ts.isBlock(n)) return true; // a local: its containers name it not
      if ((ts.isTypeAliasDeclaration(n) || ts.isInterfaceDeclaration(n) || ts.isClassLike(n) || ts.isEnumDeclaration(n) ||
          ts.isModuleDeclaration(n) || ts.isVariableDeclaration(n)) && n.name && !ts.isObjectBindingPattern(n.name) && !ts.isArrayBindingPattern(n.name) && !mapped(n.name)) return false;
    }
    return true;
  }

  // idOf is a symbol's id: global, or local to this file (null for a local of another file, or a
  // symbol with no declaration, or one only a component's generated code declares).
  idOf(s) {
    if (!s) return null;
    if (this.idCache.has(s)) return this.idCache.get(s);
    let id = null;
    const decl = s.valueDeclaration || (s.declarations && s.declarations[0]);
    const part = decl && this.partId(decl, s);
    if (part) {
      id = part;
    } else if (decl && !this.written(decl)) {
      const ts = this.ts;
      // The component a module's default export is, whose generated code exports it: the
      // component's own declaration (walk).
      const m = ts.isExportAssignment(decl) && !decl.isExportEquals && this.maps.of(decl.getSourceFile());
      if (m && m.head) id = this.componentId(decl.getSourceFile());
    } else if (decl) {
      id = this.ids.globalOf(decl, s);
      if (!id && decl.getSourceFile() === this.sf) {
        // By its declaration: a member of a value inferred from an object has a symbol of its own there
        // (const m = { send() {} } satisfies T; m.send()). A parameter that is a property too is two.
        const k = isParameterProperty(this.ts, decl) ? s : decl;
        id = this.locals.get(k);
        if (!id) {
          id = `local ${this.locals.size + 1}`;
          this.locals.set(k, id);
        }
      }
    }
    this.idCache.set(s, id);
    return id;
  }

  // partId is the id of decl, a declaration of s, where a component declares it in place or its
  // generated code hands a name on (components.cjs); null for any other.
  partId(decl, s) {
    const vm = this.maps && decl.name && this.maps.of(decl.getSourceFile());
    if (!vm) return null;
    const own = vm.range(decl.name.getStart(vm.sf), decl.name.getEnd()) && member(this.ts, decl);
    if (own) return this.memberId(decl.getSourceFile(), own);
    const to = this.component.standsFor(decl);
    return to && to !== s ? this.idOf(to) : null;
  }

  // idsOf is the ids a reference to s names: one, or for a property of a union or an
  // intersection, each declaration's.
  idsOf(s) {
    const ts = this.ts;
    if (!s) return [];
    if (!s.valueDeclaration && s.declarations && s.declarations.length > 1 && s.flags & ts.SymbolFlags.Transient) {
      const out = new Set();
      for (const d of s.declarations) {
        const id = this.partId(d, s) || (this.written(d) && this.ids.globalOf(d, s));
        if (id) out.add(id);
      }
      return [...out];
    }
    const id = this.idOf(s);
    const own = id ? [id] : [];
    if (!this.stand) return own;
    // A property of what a mock's factory gives, read off the object itself: the export's too.
    const d = s.valueDeclaration || (s.declarations && s.declarations[0]);
    if (!d || !d.parent || !ts.isObjectLiteralExpression(d.parent)) return own;
    for (const e of this.stand.of(d.parent, s.name)) {
      const to = this.idOf(this.resolve(e));
      if (to && !own.includes(to)) own.push(to);
    }
    return own;
  }

  // idsOfAll are the ids references to several symbols name, each once.
  idsOfAll(symbols) {
    return symbols.length === 1 ? this.idsOf(symbols[0]) : [...new Set(symbols.flatMap((s) => this.idsOf(s)))];
  }

  ref(to, rel, node, grade, pos, end) {
    const a = pos === undefined ? node.getStart(this.sf) : pos;
    const b = end === undefined ? node.getEnd() : end;
    let sp;
    if (this.vm) {
      const m = this.vm.range(a, b);
      if (!m) return; // a component's generated code
      this.component.hit.add(m[0]);
      this.component.used.add(m[0]);
      sp = this.vm.span(m[0], m[1]);
      // A component's template names values: the type query its generated code wraps one in is
      // no use as a type.
      if (rel === 'type' && !this.vm.inScript(m[0])) rel = 'reference';
    } else {
      sp = span(this.sf, a, b);
    }
    const r = { to, rel, file: 0, span: sp };
    const from = this.from[this.from.length - 1];
    if (from) r.from = from;
    if (grade) r.grade = grade;
    if (this.ids.built.has(to)) r.ctx = 'built';
    this.refs.push(r);
  }

  walk() {
    // A component declares itself, its module's default export, at its first block.
    if (this.vm && this.vm.head) {
      this.decls.push({ sym: this.componentId(this.sf), kind: 'constant', sub: 'component', name: 'default', file: 0,
        span: this.vm.span(...this.vm.head), extent: this.vm.span(0, this.vm.src.length), vis: 'public' });
    }
    if (this.mocks) this.standIn();
    this.visit(this.sf);
    if (this.vm) this.component.uses();
    this.framework();
  }

  // framework records what a framework or a tool uses of the file by the file's place: an export by its
  // name (GET of a route's file), or the default one, whatever it is called.
  framework() {
    const c = this.ids.conventions.of(this.ids.sources.links.place(this.sf.fileName));
    const m = c && this.checker.getSymbolAtLocation(this.sf);
    if (!m) return;
    for (const e of this.checker.getExportsOfModule(m)) {
      const each = c.names.has('+');
      if (!c.names.has(e.name) && !each && !c.names.has('*')) continue;
      const s = this.resolve(e);
      const d = s && s.declarations && s.declarations[0];
      if (!d || d.getSourceFile() !== this.sf) continue;
      const how = (each || c.names.has(e.name)) && e.name !== 'default' && s.name === e.name ? 'name:' : 'place:';
      const head = this.vm && this.vm.head;
      const at = head ? this.vm.span(head[0], head[1]) : span(this.sf, d.getStart(this.sf), d.getStart(this.sf));
      // It reads the members of what it uses itself, not of what it hands to the project's own code.
      const reads = !each && !this.vm && (this.ts.isVariableDeclaration(d) || this.ts.isExportAssignment(d));
      for (const id of this.idsOf(s)) {
        for (const ctx of reads ? [how, 'members:'] : [how]) this.refs.push({ to: id, rel: 'may-use', file: 0, span: at, ctx: ctx + c.by });
      }
    }
  }

  // standIn finds what the file puts in a module's place (mocks.cjs): an export of a file in __mocks__
  // overrides the one of its name, and where what a factory gives cannot be followed, each export of
  // the module may be given there.
  standIn() {
    const ts = this.ts;
    this.stand = new StandIns(ts, this.checker, this.sf, (n) => this.mockedModule(n), () => this.originalModule());
    for (const { module, node } of this.stand.lost) {
      for (const e of this.stand.exportsOf(module).values()) for (const id of this.idsOf(this.resolve(e))) this.may(id, 'stand-in', node);
    }
    if (!this.stand.module) return;
    const own = this.checker.getSymbolAtLocation(this.sf);
    const names = this.stand.exportsOf(this.stand.module);
    for (const e of own ? this.stand.exportsOf(own).values() : []) {
      const to = e.name !== 'default' && names.has(e.name) && this.idOf(this.resolve(names.get(e.name)));
      if (!to) continue;
      const d = (this.resolve(e).declarations || [])[0];
      const from = this.idOf(this.resolve(e));
      if (d && d.name && d.getSourceFile() === this.sf && nameText(ts, d.name) === e.name && from && !from.startsWith('local ')) {
        const span = this.at(d.name.getStart(this.sf), d.name.getEnd());
        if (span) this.refs.push({ to, rel: 'overrides', file: 0, span, from });
        continue;
      }
      // export { fake as name }, or one of another file's: the name alone is the module's.
      const x = (e.declarations || [])[0];
      if (x && ts.isExportSpecifier(x) && x.name && x.getSourceFile() === this.sf) this.ref(to, 'exports', x.name);
      else this.may(to, 'stand-in', this.sf);
    }
  }

  // originalModule is the module that the file, in a directory __mocks__, stands in for: the one of its
  // name beside that directory.
  originalModule() {
    const base = path.basename(this.sf.fileName).replace(/(\.d)?\.[cm]?[jt]sx?$/, '');
    for (const ext of ['', '.js', '.jsx', '.mjs', '.cjs']) {
      let s;
      try {
        const sf = this.ids.moduleFile('../' + base + ext, this.sf);
        s = sf && this.checker.getSymbolAtLocation(sf);
      } catch {
        s = undefined;
      }
      if (s) return s;
    }
    return undefined;
  }

  // componentId is the id of the component sf was generated from: its module's default export.
  componentId(sf) {
    const m = this.ids.moduleOf(sf);
    return symbolText(m.pkg, m.module, [['default', TERM]]);
  }

  // memberId is the id of what the component in sf declares in place (components.cjs, member).
  memberId(sf, part) {
    const m = this.ids.moduleOf(sf);
    return symbolText(m.pkg, m.module, memberDescs(part));
  }

  visit(n) {
    const ts = this.ts;
    let pushed = false;
    if (isDeclarationNode(ts, n)) {
      const id = this.declare(n);
      if (id && !id.startsWith('local ')) {
        this.from.push(id);
        pushed = true;
      }
    }
    if (ts.isIdentifier(n) || ts.isPrivateIdentifier(n)) {
      this.identifier(n);
    } else if (ts.isStringLiteral(n) && n.parent && ts.isElementAccessExpression(n.parent) && n.parent.argumentExpression === n) {
      this.stringKey(n);
    } else if (ts.isStringLiteral(n) && n.parent && n.parent.kind === ts.SyntaxKind.LiteralType) {
      this.typeKey(n);
    } else if (ts.isStringLiteral(n) && n.parent && (ts.isImportDeclaration(n.parent) || ts.isExportDeclaration(n.parent)) && n.parent.moduleSpecifier === n) {
      this.moduleRef(n, ts.isImportDeclaration(n.parent) ? 'import' : 'exports');
    } else if (ts.isStringLiteral(n) && n.parent && (n.parent.name === n || n.parent.propertyName === n || ts.isComputedPropertyName(n.parent))) {
      this.quotedKey(n);
    }
    if (ts.isClassLike(n) || ts.isInterfaceDeclaration(n)) this.overrides(n);
    this.unseen(n);
    if (this.vm && ts.isCallExpression(n)) this.component.call(n);
    if (n.jsDoc) this.docTypes(n.jsDoc);
    ts.forEachChild(n, this.visitor);
    if (pushed) this.from.pop();
  }

  // docTypes records the types the JSDoc of a JavaScript file's node gives, which are the compiler's
  // there: @type {Shape}, @param {import("./shapes.js").Shape} s, @import { Shape } from "./shapes.js".
  // In a TypeScript file they are prose.
  docTypes(docs) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    if (!/\.[cm]?jsx?$/.test(this.sf.fileName)) return;
    const types = (n) => {
      if (n.kind === SK.JSDocTypeExpression || n.kind === SK.JSDocImportTag || n.kind === SK.ExpressionWithTypeArguments) this.visit(n);
      else ts.forEachChild(n, types);
    };
    for (const d of docs) {
      if (this.documented.has(d.pos)) continue; // one comment is several nodes'
      this.documented.add(d.pos);
      ts.forEachChild(d, types);
    }
  }

  // declare records a declaration's name; returns its id.
  declare(n) {
    const ts = this.ts;
    const checker = this.checker;
    const nameNode = n.name;
    let s = nameNode ? checker.getSymbolAtLocation(nameNode) : undefined;
    if (!s) s = n.symbol || (checker.declaredSymbol && checker.declaredSymbol(n));
    if (!s) return null;
    if (ts.isExportSpecifier(n) || ts.isImportSpecifier(n) || ts.isImportClause(n) || ts.isNamespaceImport(n) || ts.isImportEqualsDeclaration(n)) return null;
    const own = descriptorOf(ts, n, s);
    if (!own && !ts.isConstructorDeclaration(n)) return null;
    let id = this.idOf(s);
    if (!id) return null;
    if (this.vm && nameNode && isDefault(ts, n) && !id.startsWith('local ')) { // withDefaults(…, { wide: false }) sets the prop
      this.key(id, 'write', nameNode);
      return null;
    }
    // A declaration of a merged symbol (overloads, an interface and a namespace) declares the one
    // symbol: its id is the symbol's.
    const d = { sym: id, kind: '', name: own ? own[0] : 'constructor', file: 0 };
    const [kind, sub] = kindOf(ts, n);
    d.kind = kind;
    if (sub) d.sub = sub;
    const at = nameNode || n;
    const nameStart = ts.isConstructorDeclaration(n) ? constructorKeyword(ts, n, this.sf) : at.getStart(this.sf);
    const nameEnd = ts.isConstructorDeclaration(n) ? nameStart + 'constructor'.length : at.getEnd();
    if (nameNode || ts.isConstructorDeclaration(n)) d.span = this.at(nameStart, nameEnd);
    d.extent = this.extent(n, d.span);
    if (d.span === null || !d.extent) return null; // a component's generated code
    // A parameter property is its class's member, though its constructor is around it.
    let parent = this.from[this.from.length - (isParameterProperty(ts, n) ? 2 : 1)];
    if (this.vm) {
      this.component.hit.add(this.vm.range(nameStart, nameEnd)[0]);
      if (member(ts, n)) parent = this.componentId(this.sf);
    }
    if (parent && !id.startsWith('local ')) d.parent = parent;
    if (!id.startsWith('local ')) {
      const vis = this.visibility(n, s);
      if (vis) d.vis = vis;
      const sig = signature(ts, n, this.sf);
      if (sig) d.sig = sig;
      const doc = docOf(ts, checker, s);
      if (doc) d.doc = doc;
      const tags = tagsOf(ts, n);
      if (tags.length) d.tags = tags;
    }
    this.decls.push(d);
    this.called(n, d, id);
    if (id.startsWith('local ') && n.parent && (ts.isPropertySignature(n) || ts.isMethodSignature(n))) {
      // A type written in a body: the members it requires, which the graph has no parent to ask.
      d.sig = `{ ${n.parent.members.filter((m) => m.name && !m.questionToken && !m.postfixToken).map((m) => nameText(ts, m.name)).filter(Boolean).join(', ')} }`;
    }
    if (ts.isEnumMember(n) && !n.initializer) this.counted(n, id);
    if ((decoratorsOf(ts, n) || []).length) this.may(id, 'tag', n);
    if (n.parent && ts.isObjectLiteralExpression(n.parent)) {
      // The properties beside it say which types the literal may be passed as (internal/graph/query,
      // Alike): a member's are its parent's in the graph, a local's nowhere else.
      const beside = n.parent.properties.map((p) => (p.name && nameText(ts, p.name)) || '...');
      d.sub = beside.includes('...') ? 'open-literal-property' : 'literal-property';
      if (id.startsWith('local ')) d.sig = `{ ${beside.join(', ')} }`;
      this.free.set(n, d);
    }
    return id;
  }

  // counted records that an enum member with no value counts from the one before it.
  counted(n, id) {
    const all = n.parent.members;
    const before = all[all.indexOf(n) - 1];
    const s = before && this.checker.getSymbolAtLocation(before.name);
    for (const to of this.idsOf(s)) this.push({ to, rel: 'read', from: id, ctx: 'counted' }, n);
  }

  // push records a use that spells no name: its span has no width, where node starts.
  push(r, node) {
    const at = node.getStart(this.sf);
    const sp = this.at(at, at + 1); // a component's map has no empty range
    if (!sp) return;
    this.refs.push({ ...r, file: 0, span: sp.length === 3 ? [sp[0], sp[1], sp[1]] : [sp[0], sp[1], sp[0], sp[1]] });
  }

  // may records, once a file, that node may use the declaration to in a way no reference shows
  // (internal/graph, RelMayUse).
  may(to, how, node) {
    const k = how + '\0' + to;
    if (this.mays.has(k)) return;
    this.mays.add(k);
    this.push({ to, rel: 'may-use', ctx: how }, node);
  }

  // unseen records the ways n may use a type's members with no name of theirs: a name computed at
  // run time (o[k], for in, Object.keys, keyof), a copy of every member (a spread, a rest,
  // Object.assign), a value given where any is taken, and a type whose members another asks for
  // some of (Partial, Pick).
  unseen(n) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    switch (n.kind) {
      case SK.ElementAccessExpression: {
        const a = n.argumentExpression;
        if (a && !ts.isStringLiteral(a) && !ts.isNumericLiteral(a) && !ts.isNoSubstitutionTemplateLiteral(a)) this.mayAll(n.expression, 'key', n);
        return;
      }
      case SK.BinaryExpression:
        if (n.operatorToken.kind === SK.InKeyword && ts.isStringLiteral(n.left)) {
          // 'k' in o: it compiles whatever the name, so a lead.
          for (const id of this.idsOf(this.propertyOf(n.right, n.left.text))) this.ref(id, 'reference', n.left, 'inferred', n.left.getStart(this.sf) + 1, n.left.getEnd() - 1);
        }
        if (n.operatorToken.kind === SK.EqualsToken) this.assigned(n);
        return;
      case SK.ForInStatement:
        this.mayAll(n.expression, 'key', n);
        return;
      case SK.SpreadAssignment:
      case SK.JsxSpreadAttribute:
        this.mayAll(n.expression, 'copy', n);
        return;
      case SK.BindingElement:
        if (n.dotDotDotToken && n.parent.kind === SK.ObjectBindingPattern) this.mayAll(n.parent, 'copy', n);
        return;
      case SK.TypeOperator:
        if (n.operator === SK.KeyOfKeyword) {
          // The keys a mapped type goes over are its own type's, not a value's.
          const mapped = n.parent.kind === SK.TypeParameter && n.parent.parent.kind === SK.MappedType ? n.parent.parent : undefined;
          if (!mapped || mapped.questionToken) this.mayAll(n.type, mapped ? 'part' : 'key', n);
        }
        return;
      case SK.AsExpression:
        this.given(n.type, n.expression);
        return;
      case SK.VariableDeclaration:
      case SK.PropertyDeclaration:
        if (n.type && n.initializer) this.given(n.type, n.initializer);
        return;
      case SK.ReturnStatement:
        if (n.expression) {
          let f = n.parent;
          while (f && !ts.isFunctionLike(f)) f = f.parent;
          if (f && f.type) this.given(f.type, n.expression);
        }
        return;
      case SK.TypeReference:
      case SK.ExpressionWithTypeArguments:
      case SK.NewExpression:
        this.typeArguments(n);
        return;
      case SK.CallExpression:
        this.typeArguments(n);
        this.call(n);
        return;
      default:
    }
  }

  // given records x, given where type (a type's node) is asked for, when that takes any value.
  given(type, x, params) {
    const how = looseType(this.ts, type, params);
    if (how) this.mayAll(x, how, x);
  }

  // assigned records what n (x = v) gives to a variable or a member declared to take any value.
  assigned(n) {
    const ts = this.ts;
    const name = ts.isPropertyAccessExpression(n.left) ? n.left.name : ts.isIdentifier(n.left) ? n.left : undefined;
    if (!name || !canHoldMembers(ts, n.right)) return;
    let s;
    try {
      s = this.resolve(this.checker.getSymbolAtLocation(name));
    } catch {
      return;
    }
    const d = s && (s.declarations || [])[0];
    if (d && d.type && !ts.isFunctionLike(d)) this.given(d.type, n.right);
  }

  // call records what a call's arguments say of the members of what they give: by the parameters
  // as declared, which costs the checker nothing.
  call(n) {
    const ts = this.ts;
    const args = n.arguments;
    if (args.length === 0) return;
    const e = n.expression;
    const name = ts.isPropertyAccessExpression(e) ? e.name : ts.isIdentifier(e) ? e : undefined;
    if (!name) return;
    // The standard library's, by what they do.
    if (name !== e && ts.isIdentifier(e.expression)) {
      const how = REFLECTS.get(e.expression.text + '.' + name.text);
      if (how) {
        for (const a of args) this.mayAll(ts.isSpreadElement(a) ? a.expression : a, how, a);
        return;
      }
    }
    let s;
    try {
      s = this.resolve(this.checker.getSymbolAtLocation(name));
    } catch {
      return;
    }
    for (const f of this.signatures(s)) {
      const params = f.parameters.filter((p) => p.name && p.name.text !== 'this');
      if (params.length === 0) continue;
      const own = new Set((f.typeParameters || []).map((t) => t.name.text));
      for (let i = 0; i < args.length; i++) {
        const last = params[params.length - 1];
        const p = i < params.length ? params[i] : last.dotDotDotToken ? last : undefined;
        if (!p || !p.type) continue;
        let type = p.type;
        if (p.dotDotDotToken && type.kind === ts.SyntaxKind.ArrayType) type = type.elementType;
        const a = args[i];
        if (ts.isStringLiteral(a)) this.keyArgument(a, type, f, params, args);
        else if (canHoldMembers(ts, a)) this.given(type, a, own);
      }
    }
  }

  // signatures are the declarations of the function s, with their parameters.
  signatures(s) {
    if (!s) return [];
    let fs = this.sigs.get(s);
    if (!fs) {
      fs = [];
      for (const d of (s.declarations || []).slice(0, 8)) {
        const f = d.parameters ? d : d.initializer && d.initializer.parameters ? d.initializer : d.type && d.type.parameters ? d.type : undefined;
        if (f) fs.push(f);
      }
      this.sigs.set(s, fs);
    }
    return fs;
  }

  // keyArgument records a string given for a parameter that takes the keys of a type (k: keyof
  // Item; o: T, k: keyof T; K extends keyof T, k: K): the compiler checks it against them, so it is
  // an exact reference to the property it names.
  keyArgument(a, type, f, params, args) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    const generic = (t) => t && t.kind === SK.TypeReference && !t.typeArguments && ts.isIdentifier(t.typeName) &&
      (f.typeParameters || []).find((p) => p.name.text === t.typeName.text);
    const by = generic(type);
    const keys = by ? by.constraint : type;
    if (!keys || keys.kind !== SK.TypeOperator || keys.operator !== SK.KeyOfKeyword) return;
    const of = generic(keys.type);
    let object = keys.type;
    if (of) {
      const i = params.findIndex((p) => generic(p.type) === of);
      if (i < 0 || !args[i]) return;
      object = args[i];
    }
    for (const id of this.idsOf(this.propertyOf(object, a.text))) this.ref(id, 'reference', a, this.checked ? undefined : 'inferred', a.getStart(this.sf) + 1, a.getEnd() - 1);
  }

  // typeArguments records what a generic does with the keys of the types given for its parameters.
  typeArguments(n) {
    const ts = this.ts;
    const given = n.typeArguments;
    if (!given || given.length === 0) return;
    const e = n.typeName || n.expression;
    const name = ts.isIdentifier(e) ? e : e.name || e.right;
    if (!name) return;
    let s;
    try {
      s = this.resolve(this.checker.getSymbolAtLocation(name));
    } catch {
      return;
    }
    if (!s) return;
    let uses = this.generics.get(s);
    if (!uses) {
      uses = [];
      for (const d of (s.declarations || []).slice(0, 8)) {
        const params = d.typeParameters || (d.initializer && d.initializer.typeParameters);
        if (params) keysTaken(ts, d, params.map((p) => p.name.text), uses);
      }
      this.generics.set(s, uses);
    }
    given.forEach((t, i) => {
      if (uses[i]) this.mayAll(t, uses[i], n);
    });
  }

  // mayAll records that node may use every member of the type x (an expression or a type) has: told
  // of the class or interface whose they are, of each member for a type written in place.
  mayAll(x, how, node) {
    let t;
    try {
      t = this.checker.getTypeAtLocation(x);
    } catch {
      return;
    }
    this.mayType(t, how, node, 0);
  }

  mayType(t, how, node, depth) {
    const ts = this.ts;
    if (!t || depth > 4) return;
    // The native compiler's types tell their parts by a call.
    const parts = t.isUnionType ? (t.isUnionType() || t.isIntersectionType()) && t.getTypes() : t.types;
    if (parts) {
      for (const p of parts.slice(0, 20)) this.mayType(p, how, node, depth + 1);
      return;
    }
    const raw = t.getSymbol();
    if (!raw) return;
    const s = this.checker.symbolOf ? this.checker.symbolOf(raw) : raw;
    const decl = s.valueDeclaration || (s.declarations && s.declarations[0]);
    if (!decl) return;
    if (HOLDERS.has(s.name) && this.checker.getTypeArguments && how !== 'copy' && how !== 'key') {
      let of = [];
      try {
        of = this.checker.getTypeArguments(t);
      } catch {
        // no type reference
      }
      for (const p of of) this.mayType(p, how, node, depth + 1);
      return;
    }
    if (!this.ids.ours(decl.getSourceFile())) return;
    if (ts.isClassLike(decl) || ts.isInterfaceDeclaration(decl) || ts.isEnumDeclaration(decl)) {
      const id = this.idOf(s);
      if (id && !id.startsWith('local ')) this.may(id, how, node);
      return;
    }
    if (ts.isSourceFile(decl)) {
      const m = this.ids.moduleOf(decl);
      this.may(symbolText(m.pkg, m.module, []), how, node);
      return;
    }
    let members = decl.members || decl.properties;
    if (ts.isTypeLiteralNode(decl) || ts.isObjectLiteralExpression(decl)) {
      members = members.map((m) => m.name && this.checker.getSymbolAtLocation(m.name));
    } else if (decl.kind === ts.SyntaxKind.MappedType) {
      try {
        members = this.checker.getPropertiesOfType(t).slice(0, 200);
      } catch {
        return;
      }
    } else {
      return;
    }
    for (const m of members) for (const id of this.idsOf(m)) this.may(id, how, node);
  }

  // called records what the language itself calls on any value, whatever its type says: a class's
  // or an object's toString and valueOf (a template, an operator), its toJSON (JSON.stringify), its
  // then (await). No reference shows such a call.
  called(n, d, id) {
    const ts = this.ts;
    const by = CALLED.get(d.name);
    if (!by || !d.span || id.startsWith('local ') || !n.parent || !(ts.isClassLike(n.parent) || ts.isObjectLiteralExpression(n.parent)) ||
        hasModifier(ts, n, ts.SyntaxKind.StaticKeyword)) return;
    const pkg = { manager: 'npm', name: 'typescript', version: this.ids.version };
    this.refs.push({ to: symbolText(pkg, 'lib/lib.es5', by), rel: 'overrides', file: 0, span: d.span, from: id });
  }

  // extent is a declaration's extent: its node's, in a component the component's range its ends
  // map to (else the name's span, nameSpan; null when it has none).
  extent(n, nameSpan) {
    const start = n.getStart(this.sf);
    if (!this.vm) return span(this.sf, start, n.getEnd());
    const a = this.vm.at(start);
    const b = this.vm.at(n.getEnd());
    return a >= 0 && b > a ? this.vm.span(a, b) : nameSpan || null;
  }

  visibility(n, s) {
    const ts = this.ts;
    const p = n.parent;
    if (p && (ts.isClassLike(p) || isParameterProperty(ts, n))) {
      if (n.name && ts.isPrivateIdentifier(n.name)) return 'private';
      const f = ts.getCombinedModifierFlags(n);
      if (f & ts.ModifierFlags.Private) return 'private';
      if (f & ts.ModifierFlags.Protected) return 'protected';
      return 'public';
    }
    if (p && (ts.isInterfaceDeclaration(p) || ts.isTypeLiteralNode(p) || ts.isEnumDeclaration(p) || ts.isObjectLiteralExpression(p))) return 'public';
    return this.exported.has(s) || (s.exportSymbol && this.exported.has(s.exportSymbol)) ? 'public' : 'private';
  }

  // identifier records the reference an identifier that is not a declaration's name makes.
  identifier(n) {
    const ts = this.ts;
    const p = n.parent;
    if (!p) return;
    // In a component, a name its generated code adds is no use of anything (and asks the checker
    // nothing).
    const at = this.vm && this.vm.range(n.getStart(this.sf), n.getEnd());
    if (this.vm && !at) return;
    if (ts.isShorthandPropertyAssignment(p) && p.name === n) {
      // { x }: the property it names (declName: the contextual type's, which it sets) and the
      // value it reads, each exact: a rename of either writes the two apart (x: y), the grammar's
      // way, so the other keeps its name. Asked before isDeclName, which counts the name a
      // declaration's: the read would be lost.
      this.declName(n);
      let v;
      try {
        v = this.checker.getShorthandAssignmentValueSymbol(p);
      } catch {
        return;
      }
      const rel = this.contextual.isAssigned(p.parent) ? 'write' : 'read'; // ({ x } = o) sets x
      if (v) for (const id of this.idsOf(this.resolve(v))) this.ref(id, rel, n);
      return;
    }
    if (isDeclName(ts, n)) {
      this.declName(n);
      return;
    }
    if (ts.isJsxAttribute(p) && p.name === n) {
      // <Badge kind={…}>: the property of the component's props that it sets.
      for (const id of this.idsOfAll(this.contextual.properties(p.parent, n.text))) this.ref(id, 'write', n);
      return;
    }
    if (ts.isBindingElement(p) && p.propertyName === n) {
      this.patternKey(p.parent, n);
      return;
    }
    let s;
    try {
      s = this.checker.getSymbolAtLocation(n);
    } catch {
      return;
    }
    if (this.stand && this.stand.names.has(n)) { // m.x = …, m what a mock's factory gives
      const has = s ? this.idsOf(this.resolve(s)) : [];
      for (const e of this.stand.named(n)) for (const id of this.idsOf(this.resolve(e))) if (!has.includes(id)) this.ref(id, 'write', n);
    }
    if (at) this.component.saw(at[0], n, s);
    if (!s) return;
    let grade;
    const property = (ts.isPropertyAccessExpression(p) && p.name === n) || (ts.isQualifiedName(p) && p.right === n);
    if (property && !this.checked) grade = 'inferred';
    const rel = this.relOf(n, s);
    for (const id of this.idsOf(this.resolve(s))) this.ref(id, rel, n, grade);
  }

  // declName records the references a declaration's name makes besides declaring it: an import
  // or export name (it names what it imports or exports), a binding element that names a property
  // of a type (that property, read), and a property an object literal sets on a contextual type (it
  // is that property: a rename of it edits the literal).
  declName(n) {
    const ts = this.ts;
    const p = n.parent;
    const checker = this.checker;
    if (ts.isImportSpecifier(p) || ts.isImportClause(p) || ts.isNamespaceImport(p) || ts.isImportEqualsDeclaration(p)) {
      const s = checker.getSymbolAtLocation(n);
      if (ts.isImportSpecifier(p) && p.propertyName && p.propertyName !== n) {
        for (const id of this.idsOf(this.resolve(s))) this.ref(id, 'import', n, 'inferred');
        return; // the local name of a renamed import: not the name it imports
      }
      for (const id of this.idsOf(this.resolve(s))) this.ref(id, 'import', n);
      return;
    }
    if (ts.isExportSpecifier(p)) {
      const s = p.propertyName === n || !p.propertyName ? checker.getExportSpecifierLocalTargetSymbol(p) : checker.getSymbolAtLocation(n);
      const grade = p.propertyName && p.propertyName !== n ? 'inferred' : undefined;
      for (const id of this.idsOf(this.resolve(s))) this.ref(id, 'exports', n, grade);
      return;
    }
    if (ts.isBindingElement(p) && !p.propertyName && p.parent && ts.isObjectBindingPattern(p.parent)) {
      // const { x } = o: the local it declares and the property of o's type it reads, exact where
      // the file is checked (a rename of the property writes the two apart, x: y).
      this.patternKey(p.parent, n);
      return;
    }
    this.literalKey(n, p);
  }

  // patternKey records the property a pattern's name n reads (a binding pattern, or an object literal
  // assigned to): exact where the file is checked.
  patternKey(pattern, n) {
    for (const id of this.idsOfAll(this.contextual.read(pattern, n.text))) this.key(id, 'read', n, this.checked ? undefined : 'inferred');
  }

  // literalKey records the property that p, one of an object literal's, names by n: the one of each
  // type the literal is written for (contextual.cjs), or that it reads when it is assigned to.
  literalKey(n, p) {
    const ts = this.ts;
    if (!(ts.isPropertyAssignment(p) || ts.isMethodDeclaration(p) || ts.isShorthandPropertyAssignment(p) || ts.isGetAccessorDeclaration(p) || ts.isSetAccessorDeclaration(p)) ||
        !p.parent || !ts.isObjectLiteralExpression(p.parent)) return;
    if (this.contextual.isAssigned(p.parent)) {
      this.patternKey(p.parent, n);
      return;
    }
    const mocked = this.stand ? this.stand.of(p.parent, n.text).map((e) => this.resolve(e)) : [];
    const ids = this.idsOfAll(this.contextual.properties(p.parent, n.text).concat(mocked));
    for (const id of ids) this.key(id, 'write', n);
    const d = this.free.get(p);
    if (d && ids.length > 0) { // the type it is written for names it: a use of that one's
      delete d.sub;
      if (d.sym.startsWith('local ')) delete d.sig;
    }
  }

  // mockedModule is the module a mock names: a path, or import(path). The compiler looks up only what
  // an import names, so a path the file does not import is resolved here.
  mockedModule(named) {
    const ts = this.ts;
    const a = ts.isCallExpression(named) && named.expression.kind === ts.SyntaxKind.ImportKeyword ? named.arguments[0] : named;
    if (!a || !ts.isStringLiteral(a)) return undefined;
    const same = a !== named ? a : (this.sf.imports || []).find((l) => l.text === a.text);
    let s;
    try {
      s = same && this.checker.getSymbolAtLocation(same);
      if (!s) {
        const sf = this.ids.moduleFile(a.text, this.sf);
        s = sf && this.checker.getSymbolAtLocation(sf);
      }
    } catch {
      s = undefined;
    }
    return s;
  }

  // key is ref of a property's name, which may be written between quotes.
  key(to, rel, n, grade) {
    const q = this.ts.isIdentifier(n) ? 0 : 1;
    this.ref(to, rel, n, grade, n.getStart(this.sf) + q, n.getEnd() - q);
  }

  // quotedKey records a string that names a property: { "k": v }, { ["k"]: v }, { "k": x } = o.
  quotedKey(n) {
    const ts = this.ts;
    const p = ts.isComputedPropertyName(n.parent) ? n.parent.parent : n.parent;
    if (ts.isBindingElement(p) && p.propertyName && propertyName(ts, p.propertyName) === n) this.patternKey(p.parent, n);
    else if (p.name && propertyName(ts, p.name) === n) this.literalKey(n, p);
  }

  // stringKey records o['k'] where k names a property of o's type: the property the checker itself
  // finds there, as for o.k, so an exact use.
  stringKey(n) {
    let s;
    try {
      s = this.checker.getSymbolAtLocation(n);
    } catch {
      return;
    }
    // Before TypeScript 7 the checker finds none through ?. on a value that may be undefined.
    const all = s ? [this.resolve(s)] : this.partsOf(n.parent.expression, n.text);
    for (const p of all) for (const id of this.idsOf(p)) this.key(id, this.relOf(n, p), n, this.checked ? undefined : 'inferred');
  }

  // typeKey records a string literal type that names a property of a type: the key of an indexed
  // access (C["k"]), or a type argument whose type parameter is constrained to the keys of another
  // argument (Pick<C, "k">, any generic of the project's own declared so), alone or in a union. The
  // compiler checks each against the type's keys (the old name is an error after a rename), so it
  // is an exact reference: the checker names the property of an indexed access itself; for a type
  // argument, the checker resolves the generic and the type its keys are of, and the property is
  // that type's. A key of a parameter constrained to any key (Omit's) names nothing.
  typeKey(n) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    const checker = this.checker;
    let t = n.parent;
    let up = t.parent;
    while (up && (up.kind === SK.UnionType || up.kind === SK.ParenthesizedType)) {
      t = up;
      up = up.parent;
    }
    if (!up) return;
    let prop;
    if (up.kind === SK.IndexedAccessType && up.indexType === t) {
      try {
        prop = t === n.parent ? checker.getSymbolAtLocation(n) : undefined;
      } catch {
        prop = undefined;
      }
      if (!prop) prop = this.propertyOf(up.objectType, n.text);
    } else if (up.kind === SK.TypeReference && up.typeArguments) {
      const object = this.keysOf(up, up.typeArguments.indexOf(t));
      if (object) prop = this.propertyOf(object, n.text);
    }
    for (const id of this.idsOf(prop)) this.ref(id, 'reference', n, undefined, n.getStart(this.sf) + 1, n.getEnd() - 1);
  }

  // keysOf is the type whose keys constrain reference up's i-th argument: the argument given for T
  // where the parameter is K extends keyof T, or the type the constraint names itself (K extends
  // keyof Col), in the generic the checker resolves up's name to; undefined when that argument's
  // parameter is not so constrained.
  keysOf(up, i) {
    const SK = this.ts.SyntaxKind;
    if (i < 0) return undefined;
    let target;
    try {
      target = this.resolve(this.checker.getSymbolAtLocation(up.typeName));
    } catch {
      return undefined;
    }
    const decl = target && target.declarations && target.declarations.find((d) => d.typeParameters && d.typeParameters.length > i);
    const c = decl && decl.typeParameters[i].constraint;
    if (!c || c.kind !== SK.TypeOperator || c.operator !== SK.KeyOfKeyword || !c.type || c.type.kind !== SK.TypeReference || c.type.typeArguments) return undefined;
    const name = c.type.typeName;
    if (!name || name.kind !== SK.Identifier) return undefined;
    const j = decl.typeParameters.findIndex((p) => p.name && p.name.text === name.text);
    if (j < 0) return c.type; // keyof a type the generic names itself (K extends keyof Col)
    return j !== i ? up.typeArguments[j] : undefined;
  }

  // propertyOf is the property named name of the type node object denotes, as the checker has it.
  propertyOf(object, name) {
    if (!object) return undefined;
    try {
      const ty = this.checker.getTypeAtLocation(object);
      return ty ? this.checker.getPropertyOfType(ty, name) : undefined;
    } catch {
      return undefined;
    }
  }

  // partsOf are the properties called name of each type object may have.
  partsOf(object, name) {
    try {
      return this.contextual.parts(this.checker.getTypeAtLocation(object)).map((t) => this.checker.getPropertyOfType(t, name)).filter(Boolean);
    } catch {
      return [];
    }
  }

  // moduleRef records an import's or a re-export's module: the module's id.
  moduleRef(n, rel) {
    const s = this.checker.getSymbolAtLocation(n);
    const decl = s && s.declarations && s.declarations.find((d) => this.ts.isSourceFile(d));
    if (!decl) return;
    const m = this.ids.moduleOf(decl);
    this.ref(symbolText(m.pkg, m.module, []), rel, n, undefined, n.getStart(this.sf) + 1, n.getEnd() - 1);
  }

  relOf(n, s) {
    const ts = this.ts;
    let p = n.parent;
    let e = n;
    if ((ts.isPropertyAccessExpression(p) && p.name === n) || (ts.isQualifiedName(p) && p.right === n) ||
        (ts.isElementAccessExpression(p) && p.argumentExpression === n)) {
      e = p;
      p = p.parent;
    }
    // A heritage clause's entry: 7.1's native compiler gives a type reference where earlier ones
    // give an expression with type arguments.
    if ((ts.isExpressionWithTypeArguments(p) || ts.isTypeReferenceNode(p)) && p.parent && ts.isHeritageClause(p.parent)) {
      return p.parent.token === ts.SyntaxKind.ImplementsKeyword ? 'implements' : 'inherits';
    }
    if (ts.isTypeReferenceNode(p) || ts.isTypeQueryNode(p) || ts.isExpressionWithTypeArguments(p) || ts.isImportTypeNode(p)) return 'type';
    if ((ts.isCallExpression(p) || ts.isNewExpression(p)) && p.expression === e) return 'call';
    if (ts.isDecorator(p)) return 'call';
    if (ts.isTaggedTemplateExpression(p) && p.tag === e) return 'call';
    if (ts.isJsxOpeningElement(p) || ts.isJsxSelfClosingElement(p) || ts.isJsxClosingElement(p)) return 'reference';
    if (ts.isBinaryExpression(p) && p.left === e && isAssignment(ts, p.operatorToken.kind)) return 'write';
    if ((ts.isPrefixUnaryExpression(p) || ts.isPostfixUnaryExpression(p)) &&
        (p.operator === ts.SyntaxKind.PlusPlusToken || p.operator === ts.SyntaxKind.MinusMinusToken)) return 'write';
    const f = s.flags;
    if (f & (ts.SymbolFlags.Variable | ts.SymbolFlags.Property | ts.SymbolFlags.EnumMember | ts.SymbolFlags.Accessor)) return 'read';
    if (f & ts.SymbolFlags.Type && !(f & ts.SymbolFlags.Value)) return 'type';
    return 'reference';
  }

  // overrides records, for a class or an interface, each member's override of the member of the
  // same name in a type it extends or implements: a class with no name, or one written in a body,
  // implements one as any other does.
  overrides(n) {
    const ts = this.ts;
    const checker = this.checker;
    if (!n.heritageClauses) return;
    const bases = [];
    for (const h of n.heritageClauses) {
      for (const t of h.types) {
        try {
          const ty = checker.getTypeAtLocation(t);
          if (ty) bases.push(ty);
        } catch {
          // an unresolved base: no edges
        }
      }
    }
    // A parameter property is a member the constructor declares.
    const ctors = n.members.filter((m) => ts.isConstructorDeclaration(m));
    const params = ctors.flatMap((c) => c.parameters.filter((p) => isParameterProperty(ts, p)));
    for (const m of [...n.members, ...params]) {
      const name = m.name && nameText(ts, m.name);
      // A static member is no member of the values its bases' types describe.
      if (!name || ts.isConstructorDeclaration(m) || hasModifier(ts, m, ts.SyntaxKind.StaticKeyword)) continue;
      const own = checker.getSymbolAtLocation(m.name);
      const from = this.idOf(own);
      if (!from) continue;
      for (const b of bases) {
        const prop = checker.getPropertyOfType(b, name);
        if (!prop || prop === own) continue;
        for (const id of this.idsOf(prop)) {
          if (id === from) continue;
          const sp = this.at(m.name.getStart(this.sf), m.name.getEnd());
          if (sp) this.refs.push({ to: id, rel: 'overrides', file: 0, span: sp, from });
        }
      }
    }
  }

  // fragment is the file's facts in one canonical order, whatever order the walk met them in (a
  // union property's declarations come in the order the checker met them, which another file's
  // edit can change): declarations and references sorted as internal/graph's Canonicalize sorts
  // them, exact duplicates dropped, and the symbol table in first use over that order. An
  // unchanged file's fragment so has the same bytes, and digest, after any pass.
  fragment(dg, version) {
    const frag = {
      unit: this.rel, tier: 'exact', extractor: EXTRACTOR, version: `typescript ${version}`,
      files: [{ path: this.rel, digest: dg, kind: 'code' }],
    };
    const symbols = [];
    const index = new Map();
    const of = (s) => {
      let i = index.get(s);
      if (i === undefined) {
        i = symbols.length;
        symbols.push(s);
        index.set(s, i);
      }
      return i;
    };
    // A component's generated code may hold a declaration of its own twice; one is kept.
    const decls = this.decls.slice().sort(cmpDecl).filter((d, i, all) => i === 0 || cmpDecl(all[i - 1], d) !== 0).map((d) => {
      const o = { sym: of(d.sym), kind: d.kind, name: d.name, file: 0 };
      if (d.sub) o.sub = d.sub;
      if (d.span) o.span = d.span;
      o.extent = d.extent;
      if (d.parent) o.parent = of(d.parent);
      if (d.vis) o.vis = d.vis;
      if (d.sig) o.sig = d.sig;
      if (d.doc) o.doc = d.doc;
      if (d.tags) o.tags = d.tags;
      return o;
    });
    const refs = [];
    for (const r of this.refs.slice().sort(cmpRef)) {
      const last = refs.length > 0 ? refs[refs.length - 1].r : undefined;
      if (last && cmpRef(last, r) === 0) continue;
      const o = { to: of(r.to), rel: r.rel, file: 0, span: r.span };
      if (r.from) o.from = of(r.from);
      if (r.grade) o.grade = r.grade;
      if (r.ctx) o.ctx = r.ctx;
      refs.push({ r, o });
    }
    if (symbols.length) frag.symbols = symbols;
    if (decls.length) frag.decls = decls;
    if (refs.length) frag.refs = refs.map((x) => x.o);
    return frag;
  }
}

// cmpSpan orders spans as internal/graph does: start line and column, then end line and column.
function cmpSpan(a, b) {
  if (!a || !b) return a ? 1 : b ? -1 : 0;
  const x = a.length === 3 ? [a[0], a[1], a[0], a[2]] : a;
  const y = b.length === 3 ? [b[0], b[1], b[0], b[2]] : b;
  for (let i = 0; i < 4; i++) if (x[i] !== y[i]) return x[i] < y[i] ? -1 : 1;
  return 0;
}

function cmpStr(a, b) {
  a = a || '';
  b = b || '';
  return a === b ? 0 : a < b ? -1 : 1;
}

// cmpDecl and cmpRef are internal/graph's cmpDecl and cmpRef on the host's records (one file).
function cmpDecl(a, b) {
  return cmpSpan(a.span, b.span) || cmpStr(a.sym, b.sym) || cmpStr(a.kind, b.kind) || cmpStr(a.sub, b.sub) ||
    cmpStr(a.name, b.name) || cmpStr(a.vis, b.vis) || cmpSpan(a.extent, b.extent) || cmpStr(a.parent, b.parent) ||
    cmpStr(a.sig, b.sig) || cmpStr(a.doc, b.doc) || cmpStr((a.tags || []).join('\0'), (b.tags || []).join('\0'));
}

function cmpRef(a, b) {
  return cmpSpan(a.span, b.span) || cmpStr(a.from, b.from) || cmpStr(a.to, b.to) || cmpStr(a.rel, b.rel) || cmpStr(a.grade, b.grade) ||
    cmpStr(a.ctx, b.ctx);
}

// constructorKeyword is where a constructor's keyword starts: after its modifiers (the native
// compiler's nodes have no token children to find it among).
function constructorKeyword(ts, n, sf) {
  if (n.getChildren) {
    for (const c of n.getChildren(sf)) if (c.kind === ts.SyntaxKind.ConstructorKeyword) return c.getStart(sf);
    return n.getStart(sf);
  }
  const from = n.modifiers && n.modifiers.length ? n.modifiers.end : n.getStart(sf);
  const at = sf.text.indexOf('constructor', from);
  return at < 0 || at > n.getEnd() ? n.getStart(sf) : at;
}

function isAssignment(ts, k) {
  return k >= ts.SyntaxKind.FirstAssignment && k <= ts.SyntaxKind.LastAssignment;
}

// isDeclarationNode is a node that declares a named symbol this extractor records. It is asked of
// every node a pass walks: one switch on the node's kind, not a predicate per kind.
function isDeclarationNode(ts, n) {
  const k = declKinds(ts);
  switch (k.get(n.kind)) {
    case DECL:
      return true;
    case NAMED: // a parameter, a variable, a binding element, a namespace: by an identifier
      // (the native compiler's hole in an array pattern, [, b], is a binding element with no name)
      return !!n.name && ts.isIdentifier(n.name);
    case IN_LITERAL: // a property assignment, a shorthand one included: in an object literal
      return !!n.parent && ts.isObjectLiteralExpression(n.parent);
    case IF_NAMED: // a function expression: with a name
      return !!n.name;
    default:
      return false;
  }
}

// REFLECTS are the standard library's functions that read an object's members by names no source
// writes, by how.
const REFLECTS = new Map([
  ['JSON.stringify', 'reflect'], ['structuredClone', 'reflect'],
  ['Object.keys', 'key'], ['Object.values', 'key'], ['Object.entries', 'key'], ['Object.getOwnPropertyNames', 'key'],
  ['Object.getOwnPropertyDescriptors', 'key'], ['Reflect.ownKeys', 'key'], ['Reflect.get', 'key'],
  ['Object.assign', 'copy'],
]);

// HOLDERS are the standard library's types whose values hold others.
const HOLDERS = new Set(['Array', 'ReadonlyArray', 'Promise', 'Set', 'ReadonlySet', 'Map', 'ReadonlyMap', 'Iterable']);

// canHoldMembers is whether expression a may be a value with members, by its syntax.
function canHoldMembers(ts, a) {
  const SK = ts.SyntaxKind;
  switch (a.kind) {
    case SK.StringLiteral: case SK.NumericLiteral: case SK.NoSubstitutionTemplateLiteral: case SK.TemplateExpression:
    case SK.TrueKeyword: case SK.FalseKeyword: case SK.NullKeyword: case SK.ArrowFunction: case SK.FunctionExpression:
    case SK.RegularExpressionLiteral: case SK.BinaryExpression: case SK.PrefixUnaryExpression: case SK.TypeOfExpression:
      return false;
    default:
      return true;
  }
}

// looseType is how a type (its node) takes a value whose members it does not name: 'reflect' for any
// value (any, unknown, object, {}, a type parameter of params with no constraint), 'key' for one
// read by any key (Record<string, …>, an index signature), undefined for any other.
function looseType(ts, type, params) {
  const SK = ts.SyntaxKind;
  switch (type.kind) {
    case SK.AnyKeyword: case SK.UnknownKeyword: case SK.ObjectKeyword:
      return 'reflect';
    case SK.ArrayType:
      return looseType(ts, type.elementType, params);
    case SK.TypeLiteral:
      if (type.members.length === 0) return 'reflect';
      return type.members.some((m) => m.kind === SK.IndexSignature) ? 'key' : undefined;
    case SK.TypeReference: {
      if (!ts.isIdentifier(type.typeName)) return undefined;
      const name = type.typeName.text;
      if (name === 'Record' && type.typeArguments && type.typeArguments[0].kind !== SK.LiteralType) return 'key';
      return params && params.has(name) && !type.typeArguments ? 'reflect' : undefined;
    }
    default:
      return undefined;
  }
}

// keysTaken adds to uses, by the place of each of names (d's type parameters), how d takes the
// members of the type given for it: 'part' when a value need not have all of them (a mapped type
// with ? or over some of the keys), 'key' when a value names one (keyof T outside such a type).
function keysTaken(ts, d, names, uses) {
  const SK = ts.SyntaxKind;
  const visit = (n) => {
    if (n.kind === SK.TypeOperator && n.operator === SK.KeyOfKeyword && n.type.kind === SK.TypeReference && ts.isIdentifier(n.type.typeName)) {
      const i = names.indexOf(n.type.typeName.text);
      if (i >= 0) {
        const p = n.parent;
        const mapped = p.kind === SK.TypeParameter && p.parent.kind === SK.MappedType ? p.parent : undefined;
        if (mapped ? mapped.questionToken : p.kind === SK.TypeParameter || p.kind === SK.TypeReference) uses[i] = uses[i] || 'part';
        else if (!mapped) uses[i] = 'key';
      }
    }
    if (n.kind === SK.Block) return; // a body's own
    ts.forEachChild(n, visit);
  };
  visit(d);
}

// CALLED are the member names the language calls, by the standard library's declaration it calls
// them through ([Ids] names it so).
const CALLED = new Map([
  ['toString', [['Object', TYPE], ['toString', METHOD]]],
  ['toLocaleString', [['Object', TYPE], ['toLocaleString', METHOD]]],
  ['valueOf', [['Object', TYPE], ['valueOf', METHOD]]],
  ['toJSON', [['JSON', TYPE], ['stringify', METHOD]]],
  ['then', [['PromiseLike', TYPE], ['then', METHOD]]],
]);

const DECL = 1;
const NAMED = 2;
const IN_LITERAL = 3;
const IF_NAMED = 4;

// declKinds is, for the compiler ts, isDeclarationNode's rule by syntax kind (the kinds' numbers
// differ between versions). It is kept by the compiler's SyntaxKind, which the native compiler's
// view (a new ts each pass) shares with every pass.
const declKindsOf = new WeakMap();
function declKinds(ts) {
  const K = ts.SyntaxKind;
  let m = declKindsOf.get(K);
  if (m) return m;
  m = new Map();
  for (const k of [K.ClassDeclaration, K.ClassExpression, K.InterfaceDeclaration, K.TypeAliasDeclaration, K.EnumDeclaration, K.EnumMember,
    K.FunctionDeclaration, K.MethodDeclaration, K.MethodSignature, K.PropertyDeclaration, K.PropertySignature, K.GetAccessor,
    K.SetAccessor, K.Constructor, K.TypeParameter]) m.set(k, DECL);
  for (const k of [K.Parameter, K.VariableDeclaration, K.BindingElement, K.ModuleDeclaration]) m.set(k, NAMED);
  m.set(K.PropertyAssignment, IN_LITERAL);
  m.set(K.ShorthandPropertyAssignment, IN_LITERAL); // { origin }: the literal's own property, as { origin: origin } declares it
  m.set(K.FunctionExpression, IF_NAMED);
  declKindsOf.set(K, m);
  return m;
}

// isDeclName reports whether an identifier is the name of the declaration it is in.
function isDeclName(ts, n) {
  const p = n.parent;
  return !!p && p.name === n && (isDeclarationNode(ts, p) || ts.isImportSpecifier(p) || ts.isImportClause(p) || ts.isNamespaceImport(p) ||
    ts.isImportEqualsDeclaration(p) || ts.isExportSpecifier(p) || ts.isShorthandPropertyAssignment(p) || ts.isNamespaceExport(p)) ||
    !!p && ts.isExportSpecifier(p) && p.propertyName === n || !!p && ts.isImportSpecifier(p) && p.propertyName === n;
}

// kindOf is a declaration's shared kind and the finer word (internal/graph DeclKind).
function kindOf(ts, n) {
  if (ts.isClassLike(n)) return ['type', hasAbstract(ts, n) ? 'abstract-class' : 'class'];
  if (ts.isInterfaceDeclaration(n)) return ['interface', ''];
  if (ts.isTypeAliasDeclaration(n)) return ['type', 'alias'];
  if (ts.isEnumDeclaration(n)) return ['enum', ''];
  if (ts.isEnumMember(n)) return ['constant', 'enum-member'];
  if (ts.isFunctionDeclaration(n) || ts.isFunctionExpression(n)) return ['function', n.asteriskToken ? 'generator' : ''];
  if (ts.isMethodSignature(n) && (n.questionToken || n.postfixToken)) return ['method', 'optional-method'];
  // An interface's or a type literal's: any value with the members it asks for is one.
  if (ts.isMethodSignature(n)) return ['method', 'type-member'];
  if (ts.isMethodDeclaration(n)) return ['method', ''];
  if (ts.isConstructorDeclaration(n)) return ['constructor', ''];
  if (ts.isGetAccessorDeclaration(n)) return ['property', 'getter'];
  if (ts.isSetAccessorDeclaration(n)) return ['property', 'setter'];
  // { origin }: the literal's own property, though one name with the value it reads.
  // A property a value may lack: a type of only such ones takes any object, checked or not.
  const lacks = n.questionToken || n.postfixToken; // the native compiler's name for it
  if (lacks && ts.isPropertySignature(n)) return ['property', 'optional-property'];
  if (ts.isPropertySignature(n)) return ['property', 'type-member'];
  if (ts.isPropertyDeclaration(n) || ts.isPropertyAssignment(n) || ts.isShorthandPropertyAssignment(n)) return ['property', ''];
  if (ts.isParameter(n)) return isParameterProperty(ts, n) ? ['property', 'parameter-property'] : ['parameter', ''];
  if (ts.isTypeParameterDeclaration(n)) return ['parameter', 'type-parameter'];
  if (ts.isModuleDeclaration(n)) return ['module', 'namespace'];
  if (ts.isVariableDeclaration(n) || ts.isBindingElement(n)) {
    const list = ts.isVariableDeclaration(n) ? n.parent : undefined;
    const isConst = list && ts.isVariableDeclarationList(list) && list.flags & ts.NodeFlags.Const;
    const init = ts.isVariableDeclaration(n) ? n.initializer : undefined;
    if (init && (ts.isArrowFunction(init) || ts.isFunctionExpression(init))) return ['function', ts.isArrowFunction(init) ? 'arrow' : 'function'];
    return [isConst ? 'constant' : 'variable', ''];
  }
  return ['variable', ''];
}

function hasAbstract(ts, n) {
  return hasModifier(ts, n, ts.SyntaxKind.AbstractKeyword);
}

function hasModifier(ts, n, kind) {
  const mods = modifiersOf(ts, n);
  return !!(mods && mods.some((m) => m.kind === kind));
}

function isParameterProperty(ts, n) {
  return ts.isParameter(n) && ts.isConstructorDeclaration(n.parent) && !!(ts.getCombinedModifierFlags(n) & ts.ModifierFlags.ParameterPropertyModifier);
}

// tagsOf are a declaration's modifier keywords and its decorators' names ("@Injectable"), sorted.
function tagsOf(ts, n) {
  const out = new Set();
  const mods = modifiersOf(ts, n);
  for (const m of mods || []) {
    const t = ts.tokenToString(m.kind);
    if (t) out.add(t);
  }
  const decs = decoratorsOf(ts, n);
  for (const d of decs || []) {
    let e = d.expression;
    if (ts.isCallExpression(e)) e = e.expression;
    out.add('@' + e.getText());
  }
  return [...out].sort();
}

// signature is the declaration's header on one line: its text up to its body, at most 160
// characters.
function signature(ts, n, sf) {
  if (ts.isParameter(n) || ts.isEnumMember(n) || ts.isTypeParameterDeclaration(n)) return '';
  let end = n.getEnd();
  const body = n.body || n.members && n.members.pos !== undefined && (ts.isClassLike(n) || ts.isInterfaceDeclaration(n) || ts.isEnumDeclaration(n)) && { getStart: () => n.members.pos - 1 };
  if (body) end = body.getStart(sf);
  if (ts.isVariableDeclaration(n) && n.initializer && (ts.isArrowFunction(n.initializer) || ts.isFunctionExpression(n.initializer))) {
    const b = n.initializer.body;
    if (b) end = b.getStart(sf);
  } else if (ts.isVariableDeclaration(n) || ts.isPropertyDeclaration(n) || ts.isPropertyAssignment(n)) {
    if (n.initializer) end = n.initializer.getStart(sf) - 1;
  }
  let s = sf.text.slice(n.getStart(sf), end).replace(/\s+/g, ' ').trim().replace(/[{=]\s*$/, '').trim();
  if (s.length > 160) s = s.slice(0, 157) + '...';
  return s;
}

// docOf is the first sentence of a symbol's documentation comment.
function docOf(ts, checker, s) {
  let text;
  try {
    forgetInheritedDocs(ts, checker, s);
    text = ts.displayPartsToString(s.getDocumentationComment(checker)).trim();
  } catch {
    return '';
  }
  if (!text) return '';
  const m = /^(.*?[.!?])(\s|$)/s.exec(text);
  const first = (m ? m[1] : text).replace(/\s+/g, ' ');
  return first.length > 200 ? first.slice(0, 197) + '...' : first;
}

// forgetInheritedDocs drops the documentation a member without its own took from the same member
// of its heritage, as the language service keeps it on the symbol: a file the builder program kept
// keeps its symbols from the program before, and with them the text a base member had then.
function forgetInheritedDocs(ts, checker, s) {
  const seen = new Set();
  const walk = (sym, depth) => {
    if (!sym || seen.has(sym) || depth > 16 || !sym.declarations) return;
    seen.add(sym);
    if (sym.declarations.some((d) => ts.getJSDocCommentsAndTags(d).length > 0 && !hasInheritDoc(ts, d))) return;
    sym.documentationComment = undefined;
    for (const d of sym.declarations) {
      const owner = d.parent;
      if (!owner || !(ts.isClassLike(owner) || ts.isInterfaceDeclaration(owner)) || !owner.heritageClauses) continue;
      for (const h of owner.heritageClauses) {
        for (const e of h.types) {
          let base;
          try {
            base = checker.getPropertyOfType(checker.getTypeAtLocation(e), sym.name);
          } catch {
            base = undefined;
          }
          walk(base, depth + 1);
        }
      }
    }
  };
  // Through the native compiler a symbol's documentation is the compiler process's answer of the
  // moment (native.cjs), and its view has no JSDoc helpers.
  if (typeof ts.getJSDocCommentsAndTags !== 'function' || typeof ts.getJSDocTags !== 'function') return;
  if (s.flags & (ts.SymbolFlags.Method | ts.SymbolFlags.Property | ts.SymbolFlags.Accessor)) {
    try {
      walk(s, 0);
    } catch {
      // a heritage the checker cannot type: the documentation as the symbol keeps it
    }
  }
}

function hasInheritDoc(ts, d) {
  return ts.getJSDocTags(d).some((t) => t.tagName.text === 'inheritDoc' || t.tagName.text === 'inheritdoc');
}

// exportedSymbols are the symbols the file's module exports (resolved through its export aliases).
function exportedSymbols(ts, checker, sf) {
  const out = new Set();
  const m = checker.getSymbolAtLocation(sf);
  if (!m) return out;
  let exports;
  try {
    exports = checker.getExportsOfModule(m);
  } catch {
    return out;
  }
  for (const e of exports) {
    out.add(e);
    if (e.flags & ts.SymbolFlags.Alias) {
      try {
        out.add(checker.getAliasedSymbol(e));
      } catch {
        // unresolved
      }
    }
  }
  return out;
}

// throwSite reads a thrown error's stack: whether it was thrown inside the TypeScript package at
// tsRoot (the compiler's failure on the project) rather than in the host's own files under hostDir,
// and the function it was in. The first frame whose file is in either decides; frames in neither
// (a native function, `<anonymous>`, Node's own `node:` modules) are passed over, since where a
// stack overflow surfaces differs by platform (String.replace under TypeScript's path functions on
// Windows, TypeScript's parser on Linux). Paths compare with separators as "/" and case folded,
// so a Windows path matches however it was spelled; a frame in some node_modules/typescript/ also
// counts as the compiler's. fn is the deciding frame's function, else the first frame's.
function throwSite(stack, tsRoot, hostDir) {
  const norm = (p) => String(p || '').replace(/\\/g, '/').replace(/\/+$/, '').toLowerCase();
  const under = (file, dir) => dir !== '' && (file === dir || file.startsWith(dir + '/'));
  const ts = norm(tsRoot);
  const host = norm(hostDir);
  let first = '';
  for (const line of String(stack || '').split('\n')) {
    const m = /^\s+at (?:async )?(?:(.+?) \((.*)\)|(.*))$/.exec(line);
    if (!m) continue;
    const fn = (m[1] || '').replace(/ \[as [^\]]*\]$/, ''); // V8's "Object.f [as g]"
    const loc = m[2] !== undefined ? m[2] : m[3];
    first = first || fn;
    const file = norm(loc.replace(/:\d+:\d+$/, '').replace(/^file:\/\/\/?/, ''));
    if (under(file, ts) || file.includes('/node_modules/typescript/')) return { compiler: true, fn: fn || first };
    if (under(file, host)) return { compiler: false, fn: fn || first };
  }
  return { compiler: false, fn: first };
}

module.exports = { facts, moduleName, symbolText, fileKey, throwSite, resolvedOf, resolvedAll, unresolved, optionsKey, CODE_FILE };
