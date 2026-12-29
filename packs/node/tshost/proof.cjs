'use strict';
// jk's TypeScript host: the proof of a refactoring's change (worker/extract with prove; protocol
// ExtractParams.Prove), once jkd has written it. The proof compares the program of the tree before
// the change with the program after it, as the next check would make it from the one before. A
// change of edits only (a rename, a signature) has its tree before made from the disk with the
// edits undone, from the program the host last made (so only what differs is parsed again), or
// afresh where the host holds none (one ended while idle, or that gave its programs back): what
// the host last read does not matter. A change that moves files has its tree before in the program
// the host made when it said what the move edits (move.cjs). The proof answers:
//
//   unknown  when the host holds no program of a project from before a move, or the program after
//            differs from the one before by anything but the change (a file changed since the host
//            last read it), or the change touches a file no project of the member holds;
//   refuted  when a file the change can reach has an error the tree before did not have, or, for a
//            change that moves files, an import resolves to another module than it did;
//   proven   otherwise.
//
// Which files the change can reach is what the program's shape-following says (host.cjs,
// noteShapes): the changed files, and every file importing a file whose declaration signature
// changed or whose declaration file names a file the change reached. A file outside that set reads
// nothing the change made: what a module exposes to its importers is its declaration file, and
// what that names. Where that cannot be followed (a changed file that augments another module or
// the global scope, a changed declaration file, a compiler without the builder's signatures) every
// file of the program is checked again. The set is checked by the compiler itself, file by file,
// as `tsc --noEmit` does; a file with no error after the change needs no reading of the tree
// before, and in one with errors each must be one it had before: the same by its code and line,
// the lines moved by the change's own edits mapped back.

const fs = require('node:fs');
const path = require('node:path');

const { resolvedOf: importsOf } = require('./facts.cjs');

// maxErrors bounds the errors a refuted change's answer lists.
const maxErrors = 500;

// proveChange answers p (p.prove: {edits, moves}) through the host's own functions h:
// compilerFor, isNative, program, nearestConfig, projectOf.
//
// A refuted change is one jkd restores, file by file, to the tree before: the host takes back the
// programs it had of that tree, so the next change tried (the rename with its uses by name too) is
// proven from them as the first was.
function proveChange(p, h) {
  const saved = []; // {proj, builder, host} as they were before this proof
  const answer = (verdict, fields) => {
    if (verdict === 'refuted') {
      for (const s of saved) {
        s.proj.builder = s.builder;
        s.proj.host = s.host;
      }
    }
    return { proof: Object.assign({ verdict }, fields) };
  };
  const unknown = (why) => answer('unknown', { why });
  const cwd = p.cwd || process.cwd();
  const root = p.root;
  const c = h.compilerFor(cwd);
  if (!c) return unknown(`no TypeScript compiler is installed for ${p.member} (typescript in node_modules)`);
  if (h.isNative(c)) return unknown(`TypeScript ${c.version} is the native compiler, whose program this host does not hold`);
  const ts = c.ts;
  const slash = (f) => f.split(path.sep).join('/');
  const canon = (f) => (ts.sys.useCaseSensitiveFileNames ? slash(f) : slash(f).toLowerCase());
  const rel = (f) => slash(path.relative(root, f));
  const ch = p.prove || {};
  const moves = (ch.moves || []).map((m) => ({ from: slash(path.resolve(root, m.from)), to: slash(path.resolve(root, m.to)) }));
  // after is where file f (absolute, as before) is after the change.
  const after = (f) => {
    const k = canon(f);
    for (const m of moves) {
      const from = canon(m.from);
      if (k === from) return m.to;
      if (k.startsWith(from + '/')) return m.to + slash(f).slice(m.from.length);
    }
    return slash(f);
  };
  // edits by the canonical path of the file before the change.
  const edits = new Map();
  // No program reads a package's entries, which a move edits: they say where others find its files.
  const changes = (ch.edits || []).filter((e) => moves.length === 0 || path.posix.basename(e.path) !== 'package.json');
  for (const e of changes) {
    const k = canon(path.resolve(root, e.path));
    if (!edits.has(k)) edits.set(k, []);
    edits.get(k).push(e);
  }
  // touched are the files the change edited or moved, by their canonical paths after it: each
  // as the change spells it (dir: a directory moved, whose files the program after holds moved).
  const touched = new Map();
  for (const e of changes) {
    const f = after(slash(path.resolve(root, e.path)));
    touched.set(canon(f), { f });
  }
  for (const m of moves) {
    // A directory moved is its files, each found moved in the program after.
    let dir = false;
    try {
      dir = fs.statSync(m.to).isDirectory();
    } catch {
      // gone: the program after says so
    }
    touched.set(canon(m.to), { f: m.to, dir });
  }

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
  for (const t of touched.values()) add(h.nearestConfig(t.dir ? path.join(t.f, 'index.ts') : t.f, cwd));
  if (configs.length === 0) return unknown(`${p.member} has no tsconfig.json or jsconfig.json, so no program holds the files the change touched`);

  // The tree before a change of edits only: each edited file's text with its edits undone.
  let beforeText;
  if (moves.length === 0) {
    beforeText = new Map();
    for (const [k, es] of edits) {
      if (configs.some((cfg) => canon(cfg) === k)) return unknown(`the change edits ${rel(k)}, a project's configuration`);
      let now;
      try {
        now = fs.readFileSync(path.resolve(root, es[0].path), 'utf8');
      } catch (err) {
        return unknown(`${es[0].path} cannot be read: ${err.message}`);
      }
      const was = undone(now, es);
      if (was === undefined) return unknown(`${es[0].path} does not read as the change wrote it`);
      beforeText.set(k, was);
    }
  }

  const held = new Set(); // the files of the programs after
  const changed = new Set(); // the files the programs after hold anew
  const errors = []; // the new errors, each at its place after the change
  const refuse = (sf, e) => {
    if (errors.length >= maxErrors) return;
    errors.push({ severity: 'error', code: `ts${e.code}`, message: e.text, location: { file: rel(sf.fileName), line: e.line, col: e.col } });
  };
  let checked = 0;
  let files = 0;
  let imports = 0;
  let clean = true; // every file of every program is without error after, as far as known
  for (const cfg of configs) {
    let made;
    if (beforeText) {
      made = h.program(c, cwd, cfg, undefined, undefined, undefined, (f) => beforeText.get(canon(f)));
      if (!made.parsed || !made.builder) return unknown(`${rel(cfg)} could not be read`);
    }
    const proj = h.projectOf(c, cfg);
    if (!proj) return unknown(`this host holds no program of ${rel(cfg)} from before the change`);
    const old = proj.builder;
    if (made && made.warm && !made.kept) settle(old, edits, canon);
    saved.push({ proj, builder: old, host: proj.host });
    const was = old.getProgram();
    // The errors the old builder keeps, by path, taken before the program after replaces it: only
    // once it has gone through every file its own change affected, since until then it keeps a
    // file's errors from the program before it.
    const st = old.state;
    const settled = st && st.semanticDiagnosticsPerFile instanceof Map && st.changedFilesSet instanceof Set &&
      st.changedFilesSet.size === 0 && !st.affectedFiles;
    const kept = settled ? new Map(st.semanticDiagnosticsPerFile) : null;
    const wasGlobal = errorCount(ts, [...was.getOptionsDiagnostics(), ...was.getGlobalDiagnostics(), ...was.getConfigFileParsingDiagnostics()]);
    const got = h.program(c, cwd, cfg);
    if (!got.parsed || !got.builder) return answer('refuted', { why: `${rel(cfg)} could not be read` });
    const builder = got.builder;
    const now = builder.getProgram();
    // The program after is the program before and the change, and nothing else.
    const diff = differences(ts, was, now, after, edits, canon, rel);
    if (diff.unknown) return unknown(diff.unknown);
    for (const k of diff.changed) changed.add(k);
    for (const sf of now.getSourceFiles()) held.add(canon(sf.fileName));
    if (errorCount(ts, [...now.getOptionsDiagnostics(), ...now.getGlobalDiagnostics(), ...now.getConfigFileParsingDiagnostics()]) > wasGlobal) {
      return answer('refuted', { why: `${rel(cfg)} has a problem it did not have` });
    }
    if (wasGlobal > 0) clean = false;
    // A move whose edits rewrite only module specifiers, every import resolving as before, binds
    // every name as before: no file but the changed ones can read anything new.
    let specifiers = false;
    if (moves.length > 0) {
      const res = sameImports(was, now, after, canon, rel, cfg);
      if (res.why) return answer('refuted', { why: res.why });
      imports += res.imports;
      specifiers = specifiersOnly(ts, was, edits, canon, configs);
    }
    let shapes = got.kept ? { files: new Set() } : got.shapes || { whole: true };
    if (specifiers) shapes = { files: new Set() };
    const whole = !specifiers && (shapes.whole || diff.changedFiles.some((sf) => affectsOthers(sf)));
    const sources = now.getSourceFiles().filter((sf) => !/\/node_modules\//.test(sf.fileName));
    files += sources.length;
    for (const sf of sources) {
      if (!whole && !shapes.files.has(sf.resolvedPath) && !diff.changed.has(canon(sf.fileName))) {
        if (clean && !cleanBefore(ts, was, kept, diff.before(sf))) clean = false;
        continue;
      }
      const before = diff.before(sf);
      const ae = errorsOf(ts, now, null, sf, lineMap(sf.text, before && edits.get(canon(before.fileName)), 'after'));
      checked++;
      if (ae.length === 0) continue; // nothing new can be in it: the tree before need not be read
      clean = false;
      const be = before ? errorsOf(ts, was, kept, before, lineMap(before.text, edits.get(canon(before.fileName)), 'before')) : [];
      const left = be.map((e) => e.key);
      for (const e of ae) {
        const i = left.indexOf(e.key);
        if (i < 0) refuse(sf, e);
        else left.splice(i, 1);
      }
    }
  }
  if (errors.length > 0) {
    const first = errors[0];
    const more = errors.length > 1 ? ` (and ${errors.length - 1} more)` : '';
    return answer('refuted', { why: `${first.location.file}:${first.location.line} has an error it did not have: ${first.message}${more}`, errors });
  }
  for (const [k, t] of touched) {
    if (t.dir || configs.some((cfg) => canon(cfg) === k)) continue;
    if (!held.has(k)) return unknown(`${rel(t.f)} is in no project's program this host holds`);
    if (!changed.has(k)) return unknown(`${rel(t.f)} reads the same in this host's program as on disk: the program is not the tree before the change`);
  }
  const n = (x, one) => `${x} ${one}${x === 1 ? '' : 's'}`;
  const what = clean ? 'the project type-checks' : 'no new error';
  let said = `${what}: the TypeScript host checked again the ${n(checked, 'file')} the change can reach, of ${files}`;
  if (moves.length > 0) said = `every import (${imports}) resolves as before, and ${said}`;
  return answer('proven', { said });
}

// settle checks the files of the tree before (builder, made from the host's last program with the
// change's edits undone) that the undoing affected, when the last program differed from that tree
// only in files the change edits, as when it was a program of the tree after read by a pass that
// passed over the errors of the files the edits reach (the graph's refresh, run between a refuted
// try and the next on a loaded machine). What it checks is then what the proof reaches anyway.
// Their errors before are what lets it say the project type-checks, as it does with no pass
// between. A last program that differed in any other file leaves the builder as it is: what it
// did not check stays unknown.
function settle(builder, edits, canon) {
  const st = builder.state;
  if (!st || !(st.changedFilesSet instanceof Set) || st.changedFilesSet.size === 0) return;
  for (const k of st.changedFilesSet) {
    if (!edits.has(canon(String(k)))) return;
  }
  while (builder.getSemanticDiagnosticsOfNextAffectedFile());
}

// differences compares the program before (was) with the program after (now): every file of now is
// the file of was at its path before the change (after maps a path before to its path after), the
// same source file where the change left it alone, and where it edited it, the text before with the
// edits (by canonical path before) applied. unknown says what else differs. changed are the
// canonical paths, after, of the files the change made anew; before(sf) is a file of now as it was.
function differences(ts, was, now, after, edits, canon, rel) {
  const out = { changed: new Set(), changedFiles: [], unknown: '' };
  const byAfter = new Map(); // canonical path after -> source file before
  for (const sf of was.getSourceFiles()) byAfter.set(canon(after(sf.fileName)), sf);
  out.before = (sf) => byAfter.get(canon(sf.fileName));
  const seen = new Set();
  for (const sf of now.getSourceFiles()) {
    const k = canon(sf.fileName);
    seen.add(k);
    const b = byAfter.get(k);
    if (b === sf) continue;
    if (!b) {
      out.unknown = `${rel(sf.fileName)} is new in the program, and the change did not make it`;
      return out;
    }
    const es = edits.get(canon(b.fileName));
    const moved = canon(b.fileName) !== k;
    if (!es && !moved && b.text === sf.text) continue; // read again (written back as it was)
    if (!es && !moved) {
      out.unknown = `${rel(sf.fileName)} changed since this host last read it`;
      return out;
    }
    const want = es ? applied(b.text, es) : b.text;
    if (want !== sf.text) {
      out.unknown = `${rel(sf.fileName)} does not read as the tree before with the change`;
      return out;
    }
    out.changed.add(k);
    out.changedFiles.push(sf, b);
  }
  for (const [k, sf] of byAfter) {
    if (!seen.has(k)) {
      out.unknown = `${rel(sf.fileName)} left the program, and the change did not move it`;
      return out;
    }
  }
  return out;
}

// specifiersOnly says every edit (by canonical path before) is inside a string literal of a file of
// prog (a module specifier, which sameImports compared) or in a config file of the change's.
function specifiersOnly(ts, prog, edits, canon, configs) {
  if (typeof ts.getTokenAtPosition !== 'function') return false;
  const byPath = new Map();
  for (const sf of prog.getSourceFiles()) byPath.set(canon(sf.fileName), sf);
  for (const [k, es] of edits) {
    if (configs.some((cfg) => canon(cfg) === k)) continue;
    const sf = byPath.get(k);
    if (!sf) return false;
    for (const e of es) {
      let pos;
      try {
        pos = sf.getPositionOfLineAndCharacter(e.line - 1, utf16Col(sf.text, e.line, e.col));
      } catch {
        return false;
      }
      const tok = ts.getTokenAtPosition(sf, pos);
      if (!tok || !ts.isStringLiteralLike(tok) || pos < tok.getStart(sf) || pos + e.old.length > tok.end) return false;
    }
  }
  return true;
}

// utf16Col is the 0-based UTF-16 column of the 1-based byte column col on 1-based line of text.
function utf16Col(text, line, col) {
  let s = 0;
  for (let i = 1; i < line; i++) s = text.indexOf('\n', s) + 1;
  const end = text.indexOf('\n', s);
  const l = text.slice(s, end < 0 ? text.length : end);
  return Buffer.from(l, 'utf8').subarray(0, col - 1).toString('utf8').length;
}

// affectsOthers says a changed file reaches files that do not import it: a script (no module), one
// that augments another module or the global scope, a declaration file.
function affectsOthers(sf) {
  if (sf.isDeclarationFile) return true;
  if (sf.moduleAugmentations && sf.moduleAugmentations.length > 0) return true;
  if (!sf.externalModuleIndicator && !sf.commonJsModuleIndicator && !/\.json$/.test(sf.fileName)) return true;
  return /\bdeclare\s+global\b/.test(sf.text);
}

function errorCount(ts, ds) {
  return ds.filter((d) => d.category === ts.DiagnosticCategory.Error).length;
}

// errorsOf are sf's errors in prog (syntax, binding, types), each keyed by its code and its line as
// lines maps it; kept are the errors a builder keeps by path (or null), read where it holds the
// file's. Otherwise prog's checker reads the file: the program's own, which the builder's next
// check reuses.
function errorsOf(ts, prog, kept, sf, lines) {
  const k = kept && kept.get(sf.resolvedPath);
  const sem = Array.isArray(k) ? k.concat(programDiagnostics(prog, sf)) : prog.getSemanticDiagnostics(sf);
  const ds = prog.getSyntacticDiagnostics(sf).concat(sem);
  return ds.filter((d) => d.category === ts.DiagnosticCategory.Error).map((d) => {
    const at = d.start === undefined ? undefined : sf.getLineAndCharacterOfPosition(d.start);
    const line = at ? at.line + 1 : 0;
    const col = at ? Buffer.byteLength(sf.text.slice(d.start - at.character, d.start), 'utf8') + 1 : 0;
    const text = ts.flattenDiagnosticMessageText(d.messageText, ' ').replace(/\s+/g, ' ').trim().replace(/\.$/, '');
    return { key: `${d.code}:${lines(line)}`, code: d.code, line, col, text };
  });
}

function programDiagnostics(prog, sf) {
  return typeof prog.getProgramDiagnostics === 'function' ? prog.getProgramDiagnostics(sf) : [];
}

// cleanBefore says a file the change does not reach had no error before, as far as the builder
// kept its errors (one it kept none of counts as unknown: not clean).
function cleanBefore(ts, prog, kept, sf) {
  if (!sf || !kept) return false;
  const k = kept.get(sf.resolvedPath);
  if (!Array.isArray(k)) return false;
  return errorCount(ts, k) === 0 && errorCount(ts, prog.getSyntacticDiagnostics(sf)) === 0;
}

// lineMap maps a line of text (a file before the change, or after: side) to the same line on the
// other side's terms: a line before or after every edit keeps its place counted from the file's
// end of the edits before it; a line an edit spans is that edit's.
function lineMap(text, es, side) {
  if (!es || es.length === 0) return (line) => String(line);
  const sorted = es.slice().sort((a, b) => a.line - b.line || a.col - b.col);
  const ranges = []; // [first, last, delta so far after it]
  let delta = 0;
  for (let i = 0; i < sorted.length; i++) {
    const e = sorted[i];
    const added = (e.new.match(/\n/g) || []).length - (e.endLine - e.line);
    const first = side === 'before' ? e.line : e.line + delta;
    const last = side === 'before' ? e.endLine : e.line + delta + (e.new.match(/\n/g) || []).length;
    delta += added;
    ranges.push({ first, last, delta, i });
  }
  return (line) => {
    let d = 0;
    for (const r of ranges) {
      if (line < r.first) break;
      if (line <= r.last) return `e${r.i}`;
      d = r.delta;
    }
    // A line after an edit: its line before the change.
    return String(side === 'before' ? line : line - d);
  };
}

// undone is the text before the edits es (1-based lines and byte columns of that text, each with
// the text it replaced) from the text after them; undefined when after does not hold each edit's
// new text where it falls. It copies after into the text before up to each edit, by the place the
// copy has reached in the text before, then the edit's old text for its new.
function undone(after, es) {
  const sorted = es.slice().sort((a, b) => a.line - b.line || a.col - b.col);
  let out = '';
  let i = 0; // in after
  let line = 1;
  let col = 1; // byte column in the text before, where out ends
  const copy = (ch) => {
    out += ch;
    if (ch === '\n') {
      line++;
      col = 1;
    } else col += Buffer.byteLength(ch, 'utf8');
  };
  for (const e of sorted) {
    while (line < e.line || (line === e.line && col < e.col)) {
      if (i >= after.length) return undefined;
      const cp = after.codePointAt(i);
      const ch = String.fromCodePoint(cp);
      copy(ch);
      i += ch.length;
    }
    if (line !== e.line || col !== e.col || !after.startsWith(e.new, i)) return undefined;
    i += e.new.length;
    for (const ch of e.old) copy(ch);
  }
  out += after.slice(i);
  return applied(out, es) === after ? out : undefined;
}

// applied is text with the edits es (1-based lines, byte columns, each with the text it replaces)
// applied; undefined when an edit does not read what it says it replaces.
function applied(text, es) {
  const starts = [0];
  for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) starts.push(i + 1);
  const off = (line, col) => {
    const s = starts[line - 1];
    if (s === undefined) return -1;
    const end = line < starts.length ? starts[line] : text.length;
    return s + Buffer.from(text.slice(s, end), 'utf8').subarray(0, col - 1).toString('utf8').length;
  };
  const sorted = es.slice().sort((a, b) => b.line - a.line || b.col - a.col);
  let out = text;
  for (const e of sorted) {
    const a = off(e.line, e.col);
    const b = off(e.endLine, e.endCol);
    if (a < 0 || b < a || out.slice(a, b) !== e.old) return undefined;
    out = out.slice(0, a) + e.new + out.slice(b);
  }
  return out;
}

// sameImports says whether every import of every file of now resolves to the module (by its path
// after the change) the same import of the file did in was: why says where one does not.
function sameImports(was, now, after, canon, rel, cfg) {
  const before = new Map();
  for (const sf of was.getSourceFiles()) {
    if (/\/node_modules\//.test(sf.fileName)) continue;
    before.set(canon(after(sf.fileName)), { sf, to: importsOf(was, sf) });
  }
  let imports = 0;
  for (const sf of now.getSourceFiles()) {
    if (/\/node_modules\//.test(sf.fileName)) continue;
    const b = before.get(canon(sf.fileName));
    if (!b) return { why: `${rel(sf.fileName)} is in ${rel(cfg)}'s program, which it was not` };
    const is = importsOf(now, sf);
    if (is === undefined || b.to === undefined) return { why: 'this TypeScript does not say what an import resolves to' };
    if (is.length !== b.to.length) return { why: `${rel(sf.fileName)} has ${is.length} imports, ${b.to.length} before` };
    for (let i = 0; i < is.length; i++) {
      const x = is[i] === null ? null : canon(is[i]);
      const y = b.to[i] === null ? null : canon(after(b.to[i]));
      if (x !== y) {
        return { why: `an import in ${rel(sf.fileName)} resolves to ${is[i] ? rel(is[i]) : 'nothing'}, where it resolved to ${b.to[i] ? rel(after(b.to[i])) : 'nothing'}` };
      }
    }
    imports += is.length;
  }
  return { imports };
}

module.exports = { proveChange, applied, undone, lineMap };
