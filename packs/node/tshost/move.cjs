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
// here the same way, each resolved as the compiler resolves it, and so are those of the package's files
// that no project includes (tests beside the sources, a script, a tool's configuration). So are the entries of the package.json
// (entries.cjs), and what a file names by its own place (places.cjs).
//
// The answer is edits by workspace path, line and byte column, each with the text it replaces,
// so jkd refuses to write over a file that changed since. Once jkd has written them, it asks the
// host to prove the move (proof.cjs).

const fs = require('node:fs');
const path = require('node:path');

const { entryEdits } = require('./entries.cjs');
const { placeEdits } = require('./places.cjs');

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
  // Every project's options, each once: a tsconfig.json that only refers to others (create-vue's) has no
  // paths, and the project of a component is none of the compiler's to say.
  const options = [];
  for (const prog of programs) {
    const o = prog.getCompilerOptions();
    const k = JSON.stringify([o.paths, o.pathsBasePath, o.baseUrl, o.moduleResolution, o.module, o.customConditions]);
    if (!options.some((x) => x.k === k)) options.push({ k, o });
  }
  const resolve = (spec, from) => {
    for (const { o } of options.length > 0 ? options : [{ o: {} }]) {
      const r = ts.resolveModuleName(spec, from, o, ts.sys);
      if (r && r.resolvedModule && r.resolvedModule.resolvedFileName) return slash(r.resolvedModule.resolvedFileName);
    }
    const f = slash(path.resolve(path.dirname(from), spec));
    return fs.existsSync(f) && fs.statSync(f).isFile() ? f : undefined;
  };
  // byTail reports whether a specifier that resolves to nothing ends, past its first name, as a moved
  // file's path does.
  const byTail = (spec) => {
    const tail = spec.replace(/^[^/]*\//, '/').replace(MODULE_EXT, '');
    return tail.length > 1 && tail.startsWith('/') && moves.some((m) => m.from.replace(MODULE_EXT, '').replace(/\/index$/, '').endsWith(tail) || m.from.endsWith(tail));
  };
  // rewrite edits the relative specifiers specs ({text, start, end}) of the file f (its content
  // text) whose target or whose file moves; only targets onlyIf takes.
  const unresolved = [];
  const rewrite = (f, text, specs, onlyIf) => {
    const fNew = moved(f) || slash(f);
    for (const s of specs) {
      const relative = s.text.startsWith('.');
      const target = resolve(s.text, f);
      if (!target && !relative && byTail(s.text)) unresolved.push(`${slash(path.relative(root, fNew))}:${at(text, s.start).line}  "${s.text}" may name it by an alias that no tsconfig's paths has`);
      if (!target || (onlyIf && !onlyIf(target))) continue;
      const tNew = moved(target) || target;
      if (fNew === slash(f) && tNew === target) continue;
      if (!relative && tNew === target) continue; // a bare specifier does not depend on where its file is
      const spec = relative ? respell(s.text, path.dirname(f), target, path.dirname(fNew), tNew) : realias(s.text, target, tNew, path.dirname(fNew));
      if (spec !== undefined && spec !== s.text) edit(f, text, s.start, s.end, spec);
    }
  };
  // A component's script blocks.
  const files = []; // what placeEdits reads
  const sources = walk(cwd);
  for (const f of sources.filter((f) => f.endsWith('.vue'))) {
    const text = fs.readFileSync(f, 'utf8');
    rewrite(f, text, scriptSpecifiers(text));
    for (const block of text.matchAll(SCRIPT)) {
      files.push({ name: f, text, base: block.index + block[0].indexOf('>') + 1, sf: ts.createSourceFile(f + '.tsx', block[1], ts.ScriptTarget.Latest, true) });
    }
  }
  // The importers of a moved file no program resolves (a component, which a shim declares as an
  // ambient module, so the language service leaves its importers alone).
  const sourceExt = /\.(d\.)?[cm]?[jt]sx?$/;
  const seen = new Set();
  const held = new Set(); // the files of the programs, and what a build writes
  const outputs = [];
  for (const prog of programs) {
    const o = prog.getCompilerOptions();
    for (const d of [o.outDir, o.declarationDir]) if (d && !moves.some((m) => canon(m.from).startsWith(canon(d) + '/'))) outputs.push(canon(d) + '/');
    for (const sf of prog.getSourceFiles()) held.add(canon(sf.fileName));

    for (const sf of prog.getSourceFiles()) {
      if (seen.has(sf.fileName) || /\/node_modules\//.test(sf.fileName) || sf.isDeclarationFile) continue;
      seen.add(sf.fileName);
      files.push({ name: sf.fileName, text: sf.text, base: 0, sf });
      // An import the compiler made (tslib's, under importHelpers) has no place in the text.
      const specs = (sf.imports || []).filter((lit) => lit.pos >= 0 && lit.end >= 0).map((lit) => ({ text: lit.text, start: lit.getStart(sf) + 1, end: lit.end - 1 }));
      rewrite(sf.fileName, sf.text, specs, (t) => !sourceExt.test(t) && moved(t) !== undefined);
    }
  }
  // The files no program holds.
  for (const f of sources) {
    const k = canon(f);
    if (!MODULE_EXT.test(f) || held.has(k) || outputs.some((d) => k.startsWith(d))) continue;
    let text;
    try {
      if (fs.statSync(f).size > MAX_LOOSE) continue;
      text = fs.readFileSync(f, 'utf8');
    } catch (err) {
      unresolved.push(`${slash(path.relative(root, f))} cannot be read (${err.code || err.message}): what it names is not edited`);
      continue;
    }
    const found = ts.preProcessFile(text, true, true);
    const specs = [];
    for (const r of found.importedFiles.concat(found.referencedFiles)) {
      const start = text.indexOf(r.fileName, r.pos); // r.pos is the quote's, or its directive's
      if (start >= 0 && !text.slice(r.pos, start).includes('\n')) specs.push({ text: r.fileName, start, end: start + r.fileName.length });
    }
    rewrite(f, text, specs);
    let sf;
    files.push({ name: f, text, base: 0, get sf() {
      return (sf = sf || ts.createSourceFile(f, text, ts.ScriptTarget.Latest, true));
    } });
  }
  // aliased are the absolute patterns that the projects' paths make of the pattern p.
  const aliased = (p) => options.flatMap(({ o }) => Object.entries(o.paths || {}).flatMap(([k, to]) => {
    const head = k.replace(/\*$/, '');
    if (!k.endsWith('*') || !p.startsWith(head)) return [];
    return to.map((t) => slash(path.resolve(o.baseUrl || o.pathsBasePath || cwd, t.replace(/\*$/, ''))) + '/' + p.slice(head.length));
  }));
  const own = placeEdits({ ts, cwd, root, moves, moved, files, rewrite, edit, aliased });
  const notes = [...entryEdits(ts, root, moves, moved, edit), ...new Set(unresolved), ...own];
  if (conflicts.length > 0) return fail(`the projects disagree on what the move edits (${conflicts.slice(0, 3).join('; ')}); move the file by hand`);
  return { edits: [...out.values()], notes };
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

// MAX_LOOSE is the size of a file that is read though no program holds it: a larger one is generated.
const MAX_LOOSE = 1 << 20;

// walk is the modules and components under dir, outside installed and hidden directories.
function walk(dir) {
  const out = [];
  const into = (d) => {
    let ents;
    try {
      ents = fs.readdirSync(d, { withFileTypes: true });
    } catch {
      return;
    }
    for (const e of ents) {
      if (e.name.startsWith('.') || e.name === 'node_modules') continue;
      const f = path.join(d, e.name);
      if (e.isDirectory()) into(f);
      else if (e.isFile() && (e.name.endsWith('.vue') || MODULE_EXT.test(e.name))) out.push(f);
    }
  };
  into(dir);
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

module.exports = { moveEdits, respell, scriptSpecifiers, at };
