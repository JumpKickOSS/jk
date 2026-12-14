'use strict';
// jk's TypeScript host: the edits a file move needs (worker/extract with moves; protocol
// ExtractParams.Moves). The TypeScript language service answers them, as an editor's "update
// imports on file move" does: getEditsForFileRename over the program a check or a pass of the
// project keeps warm, for the member's project, every project it references and the nearest
// project of each moved file. It rewrites every specifier that resolves to a moved file (static
// imports and exports, import(), require, type-only imports, triple-slash references, tsconfig
// paths aliases kept as aliases where the new location is still under one, each specifier with
// or without its extension as written) and the moved file's own relative specifiers, and a
// project's files, include and exclude lists. Components (*.vue) are not in those programs: the
// specifiers of their script blocks, and the specifiers naming a moved component, are rewritten
// here the same way, each resolved as the compiler resolves it.
//
// The answer is edits by workspace path, line and byte column, each with the text it replaces,
// so jkd refuses to write over a file that changed since.

const fs = require('node:fs');
const path = require('node:path');

// moveEdits answers p (p.moves: workspace-relative from and to) through the host's own functions
// h: compilerFor, isNative, program, nearestConfig.
function moveEdits(p, h) {
  const cwd = p.cwd || process.cwd();
  const root = p.root;
  const fail = (message) => ({ diagnostics: [{ severity: 'error', code: 'node:move', message }] });
  const c = h.compilerFor(cwd);
  if (!c) return fail(`no TypeScript compiler is installed for ${p.member} (typescript in node_modules) to say what the move edits; install it, or move the file by hand`);
  if (h.isNative(c)) return fail(`TypeScript ${c.version} is the native compiler, whose API gives no edits for a file move; move the file by hand`);
  const ts = c.ts;
  if (typeof ts.getEditsForFileRename !== 'function' || !ts.formatting || typeof ts.formatting.getFormatContext !== 'function') {
    return fail(`TypeScript ${c.version} does not expose the edits of a file move; move the file by hand`);
  }
  const slash = (f) => f.split(path.sep).join('/');
  const canon = (f) => (ts.sys.useCaseSensitiveFileNames ? slash(f) : slash(f).toLowerCase());
  const moves = (p.moves || []).map((m) => ({ from: slash(path.resolve(root, m.from)), to: slash(path.resolve(root, m.to)) }));
  // moved is where file f (absolute) is after the moves; undefined when it does not move.
  const moved = (f) => {
    const k = canon(f);
    for (const m of moves) {
      const from = canon(m.from);
      if (k === from) return m.to;
      if (k.startsWith(from + '/')) return m.to + slash(f).slice(m.from.length);
    }
    return undefined;
  };
  const configs = [];
  const add = (cfg) => {
    if (cfg && fs.existsSync(cfg) && !configs.some((x) => canon(x) === canon(cfg))) configs.push(cfg);
  };
  for (const name of ['tsconfig.json', 'jsconfig.json']) {
    if (fs.existsSync(path.join(cwd, name))) {
      add(path.join(cwd, name));
      break;
    }
  }
  for (const m of moves) {
    const isDir = fs.existsSync(m.from) && fs.statSync(m.from).isDirectory();
    add(h.nearestConfig(isDir ? path.join(m.from, 'index.ts') : m.from, cwd));
  }
  if (configs.length === 0) return fail(`${p.member} has no tsconfig.json or jsconfig.json, so no program says what imports the file; move it by hand`);

  const out = new Map(); // file\0start\0end -> edit
  const conflicts = [];
  const texts = new Map();
  const edit = (file, text, start, end, newText) => {
    const r = path.relative(root, file);
    if (!r || r.startsWith('..') || path.isAbsolute(r) || /(^|[\\/])node_modules[\\/]/.test(r)) return;
    const key = `${canon(file)}\0${start}\0${end}`;
    const had = out.get(key);
    if (had) {
      if (had.new !== newText) conflicts.push(`${slash(r)}: ${JSON.stringify(had.new)} or ${JSON.stringify(newText)}`);
      return;
    }
    const a = at(text, start);
    const b = at(text, end);
    out.set(key, { path: slash(r), line: a.line, col: a.col, endLine: b.line, endCol: b.col, old: text.slice(start, end), new: newText });
  };
  const textOf = (prog, f) => {
    const sf = prog.getSourceFile(f);
    if (sf) return sf.text;
    const cfg = prog.getCompilerOptions().configFile;
    if (cfg && canon(cfg.fileName) === canon(f)) return cfg.text;
    if (!texts.has(f)) texts.set(f, fs.readFileSync(f, 'utf8'));
    return texts.get(f);
  };
  const programs = [];
  const projs = [];
  for (let i = 0; i < configs.length; i++) {
    const got = h.program(c, cwd, configs[i]);
    if (!got.parsed) {
      const ds = got.configDiags.map((d) => ts.flattenDiagnosticMessageText(d.messageText, '\n  '));
      return fail(`${slash(path.relative(root, configs[i]))} could not be read, so what imports the file is unknown: ${ds.join('; ')}`);
    }
    for (const ref of got.parsed.projectReferences || []) add(ts.resolveProjectReferencePath(ref));
    if (!got.builder) continue;
    const prog = got.builder.getProgram();
    programs.push(prog);
    projs.push({ cfg: configs[i], builder: got.builder });
    const host = serviceHost(ts, cwd, prog, got.proj && got.proj.host);
    const fmt = ts.formatting.getFormatContext(ts.getDefaultFormatCodeSettings('\n'), host);
    for (const m of moves) {
      for (const fc of ts.getEditsForFileRename(prog, m.from, m.to, host, fmt, {}, undefined)) {
        const text = textOf(prog, fc.fileName);
        for (const tc of fc.textChanges) {
          const start = tc.span.start;
          const end = start + tc.span.length;
          edit(fc.fileName, text, start, end, asWritten(text.slice(start, end), tc.newText));
        }
      }
    }
  }
  const options = programs.length > 0 ? programs[0].getCompilerOptions() : {};
  const resolve = (spec, from) => {
    const r = ts.resolveModuleName(spec, from, options, ts.sys);
    if (r && r.resolvedModule && r.resolvedModule.resolvedFileName) return slash(r.resolvedModule.resolvedFileName);
    const f = slash(path.resolve(path.dirname(from), spec));
    return fs.existsSync(f) && fs.statSync(f).isFile() ? f : undefined;
  };
  // rewrite edits the relative specifiers specs ({text, start, end}) of the file f (its content
  // text) whose target or whose file moves; only targets onlyIf takes.
  const rewrite = (f, text, specs, onlyIf) => {
    const fNew = moved(f) || slash(f);
    for (const s of specs) {
      const relative = s.text.startsWith('.');
      const target = resolve(s.text, f);
      if (!target || (onlyIf && !onlyIf(target))) continue;
      const tNew = moved(target) || target;
      if (fNew === slash(f) && tNew === target) continue;
      if (!relative && tNew === target) continue; // a bare specifier does not depend on where its file is
      const spec = relative ? respell(s.text, path.dirname(f), target, path.dirname(fNew), tNew) : realias(s.text, target, tNew, path.dirname(fNew));
      if (spec !== undefined && spec !== s.text) edit(f, text, s.start, s.end, spec);
    }
  };
  // A component's script blocks.
  for (const f of components(cwd)) {
    const text = fs.readFileSync(f, 'utf8');
    rewrite(f, text, scriptSpecifiers(text));
  }
  // The importers of a moved file no program resolves (a component, which a shim declares as an
  // ambient module, so the language service leaves its importers alone).
  const sourceExt = /\.(d\.)?[cm]?[jt]sx?$/;
  const movesOther = moves.some((m) => !sourceExt.test(m.from));
  if (movesOther) {
    const seen = new Set();
    for (const prog of programs) {
      for (const sf of prog.getSourceFiles()) {
        if (seen.has(sf.fileName) || /\/node_modules\//.test(sf.fileName) || sf.isDeclarationFile) continue;
        seen.add(sf.fileName);
        // An import the compiler made (tslib's, under importHelpers) has no place in the text.
        const specs = (sf.imports || []).filter((lit) => lit.pos >= 0 && lit.end >= 0).map((lit) => ({ text: lit.text, start: lit.getStart(sf) + 1, end: lit.end - 1 }));
        rewrite(sf.fileName, sf.text, specs, (t) => !sourceExt.test(t) && moved(t) !== undefined);
      }
    }
  }
  if (conflicts.length > 0) return fail(`the projects disagree on what the move edits (${conflicts.slice(0, 3).join('; ')}); move the file by hand`);
  const edits = [...out.values()];
  kept = { key: moveKey(p), compiler: c, cwd, ...before(ts, projs, edits.map((e) => slash(path.resolve(root, e.path))), moved, canon) };
  return { edits };
}

// ---- the proof of a move

// kept is what the last moveEdits kept of the tree before its move, for the proof that follows it
// (moveProof): its key (the root and the moves), the compiler, and before's answer.
let kept = null;

function moveKey(p) {
  return JSON.stringify([p.root, p.member, p.moves]);
}

// before is what a move's proof compares the moved tree with, from each project's program (projs:
// {cfg, builder}) before the move: every file's imports, by the path it has after the move, each
// the module it resolves to (also by its path after the move; null for none); and the errors of
// the files the move changes (the edited files, and the moved ones), by the path after. Files and
// imports are keyed canonically (lower case where the compiler compares names without case, as on
// macOS and Windows), so a key is never a path to show: names spells each key as the program did.
// edited are the edited files' absolute paths. unknown says why no proof can be given: a file the move
// changes that no project's program holds (a component, a file no project includes), or a
// compiler that does not say what an import resolves to.
function before(ts, projs, edited, moved, canon) {
  const out = { projects: [], names: new Map(), unknown: '' };
  const key = (f) => {
    const at = moved(f) || f;
    const k = canon(at);
    if (!out.names.has(k)) out.names.set(k, at);
    return k;
  };
  const held = new Set();
  const configs = new Set();
  for (const { cfg, builder } of projs) {
    const prog = builder.getProgram();
    configs.add(canon(cfg));
    const files = new Map();
    for (const sf of prog.getSourceFiles()) {
      if (/\/node_modules\//.test(sf.fileName)) continue;
      held.add(canon(sf.fileName));
      const ts2 = importsOf(prog, sf);
      if (ts2 === undefined) {
        out.unknown = 'this TypeScript does not say what an import resolves to';
        return out;
      }
      files.set(key(sf.fileName), ts2.map((t) => (t === null ? null : key(t))));
    }
    const focus = new Map(); // canon(path after) -> {path after, errors before}
    for (const sf of prog.getSourceFiles()) {
      const k = canon(sf.fileName);
      if (/\/node_modules\//.test(sf.fileName) || !(edited.some((f) => canon(f) === k) || moved(sf.fileName) !== undefined)) continue;
      const at = moved(sf.fileName) || sf.fileName;
      focus.set(canon(at), { path: at, errors: errorsOf(ts, builder, sf) });
    }
    out.projects.push({ cfg, files, focus, options: prog.getOptionsDiagnostics().length });
  }
  for (const f of edited) {
    if (!held.has(canon(f)) && !configs.has(canon(f))) {
      out.unknown = `${path.basename(f)} is in no project's program the host holds`;
      return out;
    }
  }
  return out;
}

// importsOf is the module each import of sf resolves to in prog (its file name; null for none),
// in the order the file holds them; undefined when prog does not say. An import the compiler made
// (tslib's) is left out.
function importsOf(prog, sf) {
  const out = [];
  for (const lit of sf.imports || []) {
    if (lit.pos < 0 || lit.end < 0) continue;
    let r;
    if (typeof prog.getResolvedModuleFromModuleSpecifier === 'function') {
      r = prog.getResolvedModuleFromModuleSpecifier(lit, sf);
    } else if (typeof prog.getResolvedModule === 'function') {
      r = prog.getResolvedModule(sf, lit.text, prog.getModeForUsageLocation(sf, lit));
    } else {
      return undefined;
    }
    out.push(r && r.resolvedModule && r.resolvedModule.resolvedFileName ? r.resolvedModule.resolvedFileName : null);
  }
  return out;
}

// errorsOf are sf's errors in builder's program, each "code:line" (a move's edits change no line,
// and a message may name a path the move changed), with its message.
function errorsOf(ts, builder, sf) {
  const ds = builder.getSyntacticDiagnostics(sf).concat(builder.getSemanticDiagnostics(sf));
  return ds
    .filter((d) => d.category === ts.DiagnosticCategory.Error)
    .map((d) => ({ key: `${d.code}:${d.start === undefined ? 0 : sf.getLineAndCharacterOfPosition(d.start).line + 1}`, text: ts.flattenDiagnosticMessageText(d.messageText, ' ') }));
}

// moveProof answers p (moves and prove) once the moves and their edits are written: proven when,
// in every project's program, every file's every import resolves to the module it did before
// (moved with the move), the project holds the same files, and each file the move changed has no
// error it had not before; refuted, saying where, when not; unknown when this host kept nothing
// of the tree before these moves, or cannot tell.
function moveProof(p, h) {
  const k = kept;
  kept = null;
  const answer = (verdict, fields) => ({ moveProof: Object.assign({ verdict }, fields) });
  if (!k || k.key !== moveKey(p)) return answer('unknown', { why: 'the host keeps nothing of the tree before this move' });
  if (k.unknown) return answer('unknown', { why: k.unknown });
  const c = h.compilerFor(k.cwd);
  if (c !== k.compiler) return answer('unknown', { why: 'the project\'s TypeScript changed since the move was planned' });
  const ts = c.ts;
  const root = p.root;
  const canon = (f) => (ts.sys.useCaseSensitiveFileNames ? f.split(path.sep).join('/') : f.split(path.sep).join('/').toLowerCase());
  const rel = (f) => path.relative(root, f).split(path.sep).join('/');
  // spelled is a canonical key of the tree before (b.files, its imports) as its program spelled it.
  const spelled = (key) => rel(k.names.get(key) || key);
  const refuted = (why) => answer('refuted', { why });
  let imports = 0;
  let checked = 0;
  for (const b of k.projects) {
    const got = h.program(c, k.cwd, b.cfg);
    if (!got.parsed || !got.builder) return refuted(`${rel(b.cfg)} could not be read`);
    const prog = got.builder.getProgram();
    if (prog.getOptionsDiagnostics().length > b.options) return refuted(`${rel(b.cfg)} has a problem it did not have`);
    const now = new Map();
    const names = new Map();
    for (const sf of prog.getSourceFiles()) {
      if (/\/node_modules\//.test(sf.fileName)) continue;
      now.set(canon(sf.fileName), importsOf(prog, sf));
      names.set(canon(sf.fileName), sf.fileName);
    }
    for (const f of b.files.keys()) if (!now.has(f)) return refuted(`${spelled(f)} is no longer in ${rel(b.cfg)}'s program`);
    for (const [f, targets] of now) {
      const was = b.files.get(f);
      if (!was) return refuted(`${rel(names.get(f))} is in ${rel(b.cfg)}'s program, which it was not`);
      const is = targets.map((t) => (t === null ? null : canon(t)));
      if (is.length !== was.length) return refuted(`${rel(names.get(f))} has ${is.length} imports, ${was.length} before`);
      for (let i = 0; i < is.length; i++) {
        if (is[i] !== was[i]) {
          return refuted(`an import in ${rel(names.get(f))} resolves to ${targets[i] ? rel(targets[i]) : 'nothing'}, where it resolved to ${was[i] ? spelled(was[i]) : 'nothing'}`);
        }
      }
      imports += is.length;
    }
    for (const { path: at, errors } of b.focus.values()) {
      const sf = prog.getSourceFile(at);
      if (!sf) return refuted(`${rel(at)} is not in ${rel(b.cfg)}'s program`);
      const left = errors.map((e) => e.key);
      for (const e of errorsOf(ts, got.builder, sf)) {
        const i = left.indexOf(e.key);
        if (i < 0) return refuted(`${rel(at)}:${e.key.split(':')[1]} has an error it did not have: ${e.text}`);
        left.splice(i, 1);
      }
      checked++;
    }
  }
  return answer('proven', { said: `the TypeScript host re-resolved all ${imports} imports as before and type-checked the ${checked} changed file${checked === 1 ? '' : 's'}: no new error` });
}

// respell is the specifier spec, written in directory dir for target, rewritten for newTarget from
// newDir: written as before (with or without the extension, the extension a compiled file has, the
// directory of an index file), "./" first when it does not climb; undefined when how spec names
// target is not one of those.
function respell(spec, dir, target, newDir, newTarget) {
  const slash = (f) => f.split(path.sep).join('/');
  const written = slash(path.resolve(dir, spec));
  const ext = /(\.d)?\.[^./]+$/.exec(target);
  const bare = ext ? target.slice(0, -ext[0].length) : target;
  const newExt = /(\.d)?\.[^./]+$/.exec(newTarget);
  const newBare = newExt ? newTarget.slice(0, -newExt[0].length) : newTarget;
  let to;
  if (written === target) to = newTarget;
  else if (written === bare) to = newBare;
  else if (written === path.posix.dirname(target) && /^index$/.test(path.posix.basename(bare))) to = path.posix.dirname(newTarget);
  else if (written.startsWith(bare + '.')) to = newBare + written.slice(bare.length); // ./x.js for x.ts
  else return undefined;
  let r = slash(path.relative(newDir, to));
  if (r === '') r = '.';
  if (!r.startsWith('.')) r = './' + r;
  else if (r !== '.' && r !== '..' && !r.startsWith('./') && !r.startsWith('../')) r = './' + r;
  return r;
}

// MODULE_EXT is the extension a specifier may give a module.
const MODULE_EXT = /\.(d\.)?[cm]?[jt]sx?$/;

// asWritten is the language service's new specifier or path spelled as the old one was: it may add
// an extension the importer did not write (it infers one from the project's other imports), or
// drop the "./" a tsconfig's paths need without a baseUrl.
function asWritten(old, now) {
  if (old.startsWith('./') && !now.startsWith('.') && !now.startsWith('/')) now = './' + now; // a tsconfig path relative to it
  const added = MODULE_EXT.exec(now);
  if (old !== '' && !MODULE_EXT.test(old) && added && !/[/\\]/.test(old.slice(-1))) return now.slice(0, -added[0].length);
  return now;
}

// realias is the bare specifier spec (a paths alias, "~/lib/api") that resolves to target,
// rewritten for newTarget: the alias kept where newTarget is under the directory it maps to,
// spelled as before (with or without the extension); else the relative specifier from newDir.
function realias(spec, target, newTarget, newDir) {
  const ext = /(\.d)?\.[^./]+$/.exec(target);
  const forms = [[target, newTarget]];
  if (ext) forms.push([target.slice(0, -ext[0].length), newTarget.replace(/(\.d)?\.[^./]+$/, '')]);
  for (const [old, now] of forms) {
    const segs = old.split('/');
    for (let k = segs.length - 1; k >= 1; k--) {
      const tail = segs.slice(segs.length - k).join('/');
      if (spec !== tail && !spec.endsWith('/' + tail)) continue;
      const under = old.slice(0, old.length - tail.length);
      const alias = spec.slice(0, spec.length - tail.length);
      if (now.startsWith(under)) return alias + now.slice(under.length);
      let r = path.relative(newDir, now).split(path.sep).join('/');
      if (!r.startsWith('.')) r = './' + r;
      return r;
    }
  }
  return undefined;
}

// SPECIFIER finds a module specifier: after from, import, import( or require(.
const SPECIFIER = /\b(?:from|import|require)\s*\(?\s*(['"])([^'"\n]+)\1/g;
// SCRIPT finds a component's script blocks.
const SCRIPT = /<script\b[^>]*>([\s\S]*?)<\/script>/g;

// scriptSpecifiers are the specifiers of a component's script blocks, with their offsets.
function scriptSpecifiers(text) {
  const out = [];
  for (const block of text.matchAll(SCRIPT)) {
    const base = block.index + block[0].indexOf('>') + 1;
    for (const m of block[1].matchAll(SPECIFIER)) {
      const start = base + m.index + m[0].length - m[2].length - 1;
      out.push({ text: m[2], start, end: start + m[2].length });
    }
  }
  return out;
}

// components are the *.vue files under dir, outside installed and hidden directories.
function components(dir) {
  const out = [];
  const walk = (d) => {
    let ents;
    try {
      ents = fs.readdirSync(d, { withFileTypes: true });
    } catch {
      return;
    }
    for (const e of ents) {
      if (e.name.startsWith('.') || e.name === 'node_modules') continue;
      const f = path.join(d, e.name);
      if (e.isDirectory()) walk(f);
      else if (e.isFile() && e.name.endsWith('.vue')) out.push(f);
    }
  };
  walk(dir);
  return out;
}

// serviceHost is what getEditsForFileRename reads of a language service's host: the file system,
// the program's options and files.
function serviceHost(ts, cwd, prog, compilerHost) {
  return Object.assign({}, compilerHost || ts.createCompilerHost(prog.getCompilerOptions()), {
    useCaseSensitiveFileNames: () => ts.sys.useCaseSensitiveFileNames,
    getCurrentDirectory: () => cwd,
    getCompilationSettings: () => prog.getCompilerOptions(),
    getNewLine: () => '\n',
    getScriptFileNames: () => prog.getRootFileNames(),
    getScriptVersion: () => '',
    getScriptSnapshot: (f) => {
      const t = ts.sys.readFile(f);
      return t === undefined ? undefined : ts.ScriptSnapshot.fromString(t);
    },
    getDefaultLibFileName: (o) => ts.getDefaultLibFilePath(o),
    fileExists: ts.sys.fileExists,
    readFile: ts.sys.readFile,
    realpath: ts.sys.realpath,
    directoryExists: ts.sys.directoryExists,
    getDirectories: ts.sys.getDirectories,
    readDirectory: ts.sys.readDirectory,
  });
}

// at is the 1-based line and byte column of offset i (UTF-16 units) in text.
function at(text, i) {
  let line = 1;
  let start = 0;
  for (let j = text.indexOf('\n'); j >= 0 && j < i; j = text.indexOf('\n', j + 1)) {
    line++;
    start = j + 1;
  }
  return { line, col: Buffer.byteLength(text.slice(start, i), 'utf8') + 1 };
}

module.exports = { moveEdits, moveProof, respell, scriptSpecifiers, at };
