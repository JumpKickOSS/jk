'use strict';
// The native compiler (TypeScript 7) through its own API, for the host's exact facts: the
// project's own compiler, so its facts are the ones its build's type-check sees. TypeScript 7.0
// exports the API under `typescript/unstable/*` and 7.1 and later under `typescript/*`; both are
// the same session: the package's native `tsc` started as a child over stdio (it inherits the
// host's environment, so the lease's GOMEMLIMIT caps it), asked for a snapshot of a tsconfig
// project, then for symbols and types of the syntax trees it sends back.
//
// A Session holds one API process per compiler and, per tsconfig project, what the last snapshot
// read: the stamps of the project's own files (to tell the compiler which changed) and of what
// lies around them (the configuration, package.json and the installed tree: any change there
// reads everything again). view() gives the facts extractor (facts.cjs) the parts of the
// compiler it reads, in the JavaScript API's names.

const cp = require('node:child_process');
const fs = require('node:fs');
const { syncBuiltinESMExports } = require('node:module');
const path = require('node:path');
const { pathToFileURL } = require('node:url');
const { Links } = require('./sources.cjs');
const { Worker } = require('node:worker_threads');

// boundMs is how long one step of a pass (a snapshot, or one file's questions) may wait on the
// compiler's process. The API is synchronous: a process that stops answering (a panic it survives,
// a pipe that never connects) blocks this thread in a read no timer can end, so a watchdog thread
// stops the process when a step outlives the bound; the read then fails and the pass ends with a
// warning, its member syntactic. JK_TSHOST_API_BOUND_MS sets it (the tests' short bound).
const boundMs = Number(process.env.JK_TSHOST_API_BOUND_MS) > 0 ? Number(process.env.JK_TSHOST_API_BOUND_MS) : 120000;

// The watchdog's view, shared with it: [armed, last progress (ms), the process's pid, bound (ms),
// stopped].
const ARMED = 0;
const LAST = 1;
const PID = 2;
const BOUND = 3;
const STOPPED = 4;
const WATCHDOG = `
const { workerData } = require('node:worker_threads');
const w = new Float64Array(workerData); // ARMED, LAST, PID, BOUND, STOPPED
setInterval(() => {
  if (w[0] !== 1 || !w[2] || Date.now() - w[1] <= w[3]) return;
  w[0] = 0;
  w[4] = 1;
  try { process.kill(w[2], 'SIGKILL'); } catch {}
}, 100);
`;

// apiEntries is the API's modules as the package exports them, or null when it exports none.
function apiEntries(root, pkg) {
  const ex = (pkg && typeof pkg.exports === 'object' && pkg.exports) || {};
  for (const pre of ['./', './unstable/']) {
    const files = ['sync', 'ast', 'ast/is', 'ast/scanner'].map((k) => ex[pre + k]);
    if (files.every((f) => typeof f === 'string')) {
      const [sync, ast, is, scanner] = files.map((f) => path.join(root, f));
      return { stable: pre === './', sync, ast, is, scanner };
    }
  }
  return null;
}

// The files whose change can change what any file of a project binds to, beside the project's
// own: the configurations, the package's manifest and each package manager's record of the tree
// it installed.
const AROUND = ['tsconfig.json', 'jsconfig.json', 'package.json', 'node_modules/.package-lock.json',
  'node_modules/.modules.yaml', 'node_modules/.yarn-state.yml', 'node_modules/.yarn-integrity', 'bun.lock', 'bun.lockb'];

class Session {
  constructor(root, version, entries) {
    this.root = root;
    this.version = version;
    this.entries = entries;
    this.mods = null;
    this.api = null;
    this.projects = new Map(); // config path -> {own: Map(path -> stamp), around, epoch}
    this.opened = 0; // how many API processes there were: what one said holds for no other
    this.watch = new Float64Array(new SharedArrayBuffer(5 * 8));
    this.watch[BOUND] = boundMs;
    this.watchdog = null;
  }

  // open starts the compiler's API process, noting its pid for the watchdog: the API spawns it in
  // its constructor (both 7.0's and 7.1's), through the spawn this wraps for that call alone.
  open(cwd) {
    this.opened++;
    const spawn = cp.spawn;
    let child;
    cp.spawn = function (...args) {
      const c = spawn.apply(this, args);
      if (!child) child = c;
      return c;
    };
    syncBuiltinESMExports();
    try {
      this.api = new this.mods.sync.API({ cwd });
    } finally {
      cp.spawn = spawn;
      syncBuiltinESMExports();
    }
    this.watch[PID] = child && child.pid ? child.pid : 0;
    this.watch[STOPPED] = 0;
    if (!this.watchdog) {
      this.watchdog = new Worker(WATCHDOG, { eval: true, workerData: this.watch.buffer });
      this.watchdog.unref();
    }
  }

  // step marks progress: the bound counts from the last step.
  step() {
    this.watch[LAST] = Date.now();
    this.watch[ARMED] = 1;
  }

  // rest disarms the watchdog between passes.
  rest() {
    this.watch[ARMED] = 0;
  }

  // stopped is whether the watchdog stopped the process since it was opened.
  stopped() {
    return this.watch[STOPPED] === 1;
  }

  async load() {
    if (this.mods) return this.mods;
    const imp = (f) => import(pathToFileURL(f).href);
    const [sync, ast, is, scanner] = await Promise.all([imp(this.entries.sync), imp(this.entries.ast), imp(this.entries.is), imp(this.entries.scanner)]);
    this.mods = { sync, ast, is, scanner };
    return this.mods;
  }

  close() {
    if (this.api) {
      try {
        this.api.close();
      } catch {
        // already gone
      }
    }
    this.api = null;
    this.watch[PID] = 0;
    this.projects.clear();
  }

  // project is the tsconfig project at configPath in a snapshot that has read every change since
  // the last one, with its epoch (a new one each time everything was read again) and whether it
  // read any (kept: none, so the compiler's program and checker are the last snapshot's). A file
  // is new when the configuration's file list names it and the last snapshot did not hold it.
  project(cwd, configPath) {
    if (!this.api) {
      this.open(cwd);
      this.projects.clear();
    }
    let st = this.projects.get(configPath);
    let changes;
    const around = stamps(AROUND.map((f) => path.join(cwd, f)));
    let fresh = !st;
    if (!st || st.around !== around || (st.awaited || []).some((f) => stamp(f) !== null)) {
      // A changed configuration or tree, or a declaration an import found none of (awaits) that is
      // there now, which 7.0.2 does not look for again: a new process reads the project afresh (7.0.2, told to
      // invalidate everything, kept the compiler options it had read).
      if (st) {
        this.close();
        this.open(cwd);
        fresh = true;
      }
      st = { own: new Map(), around, epoch: this.opened };
      this.projects.set(configPath, st);
    } else {
      const changed = [];
      const created = [];
      const deleted = [];
      for (const [f, s] of st.own) {
        const now = stamp(f);
        if (now === null) deleted.push(f);
        else if (now !== s) changed.push(f);
      }
      for (const f of this.api.parseConfigFile(configPath).fileNames) {
        const abs = path.resolve(f);
        if (!st.own.has(abs) && stamp(abs) !== null) created.push(abs);
      }
      if (changed.length + created.length + deleted.length > 0) changes = { changed, created, deleted };
      // On Windows the compiler does not reliably follow a created or deleted file it is told of
      // (7.0.2: a created script never entered the program; a deleted file stayed in it, even after
      // invalidateAll), so a new process reads the project afresh, a new epoch.
      if (process.platform === 'win32' && created.length + deleted.length > 0) {
        this.close();
        this.open(cwd);
        st = { own: new Map(), around, epoch: this.opened };
        this.projects.set(configPath, st);
        changes = undefined;
        fresh = true;
      }
    }
    const params = { openProjects: [configPath] };
    if (changes) params[this.entries.stable ? 'fileNotifications' : 'fileChanges'] = changes;
    const snap = this.entries.stable ? this.api.createSnapshot(params) : this.api.updateSnapshot(params);
    const proj = this.entries.stable ? snap.getConfiguredProject(configPath) : snap.getProject(configPath);
    if (!proj) return null;
    st.own = new Map();
    for (const f of ownFiles(proj.program)) {
      const s = stamp(f);
      if (s !== null) st.own.set(path.resolve(f), s);
    }
    return { proj, epoch: st.epoch, kept: !fresh && !changes };
  }

  // awaits names the files that would answer the imports of the project at configPath that found
  // no module, once a build writes them.
  awaits(configPath, files) {
    const st = this.projects.get(configPath);
    if (st) st.awaited = files;
  }
}

function stamp(f) {
  try {
    const s = fs.statSync(f);
    return `${s.mtimeMs}:${s.size}`;
  } catch {
    return null;
  }
}

function stamps(files) {
  return files.map((f) => stamp(f) || '-').join(' ');
}

// ownFiles are the files of program but those of installed packages; one of a workspace package
// that node_modules links to is no installed package's.
function ownFiles(program) {
  const links = new Links();
  return program.getSourceFileNames().filter((f) => !links.place(f).split(path.sep).includes('node_modules'));
}

// view is the project's program and checker as facts.cjs reads them (the JavaScript API's names
// and shapes): own are the paths of the project's own source files, the ones it is asked about.
function view(mods, version, proj) {
  const { sync, ast, is, scanner } = mods;
  const SK = ast.SyntaxKind;
  const MF = ast.ModifierFlags;
  const ts = Object.create(null);
  for (const [k, f] of Object.entries(is)) if (typeof f === 'function') ts[k] = f;
  const kind = (k) => (n) => !!n && n.kind === k;
  const functionLike = new Set([SK.FunctionDeclaration, SK.FunctionExpression, SK.ArrowFunction, SK.MethodDeclaration, SK.MethodSignature,
    SK.Constructor, SK.GetAccessor, SK.SetAccessor, SK.CallSignature, SK.ConstructSignature, SK.IndexSignature, SK.FunctionType,
    SK.ConstructorType, SK.JSDocSignature]);
  Object.assign(ts, {
    SyntaxKind: SK,
    SymbolFlags: sync.SymbolFlags,
    ModifierFlags: MF,
    NodeFlags: ast.NodeFlags,
    DiagnosticCategory: sync.DiagnosticCategory,
    isParameter: kind(SK.Parameter),
    isMethodSignature: kind(SK.MethodSignature),
    isPropertySignature: kind(SK.PropertySignature),
    isFunctionLike: (n) => !!n && functionLike.has(n.kind),
    isClassLike: (n) => !!n && (n.kind === SK.ClassDeclaration || n.kind === SK.ClassExpression),
    forEachChild: (n, cb) => n.forEachChild(cb),
    isExternalModule: (sf) => !!sf.externalModuleIndicator,
    canHaveModifiers: (n) => !!n && n.modifiers !== undefined,
    getModifiers: (n) => n.modifiers && n.modifiers.filter((m) => m.kind !== SK.Decorator),
    canHaveDecorators: (n) => !!n && n.modifiers !== undefined,
    getDecorators: (n) => n.modifiers && n.modifiers.filter((m) => m.kind === SK.Decorator),
    getCombinedModifierFlags: (n) => modifierFlags(SK, MF, n),
    tokenToString: scanner.tokenToString,
    displayPartsToString: (d) => (typeof d === 'string' ? d : (d || []).map((p) => p.text).join('')),
    flattenDiagnosticMessageText: (m) => m,
  });

  // Symbols: the API's, each wrapped once (its identity is the snapshot's) with its declarations
  // resolved to the nodes of the trees the snapshot sends.
  const wrapped = new Map();
  const wrap = (raw) => {
    if (!raw) return undefined;
    let s = wrapped.get(raw);
    if (!s) {
      s = new Sym(raw, proj, wrap);
      wrapped.set(raw, s);
    }
    return s;
  };
  // A file's identifiers, names and string literals are asked for in one request (one round trip
  // to the compiler a name costs tens of microseconds; ten thousand of them in one, a few).
  const pre = new Map();
  const checker = proj.checker;
  const ch = {
    prepare(sf) {
      pre.clear();
      const nodes = [sf];
      const visit = (n) => {
        if (n.kind === SK.Identifier || n.kind === SK.PrivateIdentifier || n.kind === SK.StringLiteral) nodes.push(n);
        n.forEachChild(visit);
      };
      sf.forEachChild(visit);
      // The file's imports: a JSDoc import is no child the walk visits.
      const walked = new Set(nodes);
      for (const n of sf.imports || []) if (!walked.has(n)) nodes.push(n);
      const syms = checker.getSymbolAtLocation(nodes);
      nodes.forEach((n, i) => pre.set(n, syms[i]));
    },
    getSymbolAtLocation: (n) => wrap(pre.has(n) ? pre.get(n) : checker.getSymbolAtLocation(n)),
    // symbolsAt is getSymbolAtLocation of many nodes, of any files, in one request.
    symbolsAt: (nodes) => (nodes.length === 0 ? [] : checker.getSymbolAtLocation(nodes).map(wrap)),
    getAliasedSymbol: (s) => {
      const t = checker.getAliasedSymbol(s.raw);
      return t && checker.isUnknownSymbol(t) ? s : wrap(t);
    },
    getShorthandAssignmentValueSymbol: (n) => wrap(checker.getShorthandAssignmentValueSymbol(n)),
    getExportSpecifierLocalTargetSymbol: (n) => wrap(checker.getExportSpecifierLocalTargetSymbol(n)),
    getTypeAtLocation: (n) => checker.getTypeAtLocation(n),
    // symbolOf is a type's symbol (Type.getSymbol) as the others are.
    symbolOf: wrap,
    getTypeArguments: (t) => (t.isTypeReference() ? checker.getTypeArguments(t) : []),
    getPropertiesOfType: (t) => checker.getPropertiesOfType(t).map(wrap),
    getContextualType: (n) => checker.getContextualType(n),
    getPropertyOfType: (t, name) => wrap(checker.getPropertyOfType(t, name)),
    getTypeOfSymbolAtLocation: (s, n) => checker.getTypeOfSymbolAtLocation(s.raw, n),
    getBaseConstraintOfType: (t) => checker.getBaseConstraintOfType(t),
    isTypeAssignableTo: (from, to) => checker.isTypeAssignableTo(from, to),
    getSignaturesOfType: (t, kind) => checker.getSignaturesOfType(t, kind),
    getReturnTypeOfSignature: (sig) => checker.getReturnTypeOfSignature(sig),
    getResolvedSignature: (n) => checker.getResolvedSignature(n),
    // declarationOf is a signature's declaration (Signature.declaration of the JavaScript API).
    declarationOf: (sig) => (sig.declaration ? sig.declaration.resolve(proj) : undefined),
    getExportsOfModule: (s) => checker.getExportsOfModule(s.raw).map(wrap),
    // declaredSymbol is the symbol a declaration without a name declares (the JavaScript API's
    // node.symbol): a constructor's, its class's member __constructor.
    declaredSymbol: (n) => {
      if (n.kind !== SK.Constructor || !n.parent || !n.parent.name) return undefined;
      const cls = pre.has(n.parent.name) ? pre.get(n.parent.name) : checker.getSymbolAtLocation(n.parent.name);
      return cls ? wrap(cls.getMembers().get('__constructor')) : undefined;
    },
  };

  const program = proj.program;
  const prog = {
    getTypeChecker: () => ch,
    // The project's own files: those under node_modules and the default library are read only
    // through what the own files name, and change only with what the session stamps around them.
    getSourceFiles: () => ownFiles(program).map((f) => program.getSourceFile(f)).filter((sf) => sf && !program.isSourceFileDefaultLibrary(sf)),
    isSourceFileFromExternalLibrary: (sf) => program.isSourceFileFromExternalLibrary(sf),
    isSourceFileDefaultLibrary: (sf) => program.isSourceFileDefaultLibrary(sf),
    getSyntacticDiagnostics: (sf) => program.getSyntacticDiagnostics(sf.fileName).map((d) => diagnostic(d, sf)),
    getSemanticDiagnostics: (sf) => program.getSemanticDiagnostics(sf.fileName).map((d) => diagnostic(d, sf)),
  };
  // The builder facts.cjs reads the program and each file's errors from: the program itself (the
  // native compiler keeps a file's errors in its own session).
  const builder = { getProgram: () => prog, getSyntacticDiagnostics: prog.getSyntacticDiagnostics, getSemanticDiagnostics: prog.getSemanticDiagnostics };
  return { ts, builder, options: program.getCompilerOptions(), compiler: `typescript ${version}` };
}

class Sym {
  constructor(raw, proj, wrap) {
    this.raw = raw;
    this.proj = proj;
    this.wrap = wrap;
    this.flags = raw.flags;
    this.name = raw.name;
    this.decls = undefined;
  }

  get declarations() {
    if (this.decls === undefined) {
      this.decls = (this.raw.declarations || []).map((h) => h.resolve(this.proj)).filter(Boolean);
    }
    return this.decls;
  }

  get valueDeclaration() {
    const h = this.raw.valueDeclaration;
    return h ? h.resolve(this.proj) : undefined;
  }

  get exportSymbol() {
    const e = this.raw.getExportSymbol();
    return e && e !== this.raw ? this.wrap(e) : undefined;
  }

  getDocumentationComment() {
    return this.raw.getDocumentationComment(this.proj.checker);
  }
}

// diagnostic is the API's diagnostic in the JavaScript API's shape, its chain flattened as
// flattenDiagnosticMessageText does.
function diagnostic(d, sf) {
  let text = d.text;
  const chain = (ds, indent) => {
    for (const c of ds || []) {
      text += '\n' + '  '.repeat(indent) + c.text;
      chain(c.messageChain, indent + 1);
    }
  };
  chain(d.messageChain, 1);
  return { category: d.category, code: d.code, file: sf, start: d.pos, length: d.end - d.pos, messageText: text };
}

// modifierFlags is the flags of n's own modifier keywords.
function modifierFlags(SK, MF, n) {
  let f = 0;
  for (const m of n.modifiers || []) {
    switch (m.kind) {
      case SK.PublicKeyword: f |= MF.Public; break;
      case SK.PrivateKeyword: f |= MF.Private; break;
      case SK.ProtectedKeyword: f |= MF.Protected; break;
      case SK.ReadonlyKeyword: f |= MF.Readonly; break;
      case SK.OverrideKeyword: f |= MF.Override; break;
      default: break;
    }
  }
  return f;
}

module.exports = { apiEntries, Session, view, boundMs };
