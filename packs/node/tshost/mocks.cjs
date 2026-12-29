'use strict';
// What a test puts in a module's place: what the factory of vi.mock, vi.doMock, jest.mock, jest.doMock
// or unstable_mockModule returns, and the file of a __mocks__ directory. The test's imports of a name
// read the property or the export of that name there, and no type says so. A factory's objects are
// followed through what the file itself says: returns, variables and what is assigned to them,
// spreads, functions passed or called by name, vi.hoisted. What cannot be followed (an object that
// another file makes, a computed one) is said to be there, so that no answer calls a name gone
// from it.

const fs = require('node:fs');
const path = require('node:path');

// MOCKS are the calls that put what a factory returns in a module's place, as text tells them.
const MOCKS = /\b(vi|vitest|jest)\s*\.\s*(mock|doMock|unstable_mockModule)\s*\(/;
// REAL are the calls that give the module itself, whose names are not the test's.
const REAL = /^(importActual|requireActual|importOriginal|importMock|requireMock|createMockFromModule|genMockFromModule)$/;
// THROUGH are the calls that give back what they are given.
const THROUGH = /^(Promise\.resolve|Object\.(freeze|seal|assign|preventExtensions))$/;

const DEPTH = 24; // of values given by values

// standsIn reports whether a file of this name and text puts something in a module's place.
function standsIn(name, text) {
  return MOCKS.test(text) || inMocks(name);
}

// stoodFor are the files that those of files put something in the place of. A program of files that no
// project includes holds only what they import, and a mock is no import.
function stoodFor(ts, files, options) {
  const out = [];
  const named = new RegExp(MOCKS.source + '\\s*[\'"`]([^\'"`\\n]+)[\'"`]', 'g');
  for (const f of files) {
    let text;
    try {
      text = fs.readFileSync(f, 'utf8');
    } catch {
      continue; // gone since it was listed: the program says so
    }
    const specs = [...text.matchAll(named)].map((m) => m[3]);
    if (inMocks(f)) {
      const base = '../' + path.basename(f).replace(/(\.d)?\.[cm]?[jt]sx?$/, '');
      specs.push(base, ...['.js', '.jsx', '.mjs', '.cjs'].map((x) => base + x));
    }
    for (const s of specs) {
      const r = ts.resolveModuleName(s, f, options, ts.sys).resolvedModule;
      if (r && !r.isExternalLibraryImport) out.push(r.resolvedFileName);
    }
  }
  return out;
}

function inMocks(name) {
  return path.basename(path.dirname(name)) === '__mocks__';
}

class StandIns {
  // moduleOf(node) is the module (its symbol) that a call's first argument names, original() the one
  // that the file, in a __mocks__ directory, stands in for.
  constructor(ts, checker, sf, moduleOf, original) {
    this.ts = ts;
    this.checker = checker;
    this.sf = sf;
    this.modules = new Map(); // an object literal -> the modules it stands in for
    this.names = new Map(); // a name that sets a property of one no declaration has (m.x = …) -> the modules
    this.lost = []; // {module, node}: what stands in for module at node could not be followed
    this.module = undefined; // the module that the file itself stands in for
    this.exports = new Map(); // a module -> its exports by name
    this.assigned = []; // the file's assignments, of its own
    const calls = [];
    const walk = (n) => {
      if (ts.isCallExpression(n) && this.mocks(n)) calls.push(n);
      else if (ts.isBinaryExpression(n) && n.operatorToken.kind === ts.SyntaxKind.EqualsToken) this.assigned.push(n);
      ts.forEachChild(n, walk);
    };
    walk(sf);
    for (const c of calls) {
      const module = c.arguments[1] && moduleOf(c.arguments[0]);
      if (module) this.stand(module, c.arguments[1], () => this.made(c.arguments[1], 0));
    }
    if (inMocks(sf.fileName)) {
      this.module = original();
      for (const a of this.module ? this.assigned : []) {
        if (a.left.getText(sf) === 'module.exports') this.stand(this.module, a.right, () => this.value(a.right, 0));
      }
    }
  }

  // stand records that the objects literals() finds stand in for module, at node.
  stand(module, node, literals) {
    this.missed = false;
    this.set = [];
    const found = literals();
    for (const l of found) add(this.modules, l, module);
    for (const n of this.set) add(this.names, n, module);
    if (this.missed) this.lost.push({ module, node });
  }

  // mocks reports whether call is one of MOCKS.
  mocks(call) {
    const ts = this.ts;
    const e = call.expression;
    return ts.isPropertyAccessExpression(e) && ts.isIdentifier(e.expression) && MOCKS.test(`${e.expression.text}.${e.name.text}(`);
  }

  // of are the exports that the property name of the object literal stands in for. The default export is
  // none: its declaration has another name.
  of(literal, name) {
    return this.exported(this.modules.get(literal), name);
  }

  // named are the exports that a name setting a property (m.x = …) stands in for.
  named(node) {
    return this.exported(this.names.get(node), node.text);
  }

  exported(modules, name) {
    if (!modules || name === 'default') return [];
    return modules.map((m) => this.exportsOf(m).get(name)).filter(Boolean);
  }

  exportsOf(module) {
    let out = this.exports.get(module);
    if (!out) {
      this.exports.set(module, out = new Map());
      try {
        for (const e of this.checker.getExportsOfModule(module)) out.set(e.name, e);
      } catch {
        // no module
      }
    }
    return out;
  }

  // miss notes that a value could not be followed.
  miss() {
    this.missed = true;
    return [];
  }

  // bare is e without what is written around a value and leaves it the same.
  bare(e) {
    const ts = this.ts;
    for (;;) {
      if (ts.isParenthesizedExpression(e) || ts.isAsExpression(e) || ts.isNonNullExpression(e) || ts.isAwaitExpression(e) ||
        ts.isTypeAssertionExpression && ts.isTypeAssertionExpression(e) || ts.isSatisfiesExpression && ts.isSatisfiesExpression(e)) e = e.expression;
      else return e;
    }
  }

  // made are the object literals that the function fn, an expression, returns.
  made(fn, depth) {
    const ts = this.ts;
    fn = this.bare(fn);
    if (depth > DEPTH) return this.miss();
    if (ts.isArrowFunction(fn) || ts.isFunctionExpression(fn) || ts.isFunctionDeclaration(fn)) return this.returned(fn, depth);
    if (ts.isObjectLiteralExpression(fn)) return []; // options, no factory
    if (ts.isIdentifier(fn)) {
      const d = this.declaration(fn);
      if (d && ts.isFunctionDeclaration(d)) return this.returned(d, depth);
      if (d && ts.isVariableDeclaration(d) && ts.isIdentifier(d.name) && d.initializer) return this.made(d.initializer, depth + 1);
      return this.miss();
    }
    // vi.fn(() => ({ … }))
    if (ts.isCallExpression(fn) && fn.arguments.length === 1 && /^(vi|vitest|jest)\.fn$/.test(fn.expression.getText(this.sf))) return this.made(fn.arguments[0], depth + 1);
    return this.miss();
  }

  returned(fn, depth) {
    const ts = this.ts;
    if (!fn.body) return this.miss();
    if (!ts.isBlock(fn.body)) return this.value(fn.body, depth + 1);
    const out = [];
    const walk = (n) => {
      if (ts.isFunctionLike(n)) return;
      if (ts.isReturnStatement(n)) {
        if (n.expression) out.push(...this.value(n.expression, depth + 1));
        return;
      }
      ts.forEachChild(n, walk);
    };
    ts.forEachChild(fn.body, walk);
    return out;
  }

  // value are the object literals whose properties are those of the value of e.
  value(e, depth) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    e = this.bare(e);
    if (depth > DEPTH) return this.miss();
    if (ts.isObjectLiteralExpression(e)) {
      const out = [e];
      for (const p of e.properties) if (ts.isSpreadAssignment(p)) out.push(...this.value(p.expression, depth + 1));
      return out;
    }
    if (ts.isConditionalExpression(e)) return [...this.value(e.whenTrue, depth + 1), ...this.value(e.whenFalse, depth + 1)];
    if (ts.isBinaryExpression(e)) {
      if (e.operatorToken.kind === SK.CommaToken) return this.value(e.right, depth + 1);
      if (e.operatorToken.kind === SK.EqualsToken) return this.value(e.right, depth + 1);
      return [...this.value(e.left, depth + 1), ...this.value(e.right, depth + 1)]; // ||, &&, ??
    }
    if (ts.isIdentifier(e)) return e.text === 'undefined' ? [] : this.variable(e, depth);
    if (ts.isPropertyAccessExpression(e)) return this.property(this.value(e.expression, depth + 1), e.name.text, depth);
    if (ts.isCallExpression(e)) {
      const f = e.expression;
      const name = ts.isPropertyAccessExpression(f) ? f.name.text : ts.isIdentifier(f) ? f.text : '';
      if (REAL.test(name) || f.kind === SK.ImportKeyword) return [];
      const text = f.getText(this.sf);
      if (THROUGH.test(text)) return e.arguments.flatMap((a) => this.value(a, depth + 1));
      if (/^(vi|vitest)\.hoisted$/.test(text) || text === 'hoisted') return e.arguments[0] ? this.made(e.arguments[0], depth + 1) : [];
      if (ts.isIdentifier(f)) {
        const d = this.declaration(f);
        if (d && ts.isParameter(d)) return []; // the factory's own: the module's original
        return this.made(f, depth + 1);
      }
      return this.miss();
    }
    if (ts.isIdentifier(e) || ts.isNewExpression(e) || ts.isElementAccessExpression(e) || ts.isSpreadElement(e)) return this.miss();
    return []; // a literal, a function, a class: no object with the module's names, or its own
  }

  // property are the literals the property name of any of from is.
  property(from, name, depth) {
    const ts = this.ts;
    const out = [];
    let found = false;
    for (const l of from) {
      for (const p of l.properties) {
        if (!p.name || !(ts.isIdentifier(p.name) || ts.isStringLiteral(p.name)) || p.name.text !== name) continue;
        found = true;
        if (ts.isPropertyAssignment(p)) out.push(...this.value(p.initializer, depth + 1));
        else if (!ts.isShorthandPropertyAssignment(p)) this.miss();
        else {
          const s = this.checker.getShorthandAssignmentValueSymbol(p);
          const d = s && (s.declarations || [])[0];
          if (d && ts.isVariableDeclaration(d) && ts.isIdentifier(d.name)) out.push(...this.variable(d.name, depth + 1));
          else this.miss();
        }
      }
    }
    return found ? out : this.miss();
  }

  // variable are the literals that the variable id names holds, and it notes what is set on it by name.
  variable(id, depth) {
    const ts = this.ts;
    if (depth > DEPTH) return this.miss();
    const d = this.declaration(id);
    if (!d) return this.miss();
    if (ts.isNamespaceImport(d)) return []; // the module itself
    if (ts.isParameter(d)) return this.miss();
    if (ts.isBindingElement(d)) {
      // const { m } = vi.hoisted(() => ({ m: { … } }))
      const v = d.parent.parent;
      const name = d.propertyName || d.name;
      if (!ts.isVariableDeclaration(v) || !v.initializer || d.dotDotDotToken || !ts.isIdentifier(name)) return this.miss();
      return this.property(this.value(v.initializer, depth + 1), name.text, depth);
    }
    if (!ts.isVariableDeclaration(d) || !ts.isIdentifier(d.name)) return this.miss();
    const out = d.initializer ? this.value(d.initializer, depth + 1) : [];
    const same = (n) => ts.isIdentifier(n) && n.text === id.text && this.declaration(n) === d;
    for (const a of this.assigned) {
      if (same(a.left)) out.push(...this.value(a.right, depth + 1));
      else if (ts.isPropertyAccessExpression(a.left) && same(this.bare(a.left.expression))) this.set.push(a.left.name);
      else if (ts.isElementAccessExpression(a.left) && same(this.bare(a.left.expression))) this.miss();
    }
    return out;
  }

  // declaration is what the identifier names, as this file declares it: undefined for what another file does.
  declaration(id) {
    let s;
    try {
      s = this.checker.getSymbolAtLocation(id);
    } catch {
      return undefined;
    }
    const d = s && (s.declarations || [])[0];
    return d && d.getSourceFile() === this.sf ? d : undefined;
  }
}

function add(map, key, value) {
  const had = map.get(key);
  if (!had) map.set(key, [value]);
  else if (!had.includes(value)) had.push(value);
}

module.exports = { StandIns, standsIn, stoodFor };
