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
const Module = require('node:module');
const { createRequire } = Module;
const { pascal, spells } = require('./components.cjs');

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
        onceOnly(path.join(path.dirname(corePkg), 'lib', 'plugins', 'vue-tsx.js'));
        t = { stamp, version, core: require(path.dirname(corePkg)), volar: require(volarMain) };
      } catch (err) {
        return { missing: `the project's Vue tooling (@vue/language-core ${version}) could not be loaded: ${err && err.message ? err.message : err}` };
      }
      if (typeof t.core.createVueLanguagePlugin !== 'function' || typeof t.volar.proxyCreateProgram !== 'function') {
        return { missing: `the project's Vue tooling (@vue/language-core ${version}) has no createVueLanguagePlugin and proxyCreateProgram` };
      }
      if (![3, 4, 6].includes(t.core.createVueLanguagePlugin.length) || typeof t.core.createParsedCommandLine !== 'function' || typeof t.core.getAllExtensions !== 'function') {
        return { missing: `jk does not know how the project's Vue tooling (@vue/language-core ${version}) reads a component: it knows vue-tsc 2.0.24 to 3.4` };
      }
      loaded.set(corePkg, t);
    }
    return t;
  }
  return { missing: 'the project installs no Vue tooling (vue-tsc, or @vue/language-core)' };
}

// onceOnly loads the tooling's code generator (file) as its vue-tsc runs it: up to 2.2, a component that is
// generated for the third time in one process is taken for one a person types in, and gets other code,
// with which the compiler reports errors that vue-tsc does not.
function onceOnly(file) {
  let text;
  try {
    text = fs.readFileSync(file, 'utf8');
  } catch {
    return; // the tooling itself says what it lacks
  }
  const once = text.replace(/\(fileEditTimes\.get\(fileName\) \?\? 0\) >= 2/g, 'false');
  if (once === text || require.cache[file]) return;
  const m = new Module(file, module);
  m.filename = file;
  m.paths = Module._nodeModulePaths(path.dirname(file));
  require.cache[file] = m;
  m._compile(once, file);
  m.loaded = true;
}

// project is what a tsconfig project needs to read its components: the extensions the tooling
// claims (to parse the configuration with, so its file list holds the components) and the
// compiler's createProgram through the tooling, whose components' generated code and maps the last
// program's `generated` gives. One per project and compiler: the tooling keeps its state by the
// configuration's path. Volar 2.5 (vue-tsc 3.4.5) hands its setup the scripts by file name and
// maps by getMapper; 2.4 (vue-tsc 2.0.24 to 3.4.4) a language that holds both.
function project(ts, t, configPath) {
  const vueOptions = t.core.createParsedCommandLine(ts, ts.sys, configPath.split(path.sep).join('/')).vueOptions;
  // vue-tsc 3.0 and 3.1 write the types their code names beside vue's before they check, as their command does.
  if (typeof t.core.writeGlobalTypes === 'function') t.core.writeGlobalTypes(vueOptions, ts.sys.writeFile);
  const exts = t.core.getAllExtensions(vueOptions);
  const p = {
    tooling: t,
    extraFileExtensions: exts.map((e) => ({ extension: e.slice(1), isMixedContent: true, scriptKind: ts.ScriptKind.Deferred })),
    generated: undefined, // a program's file -> what it was generated from, null for a file of code
  };
  // born is a component's file in a program -> what it was made from. The tooling makes a component's code
  // anew for a program with other options, and not alike each time (2.0 puts its global types into another
  // component), while a file whose text stands is given as it was first made: only that one's map fits it.
  const born = new WeakMap();
  let made; // file name -> what the tooling last made of the component
  p.generated = (sf) => born.get(sf) || null;
  const scripts = typeof t.core.getMapper === 'function'; // Volar 2.5
  let plain; // the program's own getSourceFileByPath
  const create = t.volar.proxyCreateProgram(ts, (options) => {
    const program = ts.createProgram(options);
    plain = program.getSourceFileByPath;
    return program;
  }, (ts, options) => ({
    languagePlugins: [languagePlugin(ts, t.core, options, vueOptions, scripts)],
    setup: scripts
      ? ({ getScript, getServiceScript }) => {
        made = (fileName) => {
          const [service, target] = getServiceScript(fileName);
          if (!service || target.fileName !== fileName) return null;
          return { snapshot: target.snapshot, root: getScript(fileName).generated.root, service, map: t.core.getMapper(target, service.code) };
        };
      }
      : (language) => {
        made = (fileName) => {
          const script = language.scripts.get(fileName);
          const gen = script && script.generated;
          const service = gen && gen.languagePlugin.typescript && gen.languagePlugin.typescript.getServiceScript(gen.root);
          return service ? { snapshot: script.snapshot, root: gen.root, service, map: language.maps.get(service.code, script) } : null;
        };
      },
  }));
  p.createProgram = (options) => {
    const program = create(options);
    for (const sf of program.getSourceFiles()) {
      if (!born.has(sf) && exts.some((e) => sf.fileName.endsWith(e))) born.set(sf, made(sf.fileName));
    }
    // Volar puts a component's text before its generated code in the file it gives by path, and up to
    // 2.4.28 (vue-tsc 3.0 to 3.3) throws where the component was edited since: the file is right without.
    const [filled, own] = [program.getSourceFileByPath, plain];
    program.getSourceFileByPath = (p) => {
      try {
        return filled(p);
      } catch {
        return own(p);
      }
    };
    return program;
  };
  return p;
}

// languagePlugin is the tooling's reader of components, made as its own vue-tsc makes it.
function languagePlugin(ts, core, options, vueOptions, scripts) {
  if (core.createVueLanguagePlugin.length !== 6) return core.createVueLanguagePlugin(ts, options.options, vueOptions, scripts ? undefined : (id) => id);
  // vue-tsc 2.0, which puts its global types into the first root file.
  const name = (f) => ts.sys.useCaseSensitiveFileNames ? f.split(path.sep).join('/') : f.split(path.sep).join('/').toLowerCase();
  const roots = new Set(options.rootNames.map(name));
  return core.createVueLanguagePlugin(ts, (id) => id, () => '', (f) => roots.has(name(f)), options.options, vueOptions);
}

// Maps gives, for a source file of the program, the map from its text to the component it was
// generated from (null for a file no tooling generated); generated is project's.
class Maps {
  constructor(ts, generated, version) {
    this.ts = ts;
    this.generated = generated;
    this.version = version; // the tooling's
    this.bySf = new WeakMap();
    this.declared = new Map(); // a component's file -> what it takes and sends (components.cjs)
    this.named = undefined;
  }

  // filesNamed is the project's components by the name a template has for one: my-card.vue's is MyCard.
  filesNamed(program) {
    if (this.named) return this.named;
    this.named = new Map();
    for (const sf of program.getSourceFiles()) {
      if (sf.fileName.includes('/node_modules/') || !this.of(sf)) continue;
      const name = pascal(path.basename(sf.fileName, path.extname(sf.fileName)));
      this.named.set(name, [...(this.named.get(name) || []), sf]);
    }
    return this.named;
  }

  of(sf) {
    if (!this.generated) return null;
    if (this.bySf.has(sf)) return this.bySf.get(sf);
    let m = null;
    const gen = this.generated(sf);
    if (gen) {
      const src = gen.snapshot.getText(0, gen.snapshot.getLength());
      const ir = gen.root.ir || gen.root.sfc || gen.root._sfc || {}; // the last is vue-tsc 2.1's
      const scripts = [ir.script, ir.scriptSetup].filter((b) => b && typeof b.startTagEnd === 'number').map((b) => [b.startTagEnd, b.endTagStart]);
      m = new ComponentMap(this.ts, sf, src, gen.service.preventLeadingOffset ? 0 : src.length, gen.map, gen.service.scriptKind, scripts);
      const t = ir.template;
      if (t) m.template = { ast: t.ast, start: t.startTagEnd, lang: t.lang || 'html', src: t.attrs && typeof t.attrs.src === 'string' ? t.attrs.src : '' };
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
    this.template = null; // {ast: Vue's tree of it, start: where its content starts in src, lang, src: the file it is in}
    this.head = null; // the component's first block's tag name, [start, end) in src
  }

  // inScript says whether a position of src is in a script block (else it is in the template, or
  // another block the tooling reads).
  inScript(off) {
    return this.scripts.some(([s, e]) => off >= s && off < e);
  }

  // range is [start, end) in src of the generated [pos, end) when a mapping a reference may
  // follow carries it there and src spells the same name there (a template's as HTML has it, too:
  // sub-title for subTitle); null otherwise (generated code).
  range(pos, end) {
    if (pos < this.lead) return null;
    const text = this.sf.text.slice(pos, end);
    for (const [s, e] of this.map.toSourceRange(pos - this.lead, end - this.lead, false, navigable)) {
      const src = this.src.slice(s, e);
      if (src === text || (!this.inScript(s) && spells(src, text))) return [s, e];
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
