'use strict';
// jk's TypeScript host: what a Vue component declares and uses beside the names its TypeScript has.
//
// The Vue tooling (vue.cjs) gives the checker code it generates from a component. That code differs
// from one version of vue-tsc to the next, and says some things only in a comment or in a type of its
// own, so three things are read here from what the person wrote, alike for every version:
//
//   - the props, events, slots and options a component declares in place (defineProps<{ … }>(),
//     methods: { … }) are the component's, which other files name: they get ids under its default
//     export (member);
//   - a name the generated code hands on to the template (__VLS_ctx.save) is the binding, the prop or
//     the option it was made from (standsFor);
//   - a template's tags, refs, directives and events, and the events emit names, are uses (uses).
//
// What a template writes and no reading could follow is a gap of the file: an answer about it is not
// complete.

const TERM = '.';
const METHOD = '().';

const MACROS = new Map([['defineProps', 'props'], ['defineEmits', 'emits'], ['defineSlots', 'slots']]);
const OPTIONS = new Set(['props', 'emits', 'methods', 'computed']);
const RETURNS = new Set(['data', 'setup']);

const ELEMENT = 1; // the kinds of Vue's template nodes
const ATTRIBUTE = 6;
const DIRECTIVE = 7;
const NATIVE = 0; // an element's tagType: an HTML element's

function camel(s) {
  return s.replace(/-(\w)/g, (_, c) => c.toUpperCase());
}

function pascal(s) {
  const c = camel(s);
  return c.charAt(0).toUpperCase() + c.slice(1);
}

// spells is whether a template's text src writes name: as it is, or as HTML has it (sub-title for
// subTitle, my-card for MyCard).
function spells(src, name) {
  return src === name || (src.includes('-') && (camel(src) === name || pascal(src) === name));
}

// bare is expression e without the types and parentheses around it.
function bare(ts, e) {
  while (e && (ts.isAsExpression(e) || ts.isParenthesizedExpression(e) || (ts.isSatisfiesExpression && ts.isSatisfiesExpression(e)))) e = e.expression;
  return e;
}

// around is the node around n, past types and parentheses.
function around(ts, n) {
  let p = n.parent;
  while (p && (ts.isAsExpression(p) || ts.isParenthesizedExpression(p) || (ts.isSatisfiesExpression && ts.isSatisfiesExpression(p)))) p = p.parent;
  return p;
}

function nameOf(ts, name) {
  return name && (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) ? name.text : '';
}

// calleeName is the name of what call n calls, less what it is a property of.
function calleeName(ts, n) {
  const e = bare(ts, n.expression);
  return ts.isIdentifier(e) ? e.text : ts.isPropertyAccessExpression(e) ? e.name.text : '';
}

// calledName is the identifier call n calls by: save of save(), of __VLS_ctx.save() and of
// __VLS_unwrap(save, …)[0]().
function calledName(ts, n) {
  let e = bare(ts, n.expression);
  if (ts.isElementAccessExpression(e)) e = bare(ts, e.expression);
  if (ts.isCallExpression(e) && generated(calleeName(ts, e))) e = bare(ts, e.arguments[0]);
  if (e && ts.isPropertyAccessExpression(e)) e = e.name;
  return e && ts.isIdentifier(e) ? e : undefined;
}

function generated(name) {
  return name.startsWith('__VLS_');
}

// isOptions is whether object literal o is a component's options: a default export, or what
// defineComponent is called with.
function isOptions(ts, o) {
  const p = around(ts, o);
  if (!p) return false;
  if (ts.isCallExpression(p)) return calleeName(ts, p) === 'defineComponent' || calleeName(ts, p) === 'extend';
  return ts.isExportAssignment(p) || (ts.isVariableDeclaration(p) && generated(nameOf(ts, p.name)));
}

// member is what decl, whose name the component spells, is of the component itself: [container, name,
// suffix] with the container '' for a prop and an option, which a template names alike; null for what
// is no member of it.
function member(ts, decl) {
  const p = decl.parent;
  const name = nameOf(ts, decl.name);
  if (!p || !name) return null;
  const suffix = ts.isMethodSignature(decl) || ts.isMethodDeclaration(decl) ? METHOD : TERM;
  const of = (kind) => [kind === 'props' ? '' : kind, name, suffix];
  if (ts.isTypeLiteralNode(p)) {
    let t = p.parent;
    while (t && (ts.isParenthesizedTypeNode(t) || ts.isUnionTypeNode(t) || ts.isIntersectionTypeNode(t))) t = t.parent;
    if (t && (ts.isTypeAliasDeclaration(t) || ts.isVariableDeclaration(t)) && generated(nameOf(ts, t.name))) { // a variable's in vue-tsc 2.0
      const kind = /^__VLS_\w*(Props|Emit|Slots)$/.exec(t.name.text);
      return kind ? of({ Props: 'props', Emit: 'emits', Slots: 'slots' }[kind[1]]) : null;
    }
    const macro = t && ts.isCallExpression(t) && MACROS.get(calleeName(ts, t));
    return macro ? of(macro) : null;
  }
  if (!ts.isObjectLiteralExpression(p) || ts.isShorthandPropertyAssignment(decl)) return null;
  const at = around(ts, p);
  if (!at) return null;
  if (ts.isCallExpression(at)) {
    const macro = at.arguments.includes(p) && MACROS.get(calleeName(ts, at));
    return macro ? of(macro) : null;
  }
  if (ts.isVariableDeclaration(at) && /^__VLS_(props|emits?)Option$/i.test(nameOf(ts, at.name))) return of(/emit/i.test(at.name.text) ? 'emits' : 'props');
  if (ts.isPropertyAssignment(at)) {
    const option = nameOf(ts, at.name);
    return OPTIONS.has(option) && isOptions(ts, at.parent) ? of(option === 'emits' ? 'emits' : 'props') : null;
  }
  // data() { return { … } }, data: () => ({ … })
  let f = at;
  if (ts.isReturnStatement(at)) for (f = at.parent; f && !ts.isFunctionLike(f); f = f.parent);
  if (!f || !ts.isFunctionLike(f)) return null;
  const holds = ts.isMethodDeclaration(f) ? f : around(ts, f);
  return holds && holds.parent && (ts.isMethodDeclaration(holds) || ts.isPropertyAssignment(holds)) && RETURNS.has(nameOf(ts, holds.name)) && isOptions(ts, holds.parent) ? of('props') : null;
}

// isDefault is whether decl gives a prop its default: a property of withDefaults' second argument, or
// of the copy of it that the generated code keeps.
function isDefault(ts, decl) {
  const o = decl.parent;
  if (!o || !ts.isObjectLiteralExpression(o)) return false;
  let at = around(ts, o);
  if (at && ts.isCallExpression(at)) {
    if (calleeName(ts, at) === 'withDefaults') return at.arguments[1] === o || bare(ts, at.arguments[1]) === o;
    at = around(ts, at);
  }
  return !!at && ts.isVariableDeclaration(at) && /^__VLS_\w*[dD]efaults/.test(nameOf(ts, at.name));
}

// Component reads one component: f is its FileFacts.
class Component {
  constructor(f) {
    this.f = f;
    this.ts = f.ts;
    this.vm = f.vm;
    this.written = new Map(); // an offset in the template -> the name of the value the code there reads
    this.used = new Set(); // the offsets a reference was recorded at
    this.hit = new Set(); // those, and the ones of a declaration
    this.tags = new Map(); // an offset in the template -> what its name resolves to
    this.scope = null; // a node of the template's code, from which its names are resolved
  }

  // saw notes that the generated identifier n writes the component's text at offset off, and names s
  // (undefined for nothing the checker knows).
  saw(off, n, s) {
    if (this.vm.inScript(off)) return;
    this.scope = this.scope || n;
    const p = n.parent;
    const of = this.ts.isPropertyAccessExpression(p) && p.name === n ? p.expression : null; // __VLS_ctx, or a value the template writes
    if (!of || !this.vm.range(of.getStart(this.f.sf), of.getEnd())) this.written.set(off, n.text);
    if (s && !this.tags.has(off)) this.tags.set(off, s);
  }

  // binding is what the script's top level calls name, undefined for nothing.
  binding(name) {
    const checker = this.f.checker;
    const s = typeof checker.resolveName === 'function' ? checker.resolveName(name, this.scope || this.f.sf, this.ts.SymbolFlags.Value, false) : undefined;
    const d = s && s.declarations && s.declarations[0];
    return d && d.getSourceFile() === this.f.sf ? s : undefined;
  }

  // uses records what the template and the script name that the generated code does not say.
  uses() {
    const t = this.vm.template;
    if (!t) return;
    if (t.ast && t.lang === 'html' && !t.src) this.nodes(t.ast, new Set());
  }

  nodes(n, seen) {
    if (!n || typeof n !== 'object' || seen.has(n)) return;
    seen.add(n);
    if (n.type === ELEMENT) this.element(n);
    for (const c of n.children || []) this.nodes(c, seen);
    for (const b of n.branches || []) this.nodes(b, seen);
  }

  element(n) {
    const base = this.vm.template.start;
    const at = base + n.loc.start.offset + 1;
    let own;
    if (n.tagType !== NATIVE && !n.tag.includes('.')) {
      own = this.binding(n.tag) || this.binding(camel(n.tag)) || this.binding(pascal(n.tag));
      const ids = own ? this.f.idsOf(this.f.resolve(own)) : [];
      const end = base + n.loc.end.offset;
      const close = /<\/([^\s>]+)\s*>$/.exec(this.vm.src.slice(at, end));
      for (const [s, e] of [[at, at + n.tag.length], ...(close && close[1] === n.tag && !n.isSelfClosing ? [[end - close[0].length + 2, end - close[0].length + 2 + n.tag.length]] : [])]) {
        if (!this.hit.has(s)) for (const id of ids) this.ref(id, s, e);
      }
    }
    // What the tag's component is given: its file, and a grade where only the names say so.
    const known = own || this.tags.get(at);
    const to = { sf: known ? this.fileOf(this.f.resolve(known)) : undefined, grade: undefined };
    if (!known && n.tagType !== NATIVE && n.tag !== 'slot') {
      // A component registered for every template that the project's types do not say: the file of its name.
      const files = this.f.maps.filesNamed(this.f.ids.program).get(pascal(n.tag)) || [];
      if (files.length === 1) {
        [to.sf, to.grade] = [files[0], 'inferred'];
        this.ref(this.f.componentId(to.sf), at, at + n.tag.length, 'reference', to.grade);
      }
    }
    if (n.tag === 'slot') {
      const name = (n.props || []).find((p) => p.type === ATTRIBUTE && p.name === 'name' && p.value);
      if (name) {
        const s = base + name.value.loc.start.offset + (this.vm.src[base + name.value.loc.start.offset] === name.value.content[0] ? 0 : 1);
        if (!this.used.has(s)) for (const id of this.namedIn(this.f.sf, 'slots', name.value.content)) this.ref(id, s, s + name.value.content.length, 'read');
      }
      return;
    }
    for (const p of n.props || []) this.prop(p, base, to);
  }

  // prop records what attribute p names: something of the component's in file to.sf, or of the script's.
  prop(p, base, to) {
    const from = base + p.loc.start.offset;
    if (p.type === ATTRIBUTE) {
      if (p.name !== 'ref') this.passed(to, 'props', p.name, from);
      if (p.name !== 'ref' || !p.value || !p.value.content) return;
      const s = this.binding(p.value.content); // ref="card" fills the script's card
      const d = s && s.valueDeclaration;
      if (!d || !this.ts.isVariableDeclaration(d)) return;
      const at = base + p.value.loc.start.offset + (this.vm.src[base + p.value.loc.start.offset] === p.value.content[0] ? 0 : 1);
      if (!this.hit.has(at)) for (const id of this.f.idsOf(s)) this.ref(id, at, at + p.value.content.length, 'write');
      return;
    }
    if (p.type !== DIRECTIVE) return;
    const kind = { on: 'emits', bind: 'props', model: 'props', slot: 'slots' }[p.name];
    if (kind) {
      if (p.arg && p.arg.isStatic) this.passed(to, kind, p.arg.content, base + p.arg.loc.start.offset);
      return;
    }
    const own = this.binding('v' + pascal(p.name)); // v-focus is the script's vFocus
    if (own && !this.hit.has(from) && !this.hit.has(from + 2)) for (const id of this.f.idsOf(this.f.resolve(own))) this.ref(id, from, from + 2 + p.name.length);
  }

  // passed records that the template gives the component of file to.sf the prop, the slot or the
  // listener name, written at offset at, where the generated code did not say so.
  passed(to, kind, name, at) {
    if (!to.sf || this.used.has(at)) return;
    for (const id of this.namedIn(to.sf, kind, name)) this.ref(id, at, at + name.length, { props: 'write', slots: 'read', emits: 'reference' }[kind], to.grade);
  }

  // namedIn are the ids of the prop, event or slot name (as kind says) that the component in sf declares.
  namedIn(sf, kind, name) {
    for (const o of this.declared(sf)[kind]) {
      for (const n of new Set([name, camel(name)])) {
        const ids = this.f.idsOf(this.f.propertyOf(o, n));
        if (ids.length > 0) return ids;
      }
    }
    return [];
  }

  // fileOf is the component's file that s, what a tag names, is the default export of; undefined when
  // it is none of the project's.
  fileOf(s) {
    const ts = this.ts;
    const d = s && s.declarations && s.declarations[0];
    if (!d) return undefined;
    const sf = d.getSourceFile();
    if (ts.isExportAssignment(d) && this.f.maps.of(sf)) return sf;
    // Card: typeof import('./Card.vue')['default'], a component registered for every template
    let found;
    const look = (n) => {
      if (found) return;
      if (ts.isTypeQueryNode(n) && ts.isIdentifier(n.exprName)) { // AppLink: typeof AppLink, which the file imports
        const to = this.f.resolve(this.f.checker.getSymbolAtLocation(n.exprName));
        const at = to && to.declarations && to.declarations.find((x) => ts.isExportAssignment(x));
        if (at && this.f.maps.of(at.getSourceFile())) found = at.getSourceFile();
      }
      if (ts.isImportTypeNode(n) && ts.isLiteralTypeNode(n.argument)) {
        const m = this.f.checker.getSymbolAtLocation(n.argument.literal);
        const file = m && (m.declarations || []).find((x) => ts.isSourceFile(x));
        if (file && this.f.maps.of(file)) found = file;
      }
      ts.forEachChild(n, look);
    };
    if (d.type) look(d.type);
    return found;
  }

  // declared are the types and objects that say what the component in sf takes (props, slots) and
  // sends (emits), as written there.
  declared(sf) {
    const all = this.f.maps.declared;
    let got = all.get(sf);
    if (got) return got;
    got = { props: [], emits: [], slots: [] };
    all.set(sf, got);
    const ts = this.ts;
    const visit = (n) => {
      if (ts.isCallExpression(n)) {
        const macro = MACROS.get(calleeName(ts, n));
        if (got[macro]) got[macro].push(...(n.typeArguments || []), ...n.arguments.map((a) => bare(ts, a)).filter((a) => ts.isObjectLiteralExpression(a)));
      } else if (ts.isPropertyAssignment(n) && got[nameOf(ts, n.name)] && ts.isObjectLiteralExpression(n.parent) && isOptions(ts, n.parent)) {
        got[n.name.text].push(bare(ts, n.initializer));
      }
      ts.forEachChild(n, visit);
    };
    visit(sf);
    return got;
  }

  // standsFor is the declaration that decl, one of the component's generated code or a prop's default,
  // hands on: the script's binding of __VLS_ctx.save, made from { save: save as typeof save } or
  // { save: typeof save }; the prop of a default. null for any other.
  standsFor(decl) {
    const ts = this.ts;
    const name = nameOf(ts, decl.name);
    if (!name || !decl.parent) return null;
    if (isDefault(ts, decl)) {
      for (const o of this.declared(decl.getSourceFile()).props) {
        const s = this.f.propertyOf(o, name);
        if (s) return s;
      }
      return null;
    }
    const m = this.f.maps.of(decl.getSourceFile());
    if (m.range(decl.name.getStart(m.sf), decl.name.getEnd())) return null;
    let from;
    if (ts.isShorthandPropertyAssignment(decl)) return this.f.resolve(this.f.checker.getShorthandAssignmentValueSymbol(decl)) || null;
    if (ts.isPropertyAssignment(decl)) from = bare(ts, decl.initializer);
    else if (ts.isPropertySignature(decl) && decl.type && ts.isTypeQueryNode(decl.type)) from = decl.type.exprName;
    if (!from || !ts.isIdentifier(from) || from.text !== name) return null;
    return this.f.resolve(this.f.checker.getSymbolAtLocation(from)) || null;
  }

  // call records the event that a call of emit or $emit names.
  call(n) {
    const ts = this.ts;
    const a = n.arguments[0];
    if (!a || !(ts.isStringLiteral(a) || ts.isNoSubstitutionTemplateLiteral(a))) return;
    const e = calledName(ts, n);
    if (!e || (e.text !== '$emit' && !this.isEmit(e))) return;
    for (const id of this.namedIn(this.f.sf, 'emits', a.text)) this.f.key(id, 'reference', a);
  }

  // isEmit is whether identifier e is what defineEmits gave.
  isEmit(e) {
    const s = this.f.resolve(this.f.checker.getSymbolAtLocation(e));
    let d = s && (s.valueDeclaration || (s.declarations && s.declarations[0]));
    const to = d && !this.ts.isVariableDeclaration(d) && this.f.maps.of(d.getSourceFile()) ? this.standsFor(d) : null;
    if (to) d = to.valueDeclaration;
    const init = d && this.ts.isVariableDeclaration(d) && bare(this.ts, d.initializer);
    return !!init && this.ts.isCallExpression(init) && calleeName(this.ts, init) === 'defineEmits';
  }

  // ref records a use the person wrote at [s, e) of the component.
  ref(id, s, e, rel = 'reference', grade = undefined) {
    this.hit.add(s);
    this.used.add(s);
    const r = { to: id, rel, file: 0, span: this.vm.span(s, e) };
    if (grade) r.grade = grade;
    this.f.refs.push(r);
  }

  // gaps are the parts of the component that could not be followed: a template in another language or
  // file, and a name the template writes as the script does, of which no reading said what it is.
  gaps(names) {
    const line = (off) => this.vm.lineCol(off)[0] + 1;
    const t = this.vm.template;
    if (t && t.src) return [{ line: line(t.start), text: `<template src="${t.src}">`, why: 'the template is in another file, which is not read with the component' }];
    if (t && t.lang !== 'html' && this.written.size === 0) return [{ line: line(t.start), text: `<template lang="${t.lang}">`, why: 'the Vue tooling does not read a template in this language' }];
    const out = [];
    for (const [off, name] of [...this.written].sort((a, b) => a[0] - b[0])) {
      if (!this.hit.has(off) && names.has(name)) out.push({ line: line(off), text: name, why: `what it names was not found (Vue tooling ${this.f.maps.version})` });
    }
    return out.slice(0, 20);
  }
}

module.exports = { Component, isDefault, member, pascal, spells };
