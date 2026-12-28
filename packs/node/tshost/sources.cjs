'use strict';
// jk's TypeScript host: the source declaration a workspace package's built declaration was made
// from. A package reads its sibling through what the sibling's package.json names, most often the
// declaration files its build wrote (dist/index.d.ts): a use of a name there is a use of the
// source's, so the facts name the source's declaration.
//
// A declaration file under the workspace root and outside node_modules is traced, in this order:
//
//   1. by its declaration map (declarationMap), whose word for the file a declaration came from is
//      taken, not its positions: the source may have changed since;
//   2. by the package's own configurations (tsconfig*.json and those they reference): the file's
//      place under outDir or declarationDir is the source's under rootDir;
//   3. where no configuration says so, and the file is a build's output by its looks (its
//      JavaScript beside it, or in a directory builds write to): by its path under the package,
//      with the output directory taken away or a source directory in its place;
//   4. for a file that bundles several modules: the one file among those the package's entry
//      reaches by relative imports that declares the name.
//
// Each step is taken only when the source file is there and declares the name; two that could are
// none. What cannot be traced keeps the declaration file's own id, and every use of a built
// declaration, traced or not, carries the context "built" (internal/graph, UseBuilt), so a use
// whose declaration no source file of the graph holds is told, never dropped.

const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');

const DECLARATION = /\.d\.([cm]?)ts$/;
const CODE = ['.ts', '.tsx', '.mts', '.cts', '.js', '.jsx', '.mjs', '.cjs'];
const OUTPUT_DIR = new Set(['dist', 'build', 'out', 'output', 'artifacts']);
const SOURCE_DIRS = ['src', 'source', 'lib', '.'];
const ID = '[\\p{ID_Start}$_][\\p{ID_Continue}$\\u200c\\u200d]*';
const DECLARES = new RegExp(`\\b(?:class|interface|enum|function\\s*\\*?|namespace|module|const|let|var)\\s+(${ID})|\\btype\\s+(${ID})\\s*[<=]`, 'gu');
const PATTERN = /\b(?:const|let|var)\s*([{[][^=;]*[}\]])\s*(?::[^=;]+)?=/g;
const WORD = new RegExp(ID, 'gu');
const RELATIVE = /(?:\bfrom|\bimport|\brequire\s*\(|\bimport\s*\()\s*['"](\.{1,2}(?:\/[^'"]*)?)['"]/g;
const TOP = new RegExp(`^(?:export\\s+)?(?:default\\s+)?(?:declare\\s+)?(?:abstract\\s+)?(?:const\\s+enum|class|interface|type|enum|function|const|let|var|namespace|module)\\s+(${ID})`, 'gmu');
const MAX_BUNDLED = 2000; // files followed from a bundle's entry

// What was read of a file, kept while its size and time are the same.
const read = new Map(); // path -> {stamp, what: Map(kind -> value)}

function stampOf(p) {
  try {
    const s = fs.statSync(p);
    return s.isFile() ? `${s.mtimeMs}:${s.size}` : null;
  } catch {
    return null;
  }
}

// readAs is make(text) of file p, null when there is no such file.
function readAs(p, kind, make) {
  const stamp = stampOf(p);
  if (stamp === null) {
    read.delete(p);
    return null;
  }
  let r = read.get(p);
  if (!r || r.stamp !== stamp) read.set(p, (r = { stamp, what: new Map() }));
  if (!r.what.has(kind)) {
    let v = null;
    try {
      v = make(fs.readFileSync(p, 'utf8'));
    } catch {
      // not readable, or not what it should be: it says nothing
    }
    r.what.set(kind, v);
  }
  return r.what.get(kind);
}

// code is text without its comments; a comment's mark inside a string is left as it is written.
function code(text) {
  return text.replace(/'(?:[^'\\\n]|\\.)*'|"(?:[^"\\\n]|\\.)*"|\/\*[\s\S]*?\*\/|\/\/[^\n]*/g, (m) => (m[0] === '/' ? ' ' : m));
}

// declared are the names file p declares, at any depth; null when it is not there.
function declared(p) {
  return readAs(p, 'declares', (text) => {
    const src = code(text);
    const out = new Set();
    for (const m of src.matchAll(DECLARES)) out.add(m[1] || m[2]);
    for (const m of src.matchAll(PATTERN)) for (const w of m[1].match(WORD) || []) out.add(w);
    if (/\bexport\s+default\b/.test(src)) out.add('default');
    return out;
  });
}

// json is file p read as JSON with comments and trailing commas, null when it is none.
function json(p) {
  return readAs(p, 'json', (text) => {
    const plain = text.replace(/^\uFEFF/, '').replace(/"(?:[^"\\]|\\.)*"|\/\*[\s\S]*?\*\/|\/\/[^\n]*/g, (m) => (m[0] === '"' ? m : ' '));
    return JSON.parse(plain.replace(/"(?:[^"\\]|\\.)*"|,(?=\s*[}\]])/g, (m) => (m[0] === '"' ? m : '')));
  });
}

function inside(dir, p) {
  const r = path.relative(dir, p);
  return r !== '' && !r.startsWith('..') && !path.isAbsolute(r) ? r : null;
}

function installed(p) {
  return p.split(path.sep).includes('node_modules');
}

// sourcesFor are the files that the output at p (a path less its output's place) may be made of.
function sourcesFor(p) {
  const m = DECLARATION.exec(p);
  const stem = p.slice(0, m.index);
  const exts = m[1] ? [`.${m[1]}ts`, `.${m[1]}js`, ...CODE] : CODE;
  return [...exts.map((e) => stem + e), stem]; // Name.vue.d.ts is made of Name.vue
}

// realpath is where p lies, its links followed and a short name of Windows spelled out, as the
// compiler does it; p itself when it is not there.
function realpath(p, follow = fs.realpathSync.native) {
  try {
    return follow(p);
  } catch {
    return p;
  }
}

// Links say where a file that a program read under node_modules lies. A compiler told to preserve
// symbolic links names a workspace package's files by the link its package manager made to it; one that
// follows them names them by the real path, which is not the root's when the workspace itself was
// opened through a link, or on Windows by a short name.
class Links {
  // root is the workspace's, as jkd names it: what lies in it is named under it.
  constructor(root) {
    this.root = root;
    // An older compiler (3.9) follows links and leaves a short name as it is.
    this.real = root ? [realpath(root), realpath(root, fs.realpathSync)].filter((r) => r !== root) : [];
    this.dirs = new Map(); // a package's directory in node_modules -> where it lies
  }

  // named is p, a real path, as the workspace names it.
  named(p) {
    if (this.real.length === 0 || inside(this.root, p) !== null) return p;
    const rel = this.real.map((r) => inside(r, p)).find((x) => x !== null);
    return rel === undefined ? p : path.join(this.root, rel);
  }

  // place is the absolute path of file, its package's own where the package is a link out of
  // node_modules.
  place(file) {
    const p = this.named(path.resolve(file));
    const parts = p.split(path.sep);
    const at = parts.lastIndexOf('node_modules');
    if (at < 0) return p;
    const n = at + (parts[at + 1] && parts[at + 1].startsWith('@') ? 3 : 2);
    const dir = parts.slice(0, n).join(path.sep);
    let real = this.dirs.get(dir);
    if (real === undefined) {
      real = this.named(realpath(dir));
      this.dirs.set(dir, real);
    }
    return installed(real) ? p : path.join(real, ...parts.slice(n));
  }
}

class Sources {
  // root is the workspace's; what is asked is answered from the files as they are now.
  constructor(root) {
    this.root = root;
    this.links = new Links(root);
    this.outputs = new Map(); // file name in a program -> whether it is one
    this.packages = new Map(); // directory -> its package's directory, or null
    this.configs = new Map(); // package directory -> its configurations
    this.traced = new Map(); // declaration file + name -> {file, name} or null
    this.modules = new Map(); // entry -> the files it reaches
  }

  // output reports whether a source file of a program is a declaration file of the workspace's
  // own, which a build may have written.
  output(sf) {
    if (!sf.isDeclarationFile) return false;
    let is = this.outputs.get(sf.fileName);
    if (is === undefined) {
      const p = this.links.place(sf.fileName);
      is = DECLARATION.test(p) && !installed(p) && inside(this.root, p) !== null;
      this.outputs.set(sf.fileName, is);
    }
    return is;
  }

  // of is the source file that declares name, a top-level declaration of the declaration file at
  // p, and its name there; null when that cannot be told. line is the declaration's in p (from 0).
  of(p, name, line) {
    const k = p + '\0' + name;
    if (!this.traced.has(k)) this.traced.set(k, this.trace(p, name, line));
    return this.traced.get(k);
  }

  trace(p, name, line) {
    // A bundler tells two declarations of one name apart by a number.
    const plain = name.replace(/\$\d+$/, '');
    const names = plain === name || plain === '' ? [name] : [name, plain];
    const found = (f) => {
      const ds = f && declared(f);
      const n = ds && names.find((x) => ds.has(x));
      return n === undefined || n === null ? null : { file: f, name: n };
    };
    const mapped = found(this.mappedTo(p, line));
    if (mapped) return mapped;
    const pkg = this.packageOf(path.dirname(p));
    if (!pkg) return null;
    for (const f of this.configured(p, pkg)) {
      const r = found(f);
      if (r) return r;
    }
    const guessed = this.guessed(p, pkg);
    if (guessed === null) return null;
    for (const f of guessed) {
      const r = found(f);
      if (r) return r;
    }
    for (const n of names) {
      const all = this.bundled(pkg, guessed).filter((f) => (declared(f) || new Set()).has(n));
      if (all.length === 1) return { file: all[0], name: n };
      if (all.length > 1) return null;
    }
    return null;
  }

  // mappedTo is the file p's declaration map gives the declaration at line, null for none.
  mappedTo(p, line) {
    const url = readAs(p, 'map', (text) => {
      const m = /\/\/# sourceMappingURL=(\S+)\s*$/.exec(text);
      return m ? m[1] : '';
    });
    if (!url || url.startsWith('data:')) return null;
    const file = path.resolve(path.dirname(p), decodeURI(url));
    const map = readAs(file, 'sources', (text) => {
      const j = JSON.parse(text);
      const dir = path.resolve(path.dirname(file), j.sourceRoot || '');
      return { sources: j.sources.map((s) => path.resolve(dir, s)), lines: j.sources.length > 1 ? sourceLines(j.mappings) : null };
    });
    if (!map) return null;
    return map.lines ? map.sources[line === undefined ? undefined : map.lines[line]] || null : map.sources[0] || null;
  }

  // packageOf is the directory of the package holding dir: the nearest package.json with a name (a
  // build may write one of its own beside its output), no higher than the workspace.
  packageOf(dir) {
    if (this.packages.has(dir)) return this.packages.get(dir);
    const j = json(path.join(dir, 'package.json'));
    const up = path.dirname(dir);
    const got = j && j.name ? dir : dir === this.root || up === dir ? null : this.packageOf(up);
    this.packages.set(dir, got);
    return got;
  }

  // configured are the files that the configurations of package pkg make p of.
  configured(p, pkg) {
    const out = [];
    for (const c of this.configsOf(pkg)) {
      for (const dir of new Set([c.declarationDir, c.outDir])) {
        const rel = dir && inside(dir, p);
        if (rel) for (const r of c.roots) out.push(...sourcesFor(path.join(r, rel)));
      }
    }
    return out.filter((f) => f !== p);
  }

  configsOf(pkg) {
    let all = this.configs.get(pkg);
    if (all) return all;
    this.configs.set(pkg, (all = []));
    let files = [];
    try {
      files = fs.readdirSync(pkg).filter((f) => /^[tj]sconfig.*\.json$/.test(f)).sort().map((f) => path.join(pkg, f));
    } catch {
      // the package's directory went
    }
    for (let i = 0; i < files.length && i < 100; i++) {
      const c = effective(files[i], 0);
      if (!c) continue;
      const dir = path.dirname(files[i]);
      const at = (o) => (o ? path.resolve(o.dir, String(o.value).replace('${configDir}', dir)) : undefined);
      // With no rootDir, the output's shape is that of the directory the sources share, which their
      // patterns name, or the configuration's own.
      const roots = c.rootDir ? [at(c.rootDir)] : [...patternRoots(c.include), ...patternRoots(c.files, true), dir];
      if (c.outDir || c.declarationDir) all.push({ outDir: at(c.outDir), declarationDir: at(c.declarationDir), roots: [...new Set(roots)] });
      for (const r of c.references || []) {
        let f = path.resolve(dir, String((r && r.path) || ''));
        if (!f.endsWith('.json')) f = path.join(f, 'tsconfig.json');
        if (!files.includes(f) && inside(pkg, f)) files.push(f);
      }
    }
    return all;
  }

  // guessed are the files p's path under pkg suggests, null when p does not look like an output.
  guessed(p, pkg) {
    const rel = inside(pkg, p).split(path.sep);
    const stem = p.replace(DECLARATION, '');
    if (!OUTPUT_DIR.has(rel[0]) && !['.js', '.mjs', '.cjs'].some((e) => stampOf(stem + e) !== null)) return null;
    const out = [];
    for (let i = 1; i < rel.length && i <= 3; i++) {
      for (const d of SOURCE_DIRS) {
        if (d !== rel[0]) out.push(...sourcesFor(path.join(pkg, d, ...rel.slice(i))));
      }
    }
    return out.filter((f) => f !== p);
  }

  // bundled are the files of pkg that the entries reach by relative imports.
  bundled(pkg, entries) {
    const from = entries.concat(SOURCE_DIRS.flatMap((d) => sourcesFor(path.join(pkg, d, 'index.d.ts'))));
    const j = json(path.join(pkg, 'package.json'));
    if (j && typeof j.source === 'string') from.unshift(path.resolve(pkg, j.source));
    const entry = from.find((f) => stampOf(f) !== null);
    if (!entry) return [];
    let out = this.modules.get(entry);
    if (out) return out;
    out = [entry];
    for (let i = 0; i < out.length && out.length < MAX_BUNDLED; i++) {
      const specs = readAs(out[i], 'imports', (text) => [...new Set([...code(text).matchAll(RELATIVE)].map((m) => m[1]))]);
      for (const s of specs || []) {
        const to = path.resolve(path.dirname(out[i]), s);
        const stem = to.replace(/\.[cm]?jsx?$/, '');
        const f = [to, ...CODE.map((e) => stem + e), ...CODE.map((e) => to + e), ...CODE.map((e) => path.join(to, 'index' + e))]
          .find((x) => CODE.some((e) => x.endsWith(e)) && !DECLARATION.test(x) && stampOf(x) !== null);
        if (f && !out.includes(f)) out.push(f);
      }
    }
    this.modules.set(entry, out);
    return out;
  }

  // read is what the ids of a program's uses depend on beside the program itself: the outputs it
  // holds (files), and where each of their declarations comes from (stamp), as text.
  read(program) {
    const files = new Set();
    const lines = new Set();
    for (const sf of program.getSourceFiles()) {
      if (!this.output(sf)) continue;
      const p = this.links.place(sf.fileName);
      if (files.has(p)) continue;
      files.add(p);
      let at = 0;
      let line = 0;
      for (const m of sf.text.matchAll(TOP)) {
        for (; at < m.index; at++) if (sf.text.charCodeAt(at) === 10) line++;
        const s = this.of(p, m[1], line);
        lines.add(`${p}\0${m[1]}\0${s ? s.file + '\0' + s.name : ''}`);
      }
    }
    return { files: [...files].sort(), stamp: [...lines].sort().join('\n') };
  }

  // awaited are the files that would be the module spec names to a file in dir, or the declarations of
  // the package it names when that is one of the workspace, and that no build has written yet.
  awaited(spec, dir) {
    if (spec.startsWith('.') || path.isAbsolute(spec)) {
      const to = path.resolve(dir, spec);
      const stem = to.replace(/\.[cm]?jsx?$/, '');
      return [...new Set([...(path.extname(to) ? [to] : []), ...['.d.ts', '.d.mts', '.d.cts', ...CODE].flatMap((e) => [stem + e, path.join(to, 'index' + e)])])].filter((f) => stampOf(f) === null);
    }
    const name = spec.split('/', spec.startsWith('@') ? 2 : 1).join('/');
    for (let d = dir; ; d = path.dirname(d)) {
      let real;
      try {
        real = this.links.named(fs.realpathSync.native(path.join(d, 'node_modules', name)));
      } catch {
        if (d === this.root || path.dirname(d) === d) return [];
        continue;
      }
      if (installed(real) || inside(this.root, real) === null) return [];
      const j = json(path.join(real, 'package.json'));
      if (!j) return [];
      const out = new Set();
      const add = (v) => {
        if (typeof v === 'string') {
          if (v.includes('*')) return;
          const f = path.resolve(real, v);
          if (DECLARATION.test(f)) out.add(f);
          else if (/\.[cm]?js$/.test(f)) out.add(f.replace(/\.([cm]?)js$/, '.d.$1ts'));
        } else if (v && typeof v === 'object') {
          for (const x of Object.values(v)) add(x);
        }
      };
      for (const f of ['types', 'typings', 'main', 'module', 'exports']) add(j[f]);
      return [...out].filter((f) => stampOf(f) === null);
    }
  }
}

// effective are the settings of the configuration at p that say where its output goes, those it
// extends under its own: each with the directory it is relative to.
function effective(p, depth) {
  const j = json(p);
  if (!j || typeof j !== 'object' || depth > 10) return null;
  const dir = path.dirname(p);
  const out = {};
  for (const e of [].concat(j.extends || [])) {
    const f = extended(String(e), dir);
    const base = f && effective(f, depth + 1);
    if (base) Object.assign(out, base, { references: undefined });
  }
  const o = j.compilerOptions || {};
  for (const k of ['rootDir', 'outDir', 'declarationDir']) if (typeof o[k] === 'string') out[k] = { value: o[k], dir };
  for (const k of ['include', 'files']) if (Array.isArray(j[k])) out[k] = { value: j[k], dir };
  if (Array.isArray(j.references)) out.references = j.references;
  return out;
}

function extended(spec, dir) {
  if (/^\.{0,2}\//.test(spec) || spec === '..' || path.isAbsolute(spec)) {
    const f = path.resolve(dir, spec);
    return [f, f + '.json'].find((x) => stampOf(x) !== null);
  }
  const req = createRequire(path.join(dir, 'package.json'));
  for (const s of [spec, spec + '.json', spec + '/tsconfig.json']) {
    try {
      return req.resolve(s);
    } catch {
      // not this spelling
    }
  }
  return undefined;
}

// patternRoots are the directories a configuration's include patterns, or the files it names, are
// under: the part before the first wildcard.
function patternRoots(o, named) {
  if (!o) return [];
  return o.value.filter((v) => typeof v === 'string').map((v) => {
    const parts = v.replace('${configDir}/', '').split('/');
    const n = parts.findIndex((x) => /[*?]/.test(x));
    const whole = n < 0 && !named && !/\.[cm]?[jt]sx?$/.test(v);
    return path.resolve(o.dir, ...(whole ? parts : parts.slice(0, n < 0 ? -1 : n)));
  });
}

// sourceLines is, for each line of a source map's file, the index of the source its first mapped
// column comes from, undefined for none.
function sourceLines(mappings) {
  const digits = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  let source = 0;
  return mappings.split(';').map((l) => {
    let first;
    for (const seg of l.split(',')) {
      const vals = [];
      let v = 0;
      let shift = 0;
      for (const ch of seg) {
        const d = digits.indexOf(ch);
        v += (d & 31) * 2 ** shift;
        if (d & 32) {
          shift += 5;
          continue;
        }
        vals.push(v % 2 ? -(v - 1) / 2 : v / 2);
        v = 0;
        shift = 0;
      }
      if (vals.length < 4) continue;
      source += vals[1];
      if (first === undefined) first = source;
    }
    return first;
  });
}

module.exports = { Links, Sources, stampOf };
