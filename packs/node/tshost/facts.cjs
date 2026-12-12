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
// itself complete. A file outside the tsconfig project (jsconfig.json for JavaScript), or of a
// member with neither, keeps the syntactic tier's facts.

const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');

const EXTRACTOR = 'ts-exact';
const CODE_FILE = /\.(d\.)?[cm]?[jt]sx?$/;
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
// cache (the project's, kept by the host between passes) holds each file's fragment and errors
// with the source files it names; a file's are reused while it and every file whose declarations
// it names are the same source files the last pass read (the builder program makes a new one for
// each file it reads again), so a body edit reads the edited file and those that name it again,
// not the project. A changed file that is not a module or declares globals, or other options,
// empties it. Only the program's source files count: the native compiler's view lists its own
// files, not those of node_modules or the default library (a change there is a new epoch).
function facts(ts, version, builder, options, epoch, req, cancelled, cache) {
  const program = builder.getProgram();
  const root = path.resolve(req.root);
  const checker = program.getTypeChecker();
  const byPath = new Map();
  const now = new Set(program.getSourceFiles());
  for (const sf of now) byPath.set(key(path.resolve(sf.fileName)), sf);
  const out = { fragments: [], same: [], diagnostics: [], reused: 0 };
  // held: the fragments jkd holds (sha256 of their bytes, hex), answered by digest when ours is
  // the same text.
  const held = new Set(req.held || []);
  const answer = (e) => {
    if (held.has(e.sum)) out.same.push(e.sum);
    else out.fragments.push(e.text);
  };
  const entries = cacheFor(ts, cache, version + '\0' + root + '\0' + epoch + '\0' + JSON.stringify(options), now);
  const ids = new Ids(ts, checker, root, version, program);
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
    if (stripBom(bytes.toString('utf8')) !== sf.text) continue; // changed since the program read it
    const kept = entries.get(rel);
    if (kept && kept.sf === sf && kept.deps.every((d) => now.has(d))) {
      answer(kept);
      out.diagnostics.push(...kept.diags);
      out.reused++;
      continue;
    }
    const diags = [];
    const js = JS_FILE.test(rel);
    const checked = !js || checkJs(sf, options);
    if (checked) {
      const ds = builder.getSyntacticDiagnostics(sf).concat(builder.getSemanticDiagnostics(sf));
      for (const d of ds) {
        if (d.category !== ts.DiagnosticCategory.Error || !d.file || d.start === undefined) continue;
        const s = d.file.getLineAndCharacterOfPosition(d.start);
        diags.push({
          severity: 'error', code: 'tsc', message: ts.flattenDiagnosticMessageText(d.messageText, '\n  '),
          location: { file: rel, line: s.line + 1, col: byteCol(sf, d.start) },
        });
      }
    }
    const f = new FileFacts(ts, checker, ids, sf, rel, checked);
    f.walk();
    const frag = f.fragment(digest(bytes), version);
    if (js && !checked) {
      frag.files[0].gaps = [{ line: 1, text: firstLine(sf.text), why: 'plain JavaScript the compiler does not check (no checkJs, no // @ts-check): property accesses are inferred, not bound' }];
    }
    // Kept as its text: a reused fragment is not written again, and the text holds a tenth of
    // the memory its objects do.
    // Its digest is of the bytes jkd receives (the text in UTF-8), which Held names.
    const text = JSON.stringify(frag);
    f.deps.delete(sf);
    const e = { sf, deps: [...f.deps].filter((d) => now.has(d)), text, sum: crypto.createHash('sha256').update(text, 'utf8').digest('hex'), diags };
    answer(e);
    out.diagnostics.push(...diags);
    entries.set(rel, e);
  }
  return out;
}

// cacheFor is cache's entries for the options k and the program's source files now, emptied when
// the options differ or a file that changed since the last pass (new, or gone) can change what
// any other file's names bind to: a script (no import or export) or a module declaring globals.
function cacheFor(ts, cache, k, now) {
  if (!cache) return new Map();
  let global = cache.key !== k || !cache.seen;
  if (!global) {
    const changed = [];
    for (const sf of now) if (!cache.seen.has(sf)) changed.push(sf);
    for (const sf of cache.seen) if (!now.has(sf)) changed.push(sf);
    global = changed.some((sf) => !ts.isExternalModule(sf) || (sf.moduleAugmentations && sf.moduleAugmentations.length > 0));
  }
  if (global) {
    cache.key = k;
    cache.entries = new Map();
  }
  cache.seen = now;
  return cache.entries;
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

function symbolText(pkg, module, descs) {
  let s = `ts ${field(pkg.manager)} ${field(pkg.name)} ${field(pkg.version)} ` + writeName(module) + NS;
  for (const [name, suffix] of descs) s += writeName(name) + suffix;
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
  constructor(ts, checker, root, version, program) {
    this.ts = ts;
    this.checker = checker;
    this.root = root;
    this.version = version;
    this.program = program;
    this.mods = new Map(); // file name -> {pkg, module}
    this.pkgs = new Map(); // directory -> package fields of the package.json there, or null
  }

  // moduleOf is the package fields and module name of a source file.
  moduleOf(sf) {
    let m = this.mods.get(sf.fileName);
    if (m) return m;
    const abs = path.resolve(sf.fileName);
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
  // of a type or of an object at a file's top; null for a local one (in a body, a parameter) or
  // one with no name the id scheme can write.
  globalOf(decl, sym) {
    const ts = this.ts;
    const descs = [];
    const own = descriptorOf(ts, decl, sym);
    if (!own) return null;
    descs.push(own);
    // A parameter property is its class's member.
    const start = ts.isParameter(decl) && isParameterProperty(ts, decl) ? decl.parent.parent : decl.parent;
    if (start !== decl.parent) {
      const d = descriptorOf(ts, start);
      if (!d) return null;
      descs.push(d);
    }
    for (let n = start === decl.parent ? decl.parent : start.parent; n; n = n.parent) {
      if (ts.isSourceFile(n)) {
        const m = this.moduleOf(n);
        return symbolText(m.pkg, m.module, descs.reverse());
      }
      if (ts.isModuleBlock(n) || ts.isClassLike(n) || ts.isInterfaceDeclaration(n) || ts.isEnumDeclaration(n) || ts.isTypeLiteralNode(n) ||
          ts.isObjectLiteralExpression(n) || ts.isVariableDeclarationList(n) || ts.isVariableStatement(n) || ts.isExpressionStatement(n) ||
          ts.isBinaryExpression(n) || ts.isParenthesizedExpression(n) || ts.isExportAssignment(n)) {
        if (ts.isClassLike(n) || ts.isInterfaceDeclaration(n) || ts.isEnumDeclaration(n)) {
          const d = descriptorOf(ts, n);
          if (!d) return null;
          descs.push(d);
        }
        continue;
      }
      if (ts.isModuleDeclaration(n)) {
        if (!n.name || !ts.isIdentifier(n.name)) return null; // declare module "x": an ambient module
        descs.push([n.name.text, NS]);
        continue;
      }
      if (ts.isTypeAliasDeclaration(n)) {
        descs.push([n.name.text, TYPE]);
        continue;
      }
      if (ts.isVariableDeclaration(n)) {
        if (!ts.isIdentifier(n.name)) return null;
        descs.push([n.name.text, TERM]);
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
}

// nameText is a declaration name's text as source spells it (a private name with its #), null for
// a computed one.
function nameText(ts, name) {
  if (!name) return null;
  if (ts.isIdentifier(name) || ts.isPrivateIdentifier(name)) return name.text;
  if (ts.isStringLiteral(name) || ts.isNumericLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) return name.text;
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

function hasDefault(ts, n) {
  const mods = ts.canHaveModifiers(n) ? ts.getModifiers(n) : undefined;
  return !!(mods && mods.some((m) => m.kind === ts.SyntaxKind.DefaultKeyword));
}

// ---- one file

class FileFacts {
  constructor(ts, checker, ids, sf, rel, checked) {
    if (checker.prepare) checker.prepare(sf);
    this.ts = ts;
    this.checker = checker;
    this.ids = ids;
    this.sf = sf;
    this.rel = rel;
    this.checked = checked;
    this.decls = []; // symbol ids as text: fragment() indexes them

    this.refs = [];
    this.locals = new Map(); // ts.Symbol -> "local <n>"
    this.idCache = new Map(); // ts.Symbol -> id or null
    this.from = []; // the enclosing declarations' ids
    this.exported = exportedSymbols(ts, checker, sf);
    this.deps = new Set(); // the source files declaring what this one names
    this.visitor = (c) => this.visit(c);
  }

  // dependOn records the files declaring s.
  dependOn(s) {
    for (const d of (s && s.declarations) || []) this.deps.add(d.getSourceFile());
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

  // idOf is a symbol's id: global, or local to this file (null for a local of another file, or a
  // symbol with no declaration).
  idOf(s) {
    if (!s) return null;
    if (this.idCache.has(s)) return this.idCache.get(s);
    let id = null;
    const decl = s.valueDeclaration || (s.declarations && s.declarations[0]);
    if (decl) {
      id = this.ids.globalOf(decl, s);
      if (!id && decl.getSourceFile() === this.sf) {
        id = this.locals.get(s);
        if (!id) {
          id = `local ${this.locals.size + 1}`;
          this.locals.set(s, id);
        }
      }
    }
    this.idCache.set(s, id);
    return id;
  }

  // idsOf is the ids a reference to s names: one, or for a property of a union or an
  // intersection, each declaration's.
  idsOf(s) {
    const ts = this.ts;
    if (!s) return [];
    this.dependOn(s);
    if (!s.valueDeclaration && s.declarations && s.declarations.length > 1 && s.flags & ts.SymbolFlags.Transient) {
      const out = new Set();
      for (const d of s.declarations) {
        const id = this.ids.globalOf(d, s) || null;
        if (id) out.add(id);
      }
      return [...out];
    }
    const id = this.idOf(s);
    return id ? [id] : [];
  }

  ref(to, rel, node, grade, pos, end) {
    const r = { to, rel, file: 0, span: span(this.sf, pos === undefined ? node.getStart(this.sf) : pos, end === undefined ? node.getEnd() : end) };
    const from = this.from[this.from.length - 1];
    if (from) r.from = from;
    if (grade) r.grade = grade;
    this.refs.push(r);
  }

  walk() {
    this.visit(this.sf);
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
    } else if (ts.isStringLiteral(n) && n.parent && (ts.isImportDeclaration(n.parent) || ts.isExportDeclaration(n.parent)) && n.parent.moduleSpecifier === n) {
      this.moduleRef(n, ts.isImportDeclaration(n.parent) ? 'import' : 'exports');
    }
    if (ts.isClassLike(n) || ts.isInterfaceDeclaration(n)) this.overrides(n);
    ts.forEachChild(n, this.visitor);
    if (pushed) this.from.pop();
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
    // A declaration of a merged symbol (overloads, an interface and a namespace) declares the one
    // symbol: its id is the symbol's.
    const d = { sym: id, kind: '', name: own ? own[0] : 'constructor', file: 0 };
    const [kind, sub] = kindOf(ts, n);
    d.kind = kind;
    if (sub) d.sub = sub;
    const at = nameNode || n;
    const nameStart = ts.isConstructorDeclaration(n) ? constructorKeyword(ts, n, this.sf) : at.getStart(this.sf);
    const nameEnd = ts.isConstructorDeclaration(n) ? nameStart + 'constructor'.length : at.getEnd();
    if (nameNode || ts.isConstructorDeclaration(n)) d.span = span(this.sf, nameStart, nameEnd);
    d.extent = span(this.sf, n.getStart(this.sf), n.getEnd());
    const parent = this.from[this.from.length - 1];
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
    return id;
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
    if (isDeclName(ts, n)) {
      this.declName(n);
      return;
    }
    let s;
    try {
      s = this.checker.getSymbolAtLocation(n);
    } catch {
      return;
    }
    if (!s) return;
    let grade;
    if (ts.isShorthandPropertyAssignment(p) && p.name === n) {
      // { x }: the property it names and the value it reads. Renaming either would change the
      // other: the value's reference is a lead.
      const v = this.checker.getShorthandAssignmentValueSymbol(p);
      for (const id of this.idsOf(this.resolve(v))) this.ref(id, 'read', n, 'inferred');
      return;
    }
    const property = (ts.isPropertyAccessExpression(p) && p.name === n) || (ts.isQualifiedName(p) && p.right === n);
    if (property && !this.checked) grade = 'inferred';
    const rel = this.relOf(n, s);
    for (const id of this.idsOf(this.resolve(s))) this.ref(id, rel, n, grade);
  }

  // declName records the references a declaration's name makes besides declaring it: an import
  // or export name (it names what it imports or exports), a binding element or an object literal's
  // property that names a property of a type (a lead), and a property an object literal sets on a
  // contextual type (it is that property: a rename of it edits the literal).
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
      const t = checker.getTypeAtLocation(p.parent);
      const prop = t && checker.getPropertyOfType(t, n.text);
      for (const id of this.idsOf(prop)) this.ref(id, 'read', n, 'inferred');
      return;
    }
    if ((ts.isPropertyAssignment(p) || ts.isMethodDeclaration(p) || ts.isShorthandPropertyAssignment(p)) && p.parent && ts.isObjectLiteralExpression(p.parent)) {
      const t = checker.getContextualType(p.parent);
      if (!t) return;
      const prop = checker.getPropertyOfType(t, n.text);
      const own = checker.getSymbolAtLocation(n);
      if (prop && prop !== own) for (const id of this.idsOf(prop)) this.ref(id, 'write', n);
    }
  }

  // stringKey records o['k'] where k names a property of o's type: a lead, never an edit.
  stringKey(n) {
    let s;
    try {
      s = this.checker.getSymbolAtLocation(n);
    } catch {
      return;
    }
    for (const id of this.idsOf(this.resolve(s))) this.ref(id, 'reference', n, 'inferred', n.getStart(this.sf) + 1, n.getEnd() - 1);
  }

  // moduleRef records an import's or a re-export's module: the module's id.
  moduleRef(n, rel) {
    const s = this.checker.getSymbolAtLocation(n);
    const decl = s && s.declarations && s.declarations.find((d) => this.ts.isSourceFile(d));
    if (!decl) return;
    this.deps.add(decl);
    const m = this.ids.moduleOf(decl);
    this.ref(symbolText(m.pkg, m.module, []), rel, n, undefined, n.getStart(this.sf) + 1, n.getEnd() - 1);
  }

  relOf(n, s) {
    const ts = this.ts;
    let p = n.parent;
    let e = n;
    if ((ts.isPropertyAccessExpression(p) && p.name === n) || (ts.isQualifiedName(p) && p.right === n)) {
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
  // same name in a type it extends or implements.
  overrides(n) {
    const ts = this.ts;
    const checker = this.checker;
    if (!n.heritageClauses) return;
    const owner = n.name ? this.idOf(checker.getSymbolAtLocation(n.name)) : null;
    if (!owner || owner.startsWith('local ')) return;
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
    for (const m of n.members) {
      const name = m.name && nameText(ts, m.name);
      if (!name || ts.isConstructorDeclaration(m)) continue;
      const own = checker.getSymbolAtLocation(m.name);
      const from = this.idOf(own);
      if (!from || from.startsWith('local ')) continue;
      for (const b of bases) {
        const prop = checker.getPropertyOfType(b, name);
        if (!prop || prop === own) continue;
        for (const id of this.idsOf(prop)) {
          if (id === from) continue;
          this.refs.push({ to: id, rel: 'overrides', file: 0, span: span(this.sf, m.name.getStart(this.sf), m.name.getEnd()), from });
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
    const decls = this.decls.slice().sort(cmpDecl).map((d) => {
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
  return cmpSpan(a.span, b.span) || cmpStr(a.from, b.from) || cmpStr(a.to, b.to) || cmpStr(a.rel, b.rel) || cmpStr(a.grade, b.grade);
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
    case IN_LITERAL: // a property assignment: in an object literal
      return !!n.parent && ts.isObjectLiteralExpression(n.parent);
    case IF_NAMED: // a function expression: with a name
      return !!n.name;
    default:
      return false;
  }
}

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
  if (ts.isMethodDeclaration(n) || ts.isMethodSignature(n)) return ['method', ''];
  if (ts.isConstructorDeclaration(n)) return ['constructor', ''];
  if (ts.isGetAccessorDeclaration(n)) return ['property', 'getter'];
  if (ts.isSetAccessorDeclaration(n)) return ['property', 'setter'];
  if (ts.isPropertyDeclaration(n) || ts.isPropertySignature(n) || ts.isPropertyAssignment(n)) return ['property', ''];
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
  const mods = ts.canHaveModifiers(n) ? ts.getModifiers(n) : undefined;
  return !!(mods && mods.some((m) => m.kind === ts.SyntaxKind.AbstractKeyword));
}

function isParameterProperty(ts, n) {
  return ts.isParameter(n) && ts.isConstructorDeclaration(n.parent) && !!(ts.getCombinedModifierFlags(n) & ts.ModifierFlags.ParameterPropertyModifier);
}

// tagsOf are a declaration's modifier keywords and its decorators' names ("@Injectable"), sorted.
function tagsOf(ts, n) {
  const out = new Set();
  const mods = ts.canHaveModifiers(n) ? ts.getModifiers(n) : undefined;
  for (const m of mods || []) {
    const t = ts.tokenToString(m.kind);
    if (t) out.add(t);
  }
  const decs = ts.canHaveDecorators(n) ? ts.getDecorators(n) : undefined;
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
    text = ts.displayPartsToString(s.getDocumentationComment(checker)).trim();
  } catch {
    return '';
  }
  if (!text) return '';
  const m = /^(.*?[.!?])(\s|$)/s.exec(text);
  const first = (m ? m[1] : text).replace(/\s+/g, ' ');
  return first.length > 200 ? first.slice(0, 197) + '...' : first;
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

module.exports = { facts, moduleName, symbolText };
