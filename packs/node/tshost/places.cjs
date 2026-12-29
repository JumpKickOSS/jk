'use strict';
// What a file names by its own place beside its imports, which a file move changes and the language
// service does not see: new URL("./job.ts", import.meta.url), import.meta.resolve and
// require.resolve, the module a test mocks (vi.mock, jest.mock and their kin). Each names one file, so
// it is edited as an import is. Files taken by a pattern (import.meta.glob, require.context) and a
// path the file makes of its own directory (__dirname, import.meta.dirname) are said instead: only
// whoever wrote them knows what they are to hold after the move.

const fs = require('node:fs');
const path = require('node:path');

// ANY tells by the text alone whether a file may have one of them.
const ANY = /\bimport\s*\.\s*meta\b|\b__dirname\b|\b__filename\b|\brequire\s*\.\s*(resolve|context)\b|\b(vi|vitest|jest)\s*\.\s*\w*([mM]ock|Actual)\w*/;
// COMPILED are the extensions a file named by a compiled module's may have before it is compiled:
// "./job.js" is written for job.ts, as an import of it is.
const COMPILED = { '.js': ['.ts', '.tsx'], '.jsx': ['.tsx'], '.mjs': ['.mts'], '.cjs': ['.cts'] };
// MOCKING are the calls that name a module as an import does.
const MOCKING = /^(vi|vitest|jest)\.(mock|doMock|unmock|doUnmock|dontMock|unstable_mockModule|unstable_unmockModule|importActual|importMock|requireActual|requireMock|createMockFromModule|genMockFromModule|setMock)$/;
const OWN = /^(__dirname|__filename|import\.meta\.(dirname|filename|url))$/;

// placesOf are those of a file ({text, sf, base}: its text, its parsed form, asked for only when the text
// may have one, and where that begins in it), offsets in the text: modules ({text, start, end}) name a
// module, urls a file, or a directory, from the file's own; globs ({patterns, text, start}) take files by
// pattern; own ({text, start}) are its own place.
function placesOf(ts, file) {
  const out = { modules: [], urls: [], globs: [], own: [] };
  if (!ANY.test(file.text)) return out;
  const { sf, base } = file;
  const literal = (n) => n && ts.isStringLiteralLike(n);
  const lit = (n) => ({ text: n.text, start: base + n.getStart(sf) + 1, end: base + n.end - 1 });
  const dotted = (n) => n.getText(sf).replace(/\s+/g, '');
  const said = (n) => ({ text: n.getText(sf).split('\n')[0].trim(), start: base + n.getStart(sf) });
  const visit = (n) => {
    if (ts.isNewExpression(n) && dotted(n.expression) === 'URL' && n.arguments && n.arguments.length === 2 && dotted(n.arguments[1]) === 'import.meta.url') {
      const a = n.arguments[0];
      if (literal(a)) {
        out.urls.push(lit(a));
        return;
      }
      out.own.push(said(n));
      visit(a);
      return;
    }
    if (ts.isCallExpression(n) && n.arguments.length > 0) {
      const f = dotted(n.expression).replace(/<.*$/, '');
      const a = n.arguments[0];
      if (f === 'import.meta.glob' || f === 'import.meta.globEager' || f === 'require.context') {
        let patterns = (ts.isArrayLiteralExpression(a) ? [...a.elements] : [a]).filter(literal).map((x) => x.text);
        if (f === 'require.context') patterns = patterns.map((d) => d.replace(/\/+$/, '') + '/**');
        out.globs.push({ patterns, ...said(n) });
      } else if (literal(a) && (f === 'import.meta.resolve' || f === 'require.resolve' || MOCKING.test(f))) out.modules.push(lit(a));
    }
    if ((ts.isIdentifier(n) || ts.isPropertyAccessExpression(n)) && OWN.test(dotted(n))) {
      const p = n.parent;
      // createRequire(import.meta.url) resolves what its require names; a comparison asks whether the
      // file is the program run.
      const line = sf.text.slice(sf.text.lastIndexOf('\n', n.getStart(sf)) + 1).split('\n')[0];
      if (!(p && ts.isCallExpression(p) && dotted(p.expression).endsWith('createRequire')) && !/process\s*\.\s*argv/.test(line)) out.own.push(said(n));
      return;
    }
    ts.forEachChild(n, visit);
  };
  visit(sf);
  return out;
}

// globPattern is the absolute path pattern (slashes) as an expression over absolute paths. One with a
// form it does not know takes everything below the part before the form.
function globPattern(p) {
  let re = '';
  let braces = 0;
  for (let i = 0; i < p.length; i++) {
    const c = p[i];
    if (p.startsWith('**/', i)) {
      re += '(?:.*/)?';
      i += 2;
    } else if (p.startsWith('**', i)) {
      re += '.*';
      i++;
    } else if (c === '*') re += '[^/]*';
    else if (c === '?') re += '[^/]';
    else if (c === '{') {
      re += '(?:';
      braces++;
    } else if (c === '}' && braces > 0) {
      re += ')';
      braces--;
    } else if (c === ',' && braces > 0) re += '|';
    else if (c === '[' || c === '(') return new RegExp('^' + re + '.*$');
    else re += c.replace(/[.+^$()|\]\\{}]/g, '\\$&');
  }
  return braces > 0 ? /$^/ : new RegExp('^' + re + '$');
}

// written is the file that the path p, without its links, names: itself, or the source it is
// compiled from when only that is there; undefined for none.
function written(p) {
  if (fs.existsSync(p)) return p;
  const ext = path.posix.extname(p);
  return (COMPILED[ext] || []).map((e) => p.slice(0, -ext.length) + e).find((f) => fs.existsSync(f));
}

// placeEdits edits and says what the files of h name so. h has ts, cwd, root, moves and moved (move.cjs),
// files ({name, text, sf, base}: the parsed sources and script blocks), rewrite and edit (move.cjs), and
// aliased(pattern): the absolute patterns a tsconfig's paths make of one. The answer is the notes.
function placeEdits(h) {
  const { ts, cwd, root, moves, moved, files } = h;
  const slash = (f) => f.split(path.sep).join('/');
  const notes = [];
  const note = (f, text, start, what) => {
    let line = 1;
    for (let i = text.indexOf('\n'); i >= 0 && i < start; i = text.indexOf('\n', i + 1)) line++;
    const s = `${slash(path.relative(root, moved(f) || f))}:${line}  ${what}`;
    if (!notes.includes(s)) notes.push(s);
  };
  const short = (s) => (s.length > 100 ? s.slice(0, 99) + '\u2026' : s);
  let gone; // the files that move: [from, to]
  const movedFiles = () => {
    if (gone) return gone;
    gone = [];
    const walk = (from, to) => {
      let st;
      try {
        st = fs.statSync(from);
      } catch {
        return;
      }
      if (!st.isDirectory()) {
        gone.push([from, to]);
        return;
      }
      for (const e of fs.readdirSync(from)) if (e !== 'node_modules') walk(from + '/' + e, to + '/' + e);
    };
    for (const m of moves) walk(m.from, m.to);
    return gone;
  };
  for (const f of files) {
    const at = placesOf(ts, f);
    const dir = path.posix.dirname(slash(f.name));
    const to = moved(f.name);
    const newDir = to ? path.posix.dirname(to) : dir;
    h.rewrite(f.name, f.text, at.modules);
    for (const u of at.urls) {
      if (/^([a-z][a-z0-9+.-]*:|\/|[?#])/i.test(u.text) || u.text === '') continue;
      const tail = /[?#].*$/.exec(u.text);
      const spec = tail ? u.text.slice(0, tail.index) : u.text;
      // Joined: dir is absolute, and path.posix does not take C:/ for a root.
      const target = path.posix.join(dir, spec).replace(/\/$/, '');
      const file = written(target);
      let now = moved(file || target) || file || target;
      if (file && file !== target) now = now.slice(0, -path.posix.extname(now).length) + path.posix.extname(target); // named as before
      if (newDir === dir && now === target) continue;
      let r = slash(path.relative(newDir, now)) || '.';
      if (spec.startsWith('.') && !r.startsWith('.')) r = './' + r;
      if (spec.endsWith('/')) r += '/';
      r += tail ? tail[0] : '';
      if (r === u.text) continue;
      if (file) h.edit(f.name, f.text, u.start, u.end, r);
      else note(f.name, f.text, u.start, `new URL("${u.text}", import.meta.url) names no file there is, and ${newDir === dir ? 'its directory is another now' : "is read from the file's new directory now"}`);
    }
    for (const g of at.globs) {
      const pats = g.patterns.map((p) => ({ not: p.startsWith('!'), p: p.replace(/^!/, '') }));
      const absolute = (p, d) => (p.startsWith('.') ? [path.posix.join(d, p)] : p.startsWith('/') ? [slash(cwd) + p] : p.startsWith('**') ? [d + '/' + p] : h.aliased(p));
      const taker = (d) => {
        const res = pats.map(({ not, p }) => ({ not, res: absolute(p, d).map(globPattern) }));
        return (x) => res.some((r) => !r.not && r.res.some((e) => e.test(x))) && !res.some((r) => r.not && r.res.some((e) => e.test(x)));
      };
      if (newDir !== dir && pats.some(({ p }) => {
        if (!p.startsWith('.') && !p.startsWith('**')) return false;
        const fixed = path.posix.join(dir, p).replace(/[^/]*[*?{[(].*$/, '').replace(/\/$/, '');
        return (moved(fixed) || fixed) !== path.posix.join(newDir, path.posix.relative(dir, fixed));
      })) {
        note(f.name, f.text, g.start, `${short(g.text)} takes files from the file's own directory, which is another now`);
        continue;
      }
      const before = taker(dir);
      const after = taker(newDir);
      const lost = movedFiles().filter(([a, b]) => before(a) && !after(b));
      const won = movedFiles().filter(([a, b]) => !before(a) && after(b));
      const names = (fs) => slash(path.relative(root, fs[0][1])) + (fs.length > 1 ? ` and ${fs.length - 1} more` : '');
      if (lost.length > 0) note(f.name, f.text, g.start, `${short(g.text)} took it before, and does not take ${names(lost)}`);
      if (won.length > 0) note(f.name, f.text, g.start, `${short(g.text)} did not take it before, and takes ${names(won)}`);
    }
    if (newDir !== dir) for (const o of at.own) note(f.name, f.text, o.start, `${short(o.text)} is the file's own place, which is another now`);
  }
  return notes;
}

module.exports = { placeEdits };
