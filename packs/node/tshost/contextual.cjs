'use strict';
// Whose property a name written in an object literal, a component's attribute or an object pattern
// is: the declaration of it in each type TypeScript checks the literal against or reads the pattern
// from. The checker says which type that is (the contextual type), but not always the property: of
// undefined | T, of a union told apart by a literal, and of a type parameter it has inferred from
// the literal itself, it finds none, or the literal's own. So the parts of a union are asked one by
// one, those the literal's own values rule out left aside (as the language service does), and what
// was inferred gives way to what the parameter was declared with: its constraint.

const REFERENCE = 4; // ObjectFlags.Reference
const DEPTH = 24; // of literals in literals and callbacks around one

class Contextual {
  constructor(ts, checker) {
    this.ts = ts;
    this.checker = checker;
    this.at = undefined; // where a tuple's element is asked for: any node of the program
    this.asked = new Map(); // a literal or a JSX element's attributes -> its types
    this.declaredOf = new Map(); // an expression -> the types it was declared to be given as
    this.patterns = new Map(); // an object or array literal that is assigned to -> the types it reads
  }

  // properties are the symbols of the property name that literal (an object literal, or a JSX
  // element's attributes) sets: one for each type it may be of. None when no type asks for it.
  properties(literal, name) {
    let types = this.asked.get(literal);
    if (!types) this.asked.set(literal, types = this.fitting(this.parts(this.contextual(literal)), literal));
    const own = withinLiteral(this.ts, literal);
    const found = this.of(types, name).filter((s) => !own(s));
    if (found.length > 0 && !found.every((s) => this.inLiteral(s))) return found;
    // Nothing, or what the checker inferred of another literal: the type as it was declared.
    for (const s of this.of(this.fitting(this.declared(literal, 0), literal), name)) if (!found.includes(s) && !own(s)) found.push(s);
    return found;
  }

  // read are the symbols of the property name that an object pattern reads: a binding pattern, or an
  // object literal assigned to.
  read(pattern, name) {
    const types = this.ts.isObjectLiteralExpression(pattern) ? this.assignedFrom(pattern) : this.parts(this.typeAt(pattern));
    return this.of(types, name);
  }

  // of are the distinct symbols of the property name of types.
  of(types, name) {
    const out = [];
    for (const t of types) {
      const s = this.property(t, name);
      if (s && !out.includes(s)) out.push(s);
    }
    return out;
  }

  property(t, name) {
    try {
      return this.checker.getPropertyOfType(t, name);
    } catch {
      return undefined;
    }
  }

  typeAt(n) {
    try {
      return this.checker.getTypeAtLocation(n);
    } catch {
      return undefined;
    }
  }

  // inLiteral is whether an object literal, and no type, declares s.
  inLiteral(s) {
    const ds = s.declarations || [];
    return ds.length > 0 && ds.every((d) => d.parent && this.ts.isObjectLiteralExpression(d.parent));
  }

  // contextual is the type literal is checked against. A literal spread into another is so for that
  // one, which not every compiler says.
  contextual(n) {
    let t;
    try {
      t = this.checker.getContextualType(n);
    } catch {
      return undefined;
    }
    if (t) return t;
    const SK = this.ts.SyntaxKind;
    let p = n.parent;
    while (p && this.passes(p, n)) {
      n = p;
      p = p.parent;
    }
    if (p && (p.kind === SK.SpreadAssignment || p.kind === SK.JsxSpreadAttribute)) return this.contextual(p.parent);
    return undefined;
  }

  // passes is whether expression p has the value of n, its part, so that what p is given as n is.
  passes(p, n) {
    const SK = this.ts.SyntaxKind;
    switch (p.kind) {
      case SK.ParenthesizedExpression:
      case SK.NonNullExpression:
        return true;
      case SK.ConditionalExpression:
        return p.condition !== n;
      case SK.BinaryExpression:
        switch (p.operatorToken.kind) {
          case SK.BarBarToken:
          case SK.QuestionQuestionToken:
            return true;
          case SK.AmpersandAmpersandToken:
          case SK.CommaToken:
            return p.right === n;
          default:
            return false;
        }
      default:
        return false;
    }
  }

  // parts are the types t may be, but for undefined, null and the like, which have no property.
  parts(t, out = [], depth = 0) {
    if (!t || depth > 8) return out;
    const union = t.isUnionType ? t.isUnionType() : t.isUnion && t.isUnion();
    if (union) {
      const all = t.isUnionType ? t.getTypes() : t.types;
      for (const p of all || []) this.parts(p, out, depth + 1);
    } else if (!out.includes(t)) {
      out.push(t);
    }
    return out;
  }

  // fitting are those of types that no property of the literal rules out by its value ({kind: 'a'}
  // is no {kind: 'b'}); all of them when each is ruled out.
  fitting(types, literal) {
    if (types.length < 2 || !this.ts.isObjectLiteralExpression(literal)) return types;
    const fit = types.filter((t) => !this.ruledOut(t, literal));
    return fit.length > 0 ? fit : types;
  }

  ruledOut(t, literal) {
    const checker = this.checker;
    try {
      if (checker.isTypeInvalidDueToUnionDiscriminant) return checker.isTypeInvalidDueToUnionDiscriminant(t, literal);
      return literal.properties.some((p) => {
        const name = this.nameOf(p);
        const s = name !== null && this.property(t, name);
        const want = s && checker.getTypeOfSymbolAtLocation(s, p);
        if (!want || !this.isLiteral(want)) return false;
        const has = this.typeAt(p.initializer || p.name);
        return !!has && !checker.isTypeAssignableTo(has, want);
      });
    } catch {
      return false;
    }
  }

  // isLiteral is whether t is a literal's type or a union of them (native compiler's types).
  isLiteral(t) {
    if (t.isUnionType()) return t.getTypes().every((p) => this.isLiteral(p));
    return t.isLiteralType();
  }

  nameOf(p) {
    const n = p.name && propertyName(this.ts, p.name);
    return n ? n.text : null;
  }

  // declared are the types expression n is given as, by what the declarations around it say and
  // not what the checker inferred from n: the parameter's own type, whose type parameters stand for
  // their constraints.
  declared(n, depth) {
    let out = this.declaredOf.get(n);
    if (!out) {
      this.declaredOf.set(n, []); // in its own answer: none
      try {
        out = depth > DEPTH ? [] : this.declaredAs(n, n.parent, depth + 1);
      } catch {
        out = [];
      }
      this.declaredOf.set(n, out);
    }
    return out;
  }

  declaredAs(n, p, depth) {
    const ts = this.ts;
    const SK = ts.SyntaxKind;
    if (!p) return [];
    this.at = n;
    if (this.passes(p, n)) return this.declared(p, depth);
    // { a: { b } = n } = x: a default, of what a is.
    if (p.kind === SK.BinaryExpression) return p.operatorToken.kind === SK.EqualsToken && p.right === n ? this.taken(p, p.parent) : [];
    switch (p.kind) {
      case SK.PropertyAssignment:
        return p.initializer === n ? this.member(p.parent, p, depth) : [];
      case SK.SpreadAssignment:
      case SK.JsxSpreadAttribute:
        return this.declared(p.parent, depth);
      case SK.JsxExpression:
        return this.declared(p, depth);
      case SK.JsxAttribute:
        return this.member(p.parent, p, depth);
      case SK.JsxOpeningElement:
      case SK.JsxSelfClosingElement:
        return this.parameter(p, 0);
      case SK.ArrayLiteralExpression:
        // [...] spread into another, or into a call: its elements are that one's.
        if (p.parent && p.parent.kind === SK.SpreadElement) return this.declared(p.parent, depth);
        return this.elements(this.declared(p, depth), p.elements.indexOf(n));
      case SK.CallExpression:
      case SK.NewExpression: {
        const i = (p.arguments || []).indexOf(n);
        return i < 0 ? [] : this.parameter(p, i);
      }
      case SK.ArrowFunction:
        return p.body === n ? this.returned(p, depth) : [];
      case SK.ReturnStatement: {
        let f = p.parent;
        while (f && !ts.isFunctionLike(f)) f = f.parent;
        return f ? this.returned(f, depth) : [];
      }
      default:
        return [];
    }
  }

  // member are the types of the property that p, one of holder's, sets.
  member(holder, p, depth) {
    const name = this.nameOf(p);
    if (name === null) return [];
    const out = [];
    for (const t of this.fitting(this.declared(holder, depth), holder)) {
      const s = this.property(t, name);
      if (s) this.parts(this.checker.getTypeOfSymbolAtLocation(s, p), out);
    }
    return out;
  }

  // elements are the types of the i-th element of an array or a tuple of types.
  elements(types, i) {
    const out = [];
    for (const of of types) {
      const t = this.constraint(of);
      const s = i >= 0 && this.property(t, String(i)); // a tuple's
      if (s) {
        this.parts(this.checker.getTypeOfSymbolAtLocation(s, this.at), out);
        continue;
      }
      const args = this.arguments(t);
      if (args.length > 0) this.parts(args[args.length - 1], out);
    }
    return out;
  }

  // arguments are the types a reference to a generic gives its parameters; the checker may add one
  // for `this` after them.
  arguments(t) {
    if (t.isTypeReference ? !t.isTypeReference() : !(t.objectFlags & REFERENCE)) return [];
    const target = t.isTypeReference ? t.getTarget() : t.target;
    const args = this.checker.getTypeArguments(t);
    return args.slice(0, (target.elementFlags || []).length || (target.typeParameters || []).length || args.length);
  }

  // constraint is t, or what a type parameter must be of.
  constraint(t) {
    const is = t.isTypeParameter && t.isTypeParameter();
    return (is && this.checker.getBaseConstraintOfType(t)) || t;
  }

  // parameter are the types call's i-th argument is given as, as the function declares them.
  parameter(call, i) {
    const sig = this.checker.getResolvedSignature(call);
    const decl = sig && (this.checker.declarationOf ? this.checker.declarationOf(sig) : sig.declaration);
    if (!decl || !decl.parameters) return [];
    const params = decl.parameters.filter((p) => !(p.name && p.name.text === 'this'));
    const last = params[params.length - 1];
    const p = i < params.length ? params[i] : last && last.dotDotDotToken ? last : undefined;
    if (!p || !p.type) return [];
    const types = this.parts(this.typeAt(p.type)).flatMap((t) => this.parts(this.constraint(t)));
    return p.dotDotDotToken && call.arguments ? this.elements(types, i - params.indexOf(p)) : types;
  }

  // returned are the types function f gives back, by the type it is given as itself.
  returned(f, depth) {
    const SK = this.ts.SyntaxKind;
    const as = f.kind === SK.MethodDeclaration || f.kind === SK.GetAccessor
      ? (this.ts.isObjectLiteralExpression(f.parent) ? this.member(f.parent, f, depth) : [])
      : this.declared(f, depth);
    if (f.kind === SK.GetAccessor) return as;
    const out = [];
    for (const t of as) {
      for (const s of this.checker.getSignaturesOfType(this.constraint(t), 0)) {
        for (const r of this.parts(this.checker.getReturnTypeOfSignature(s))) {
          this.parts(this.constraint(r), out);
          // An async function's: what its promise holds.
          for (const a of this.arguments(r)) this.parts(this.constraint(a), out);
        }
      }
    }
    return out;
  }

  // assignedFrom are the types an object or array literal that is assigned to takes apart; none for
  // any other literal.
  assignedFrom(literal) {
    let out = this.patterns.get(literal);
    if (!out) {
      this.patterns.set(literal, []);
      try {
        out = this.taken(literal, literal.parent);
      } catch {
        out = [];
      }
      this.patterns.set(literal, out);
    }
    return out;
  }

  taken(n, p) {
    const SK = this.ts.SyntaxKind;
    this.at = n;
    while (p && p.kind === SK.ParenthesizedExpression) {
      n = p;
      p = p.parent;
    }
    if (!p) return [];
    switch (p.kind) {
      case SK.BinaryExpression: {
        if (p.operatorToken.kind !== SK.EqualsToken || p.left !== n) return [];
        const outer = this.taken(p, p.parent); // { a: { b } = {} } = x: the = is a default
        return outer.length > 0 ? outer : this.parts(this.typeAt(p.right));
      }
      case SK.ForOfStatement:
        return p.initializer === n ? this.elements(this.parts(this.typeAt(p.expression)), -1) : [];
      case SK.PropertyAssignment: {
        if (p.initializer !== n) return [];
        const name = this.nameOf(p);
        const out = [];
        if (name !== null) for (const s of this.of(this.assignedFrom(p.parent), name)) this.parts(this.checker.getTypeOfSymbolAtLocation(s, p), out);
        return out;
      }
      case SK.ArrayLiteralExpression:
        return this.elements(this.assignedFrom(p), p.elements.indexOf(n));
      default:
        return [];
    }
  }

  // isAssigned is whether an object literal is a pattern: assigned to, not a value.
  isAssigned(literal) {
    const SK = this.ts.SyntaxKind;
    for (let n = literal, p = literal.parent; p; n = p, p = p.parent) {
      switch (p.kind) {
        case SK.ParenthesizedExpression:
        case SK.ArrayLiteralExpression:
        case SK.ObjectLiteralExpression:
          continue;
        case SK.PropertyAssignment:
          if (p.initializer !== n) return false;
          continue;
        case SK.SpreadElement:
        case SK.SpreadAssignment:
          continue;
        case SK.BinaryExpression:
          if (p.operatorToken.kind !== SK.EqualsToken || p.left !== n) return false;
          return true;
        case SK.ForOfStatement:
        case SK.ForInStatement:
          return p.initializer === n;
        default:
          return false;
      }
    }
    return false;
  }
}

// propertyName is the node whose text names a property, an identifier or a string literal ("k",
// ["k"]); undefined for a name no source spells.
function propertyName(ts, name) {
  if (ts.isIdentifier(name) || ts.isStringLiteral(name) || ts.isNoSubstitutionTemplateLiteral(name)) return name;
  if (ts.isComputedPropertyName(name) && (ts.isStringLiteral(name.expression) || ts.isNoSubstitutionTemplateLiteral(name.expression))) return name.expression;
  return undefined;
}

// withinLiteral tells of a property's symbol whether every declaration of it is a property of the
// literal holding o (o itself, or one it is nested in through literals): a generic call's argument
// is its own contextual type while its type argument is inferred, so the property found is the
// literal's own or a sibling's, which the checker finds or not by the order it met them.
function withinLiteral(ts, o) {
  let root = o;
  while (root.parent && (ts.isObjectLiteralExpression(root.parent) || ts.isArrayLiteralExpression(root.parent) || ts.isPropertyAssignment(root.parent) || ts.isParenthesizedExpression(root.parent) || ts.isSpreadElement(root.parent) || ts.isShorthandPropertyAssignment(root.parent))) {
    root = root.parent;
  }
  const sf = o.getSourceFile();
  return (prop) => {
    const ds = prop.declarations || [];
    return ds.length > 0 && ds.every((d) => d.getSourceFile() === sf && d.pos >= root.pos && d.end <= root.end);
  };
}

module.exports = { Contextual, propertyName };
