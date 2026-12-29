'use strict';
// What a package.json says of a file that moves: the entries (main, module, types, exports, bin,
// imports, files, …) that name it, or that name what the compiler writes from it (dist/index.js of
// src/index.ts, by outDir and rootDir). Nothing the compiler resolves in the project tells of them,
// so an answer without them left a package no other could import. An entry whose file is known is
// edited; one that names it by a pattern, or that seems to be what another tool builds from it,
// is said.

const fs = require('node:fs');
const path = require('node:path');

const FIELDS = ['main', 'module', 'types', 'typings', 'browser', 'exports', 'bin', 'imports', 'files', 'typesVersions'];
// EXT is the extension of a program, or of what a compiler writes beside one.
const EXT = /(\.d)?\.[cm]?[jt]sx?(\.map)?$/;
// OUTPUTS are the directories that hold what a build writes, by their names.
const OUTPUTS = new Set(['dist', 'build', 'out', 'lib', 'es', 'esm', 'cjs', 'umd', 'types', 'typings']);

// entryEdits calls edit(file, text, start, end, now) for each entry that moves with a file of moves
// ({from, to}, absolute), and answers the lines that say of the others. moved is where a file is
// after the moves, undefined for one that stays.
function entryEdits(ts, root, moves, moved, edit) {
  const slash = (f) => f.split(path.sep).join('/');
  const canon = (f) => (ts.sys.useCaseSensitiveFileNames ? slash(f) : slash(f).toLowerCase());
  const notes = [];
  const files = moves.flatMap((m) => filesOf(m.from)).map(slash).filter((f) => path.basename(f) !== 'package.json');
  const byPackage = new Map();
  for (const f of files) {
    const dir = packageOf(root, f);
    if (dir === undefined || moved(path.join(dir, 'package.json')) !== undefined) continue; // moves with its files
    if (!byPackage.has(dir)) byPackage.set(dir, []);
    byPackage.get(dir).push(f);
  }
  for (const [dir, own] of byPackage) {
    const at = path.join(dir, 'package.json');
    const text = fs.readFileSync(at, 'utf8');
    const entries = entriesOf(ts, at, text);
    if (entries.length === 0) continue;
    const written = outputsOf(ts, dir, own, moved, canon);
    const from = new Map(); // a file's canonical path -> where it, or what is written from its source, is after
    for (const f of own) from.set(canon(f), { source: f, to: moved(f) });
    for (const [k, v] of written.moving) if (!from.has(k)) from.set(k, v);
    const name = slash(path.relative(root, at));
    for (const e of entries) {
      const said = `${name}:${text.slice(0, e.start).split('\n').length} (${e.field}: ${JSON.stringify(e.text)})`;
      const abs = slash(path.resolve(dir, e.text));
      if (e.text.includes('*')) {
        const hit = [...from].find(([k]) => matches(canon(abs), k));
        if (hit && !(e.field === 'files' && matches(canon(abs), canon(hit[1].to)))) {
          notes.push(`${said} takes ${slash(path.relative(root, hit[1].source))} by a pattern, so its path for those who import the package is another now`);
        }
        continue;
      }
      const hit = e.field === 'files' ? from.get(canon(abs)) : named(from, canon(abs)); // files names a directory whole
      if (hit) {
        let now = slash(path.relative(dir, hit.to));
        if (e.text.startsWith('./') && !now.startsWith('.')) now = './' + now;
        if (now.startsWith('../')) notes.push(`${said} names a file that has left the package`);
        else edit(at, text, e.start, e.end, now);
        continue;
      }
      if (e.field === 'files' || written.staying.has(canon(abs))) continue;
      const f = own.find((s) => builtFrom(slash(path.relative(dir, s)), slash(path.relative(dir, abs))));
      if (f && !(fs.existsSync(abs) && !OUTPUTS.has(first(slash(path.relative(dir, abs)))))) {
        notes.push(`${said} may be what a build makes of ${slash(path.relative(root, f))}, under its old name`);
      }
    }
  }
  return notes;
}

// named is what from holds of an entry's file: as it is written, without its extension, or a
// directory by its index.
function named(from, abs) {
  if (from.has(abs)) return from.get(abs);
  for (const tail of ['.js', '.cjs', '.mjs', '.ts', '.tsx', '/index.js', '/index.ts']) {
    const v = from.get(abs + tail);
    if (v) return /^\/index/.test(tail) || !EXT.test(v.to) ? v : { source: v.source, to: v.to.replace(EXT, '') };
  }
  return undefined;
}

// outputsOf is what the compiler writes from the files own of the package at dir, by each of its
// tsconfig files: moving, by canonical path, the ones whose name changes with their sources, and
// staying, those it writes from the others.
function outputsOf(ts, dir, own, moved, canon) {
  const out = { moving: new Map(), staying: new Set() };
  if (typeof ts.getOutputFileNames !== 'function') return out;
  const ignoreCase = !ts.sys.useCaseSensitiveFileNames;
  const host = Object.assign({}, ts.sys, { onUnRecoverableConfigFileDiagnostic: () => {} });
  const mine = new Set(own.map(canon));
  for (const n of fs.readdirSync(dir).filter((x) => /^[tj]sconfig.*\.json$/.test(x)).sort()) {
    const cfg = path.join(dir, n);
    const parsed = ts.getParsedCommandLineOfConfigFile(cfg, {}, host);
    if (!parsed || parsed.options.noEmit || !(parsed.options.outDir || parsed.options.declarationDir)) continue;
    const after = Object.assign({}, parsed, { fileNames: parsed.fileNames.map((f) => moved(f) || f) });
    parsed.fileNames.forEach((f, i) => {
      if (/\.d\.[cm]?ts$/.test(f)) return;
      let was;
      let now;
      try {
        was = ts.getOutputFileNames(parsed, f, ignoreCase);
        now = ts.getOutputFileNames(after, after.fileNames[i], ignoreCase);
      } catch {
        return; // outside its rootDir
      }
      was.forEach((w, j) => {
        if (mine.has(canon(f)) && now[j] && canon(now[j]) !== canon(w)) out.moving.set(canon(w), { source: f, to: now[j] });
        else out.staying.add(canon(w));
      });
    });
  }
  return out;
}

// entriesOf are the strings of a package.json's entry fields, with their places between the quotes.
function entriesOf(ts, at, text) {
  const sf = ts.parseJsonText(at, text);
  const top = sf.statements[0] && sf.statements[0].expression;
  const out = [];
  if (!top || !top.properties) return out;
  const take = (n, field) => {
    if (ts.isStringLiteral(n)) {
      if (/^#|^[a-z]+:/.test(n.text) || n.text === '') return;
      out.push({ field, text: n.text, start: n.getStart(sf) + 1, end: n.end - 1 });
    } else if (ts.isArrayLiteralExpression(n)) n.elements.forEach((x) => take(x, field));
    else if (ts.isObjectLiteralExpression(n)) {
      for (const p of n.properties) {
        if (field === 'browser' && p.name && ts.isStringLiteral(p.name) && p.name.text.startsWith('.')) take(p.name, field);
        if (p.initializer) take(p.initializer, field);
      }
    }
  };
  for (const p of top.properties) if (p.name && FIELDS.includes(p.name.text) && p.initializer) take(p.initializer, p.name.text);
  return out;
}

// matches reports whether path k is one the pattern takes: each * any part of a path.
function matches(pattern, k) {
  return new RegExp('^' + pattern.split('*').map((s) => s.replace(/[.+?^${}()|[\]\\]/g, '\\$&')).join('.*') + '$').test(k);
}

// builtFrom reports whether entry, a package's path, reads as what a build makes of source: its path
// below the first directory, whatever its extension, is where entry's ends (src/a/b.ts, dist/esm/a/b.js).
function builtFrom(source, entry) {
  if (!entry.includes('/') || entry.startsWith('../')) return false;
  const stem = (f) => '/' + f.slice(f.indexOf('/') + 1).replace(EXT, '');
  const s = stem(source);
  const e = stem(entry);
  return s === '/index' ? e === s || /^\/[^/]+\/index$/.test(e) : e.endsWith(s);
}

function first(p) {
  return p.split('/')[0];
}

// packageOf is the nearest directory at or below root, above f, that holds a package.json.
function packageOf(root, f) {
  for (let d = path.dirname(f); ; d = path.dirname(d)) {
    if (path.relative(root, d).startsWith('..')) return undefined;
    if (fs.existsSync(path.join(d, 'package.json'))) return d;
    if (d === path.dirname(d)) return undefined;
  }
}

// filesOf are the files at or below f, outside installed directories.
function filesOf(f) {
  if (!fs.statSync(f).isDirectory()) return [f];
  return fs.readdirSync(f, { withFileTypes: true })
    .filter((e) => e.name !== 'node_modules' && (e.isDirectory() || e.isFile()))
    .flatMap((e) => filesOf(path.join(f, e.name)));
}

module.exports = { entryEdits };
