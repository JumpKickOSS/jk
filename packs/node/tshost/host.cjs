'use strict';
// jk's TypeScript host: one Node process per workspace that jkd starts on demand, leases, trims and
// idles out (docs/design/runtime-hosts.md 5.6, docs/design/typescript.md 4). It speaks the worker
// contract on the channel jkd gave it (newline-delimited JSON-RPC 2.0; protocol/README.md, "Worker
// contract") and holds, per tsconfig project, the project's own TypeScript compiler and the last
// program it checked, so the next check after an edit reparses the edited files and checks the
// files the edit can affect, as `tsc --watch` does. It never runs the project's code: it loads the
// compiler from the project's node_modules and nothing else.
//
// Requests are executions (worker/execute) whose spec names an op, and exact graph passes
// (worker/extract), one of which may ask instead what moving files edits (move.cjs), or whether a
// refactoring's change, written, holds (proof.cjs). Ops:
//   check {project}: `tsc --noEmit [-p project]`; its diagnostics as jk diagnostics.
// A pass reads each file's facts (facts.cjs) where an editor's language service reads the file: in
// the member's tsconfig.json (else jsconfig.json) project, from the same compiler session and
// program a check of that project keeps; else in a project that one references, at any depth;
// else in the nearest project that includes it; else in an inferred program (extract).
//
// A compiler with a JavaScript API (TypeScript 6 and older) runs in this process, warm. The native
// compiler (TypeScript 7) runs as `tsc` from this process per check, its errors read from its
// output; its facts come from its own API (native.cjs: `typescript/unstable/sync` in 7.0,
// `typescript/sync` from 7.1), one warm session per compiler, the native `tsc` its child.
//
// Executions run one at a time on the one JavaScript thread, in the order they arrive: worker
// threads do not share a heap, so a second thread would load a second program and a second copy
// of every declaration file, where one thread shares parsed declaration files between projects
// whose options parse them alike. jkd may hand it several at once (its slots); they queue here.

const fs = require('node:fs');
const net = require('node:net');
const path = require('node:path');
const v8 = require('node:v8');
const crypto = require('node:crypto');
const cp = require('node:child_process');
const { createRequire } = require('node:module');

const { facts, fileKey, throwSite, resolvedAll, unresolved, optionsKey, CODE_FILE } = require('./facts.cjs');
const native = require('./native.cjs');
const { Sources, stampOf } = require('./sources.cjs');
const vue = require('./vue.cjs');
const { stoodFor } = require('./mocks.cjs');
const { moveEdits } = require('./move.cjs');
const { proveChange } = require('./proof.cjs');

const CONTRACT = '__JK_CONTRACT__';

function log(msg) {
  process.stderr.write(`tshost: ${msg}\n`);
}

// ---- wire

// The two files of the channel, by the names jkd gave them; no process this one starts is told them.
const channelIn = process.env.JK_PROTOCOL_IN;
const channelOut = process.env.JK_PROTOCOL_OUT;
delete process.env.JK_PROTOCOL_IN;
delete process.env.JK_PROTOCOL_OUT;
if (!channelIn || !channelOut) throw new Error('JK_PROTOCOL_IN and JK_PROTOCOL_OUT are not set: jkd starts this program and names its channel there');

const out = fs.openSync(channelOut, fs.constants.O_WRONLY);

// write writes text whole before it returns, so what is said during a long check is read during it.
function write(text) {
  const b = Buffer.from(text);
  for (let at = 0; at < b.length;) at += fs.writeSync(out, b, at);
}

function send(msg) {
  write(JSON.stringify(msg) + '\n');
}

function reply(id, result) {
  send({ jsonrpc: '2.0', id, result });
}

function replyError(id, code, message) {
  send({ jsonrpc: '2.0', id, error: { code, message } });
}

// replyFragments answers an extract whose fragments are JSON texts already. Every message is one
// line under the framing's bound (64 MiB), which a large project's answer passes (typeorm's 3,294
// files write 32 MiB, three copies of it in one project 98 MiB), so the fragments go first, in
// fragments events of at most fragmentPartBytes each, then the result without them. Each message
// is written in pieces, never as one string, all in this one turn of the thread, so no other
// message comes between them.
function replyFragments(id, exec, result) {
  const rest = Object.assign({}, result);
  delete rest.fragments;
  const frags = result.fragments;
  const head = '{"jsonrpc":"2.0","method":"worker/event","params":{"exec":' + JSON.stringify(exec) + ',"type":"fragments","fragments":[';
  let i = 0;
  while (i < frags.length) {
    let bytes = 0;
    let piece = head;
    const start = i;
    while (i < frags.length && (i === start || bytes + frags[i].length < fragmentPartBytes)) {
      bytes += frags[i].length + 1;
      piece += (i > start ? ',' : '') + frags[i];
      i++;
      if (piece.length >= 1 << 20) {
        write(piece);
        piece = '';
      }
    }
    write(piece + ']}}\n');
  }
  reply(id, rest);
}

// fragmentPartBytes bounds one fragments event's fragments (UTF-16 units, at most three bytes each
// when written): a part stays well under the framing's line bound. JK_TSHOST_PART_BYTES sets it
// lower for the tests that prove an answer in several parts arrives whole.
const fragmentPartBytes = Number(process.env.JK_TSHOST_PART_BYTES) || 8 << 20;

function notify(method, params) {
  send({ jsonrpc: '2.0', method, params });
}

let buffered = '';
// Read on the event loop and not by fs, whose pending read of a pipe would hold the process's exit.
const fd = /^\/dev\/fd\/(\d+)$/.exec(channelIn);
const requests = fd ? new net.Socket({ fd: Number(fd[1]), readable: true, writable: false }) : net.connect(channelIn);
requests.setEncoding('utf8');
requests.on('error', (err) => {
  log(`the channel failed: ${err.message}`);
  process.exit(1);
});
requests.on('data', (chunk) => {
  buffered += chunk;
  let nl;
  while ((nl = buffered.indexOf('\n')) >= 0) {
    const line = buffered.slice(0, nl).trim();
    buffered = buffered.slice(nl + 1);
    if (!line) continue;
    let msg;
    try {
      msg = JSON.parse(line);
    } catch (err) {
      log(`unreadable message: ${err.message}`);
      continue;
    }
    onMessage(msg);
  }
});
requests.on('end', () => process.exit(0));

// ---- the worker contract

const queue = []; // executions waiting for the thread: {id, params}
const cancelled = new Set(); // request ids jkd cancelled
let inflight = 0;
let busy = false;

function onMessage(msg) {
  if (msg.method === undefined) return; // a response: this host asks nothing
  const { id, method, params } = msg;
  switch (method) {
    case 'worker/hello':
      reply(id, {
        contract: CONTRACT,
        pid: process.pid,
        runtime: `node ${process.version}`,
        concurrency: Math.max(1, (params && params.concurrency) || 1),
      });
      return;
    case 'worker/execute':
    case 'worker/extract':
      inflight++;
      queue.push({ id, params, extract: method === 'worker/extract' });
      pump();
      return;
    case '$/cancel': {
      const target = params && params.id;
      const i = queue.findIndex((q) => q.id === target);
      if (i >= 0) {
        const [q] = queue.splice(i, 1);
        inflight--;
        if (q.extract) replyError(q.id, CANCELLED, 'cancelled');
        else reply(q.id, { exec: q.params.exec, status: 'cancelled' });
      } else {
        cancelled.add(target);
      }
      return;
    }
    case 'worker/trim':
      reply(id, trim(params || {}));
      return;
    case 'worker/shutdown':
      reply(id, {});
      process.exit(0);
      return;
    default:
      if (id !== undefined) replyError(id, -32601, `method not found: ${method}`);
  }
}

function report() {
  const h = v8.getHeapStatistics();
  return {
    rssBytes: process.memoryUsage.rss(),
    heapUsedBytes: h.used_heap_size,
    heapCommittedBytes: h.total_heap_size,
    heapLimitBytes: h.heap_size_limit,
    inflight,
  };
}

setInterval(() => {
  if (inflight > 0) notify('worker/report', report());
}, 1000).unref();

// trim gives memory back: a collection always; when memory is wanted, also every compiler session
// and parsed file it keeps for the next check (they are rebuilt on the next one), and then, with
// nothing in flight, it asks to be ended (retire): it keeps nothing worth a process.
function trim(p) {
  const drop = !!p.memoryWanted;
  if (drop) {
    projects.clear();
    for (const c of compilers.values()) c.drop();
    compilers.clear();
  }
  collect();
  const r = report();
  if (drop && inflight === 0) r.retire = true;
  return r;
}

// collect is a full collection that also gives the operating system back what the heap no longer
// uses (V8's last-resort flavour: it compacts and releases the young generation's and the free
// pages, where a plain one keeps them for the next allocation); about 0.25 s on typeorm's program.
function collect() {
  if (typeof global.gc !== 'function') return;
  global.gc({ type: 'major', execution: 'sync', flavor: 'last-resort' });
}

// idleCollectMs is how long the host waits, idle, before collecting: a check or a pass leaves
// the garbage of a second program (the one it replaced) and the pages it took, which V8 would
// otherwise keep at their peak while the host waits for the next edit (on typeorm 1.2-1.36 GiB
// resident, 0.8 GiB after it). The end of each request puts it off again; one running skips it.
const idleCollectMs = 2000;
let idleTimer;

function idleLater() {
  clearTimeout(idleTimer);
  idleTimer = setTimeout(() => {
    if (inflight > 0 || busy) return;
    const before = process.memoryUsage.rss();
    const began = Date.now();
    // Windows deletes no program that runs: npm ci and npm install failed on the native compiler in
    // node_modules for as long as a session of it was kept. The next pass starts another.
    if (process.platform === 'win32') for (const c of compilers.values()) if (c instanceof NativeCompiler) c.drop();
    collect();
    log(`idle: collected, resident ${mib(before)} -> ${mib(process.memoryUsage.rss())} MiB, ${Date.now() - began} ms`);
  }, idleCollectMs);
  idleTimer.unref();
}

function mib(n) {
  return Math.round(n / 1048576);
}

// CANCELLED is JSON-RPC's request-cancelled code (LSP's), answering a cancelled pass.
const CANCELLED = -32800;

async function pump() {
  if (busy) return;
  busy = true;
  try {
    while (queue.length > 0) {
      const { id, params, extract } = queue.shift();
      if (extract) {
        await answerExtract(id, params);
        continue;
      }
      let result;
      try {
        result = await execute(id, params);
      } catch (err) {
        event(params.exec, 'diagnostic', {
          diagnostic: { severity: 'error', code: 'node:tshost', message: `the TypeScript host failed: ${err && err.stack ? err.stack : err}` },
        });
        result = { exec: params.exec, status: 'failed' };
      }
      cancelled.delete(id);
      inflight--;
      reply(id, result);
    }
  } finally {
    busy = false;
  }
  idleLater();
}

function event(exec, type, fields) {
  notify('worker/event', Object.assign({ exec, type }, fields));
}

async function execute(id, p) {
  const spec = p.spec || {};
  const ctx = {
    exec: p.exec,
    cwd: p.cwd || process.cwd(),
    cancelled: () => cancelled.has(id),
    event: (type, fields) => event(p.exec, type, fields),
    env: childEnv(p),
  };
  if (ctx.cancelled()) return { exec: p.exec, status: 'cancelled' };
  switch (spec.op) {
    case 'check':
      return check(ctx, spec);
    default:
      ctx.event('diagnostic', { diagnostic: { severity: 'error', code: 'node:tshost', message: `the TypeScript host has no op ${JSON.stringify(spec.op)}` } });
      return { exec: p.exec, status: 'failed' };
  }
}

// childEnv is the environment of a process an execution starts: this host's, the action's
// toolchains' activation, then its keyed variables, less those keyed as unset.
function childEnv(p) {
  const env = Object.assign({}, process.env);
  const a = p.activate || {};
  if (a.path && a.path.length) {
    const key = Object.keys(env).find((k) => k.toUpperCase() === 'PATH') || 'PATH';
    env[key] = a.path.concat(env[key] ? [env[key]] : []).join(path.delimiter);
  }
  Object.assign(env, a.set || {}, p.env || {});
  for (const k of (a.unset || []).concat(p.unset || [])) delete env[k];
  return env;
}

// ---- compilers

// compilers are the TypeScript packages loaded, by package directory.
const compilers = new Map();
// projects are the checked tsconfig projects, by config path (and, for a pass that reads the
// project's components through its Vue tooling, the path and "\0vue": vue.cjs).
const projects = new Map();

// compilerFor is the project's own TypeScript, found from dir as `require('typescript')` would
// find it, reloaded when its package changed.
function compilerFor(dir) {
  const req = createRequire(path.join(dir, 'package.json'));
  let pkgFile;
  try {
    pkgFile = req.resolve('typescript/package.json');
  } catch {
    return null;
  }
  const root = path.dirname(pkgFile);
  // By its content: a package manager may give every version's file one time.
  const stamp = fs.readFileSync(pkgFile, 'utf8');
  let c = compilers.get(root);
  if (c && c.stamp === stamp) return c;
  if (c) c.drop();
  if (!firstSeen.has(root)) firstSeen.set(root, stamp);
  const pkg = JSON.parse(stamp);
  const lib = path.join(root, 'lib', 'typescript.js');
  const major = parseInt(String(pkg.version), 10);
  if (major < 7 && fs.existsSync(lib)) {
    c = new ApiCompiler(root, pkg.version, stamp, lib);
  } else {
    const bin = typeof pkg.bin === 'string' ? pkg.bin : pkg.bin && pkg.bin.tsc;
    if (!bin) throw new Error(`${root}: TypeScript ${pkg.version} has neither a JavaScript API nor a tsc`);
    c = new NativeCompiler(root, pkg.version, stamp, path.join(root, bin), native.apiEntries(root, pkg));
  }
  compilers.set(root, c);
  return c;
}

// firstSeen are the stamps of the TypeScript packages as this process first saw them, by package
// directory.
const firstSeen = new Map();

// ApiCompiler is a TypeScript loaded in this process, with its parsed files shared by the
// projects whose options parse a file alike.
class ApiCompiler {
  constructor(root, version, stamp, lib) {
    this.root = root;
    this.version = version;
    this.stamp = stamp;
    this.lib = lib;
    this.ts = require(lib);
    this.buckets = new Map(); // parse settings -> fileName -> {mtimeMs, size, sf}
  }

  drop() {
    this.buckets.clear();
    delete require.cache[this.lib];
  }

  // bucket is the file cache of projects whose options give equal source files: those that
  // change how a file is parsed and bound, not where outputs go or which files are roots.
  bucket(options) {
    const ignored = new Set(['configFilePath', 'configFile', 'outDir', 'rootDir', 'declarationDir', 'tsBuildInfoFile', 'noEmit',
      'composite', 'incremental', 'declaration', 'declarationMap', 'sourceMap', 'inlineSourceMap', 'emitDeclarationOnly', 'outFile',
      'pathsBasePath', 'baseUrl', 'paths', 'rootDirs', 'types', 'typeRoots', 'skipLibCheck', 'skipDefaultLibCheck', 'listFiles',
      'listEmittedFiles', 'pretty', 'project', 'watch', 'extendedDiagnostics', 'diagnostics', 'generateTrace',
      // which files are roots, and which are checked: an inferred program shares its project's files,
      // a project read through its Vue tooling (any extension a root) the plain one's
      'allowJs', 'checkJs', 'maxNodeModuleJsDepth', 'allowNonTsExtensions',
      // what the checker reports, not how a file binds
      'noImplicitAny', 'noUnusedLocals', 'noUnusedParameters', 'noImplicitReturns']);
    const key = JSON.stringify(Object.keys(options).filter((k) => !ignored.has(k)).sort().map((k) => [k, options[k]]));
    let b = this.buckets.get(key);
    if (!b) {
      b = new Map();
      this.buckets.set(key, b);
    }
    return b;
  }

  sourceFile(bucket, fileName, settings, onError) {
    let st;
    try {
      st = fs.statSync(fileName);
    } catch {
      return undefined;
    }
    const k = typeof settings === 'object' ? `${fileName}\0${settings.languageVersion}\0${settings.impliedNodeFormat}\0${settings.jsDocParsingMode}` : `${fileName}\0${settings}`;
    const e = bucket.get(k);
    if (e && e.mtimeMs === st.mtimeMs && e.size === st.size) return e.sf;
    let text;
    try {
      text = fs.readFileSync(fileName, 'utf8');
    } catch (err) {
      if (onError) onError(err.message);
      return undefined;
    }
    const sf = this.ts.createSourceFile(fileName, text, settings, false);
    sf.version = hash(text);
    bucket.set(k, { mtimeMs: st.mtimeMs, size: st.size, sf });
    return sf;
  }
}

function hash(s) {
  return crypto.createHash('sha256').update(s).digest('hex');
}

// NativeCompiler is the native TypeScript (7): `tsc` per check, and for facts its API's session
// (null when the package exports no API).
class NativeCompiler {
  constructor(root, version, stamp, bin, entries) {
    this.root = root;
    this.version = version;
    this.stamp = stamp;
    this.bin = bin;
    this.session = entries ? new native.Session(root, version, entries) : null;
  }

  // replaced is whether another version was here when this process first looked: Node keeps a
  // package's manifest, and the modules it imported, for the life of the process, so the API of
  // this one cannot be loaded in it.
  replaced() {
    return firstSeen.get(this.root) !== this.stamp;
  }

  drop() {
    if (this.session) this.session.close();
  }
}

// ---- check

async function check(ctx, spec) {
  const c = compilerFor(ctx.cwd);
  if (!c) {
    ctx.event('diagnostic', {
      diagnostic: {
        severity: 'error',
        code: 'node:tshost',
        message: `no TypeScript compiler is installed for ${ctx.cwd} (typescript in node_modules): add it to the package's devDependencies`,
      },
    });
    return { exec: ctx.exec, status: 'failed', exitCode: 1 };
  }
  if (c instanceof NativeCompiler) return checkCli(ctx, spec, c);
  return checkApi(ctx, spec, c);
}

// program is the project at configPath as the compiler c sees it now: its parsed configuration
// and a builder program made from the last one this host made for it (a check's or a pass's),
// so what did not change is not parsed or checked again, or that last one itself when nothing
// changed (kept). parsed is undefined when the configuration could not be read (configDiags say
// why). With the project's Vue tooling (vt: vue.tooling's) the program is the one its vue-tsc
// reads, the components (*.vue) among its files, and maps their generated code back to them; it
// is a project of its own beside the plain one a `tsc --noEmit` check reads, which never holds a
// component.
//
// With inferred (an editor's inferred project: the member's files no project includes), the
// program is inferred.roots read with the options of the project at configPath (null: none, the
// defaults), JavaScript allowed and unchecked; one per configuration, a project of its own. With
// want, a configuration's files that want refuses build no program (built false). With overlay
// (a file name to the text it reads instead of the disk's, or undefined), the program is of a tree
// that is not on disk: a refactoring's proof makes the tree before the change so (proof.cjs).
function program(c, cwd, configPath, vt, inferred, want, overlay) {
  const ts = c.ts;
  const configDiags = [];
  const parseHost = {
    useCaseSensitiveFileNames: ts.sys.useCaseSensitiveFileNames,
    readDirectory: ts.sys.readDirectory,
    fileExists: ts.sys.fileExists,
    readFile: ts.sys.readFile,
    getCurrentDirectory: () => cwd,
    onUnRecoverableConfigFileDiagnostic: (d) => configDiags.push(d),
  };
  // The host emits nothing, so options that only shape what an emit leaves out are dropped:
  // with them the declaration signatures by which the builder and the pass tell a change of shape
  // would miss an @internal declaration's type, or the documentation a member inherits.
  const projKey = inferred ? (configPath || cwd) + '\0inferred' : vt ? configPath + '\0vue' : configPath;
  let proj = projects.get(projKey);
  if (!proj || proj.compiler !== c || vt && proj.vue.tooling !== vt) {
    proj = { compiler: c, builder: undefined, vue: vt ? vue.project(ts, vt, configPath) : undefined };
    projects.set(projKey, proj);
  }
  const emitless = { noEmit: true, stripInternal: false, removeComments: false };
  let parsed = configPath ? ts.getParsedCommandLineOfConfigFile(configPath, emitless, parseHost,
    undefined, undefined, proj.vue && proj.vue.extraFileExtensions) : { options: Object.assign(defaultInferred(ts), emitless), errors: [] };
  if (!parsed) return { configDiags };
  if (inferred) {
    const options = inferredOptions(parsed.options);
    parsed = { options, fileNames: [...new Set([...inferred.roots, ...stoodFor(c.ts, inferred.roots, options)])], errors: [] };
  } else if (want && !want(parsed)) {
    return { parsed, built: false, configDiags };
  }
  // A component is a root file only where the compiler takes any extension (as tsserver does for
  // files of mixed content).
  if (proj.vue) parsed.options.allowNonTsExtensions = true;
  const warm = proj.builder !== undefined;
  const bucket = c.bucket(parsed.options);
  const host = ts.createCompilerHost(parsed.options);
  host.getCurrentDirectory = () => cwd;
  host.getSourceFile = (fileName, settings, onError) => {
    const text = overlay && overlay(fileName);
    if (text === undefined) return c.sourceFile(bucket, fileName, settings, onError);
    const was = old && old.getSourceFile(fileName);
    if (was && was.text === text) return was;
    const sf = ts.createSourceFile(fileName, text, settings, false);
    sf.version = hash(text);
    return sf;
  };
  host.createHash = hash;
  const configFileDiags = ts.getConfigFileParsingDiagnostics(parsed);
  const old = proj.builder && proj.builder.getProgram();
  // An older compiler (3.9) marks a program that another was made from, and asserts that none is made
  // from it again; here one is, when the other had nothing new and was dropped.
  if (old && old.structureIsReused) old.structureIsReused = 0;
  // An import that found no module is looked for again once a build has written what would answer it.
  if (old) {
    const now = new Set([...proj.unresolved].filter(([, waits]) => waits.some((f) => stampOf(f) !== null)).map(([p]) => p));
    // Before TypeScript 5 the compiler asks by the second name.
    if (now.size > 0) host.hasInvalidatedResolutions = host.hasInvalidatedResolution = (p) => now.has(p);
  }
  const next = (proj.vue ? proj.vue.createProgram : ts.createProgram)({
    rootNames: parsed.fileNames, options: parsed.options, host, oldProgram: old,
    configFileParsingDiagnostics: configFileDiags, projectReferences: parsed.projectReferences,
  });
  // Nothing changed: the last program stays, with its checker and what it has checked (a pass
  // after the build's check reads the types the check resolved, not a second checker's).
  if (old && same(old, next, configFileDiags)) return { parsed, proj, builder: proj.builder, warm, kept: true, built: true, configDiags };
  // The first program of the project is where the shapes noted until the first pass start from:
  // that pass may take the facts jkd holds of it (facts.cjs, seed) rather than read every file.
  // Kept of it until then: its identity, its source files (those changed since are the only ones
  // no later program shares) and where each file's imports resolve.
  if (!old && !proj.facts) proj.first = firstOf(c, proj, next, cwd);
  const shapes = old ? noteShapes(ts, proj, old, next, host) : undefined;
  const builder = ts.createSemanticDiagnosticsBuilderProgram(next, host, proj.builder, configFileDiags);
  proj.builder = builder;
  proj.host = host;
  proj.unresolved = unresolved(next, new Sources(path.parse(cwd).root));
  return { parsed, proj, builder, warm, kept: false, built: true, configDiags, shapes };
}

// projectOf is what this host keeps of the project at configPath with the compiler c (its last
// builder program, a check's or a pass's, and that builder's compiler host), undefined when it
// holds no program of it.
function projectOf(c, configPath) {
  const proj = projects.get(configPath);
  return proj && proj.compiler === c && proj.builder ? proj : undefined;
}

// inferredOptions are a project's options as an inferred program of the files it does not include
// reads them: its module resolution, paths, libraries and types, JavaScript allowed (a loose
// script is a root) and not checked unless the file asks (// @ts-check), none of the project's
// lint (an implicit any, an unused name, a missing return: an editor's inferred project reports
// none of them, and they leave every name bound), and nothing that ties the files to the
// configuration's own list (composite, a root directory).
function inferredOptions(o) {
  const out = Object.assign({}, o, {
    allowJs: true, checkJs: false, noEmit: true,
    noImplicitAny: false, noUnusedLocals: false, noUnusedParameters: false, noImplicitReturns: false,
  });
  for (const k of ['configFile', 'configFilePath', 'composite', 'rootDir', 'tsBuildInfoFile', 'incremental', 'declaration', 'declarationMap', 'emitDeclarationOnly', 'outFile']) delete out[k];
  return out;
}

// defaultInferred are the options of an inferred program with no configuration to read: as an
// editor infers them for loose files, modules resolved as a bundler resolves them.
function defaultInferred(ts) {
  const MRK = ts.ModuleResolutionKind;
  const bundler = MRK.Bundler !== undefined;
  return {
    allowJs: true, checkJs: false, target: ts.ScriptTarget.ESNext, jsx: ts.JsxEmit.Preserve,
    module: bundler ? ts.ModuleKind.ESNext : ts.ModuleKind.CommonJS, moduleResolution: bundler ? MRK.Bundler : MRK.NodeJs,
    allowSyntheticDefaultImports: true, esModuleInterop: true, resolveJsonModule: true, skipLibCheck: true,
    allowImportingTsExtensions: bundler, maxNodeModuleJsDepth: 0,
  };
}

// noteShapes gives each file of the last program (old) that changed in next its declaration
// signature in old: the hash of the declaration file the compiler would emit for it, with that
// emit's errors, as TypeScript's builder computes a file's shape; computed while old and its
// checker are at hand. It is the builder's last signature of the file (a builder made with no last
// state, as after a cold check, stores a file's text hash instead, so its first edit would look
// like a change of shape and its importers' importers would all be checked again: 3,032 of
// typeorm's 3,587 files for one statement in a function's body), and the facts pass's word on
// what the file exposed (proj.shapes, the first since the last pass).
//
// Where a changed file's signature changed (or the file is gone), it follows the change through
// the files importing it (the builder's map of who imports whom in old), each of which the facts
// pass reads again (proj.reach): a file whose own signature changed, or whose declaration file
// names a file the change reached, hands the change on to its importers; one whose declaration
// file is the same and names none of them exposes nothing of it, so the files importing it read
// nothing of the change through it (what they read of its exports is that declaration file). Each
// file visited starts in the builder from its signature in old, so the builder, which compares the
// signature it keeps, follows the change as far as it reaches and no further.
//
// Only with a compiler that has the builder's signature (its BuilderState, and the builder's state
// on the builder program, as TypeScript 5 and 6 have them); otherwise nothing is noted, and the
// pass reads every file importing a changed one at any depth. A signature that cannot be computed
// makes the pass do the same (proj.reach is false until the pass).
//
// It answers the files this change can reach (files: their resolved paths, the changed files
// among them), the set a refactoring's proof checks again (proof.cjs), or whole when it could not
// follow the change, and every file may read it.
function noteShapes(ts, proj, old, next, host) {
  const bs = ts.BuilderState;
  const state = proj.builder.state;
  const infos = state && state.fileInfos;
  if (!bs || typeof bs.computeDtsSignature !== 'function' || typeof ts.computeSignatureWithDiagnostics !== 'function' || !(infos instanceof Map)) {
    proj.reach = false;
    return { whole: true };
  }
  const sigOf = (program, sf) => {
    let sig;
    try {
      bs.computeDtsSignature(program, sf, undefined, host, (s) => {
        sig = s;
      });
    } catch {
      sig = undefined;
    }
    return sig;
  };
  // dtsIn is sf's declaration file in program and its signature, from one emit.
  const dtsIn = (program, sf) => {
    let out;
    try {
      program.emit(sf, (fileName, text, _bom, _onError, _files, data) => {
        out = { text, sig: ts.computeSignatureWithDiagnostics(program, sf, text, host, data) };
      }, undefined, 2 /* EmitOnly.BuilderSignature */, undefined, true);
    } catch {
      out = undefined;
    }
    return out;
  };
  // names is whether a declaration file of sf names a module that resolves to one of paths.
  const options = next.getCompilerOptions();
  const names = (text, sf, paths) => {
    for (const f of ts.preProcessFile(text, true, true).importedFiles) {
      let r;
      try {
        r = ts.resolveModuleName(f.fileName, sf.fileName, options, host, undefined, undefined, sf.impliedNodeFormat).resolvedModule;
      } catch {
        return true;
      }
      const target = r && next.getSourceFile(r.resolvedFileName);
      if (target && paths.has(target.resolvedPath)) return true;
    }
    return false;
  };
  const importers = (p) => (state.referencedMap && typeof bs.getReferencedByPaths === 'function' ? bs.getReferencedByPaths(state, p) : []);
  proj.shapes = proj.shapes || new Map();
  if (proj.reach === undefined) proj.reach = new Set();
  const reach = proj.reach;
  const reached = new Set();
  const memo = new Map();
  const queue = [];
  let lost = !state.referencedMap || typeof bs.getReferencedByPaths !== 'function';
  for (const sf of old.getSourceFiles()) {
    if (sf.isDeclarationFile || next.getSourceFileByPath(sf.resolvedPath) === sf) continue;
    if (old.isSourceFileFromExternalLibrary(sf) || old.isSourceFileDefaultLibrary(sf)) continue;
    const sig = sigOf(old, sf);
    const info = infos.get(sf.resolvedPath);
    if (info && sig !== undefined) info.signature = sig;
    if (!proj.shapes.has(fileKey(sf))) proj.shapes.set(fileKey(sf), sig);
    const now = next.getSourceFileByPath(sf.resolvedPath);
    if (!now) {
      reached.add(sf.resolvedPath);
      queue.push(...importers(sf.resolvedPath));
    } else {
      memo.set(sf.resolvedPath, { sig, d: dtsIn(next, now) });
      queue.push(sf.resolvedPath);
    }
  }
  // A file is weighed again each time a file it imports is reached, until it is reached itself.
  while (queue.length > 0) {
    const p = queue.pop();
    if (reached.has(p)) continue;
    const info = infos.get(p);
    const was = old.getSourceFileByPath(p);
    const now = next.getSourceFileByPath(p);
    if (!info || !was || !now || was.isDeclarationFile) continue;
    let m = memo.get(p);
    if (!m) {
      if (reach) reach.add(fileKey(now));
      const sig = info.signature !== undefined && info.signature !== info.version ? info.signature : sigOf(old, was);
      if (sig !== undefined) info.signature = sig;
      m = { sig, d: dtsIn(next, now) };
      memo.set(p, m);
    }
    if (m.sig === undefined || m.d === undefined) {
      proj.reach = false;
      lost = true;
      continue;
    }
    if (m.d.sig !== m.sig || names(m.d.text, now, reached)) {
      reached.add(p);
      queue.push(...importers(p));
    }
  }
  return lost ? { whole: true } : { files: new Set(memo.keys()) };
}

// dtsOf is the facts pass's view of the declaration signatures (facts.cjs, dts): undefined when
// the compiler has none. reach is the files a change of shape reached since the last pass
// (noteShapes), or undefined when the pass must follow it through every importer itself.
function dtsOf(ts, proj, builder) {
  const bs = ts.BuilderState;
  const shapes = proj.shapes || new Map();
  const reach = proj.reach || undefined;
  proj.shapes = new Map();
  proj.reach = undefined;
  if (!bs || typeof bs.computeDtsSignature !== 'function' || !proj.host) return undefined;
  return {
    before: shapes,
    reach,
    now: (sf) => {
      let sig;
      try {
        bs.computeDtsSignature(builder.getProgram(), sf, undefined, proj.host, (s) => {
          sig = s;
        });
      } catch {
        sig = undefined;
      }
      return sig;
    },
  };
}

// same is whether the program next is the program old again: the same root names, options and
// references, and the same source files (the host's cache hands back a file's source file while
// it is unchanged, so an edit, a new file or a changed resolution gives a different list).
function same(old, next, configFileDiags) {
  if (configFileDiags.length > 0 || old.getConfigFileParsingDiagnostics().length > 0) return false;
  const a = old.getSourceFiles();
  const b = next.getSourceFiles();
  if (a.length !== b.length || a.some((sf, i) => sf !== b[i])) return false;
  const ra = old.getRootFileNames();
  const rb = next.getRootFileNames();
  if (ra.length !== rb.length || ra.some((f, i) => f !== rb[i])) return false;
  return optionsText(old.getCompilerOptions()) === optionsText(next.getCompilerOptions()) &&
    JSON.stringify(old.getProjectReferences() || []) === JSON.stringify(next.getProjectReferences() || []);
}

// firstOf is what the first pass needs of a project's first program (facts.cjs, seed), or
// undefined when it has no identity (basisOf).
// A failure here costs the first pass its seed, never the check or pass that made the program.
function firstOf(c, proj, program, cwd) {
  try {
    const basis = basisOf(c, proj, program, cwd);
    if (basis === undefined) return undefined;
    return { basis, files: new Set(program.getSourceFiles()), options: optionsKey(program.getCompilerOptions()), resolved: resolvedAll(program) };
  } catch (err) {
    log(`the first program's basis: ${err && err.stack ? err.stack : err}`);
    return undefined;
  }
}

// basisOf is the identity of what the facts of program's files are read from (protocol
// FactBasis): every input a file's facts depend on, so that two programs of equal bases give
// every file the same facts, byte for byte (facts.cjs writes them canonically). It covers this
// host's own code (the extractor), the compiler (its package and version), the options, roots and
// references, every source file the program read (default library and installed declarations
// included) by its path and content hash, and the installed trees' records in the member's
// directory and above it (a dependency's id names its package and version, read from its
// package.json, which the program does not hold); a pass adds the workspace root, from which ids
// name files (rooted). undefined when a file has no content hash (one the host did not read
// itself) or the program was made through the Vue tooling (its generated files and maps are the
// tooling's): no basis is named.
function basisOf(c, proj, program, cwd) {
  if (proj.vue) return undefined;
  const files = [];
  for (const sf of program.getSourceFiles()) {
    if (typeof sf.version !== 'string') return undefined;
    files.push(sf.resolvedPath + '\0' + sf.version);
  }
  files.sort();
  const h = crypto.createHash('sha256');
  h.update([hostCode(), c.root, c.version, optionsText(program.getCompilerOptions()),
    JSON.stringify(program.getRootFileNames()), JSON.stringify(program.getProjectReferences() || []), around(cwd)].join('\0'));
  h.update('\0' + files.join('\n'));
  return h.digest('hex').slice(0, 32);
}

// INSTALLED are the records each package manager keeps of the tree it installed.
const INSTALLED = ['node_modules/.package-lock.json', 'node_modules/.modules.yaml', 'node_modules/.yarn-state.yml',
  'node_modules/.yarn-integrity', 'bun.lock', 'bun.lockb', 'package.json'];

// rooted is a basis (basisOf) of a pass under the workspace root, where the built declarations the
// program holds are traced as read says (sources.cjs).
function rooted(basis, root, read) {
  return basis === undefined ? undefined : crypto.createHash('sha256').update(basis + '\0' + path.resolve(root) + '\0' + read.stamp).digest('hex').slice(0, 32);
}

// around is the content hash of the installed trees' records in cwd and every directory above
// it, where a dependency of the member resolves from.
function around(cwd) {
  const h = crypto.createHash('sha256');
  for (let dir = path.resolve(cwd); ; dir = path.dirname(dir)) {
    for (const f of INSTALLED) {
      let b;
      try {
        b = fs.readFileSync(path.join(dir, f));
      } catch {
        continue;
      }
      h.update(`${dir}/${f}\0${b.length}\0`).update(b);
    }
    if (path.dirname(dir) === dir) break;
  }
  return h.digest('hex');
}

let hostCodeHash;

// hostCode is the hash of this host's own files: another extractor is another basis.
function hostCode() {
  if (hostCodeHash === undefined) {
    const h = crypto.createHash('sha256');
    for (const f of fs.readdirSync(__dirname).filter((n) => n.endsWith('.cjs')).sort()) {
      h.update(f + '\0').update(fs.readFileSync(path.join(__dirname, f))).update('\0');
    }
    hostCodeHash = h.digest('hex');
  }
  return hostCodeHash;
}

// optionsText is compiler options as text, less the parsed configuration file they carry (a new
// object on every parse; its text is what the options already say).
function optionsText(o) {
  return JSON.stringify(Object.keys(o).filter((k) => k !== 'configFile').sort().map((k) => [k, o[k]]));
}

async function checkApi(ctx, spec, c) {
  const ts = c.ts;
  const began = Date.now();
  let configPath = path.resolve(ctx.cwd, spec.project || 'tsconfig.json');
  try {
    if (fs.statSync(configPath).isDirectory()) configPath = path.join(configPath, 'tsconfig.json');
  } catch {
    // tsc says what is missing.
  }
  const { parsed, builder, warm, configDiags } = program(c, ctx.cwd, configPath);
  if (!parsed) return finish(ctx, ts, configDiags, { checked: 0, files: 0, began, warm: false, configPath });

  // As tsc reports them: the configuration's, then syntax; the options' and global ones and the
  // types only when the syntax is clean.
  const files = builder.getSourceFiles().length;
  const diags = builder.getConfigFileParsingDiagnostics().slice();
  const before = diags.length;
  diags.push(...builder.getSyntacticDiagnostics());
  let checked = 0;
  if (diags.length === before) {
    diags.push(...builder.getOptionsDiagnostics(), ...builder.getGlobalDiagnostics());
    if (diags.length === before) {
      let yielded = Date.now();
      for (;;) {
        if (ctx.cancelled()) {
          log(`check ${rel(ctx.cwd, configPath)}: cancelled after ${checked} files (${ctx.exec})`);
          return { exec: ctx.exec, status: 'cancelled' };
        }
        const next = builder.getSemanticDiagnosticsOfNextAffectedFile();
        if (!next) break;
        checked += next.affected === builder.getProgram() ? files : 1;
        if (Date.now() - yielded > 20) {
          // Let a cancel, a report or a trim in.
          ctx.event('progress', { done: Math.min(checked, files), total: files });
          await new Promise((r) => setImmediate(r));
          yielded = Date.now();
        }
      }
      diags.push(...builder.getSemanticDiagnostics());
    }
  }
  const res = finish(ctx, ts, diags, { checked, files, began, warm, configPath });
  const reads = outside(ctx.cwd, builder, parsed);
  if (reads.length > 0 && res.status === 'succeeded') res.reads = { files: reads };
  return res;
}

// finish reports diags as jk diagnostics and answers the execution.
function finish(ctx, ts, diags, s) {
  let errors = 0;
  for (const d of ts.sortAndDeduplicateDiagnostics(diags)) {
    const out = toDiagnostic(ts, d);
    if (!out) continue;
    if (out.severity === 'error') errors++;
    ctx.event('diagnostic', { diagnostic: out });
  }
  ctx.event('progress', { done: s.files, total: s.files });
  // The execution's token ends the line: the host runs two at once, and its log reaches jkd's
  // apart from its answers, so the token is what ties a line to the execution it reports.
  log(`check ${rel(ctx.cwd, s.configPath)}: ${s.checked} of ${s.files} files checked (${s.warm ? 'warm' : 'cold'}), ${errors} errors, ${Date.now() - s.began} ms (${ctx.exec})`);
  return errors > 0 ? { exec: ctx.exec, status: 'failed', exitCode: 2 } : { exec: ctx.exec, status: 'succeeded', exitCode: 0 };
}

// toDiagnostic is a TypeScript diagnostic as jk's: errors and warnings, located where the
// compiler locates them; suggestions and messages are not a check's.
function toDiagnostic(ts, d) {
  let severity;
  if (d.category === ts.DiagnosticCategory.Error) severity = 'error';
  else if (d.category === ts.DiagnosticCategory.Warning) severity = 'warning';
  else return null;
  const out = { severity, code: 'tsc', message: ts.flattenDiagnosticMessageText(d.messageText, '\n  ') };
  if (d.file && d.start !== undefined) {
    const s = d.file.getLineAndCharacterOfPosition(d.start);
    const e = d.file.getLineAndCharacterOfPosition(d.start + (d.length || 0));
    out.location = { file: path.resolve(d.file.fileName), line: s.line + 1, col: s.character + 1, endLine: e.line + 1, endCol: e.character + 1 };
  }
  return out;
}

// outside are the files the check read beyond the member's directory and any node_modules (a
// configuration it extends, a sibling's sources through paths): jkd keys the result on them too.
function outside(cwd, builder, parsed) {
  const dir = path.resolve(cwd) + path.sep;
  const seen = new Set();
  const add = (f) => {
    const abs = path.resolve(f);
    if (!abs.startsWith(dir) && !abs.split(path.sep).includes('node_modules')) seen.add(abs);
  };
  for (const sf of builder.getSourceFiles()) add(sf.fileName);
  const cfg = parsed.options.configFile;
  if (cfg) {
    add(cfg.fileName);
    for (const f of cfg.extendedSourceFiles || []) add(f);
  }
  return [...seen].sort();
}

function rel(cwd, p) {
  const r = path.relative(cwd, p);
  return r && !r.startsWith('..') ? r.split(path.sep).join('/') : p;
}

// ---- exact facts

// answerExtract answers one worker/extract: the facts of the member's project (facts.cjs), or
// none with the reason when its compiler has no API or it has no project; the graph keeps the
// syntactic tier's facts for what is not answered. A pass that throws answers an error, so jkd
// counts the pass failed (its answers and jk code status say so, and a later question asks again):
// one line saying what threw and where (passFailure), the whole stack in the log.
async function answerExtract(id, p) {
  const began = Date.now();
  let res;
  try {
    res = await extract(id, p);
  } catch (err) {
    cancelled.delete(id);
    inflight--;
    log(`extract ${p.member}: failed after ${Date.now() - began} ms: ${err && err.stack ? err.stack : err}`);
    replyError(id, PASS_FAILED, passFailure(err, p));
    await new Promise((r) => setImmediate(r));
    return;
  }
  cancelled.delete(id);
  inflight--;
  if (res === null) {
    log(`extract ${p.member}: cancelled`);
    replyError(id, CANCELLED, 'cancelled');
    return;
  }
  const answered = (res.fragments || []).length + (res.same || []).length;
  const programs = res.programs && res.programs.length > 0 ? ` (${res.programs.join(', ')})` : '';
  const seeded = res.seeded ? `, ${res.seeded} held as before` : '';
  const factsMs = res.factsMs !== undefined ? ` (facts ${res.factsMs} ms, affected ${res.affectedMs} ms)` : '';
  log(`extract ${p.member}: ${answered} of ${(p.files || []).length} files (${res.reused || 0} reused${seeded}, ${(res.same || []).length} by digest), ${res.kept ? 'the last program' : 'a new program'}${programs}, ${Date.now() - began} ms${factsMs}`);
  if (res.same && res.same.length === 0) delete res.same;
  const asked = new Set(p.files || []); // jkd sees those change itself
  res.beside = [...(res.beside || [])].filter((f) => !asked.has(f)).sort();
  if (res.beside.length === 0) delete res.beside;
  if (res.bases && res.bases.length === 0) delete res.bases;
  delete res.reused;
  delete res.seeded;
  delete res.factsMs;
  delete res.affectedMs;
  delete res.kept;
  delete res.programs;
  delete res.answered;
  if (res.fragments) replyFragments(id, p.exec, res);
  else reply(id, res);
  // Let a cancel, a report or a trim in before the next request.
  await new Promise((r) => setImmediate(r));
}

// PASS_FAILED is the error code of a pass that threw: JSON-RPC's internal error.
const PASS_FAILED = -32603;

// passFailure is what a pass that threw says, in one line: the error and the function it was in,
// the compiler's failure on the project when its stack was thrown inside the project's TypeScript
// package (throwSite: an import chain of about 12,000 modules overflows TypeScript 6's stack, in
// tsc too), with what shows it outside jk; else the host's own failure.
function passFailure(err, p) {
  const what = err && err.name && err.message ? `${err.name}: ${err.message}` : String(err);
  let c = null;
  try {
    c = compilerFor(p.cwd || process.cwd());
  } catch {
    // no compiler to blame
  }
  const site = throwSite(err && err.stack, c ? c.root : '', __dirname);
  const where = site.fn ? ` in ${site.fn}` : '';
  if (c && site.compiler) {
    return `TypeScript ${c.version}'s compiler failed on ${p.member === '.' ? 'this project' : p.member} (${what}${where}); \`tsc --noEmit\` there shows whether it fails on its own`;
  }
  return `the TypeScript host's exact pass failed (${what}${where})`;
}

async function extract(id, p) {
  const cwd = p.cwd || process.cwd();
  const c = compilerFor(cwd);
  if (c instanceof NativeCompiler && c.session && c.replaced()) return { retire: true };
  if (p.prove || p.moves) {
    const h = { compilerFor, isNative: (c) => c instanceof NativeCompiler, program, nearestConfig, projectOf };
    return p.prove ? proveChange(p, h) : moveEdits(p, h);
  }
  const note = (severity, message) => ({ diagnostics: [{ severity, code: 'node:facts', message }] });
  if (!c) return note('info', `no TypeScript compiler is installed for ${p.member} (typescript in node_modules): its facts stay syntactic`);
  if (c instanceof NativeCompiler && !c.session) {
    return note('warning', `TypeScript ${c.version} exports no compiler API (typescript/sync or typescript/unstable/sync), so the facts of ${p.member} stay syntactic`);
  }
  let configPath = null;
  for (const name of ['tsconfig.json', 'jsconfig.json']) {
    if (fs.existsSync(path.join(cwd, name))) {
      configPath = path.join(cwd, name);
      break;
    }
  }
  if (c instanceof NativeCompiler && !configPath) return note('info', `${p.member} has no tsconfig.json or jsconfig.json: its facts stay syntactic`);
  if (c instanceof NativeCompiler) return withComponents(await extractNative(id, p, c, cwd, configPath), p, `TypeScript ${c.version} is the native compiler, which the Vue tooling cannot read through`);
  let vt = components(p) ? vue.tooling(cwd) : { missing: 'none asked' };
  // open is the project at cfg's program, through the project's Vue tooling when it is asked for
  // components and has it.
  const open = (cfg, want) => timed(() => openOf(cfg, want));
  const openOf = (cfg, want) => {
    if (!vt.missing) {
      try {
        return program(c, cwd, cfg, vt, undefined, want);
      } catch (err) {
        // Tooling this host cannot drive (another major version, say): the components stay
        // syntactic and the rest of the member exact, from the plain program.
        projects.delete(cfg + '\0vue');
        vt = { missing: `the project's Vue tooling (@vue/language-core ${vt.version}) failed: ${err && err.message ? err.message : err}` };
      }
    }
    return program(c, cwd, cfg, undefined, undefined, want);
  };
  const left = new Set((p.files || []).filter((f) => CODE_FILE.test(f)));
  const out = { fragments: [], same: [], diagnostics: [], reused: 0, seeded: 0, read: [], kept: true, programs: [], bases: [], beside: new Set(), factsMs: 0, affectedMs: 0 };
  const held = new Set(); // the files of the programs read (fileKey): none is a loose file
  // take reads the facts of the files left that got's program holds; false when cancelled.
  const take = (got, what) => {
    const { parsed, proj, builder, kept } = got;
    proj.facts = proj.facts || {};
    // The builder reads what changed before a file's errors are asked: a file whose shape changed
    // drops the errors it kept for the files importing it, which the pass then asks afresh. Each
    // affected file is passed over here (its errors are computed when asked, by this pass or the
    // next check), so a pass with no check before it reads no errors an edit made stale. A
    // builder that keeps no file's errors (a host's first program, with no check yet) has none to
    // go stale: on typeorm passing over its 3,587 files took 0.5 s, left to the next check.
    const t0 = Date.now();
    const errs = builder.state && builder.state.semanticDiagnosticsPerFile;
    if (!(errs instanceof Map) || errs.size > 0) while (builder.getSemanticDiagnosticsOfNextAffectedFile(undefined, () => true));
    out.affectedMs += Date.now() - t0;
    const maps = proj.vue ? new vue.Maps(c.ts, proj.vue.generated, proj.vue.tooling.version) : undefined;
    // The first pass of a host that has just started may take what jkd holds of the project's
    // first program (facts.cjs, seed).
    const sources = new Sources(path.resolve(p.root));
    const read = sources.read(builder.getProgram());
    const first = proj.first && Object.assign({}, proj.first, { basis: rooted(proj.first.basis, p.root, read) });
    proj.first = undefined;
    const now = first && first.files.size === builder.getProgram().getSourceFiles().length && builder.getProgram().getSourceFiles().every((sf) => first.files.has(sf))
      ? first.basis : rooted(basisOf(c, proj, builder.getProgram(), cwd), p.root, read);
    const began = Date.now();
    const res = facts(c.ts, c.version, builder, parsed.options, 0, Object.assign({}, p, { files: [...left] }), () => cancelled.has(id), proj.facts, dtsOf(c.ts, proj, builder), maps,
      { id: now, first }, sources, read);
    out.factsMs += Date.now() - began;
    if (!res) return false;
    if (res.basis && res.basis.files.length > 0) out.bases.push(res.basis);
    out.seeded += res.seeded;
    for (const f of res.answered) left.delete(f);
    for (const f of res.beside) out.beside.add(f);
    for (const sf of builder.getProgram().getSourceFiles()) held.add(fileKey(sf));
    out.fragments.push(...res.fragments);
    out.same.push(...res.same);
    out.diagnostics.push(...res.diagnostics);
    out.read.push(...res.read);
    out.reused += res.reused;
    out.kept = out.kept && kept;
    out.programs.push(`${what} ${res.answered.length} in ${got.ms} ms`);
    return true;
  };
  const root = configPath ? open(configPath) : null;
  if (root && !root.parsed) {
    const ds = root.configDiags.map((d) => c.ts.flattenDiagnosticMessageText(d.messageText, '\n  '));
    return note('warning', `${rel(cwd, configPath)} could not be read, so the facts of ${p.member} stay syntactic: ${ds.join('; ')}`);
  }
  // project reads the files left of the project at cfg and of those it references, depth first,
  // each once; a project other than the member's builds a program only when it includes a file
  // left, as an editor opens a project for a file it includes.
  const opened = new Set();
  const project = (cfg, got) => {
    if (opened.has(cfg)) return true;
    opened.add(cfg);
    if (left.size === 0) return true;
    if (!got) {
      if (!fs.existsSync(cfg)) return true;
      got = open(cfg, (parsed) => parsed.fileNames.some((f) => left.has(rel(p.root, path.resolve(cwd, f)))));
      if (!got.parsed) {
        const ds = got.configDiags.map((d) => c.ts.flattenDiagnosticMessageText(d.messageText, '\n  '));
        out.diagnostics.push({ severity: 'warning', code: 'node:facts', message: `${rel(p.root, cfg)} could not be read, so the files only it includes stay syntactic: ${ds.join('; ')}` });
        return true;
      }
    }
    if (got.built && !take(got, rel(p.root, cfg))) return false;
    for (const ref of got.parsed.projectReferences || []) {
      if (!project(c.ts.resolveProjectReferencePath(ref), undefined)) return false;
    }
    return true;
  };
  if (root && !project(configPath, root)) return null;
  // The nearest project of each file left, then an inferred program per nearest configuration
  // of what no project includes (components need their project's tooling: they stay unread).
  for (const f of [...left]) {
    const cfg = nearestConfig(path.join(p.root, f), cwd);
    if (cfg && left.has(f) && !project(cfg, undefined)) return null;
  }
  const loose = new Map();
  for (const f of left) {
    const abs = path.join(p.root, f);
    // A file a program holds that it did not answer changed since the program read it: the next
    // pass reads it there.
    if (f.endsWith('.vue') || held.has(fileKey({ fileName: abs })) || !fs.existsSync(abs)) continue;
    const cfg = nearestConfig(abs, cwd) || configPath;
    if (!loose.has(cfg)) loose.set(cfg, []);
    loose.get(cfg).push(abs);
  }
  for (const [cfg, roots] of loose) {
    const got = timed(() => program(c, cwd, cfg, undefined, { roots: roots.sort() }));
    if (!got.parsed) continue; // its project's configuration could not be read: said above
    if (!take(got, `inferred ${cfg ? rel(p.root, cfg) : p.member}`)) return null;
  }
  return withComponents(out, p, vt.missing, root && root.proj.vue && root.proj.vue.tooling.version);
}

// timed is f's answer, a program (host.cjs, program), with the milliseconds it took to make (ms).
function timed(f) {
  const began = Date.now();
  const got = f();
  got.ms = Date.now() - began;
  return got;
}

// nearestConfig is the tsconfig.json, else jsconfig.json, nearest above file, no higher than the
// member's directory cwd; null when none.
function nearestConfig(file, cwd) {
  const top = path.resolve(cwd);
  for (let dir = path.dirname(path.resolve(file)); ; dir = path.dirname(dir)) {
    for (const name of ['tsconfig.json', 'jsconfig.json']) {
      const f = path.join(dir, name);
      if (fs.existsSync(f)) return f;
    }
    if (dir === top || !dir.startsWith(top + path.sep)) return null;
  }
}

// components says whether a pass asks for a component (*.vue).
function components(p) {
  return (p.files || []).some((f) => f.endsWith('.vue'));
}

// withComponents adds to a pass's answer res what it says of the components it was asked for:
// those it read none of keep the syntactic tier's facts, and why (no tooling: missing), as one
// note; nothing when it read them all, or was asked none.
function withComponents(res, p, missing, version) {
  if (!res || !components(p)) return res;
  const asked = p.files.filter((f) => f.endsWith('.vue'));
  const read = new Set(res.read || []);
  delete res.read;
  const unread = asked.filter((f) => !read.has(f));
  if (unread.length === 0) return res;
  let why = missing;
  if (!why) why = version ? `the tsconfig project does not include them (Vue tooling ${version})` : 'they are outside the tsconfig project';
  res.diagnostics = (res.diagnostics || []).concat([{
    severity: 'info', code: 'node:facts',
    message: `${unread.length} of ${asked.length} Vue components of ${p.member} keep syntactic facts (script blocks only, no template): ${why}`,
  }]);
  return res;
}

// extractNative answers a pass from the native compiler's API: a snapshot of the project that
// has read what changed since the last, then the same facts.
async function extractNative(id, p, c, cwd, configPath) {
  const mods = await c.session.load();
  try {
    c.session.step();
    const got = c.session.project(cwd, configPath);
    if (!got) {
      return { diagnostics: [{ severity: 'warning', code: 'node:facts', message: `TypeScript ${c.version} opened no project from ${rel(cwd, configPath)}, so the facts of ${p.member} stay syntactic` }] };
    }
    let proj = projects.get(configPath);
    if (!proj || proj.compiler !== c) {
      proj = { compiler: c, builder: undefined };
      projects.set(configPath, proj);
    }
    proj.facts = proj.facts || {};
    const v = native.view(mods, c.version, got.proj);
    const sources = new Sources(path.resolve(p.root));
    // Each file is a step: the bound is on one file's questions, not on the whole project's.
    const res = facts(v.ts, c.version, v.builder, v.options, got.epoch, p, () => {
      c.session.step();
      return cancelled.has(id);
    }, proj.facts, undefined, undefined, undefined, sources, sources.read(v.builder.getProgram()));
    if (res) {
      res.kept = got.kept;
      c.session.awaits(configPath, res.awaited);
      delete res.awaited;
    }
    return res;
  } catch (err) {
    if (!c.session.stopped()) throw err;
    // The watchdog stopped a compiler that did not answer: the session goes, the next pass opens
    // a new one, and this member's facts stay syntactic.
    c.session.close();
    projects.delete(configPath);
    return { diagnostics: [{ severity: 'warning', code: 'node:facts', message: `TypeScript ${c.version}'s compiler API did not answer within ${Math.round(native.boundMs / 1000)} s, so its process was stopped and the facts of ${p.member} stay syntactic` }] };
  } finally {
    c.session.rest();
  }
}

// checkCli runs the native tsc for one check and reads its errors.
function checkCli(ctx, spec, c) {
  const began = Date.now();
  const args = [c.bin, '--noEmit', '--pretty', 'false'];
  if (spec.project) args.push('-p', spec.project);
  return new Promise((resolve) => {
    const child = cp.spawn(process.execPath, args, { cwd: ctx.cwd, env: ctx.env, stdio: ['ignore', 'pipe', 'pipe'], windowsHide: true });
    let errors = 0;
    let pending = null;
    const flush = () => {
      if (pending) ctx.event('diagnostic', { diagnostic: pending });
      pending = null;
    };
    const line = (l) => {
      const m = /^(.+)\((\d+),(\d+)\): (error|warning) TS\d+: (.*)$/.exec(l);
      if (m) {
        flush();
        if (m[4] === 'error') errors++;
        pending = { severity: m[4], code: 'tsc', message: m[5], location: { file: path.resolve(ctx.cwd, m[1]), line: +m[2], col: +m[3] } };
      } else if (pending && /^\s/.test(l) && l.trim()) {
        pending.message += '\n  ' + l.trim();
      } else if (l.trim()) {
        flush();
        const g = /^(error|warning) TS\d+: (.*)$/.exec(l);
        if (g) {
          if (g[1] === 'error') errors++;
          pending = { severity: g[1], code: 'tsc', message: g[2] };
        } else {
          ctx.event('output', { stream: 'stdout', line: l });
        }
      }
    };
    let rest = '';
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', (d) => {
      rest += d;
      const lines = rest.split(/\r?\n/);
      rest = lines.pop();
      lines.forEach(line);
    });
    child.stderr.setEncoding('utf8');
    child.stderr.on('data', (d) => d.split(/\r?\n/).filter((l) => l.trim()).forEach((l) => ctx.event('output', { stream: 'stderr', line: l })));
    const poll = setInterval(() => {
      if (ctx.cancelled()) child.kill();
    }, 50);
    child.on('close', (code) => {
      clearInterval(poll);
      if (rest) line(rest);
      flush();
      log(`check ${spec.project || 'tsconfig.json'}: tsc ${c.version} run (the native compiler), ${errors} errors, ${Date.now() - began} ms`);
      if (ctx.cancelled()) return resolve({ exec: ctx.exec, status: 'cancelled' });
      const exitCode = code === null ? 1 : code;
      resolve({ exec: ctx.exec, status: exitCode === 0 ? 'succeeded' : 'failed', exitCode });
    });
  });
}
