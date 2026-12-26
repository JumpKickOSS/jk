'use strict';
// jk's TypeScript host: Vue single-file components (*.vue) in a project's exact facts, read the way
// the project's own `vue-tsc` reads them. The project's Vue tooling (@vue/language-core, through
// the vue-tsc it installs, and the @volar/typescript beside it) turns each component into the
// TypeScript its checker reads, its script blocks and its template's expressions alike, with a
// map back to the component; the host builds its program through that tooling's own
// createProgram, so the program holds the components and an import of `./X.vue` resolves, and the
// facts pass (facts.cjs) keeps a component's facts only where a name maps back to the same name
// in the component. The tooling is loaded from the project, never bundled; without it, or on a
// compiler with no JavaScript API (TypeScript 7), components keep the syntactic tier's facts and
// the pass says why.

const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');

// tooling is the project at cwd's Vue tooling: {core, volar, version, stamp}, or {missing} with
// the reason there is none. Found as vue-tsc finds its own: vue-tsc's package from the project,
// @vue/language-core and @volar/typescript from vue-tsc (pnpm installs them beside it, not at the
// project's top); else @vue/language-core and @volar/typescript from the project itself.
const loaded = new Map(); // language-core's package.json -> {stamp, core, volar, version}
function tooling(cwd) {
  const req = createRequire(path.join(cwd, 'package.json'));
  const from = [];
  try {
    from.push(createRequire(req.resolve('vue-tsc/package.json')));
  } catch {
    // no vue-tsc: perhaps the language core alone
  }
  from.push(req);
  for (const r of from) {
    let corePkg;
    let volarMain;
    try {
      corePkg = r.resolve('@vue/language-core/package.json');
      volarMain = r.resolve('@volar/typescript');
    } catch {
      continue;
    }
    const stamp = fs.statSync(corePkg).mtimeMs;
    let t = loaded.get(corePkg);
    if (!t || t.stamp !== stamp) {
      const version = JSON.parse(fs.readFileSync(corePkg, 'utf8')).version;
      try {
        t = { stamp, version, core: require(path.dirname(corePkg)), volar: require(volarMain) };
      } catch (err) {
        return { missing: `the project's Vue tooling (@vue/language-core ${version}) could not be loaded: ${err && err.message ? err.message : err}` };
      }
      if (typeof t.core.createVueLanguagePlugin !== 'function' || typeof t.volar.proxyCreateProgram !== 'function') {
        return { missing: `the project's Vue tooling (@vue/language-core ${version}) has no createVueLanguagePlugin and proxyCreateProgram` };
      }
      loaded.set(corePkg, t);
    }
    return t;
  }
  return { missing: 'the project installs no Vue tooling (vue-tsc, or @vue/language-core)' };
}

// project is what a tsconfig project needs to read its components: the extensions the tooling
// claims (to parse the configuration with, so its file list holds the components) and the
// compiler's createProgram through the tooling, whose components' generated code and maps the last
// program's `generated` gives. One per project and compiler: the tooling keeps its state by the
// configuration's path. Volar 2.5 (vue-tsc 3.4.5) hands its setup the scripts by file name and
// maps by getMapper; 2.4 a language that holds both.
function project(ts, t, configPath) {
  const vueOptions = t.core.createParsedCommandLine(ts, ts.sys, configPath.split(path.sep).join('/')).vueOptions;
  const exts = t.core.getAllExtensions(vueOptions);
  const p = {
    tooling: t,
    extraFileExtensions: exts.map((e) => ({ extension: e.slice(1), isMixedContent: true, scriptKind: ts.ScriptKind.Deferred })),
    generated: undefined,
  };
  const scripts = typeof t.core.getMapper === 'function'; // Volar 2.5
  p.createProgram = t.volar.proxyCreateProgram(ts, ts.createProgram, (ts, options) => ({
    languagePlugins: [t.core.createVueLanguagePlugin(ts, options.options, vueOptions, scripts ? undefined : (id) => id)],
    setup: scripts
      ? ({ getScript, getServiceScript }) => {
        p.generated = (fileName) => {
          const [service, target] = getServiceScript(fileName);
          if (!service || target.fileName !== fileName) return null;
          return { snapshot: target.snapshot, root: getScript(fileName).generated.root, service, map: t.core.getMapper(target, service.code) };
        };
      }
      : (language) => {
        p.generated = (fileName) => {
          const script = language.scripts.get(fileName);
          const gen = script && script.generated;
          const service = gen && gen.languagePlugin.typescript && gen.languagePlugin.typescript.getServiceScript(gen.root);
          return service ? { snapshot: script.snapshot, root: gen.root, service, map: language.maps.get(service.code, script) } : null;
        };
      },
  }));
  return p;
}

// Maps gives, for a source file of the program, the map from its text to the component it was
// generated from (null for a file no tooling generated); generated is project's.
class Maps {
  constructor(ts, generated) {
    this.ts = ts;
    this.generated = generated;
    this.bySf = new WeakMap();
  }

  of(sf) {
    if (!this.generated) return null;
    if (this.bySf.has(sf)) return this.bySf.get(sf);
    let m = null;
    const gen = this.generated(sf.fileName);
    if (gen) {
      const src = gen.snapshot.getText(0, gen.snapshot.getLength());
      const ir = gen.root.ir || gen.root.sfc || {};
      const scripts = [ir.script, ir.scriptSetup].filter((b) => b && typeof b.startTagEnd === 'number').map((b) => [b.startTagEnd, b.endTagStart]);
      m = new ComponentMap(this.ts, sf, src, gen.service.preventLeadingOffset ? 0 : src.length, gen.map, gen.service.scriptKind, scripts);
      // The component's own place: its first block's tag name.
      const first = Math.min(...[ir.template, ir.script, ir.scriptSetup, ...(ir.styles || []), ...(ir.customBlocks || [])]
        .filter((b) => b && typeof b.start === 'number').map((b) => b.start));
      const tag = Number.isFinite(first) && /^<([A-Za-z][\w-]*)/.exec(src.slice(first, first + 64));
      if (tag) m.head = [first + 1, first + 1 + tag[1].length];
    }
    this.bySf.set(sf, m);
    return m;
  }
}

// ComponentMap maps positions in a component's generated file (sf: the component's text blanked,
// then the generated code from lead on) to the component's own text (src).
class ComponentMap {
  constructor(ts, sf, src, lead, map, scriptKind, scripts) {
    this.ts = ts;
    this.sf = sf;
    this.src = src;
    this.lead = lead;
    this.map = map;
    this.js = scriptKind === ts.ScriptKind.JS || scriptKind === ts.ScriptKind.JSX;
    this.lines = undefined;
    this.scripts = scripts; // the script blocks' contents, [start, end) in src
    this.head = null; // the component's first block's tag name, [start, end) in src
  }

  // inScript says whether a position of src is in a script block (else it is in the template, or
  // another block the tooling reads).
  inScript(off) {
    return this.scripts.some(([s, e]) => off >= s && off < e);
  }

  // range is [start, end) in src of the generated [pos, end) when a mapping a reference may
  // follow carries it there and src spells the same text there; null otherwise (generated code).
  range(pos, end) {
    if (pos < this.lead) return null;
    const text = this.sf.text.slice(pos, end);
    for (const [s, e] of this.map.toSourceRange(pos - this.lead, end - this.lead, false, navigable)) {
      if (this.src.slice(s, e) === text) return [s, e];
    }
    return null;
  }

  // at is one position of src a generated position maps to (any mapping), or -1.
  at(pos) {
    if (pos < this.lead) return -1;
    for (const [s] of this.map.toSourceLocation(pos - this.lead)) return s;
    return -1;
  }

  // lineCol is the 0-based line and 1-based UTF-8 byte column of a position of src.
  lineCol(off) {
    if (!this.lines) this.lines = this.ts.computeLineStarts(this.src);
    const lc = this.ts.computeLineAndCharacterOfPosition(this.lines, off);
    return [lc.line, Buffer.byteLength(this.src.slice(off - lc.character, off), 'utf8') + 1];
  }

  // span is a fact's span ([line, col, endCol] or [line, col, endLine, endCol]) of the source
  // range [s, e).
  span(s, e) {
    const [la, ca] = this.lineCol(s);
    const [lb, cb] = this.lineCol(e);
    return la === lb ? [la + 1, ca, cb] : [la + 1, ca, lb + 1, cb];
  }
}

// navigable is a mapping a reference may follow: the language tools' own test for finding
// references (navigation on, with or without conditions).
function navigable(data) {
  return !!data.navigation;
}

module.exports = { tooling, project, Maps };
