package syntactic

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"

	ts "github.com/odvcencio/gotreesitter"
)

// What a call sees, for a change of parameters that passes each call the caller's own value: the
// names declared inside the functions around it (Call.Scope, read with the call) and the names its
// file declares at the top (TopNames). The compiler's check after the change proves what this
// reads: it is syntax, without types, so a name it finds may be of another type than the one
// wanted, and the check then refuses the change.

// goScopeAt is the names a call at pos sees inside the functions around it (stack is the nodes
// above it, outermost first), outermost first, and the name offset of the function declaration it
// is in (-1 for none), and whether a function literal inside it holds the call. A block's
// declarations count when they end before the call; a function's parameters, results and receiver
// when the call is in its body.
func goScopeAt(stack []ast.Node, pos token.Pos, src []byte, off func(token.Pos) int) ([]Local, int, bool) {
	var scope []Local
	encl := -1
	lit := false
	typ := func(e ast.Expr) string {
		if e == nil {
			return ""
		}
		return string(src[off(e.Pos()):off(e.End())])
	}
	add := func(name, t string) {
		if name != "_" && name != "" {
			scope = append(scope, Local{Name: name, Type: t})
		}
	}
	fields := func(fl *ast.FieldList) {
		if fl == nil {
			return
		}
		for _, f := range fl.List {
			for _, n := range f.Names {
				add(n.Name, typ(f.Type))
			}
		}
	}
	var decl func(s ast.Stmt)
	decl = func(s ast.Stmt) {
		switch x := s.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, l := range x.Lhs {
					if id, ok := l.(*ast.Ident); ok {
						add(id.Name, "")
					}
				}
			}
		case *ast.DeclStmt:
			if gd, ok := x.Decl.(*ast.GenDecl); ok && (gd.Tok == token.VAR || gd.Tok == token.CONST) {
				for _, sp := range gd.Specs {
					if vs, ok := sp.(*ast.ValueSpec); ok {
						for _, n := range vs.Names {
							add(n.Name, typ(vs.Type))
						}
					}
				}
			}
		case *ast.LabeledStmt:
			decl(x.Stmt)
		}
	}
	before := func(list []ast.Stmt) {
		for _, s := range list {
			if s.End() > pos {
				break
			}
			decl(s)
		}
	}
	init := func(s ast.Stmt) {
		if s != nil && s.End() <= pos {
			decl(s)
		}
	}
	for i, n := range stack {
		var inner ast.Node
		if i+1 < len(stack) {
			inner = stack[i+1]
		}
		switch x := n.(type) {
		case *ast.FuncDecl:
			if x.Body != nil && inner == ast.Node(x.Body) {
				encl = off(x.Name.Pos())
				fields(x.Recv)
				fields(x.Type.Params)
				fields(x.Type.Results)
			}
		case *ast.FuncLit:
			if inner == ast.Node(x.Body) {
				lit = lit || encl >= 0
				fields(x.Type.Params)
				fields(x.Type.Results)
			}
		case *ast.BlockStmt:
			before(x.List)
		case *ast.CaseClause:
			before(x.Body)
		case *ast.CommClause:
			init(x.Comm)
			before(x.Body)
		case *ast.IfStmt:
			init(x.Init)
		case *ast.ForStmt:
			init(x.Init)
		case *ast.SwitchStmt:
			init(x.Init)
		case *ast.TypeSwitchStmt:
			init(x.Init)
			if as, ok := x.Assign.(*ast.AssignStmt); ok && inner == ast.Node(x.Body) {
				decl(as)
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE && inner == ast.Node(x.Body) {
				for _, e := range []ast.Expr{x.Key, x.Value} {
					if id, ok := e.(*ast.Ident); ok {
						add(id.Name, "")
					}
				}
			}
		}
	}
	return scope, encl, lit
}

// TopNames is the names the file p holding src declares at its top level: what code anywhere in
// its package sees besides its language's globals and what the functions around it declare. In a
// language whose files share a scope by directory (Go) these are its package's, and a file's
// imports are its own (Imports), not among them; in a module (TypeScript, JavaScript) its imports
// are; in Java, the types and methods it declares and the simple names it imports. A language this
// does not read gives nil.
func TopNames(p string, src []byte) map[string]bool {
	switch l := sigLang(p); l {
	case 0:
		return nil
	case langGo:
		f, _ := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		if f == nil {
			return nil
		}
		out := map[string]bool{}
		for _, d := range f.Decls {
			switch x := d.(type) {
			case *ast.FuncDecl:
				if x.Recv == nil {
					out[x.Name.Name] = true
				}
			case *ast.GenDecl:
				for _, sp := range x.Specs {
					switch s := sp.(type) {
					case *ast.ValueSpec:
						for _, n := range s.Names {
							out[n.Name] = true
						}
					case *ast.TypeSpec:
						out[s.Name.Name] = true
					}
				}
			}
		}
		return out
	case langJava:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return nil
		}
		defer release()
		r := &javaSig{tsSig: tsSig{src: src, lang: lang}, path: p}
		return r.topNames(tree.RootNode())
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return nil
		}
		defer release()
		r := &tsSig{src: src, lang: lang}
		out := map[string]bool{}
		for _, lo := range r.blockDecls(tree.RootNode(), -1) {
			out[lo.Name] = true
		}
		return out
	}
}

// scopeAt is goScopeAt for TypeScript and JavaScript: the names the call node sees inside the
// functions and blocks around it, the module's top level included, outermost first, and the name
// offset of the innermost named function around it. A block's variables count when they end
// before the call in the innermost function's own blocks (a function declared later may run
// later, and sees them); functions and classes count wherever they are declared.
func (r *tsSig) scopeAt(call *ts.Node) ([]Local, int, bool) {
	encl := -1
	lit := false
	pos := int(call.StartByte())
	var levels [][]Local
	cut := pos
	for a := call.Parent(); a != nil; a = a.Parent() {
		var ls []Local
		switch t := r.typ(a); {
		case tsFuncDecls[t] || tsFuncValues[t] || t == "arrow_function":
			for _, it := range r.params(a).Items {
				if it.Name != "" {
					ls = append(ls, Local{Name: it.Name, Type: string(r.src[it.Type.Start:it.Type.End])})
					continue
				}
				if it.Pattern != (Range{}) {
					if pat := a.NamedDescendantForByteRange(uint32(it.Pattern.Start), uint32(it.Pattern.End)); pat != nil {
						ls = append(ls, r.patternNames(pat)...)
					}
				}
			}
			if encl < 0 {
				encl = r.funcName(a)
				lit = lit || encl < 0
			}
			cut = -1 // outside the innermost function, declarations anywhere in a block are seen
		case t == "statement_block" || t == "program" || t == "switch_case" || t == "switch_default" || t == "class_static_block":
			ls = r.blockDecls(a, cut)
		case t == "for_statement":
			if in := r.field(a, "initializer"); in != nil {
				ls = r.declNames(in)
			}
		case t == "for_in_statement":
			if left := r.field(a, "left"); left != nil {
				ls = r.patternNames(left)
			}
		case t == "catch_clause":
			if prm := r.field(a, "parameter"); prm != nil {
				ls = r.patternNames(prm)
			}
		}
		levels = append(levels, ls)
	}
	var scope []Local
	for i := len(levels) - 1; i >= 0; i-- {
		scope = append(scope, levels[i]...)
	}
	return scope, encl, lit && encl >= 0
}

// FuncBody is the body of the function declared at the name offset decl in the file p holding
// src, and the function literals inside it (code that may run after it returns); ok is false when
// no function with a body is declared there or the language is not read.
func FuncBody(p string, src []byte, decl int) (body Range, lits []Range, ok bool) {
	switch l := sigLang(p); l {
	case 0:
		return Range{}, nil, false
	case langGo:
		fset := token.NewFileSet()
		f, _ := parser.ParseFile(fset, p, src, goParseMode)
		if f == nil {
			return Range{}, nil, false
		}
		tf := fset.File(f.Pos())
		for _, d := range f.Decls {
			fd, isFn := d.(*ast.FuncDecl)
			if !isFn || fd.Body == nil || tf.Offset(fd.Name.Pos()) != decl {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if fl, isLit := n.(*ast.FuncLit); isLit {
					lits = append(lits, Range{tf.Offset(fl.Pos()), tf.Offset(fl.End())})
					return false
				}
				return true
			})
			return Range{tf.Offset(fd.Body.Lbrace), tf.Offset(fd.Body.Rbrace) + 1}, lits, true
		}
		return Range{}, nil, false
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return Range{}, nil, false
		}
		defer release()
		r := &tsSig{src: src, lang: lang}
		n := r.nameAt(tree.RootNode(), decl)
		if n == nil {
			return Range{}, nil, false
		}
		fn := n.Parent()
		if v := r.field(fn, "value"); v != nil && tsFuncValues[r.typ(v)] {
			fn = v
		}
		b := r.field(fn, "body")
		if b == nil || r.typ(b) != "statement_block" && r.typ(b) != "block" && r.typ(b) != "constructor_body" {
			return Range{}, nil, false
		}
		stack := []*ts.Node{b}
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for i := 0; i < x.NamedChildCount(); i++ {
				c := x.NamedChild(i)
				if t := r.typ(c); tsFuncValues[t] || t == "arrow_function" || t == "function_declaration" || t == "lambda_expression" || t == "class_body" {
					lits = append(lits, Range{int(c.StartByte()), int(c.EndByte())})
					continue
				}
				stack = append(stack, c)
			}
		}
		slices.SortFunc(lits, func(a, b Range) int { return a.Start - b.Start })
		return Range{int(b.StartByte()), int(b.EndByte())}, lits, true
	}
}

// FuncNames is the names the function declared at the name offset decl in the file p holding src
// writes where a name means a variable, parameter, function or other value in scope: its
// receiver's, its parameters', its body's (function literals' included), read from the syntax
// tree, so a string, a regular expression, a comment or JSX text names none and a template's
// substitutions do. A member's name after a dot or an object key is no such name, nor (in Java,
// whose methods and fields are not looked up as its variables are) a method's or a field access's.
// The function's own name is not counted. ok is false when no function is declared there or the
// language is not read.
func FuncNames(p string, src []byte, decl int) (names map[string]bool, ok bool) {
	names = map[string]bool{}
	switch l := sigLang(p); l {
	case 0:
		return nil, false
	case langGo:
		fset := token.NewFileSet()
		f, _ := parser.ParseFile(fset, p, src, goParseMode)
		if f == nil {
			return nil, false
		}
		tf := fset.File(f.Pos())
		for _, d := range f.Decls {
			fd, isFn := d.(*ast.FuncDecl)
			if !isFn || tf.Offset(fd.Name.Pos()) != decl {
				continue
			}
			sels := map[*ast.Ident]bool{}
			ast.Inspect(fd, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					sels[x.Sel] = true
				case *ast.Ident:
					if x != fd.Name && !sels[x] {
						names[x.Name] = true
					}
				}
				return true
			})
			return names, true
		}
		return nil, false
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return nil, false
		}
		defer release()
		r := &tsSig{src: src, lang: lang}
		n := r.nameAt(tree.RootNode(), decl)
		if n == nil || n.Parent() == nil {
			return nil, false
		}
		fn := n.Parent()
		valueKinds := setOf("identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern")
		stack := []*ts.Node{fn}
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for i := 0; i < x.NamedChildCount(); i++ {
				c := x.NamedChild(i)
				stack = append(stack, c)
				if !valueKinds[r.typ(c)] || same(c, n) {
					continue
				}
				if l == langJava && (same(c, r.field(x, "field")) && r.typ(x) == "field_access" || same(c, r.field(x, "name")) && r.typ(x) == "method_invocation") {
					continue
				}
				names[r.text(c)] = true
			}
		}
		return names, true
	}
}

// A Use is where a function reads a name it does not declare (UndeclaredUse).
type Use struct {
	At int
	// Shorthand: the use is a shorthand property ({ origin }, a node kind of the grammar's): it
	// names a property of the object as well as reading the value, so what binds it there is the
	// value's binder, not the property.
	Shorthand bool
}

// UndeclaredUse is the first place the function declared at the name offset decl in the file p
// holding src writes name as a value (as FuncNames reads them) where no declaration in the
// function is in scope: no parameter, receiver, local, nested function or pattern of the name
// whose scope holds that use, so the name is a field, an import, a package's or module's, or an
// outer function's there. A declaration's scope is its block's rest from the declaration on (a
// nested function's name: its whole block; a parameter: its function; a loop's or a catch's
// variable: the loop or the catch), as the grammar places it; a declaration whose scope the
// syntax does not place counts as none, so a use beside it is reported. found is false when every
// use is in a declaration's scope, or there is none; ok is false when no function is declared
// there or the language is not read.
func UndeclaredUse(p string, src []byte, decl int, name string) (u Use, found, ok bool) {
	switch l := sigLang(p); l {
	case 0:
		return Use{}, false, false
	case langGo:
		fset := token.NewFileSet()
		f, _ := parser.ParseFile(fset, p, src, goParseMode)
		if f == nil {
			return Use{}, false, false
		}
		tf := fset.File(f.Pos())
		for _, d := range f.Decls {
			fd, isFn := d.(*ast.FuncDecl)
			if !isFn || tf.Offset(fd.Name.Pos()) != decl {
				continue
			}
			at, found := goUndeclared(tf, fd, name)
			return Use{At: at}, found, true
		}
		return Use{}, false, false
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return Use{}, false, false
		}
		defer release()
		r := &tsSig{src: src, lang: lang}
		n := r.nameAt(tree.RootNode(), decl)
		if n == nil || n.Parent() == nil {
			return Use{}, false, false
		}
		fn := n.Parent()
		valueKinds := setOf("identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern")
		var scopes []Range
		var uses []Use
		stack := []*ts.Node{fn}
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for i := 0; i < x.NamedChildCount(); i++ {
				c := x.NamedChild(i)
				stack = append(stack, c)
				if !valueKinds[r.typ(c)] || same(c, n) || r.text(c) != name {
					continue
				}
				if l == langJava && (same(c, r.field(x, "field")) && r.typ(x) == "field_access" || same(c, r.field(x, "name")) && r.typ(x) == "method_invocation") {
					continue
				}
				// A name counts as declared only where the syntax places its scope; any other (an
				// assignment through a pattern, a loop's assigned variable) is a use.
				if r.declares(x, c) {
					if s, placed := r.declScope(x); placed {
						scopes = append(scopes, s)
						continue
					}
				}
				k, pun := punKinds[r.typ(c)]
				uses = append(uses, Use{At: int(c.StartByte()), Shorthand: pun && !k.pattern})
			}
		}
		slices.SortFunc(uses, func(a, b Use) int { return a.At - b.At })
		for _, u := range uses {
			if !inAny(scopes, u.At) {
				return u, true, true
			}
		}
		return Use{}, false, true
	}
}

// inAny reports whether offset at lies in one of rs.
func inAny(rs []Range, at int) bool {
	return slices.ContainsFunc(rs, func(r Range) bool { return r.Start <= at && at < r.End })
}

// goUndeclared is UndeclaredUse in the Go function fd: the offset of the first use of name no
// declaration in fd is in scope at, by the language's rules (a short variable declaration's or a
// var's scope begins at the end of its statement, a type's at its name, and ends with the
// innermost block, clause or statement holding it; a parameter's is its function; a range's
// variables are its body's).
func goUndeclared(tf *token.File, fd *ast.FuncDecl, name string) (int, bool) {
	skip := map[*ast.Ident]bool{fd.Name: true}
	var scopes []Range
	whole := Range{tf.Offset(fd.Pos()), tf.Offset(fd.End())}
	params := func(fl *ast.FieldList, in Range, declare bool) {
		if fl == nil {
			return
		}
		for _, fld := range fl.List {
			for _, id := range fld.Names {
				skip[id] = true
				if declare && id.Name == name {
					scopes = append(scopes, in)
				}
			}
		}
	}
	params(fd.Recv, whole, true)
	params(fd.Type.TypeParams, whole, true)
	params(fd.Type.Params, whole, true)
	params(fd.Type.Results, whole, true)
	var stack []ast.Node // the ancestors of the node visited
	blockEnd := func() int {
		for i := len(stack) - 1; i >= 0; i-- {
			switch stack[i].(type) {
			case *ast.BlockStmt, *ast.CaseClause, *ast.CommClause, *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt,
				*ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.SelectStmt, *ast.FuncLit, *ast.FuncDecl:
				return tf.Offset(stack[i].End())
			}
		}
		return whole.End
	}
	declare := func(e ast.Expr, from int) {
		if id, isID := e.(*ast.Ident); isID {
			skip[id] = true
			if id.Name == name {
				scopes = append(scopes, Range{from, blockEnd()})
			}
		}
	}
	ast.Inspect(fd, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		switch x := n.(type) {
		case *ast.SelectorExpr:
			skip[x.Sel] = true
		case *ast.FuncLit:
			body := Range{tf.Offset(x.Body.Pos()), tf.Offset(x.Body.End())}
			params(x.Type.Params, body, true)
			params(x.Type.Results, body, true)
		case *ast.FuncType:
			params(x.Params, Range{}, false) // a function type's names declare nothing
			params(x.Results, Range{}, false)
		case *ast.StructType:
			params(x.Fields, Range{}, false)
		case *ast.InterfaceType:
			params(x.Methods, Range{}, false)
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, e := range x.Lhs {
					declare(e, tf.Offset(x.End()))
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				body := Range{tf.Offset(x.Body.Pos()), tf.Offset(x.Body.End())}
				for _, e := range []ast.Expr{x.Key, x.Value} {
					if id, isID := e.(*ast.Ident); isID {
						skip[id] = true
						if id.Name == name {
							scopes = append(scopes, body)
						}
					}
				}
			}
		case *ast.ValueSpec:
			for _, id := range x.Names {
				declare(id, tf.Offset(x.End()))
			}
		case *ast.TypeSpec:
			declare(x.Name, tf.Offset(x.Name.Pos()))
		case *ast.LabeledStmt:
			skip[x.Label] = true
		case *ast.BranchStmt:
			if x.Label != nil {
				skip[x.Label] = true
			}
		}
		stack = append(stack, n)
		return true
	})
	first := -1
	ast.Inspect(fd, func(n ast.Node) bool {
		if id, isID := n.(*ast.Ident); isID && !skip[id] && id.Name == name && !inAny(scopes, tf.Offset(id.Pos())) {
			first = tf.Offset(id.Pos())
		}
		return first < 0
	})
	return first, first >= 0
}

// tsBlockKinds are the nodes whose rest a declaration in them is seen through, in the tree-sitter
// grammars read here; tsFuncKinds those whose parameters are seen through the whole node.
var (
	tsBlockKinds = setOf("statement_block", "block", "program", "class_body", "enum_body", "switch_body", "switch_block",
		"switch_block_statement_group", "constructor_body", "for_statement")
	tsFuncKinds = setOf("function_declaration", "generator_function_declaration", "function_expression", "function",
		"generator_function", "arrow_function", "method_definition", "method_declaration", "constructor_declaration",
		"lambda_expression")
)

// above is the nearest ancestor of x (not x) of one of kinds; nil for none.
func (r *tsSig) above(x *ts.Node, kinds map[string]bool) *ts.Node {
	for a := x.Parent(); a != nil; a = a.Parent() {
		if kinds[r.typ(a)] {
			return a
		}
	}
	return nil
}

// declScope is where a name declared by x (declares) is seen, by the grammar's node kinds: a
// variable's, from the end of its declarator to the end of its block (a type body's whole: a
// field); a parameter's, its function; a catch's or a loop's variable, the catch or the loop; a
// nested function's name, its whole block (it is hoisted); a class's, from it to the end of its
// block; a resource's, the resources after it and the try's body. placed is false where the syntax
// does not say (a pattern in an assignment, a loop's variable it does not declare).
func (r *tsSig) declScope(x *ts.Node) (Range, bool) {
	whole := func(a *ts.Node) (Range, bool) { return Range{int(a.StartByte()), int(a.EndByte())}, true }
	switch r.typ(x) {
	case "function_declaration", "generator_function_declaration":
		if b := r.above(x, tsBlockKinds); b != nil {
			return whole(b)
		}
		return Range{}, false
	case "class_declaration", "local_class_declaration":
		if b := r.above(x, tsBlockKinds); b != nil {
			return Range{int(x.StartByte()), int(b.EndByte())}, true
		}
		return Range{}, false
	}
	for a := x; a != nil; a = a.Parent() {
		switch r.typ(a) {
		case "variable_declarator":
			b := r.above(a, tsBlockKinds)
			if b == nil {
				return Range{}, false
			}
			if r.typ(b) == "class_body" || r.typ(b) == "enum_body" {
				return whole(b)
			}
			return Range{int(a.EndByte()), int(b.EndByte())}, true
		case "formal_parameters", "formal_parameter", "required_parameter", "optional_parameter", "spread_parameter", "inferred_parameters":
			if f := r.above(a, tsFuncKinds); f != nil {
				return whole(f)
			}
			return Range{}, false
		case "arrow_function", "lambda_expression", "catch_clause", "enhanced_for_statement":
			return whole(a)
		case "for_in_statement":
			if r.field(a, "kind") == nil {
				return Range{}, false // for (x of xs), for ([x] of xs): an assignment to a name declared elsewhere
			}
			return whole(a)
		case "resource":
			// A resource is seen by the resources after it and the try's body, not its catch or
			// finally.
			t := r.above(a, setOf("try_with_resources_statement", "try_statement"))
			if t == nil {
				return Range{}, false
			}
			if b := r.field(t, "body"); b != nil {
				return Range{int(a.EndByte()), int(b.EndByte())}, true
			}
			return Range{}, false
		case "assignment_expression", "expression_statement", "statement_block", "block", "program":
			return Range{}, false
		}
	}
	return Range{}, false
}

// declares reports whether the identifier c, a child of x, is a name x declares: a variable's,
// a parameter's, a catch's or a loop's, a nested function's or class's, a name a pattern binds.
func (r *tsSig) declares(x, c *ts.Node) bool {
	is := func(field string) bool { return same(c, r.field(x, field)) }
	switch r.typ(c) {
	case "shorthand_property_identifier_pattern":
		return true
	}
	switch r.typ(x) {
	case "variable_declarator", "formal_parameter", "catch_formal_parameter", "enhanced_for_statement", "resource",
		"function_declaration", "generator_function_declaration", "class_declaration", "local_class_declaration":
		return is("name")
	case "required_parameter", "optional_parameter":
		return is("pattern")
	case "arrow_function":
		return is("parameter")
	case "lambda_expression":
		return is("parameters")
	case "inferred_parameters", "array_pattern", "rest_pattern", "spread_parameter":
		return true
	case "formal_parameters":
		return r.typ(c) == "identifier" // a plain parameter written without a type
	case "assignment_pattern", "object_assignment_pattern":
		return is("left")
	case "pair_pattern":
		return is("value")
	case "for_in_statement":
		return is("left") && r.field(x, "kind") != nil // for (x of xs) assigns an outer x
	case "catch_clause":
		return is("parameter")
	}
	return false
}

// funcName is the name offset of the function node fn: its own name, or the variable, field or
// property it is the value of; -1 for an anonymous one.
func (r *tsSig) funcName(fn *ts.Node) int {
	if nm := r.field(fn, "name"); nm != nil && tsFuncDecls[r.typ(fn)] {
		return int(nm.StartByte())
	}
	if p := fn.Parent(); p != nil {
		switch r.typ(p) {
		case "variable_declarator", "public_field_definition", "field_definition", "pair":
			key := r.field(p, "name")
			if key == nil {
				key = r.field(p, "key")
			}
			if key != nil && same(r.field(p, "value"), fn) {
				return int(key.StartByte())
			}
		}
	}
	return -1
}

// blockDecls is the names a block (a statement block, a case, the module) declares: its variables
// that end before cut (any when cut is -1), its functions and classes wherever they are, and, in
// the module, its imports.
func (r *tsSig) blockDecls(b *ts.Node, cut int) []Local {
	var out []Local
	var stmt func(c *ts.Node)
	stmt = func(c *ts.Node) {
		switch r.typ(c) {
		case "lexical_declaration", "variable_declaration":
			if cut < 0 || int(c.EndByte()) <= cut {
				out = append(out, r.declNames(c)...)
			}
		case "function_declaration", "generator_function_declaration", "class_declaration", "abstract_class_declaration", "enum_declaration":
			if nm := r.field(c, "name"); nm != nil {
				out = append(out, Local{Name: r.text(nm)})
			}
		case "export_statement":
			if d := r.field(c, "declaration"); d != nil {
				stmt(d)
			}
		case "import_statement":
			for i := 0; i < c.NamedChildCount(); i++ {
				if cl := c.NamedChild(i); r.typ(cl) == "import_clause" {
					out = append(out, r.importNames(cl)...)
				}
			}
		}
	}
	for i := 0; i < b.NamedChildCount(); i++ {
		stmt(b.NamedChild(i))
	}
	return out
}

// declNames is the names a variable declaration declares, each with its type as written.
func (r *tsSig) declNames(d *ts.Node) []Local {
	var out []Local
	for i := 0; i < d.NamedChildCount(); i++ {
		v := d.NamedChild(i)
		if r.typ(v) != "variable_declarator" {
			continue
		}
		nm := r.field(v, "name")
		if nm == nil {
			continue
		}
		if r.typ(nm) != "identifier" {
			out = append(out, r.patternNames(nm)...)
			continue
		}
		typ := ""
		if ta := r.field(v, "type"); ta != nil && ta.NamedChildCount() > 0 {
			typ = r.text(ta.NamedChild(0))
		}
		out = append(out, Local{Name: r.text(nm), Type: typ})
	}
	return out
}

// patternNames is the names a binding pattern binds (an identifier, a destructuring), types not
// written.
func (r *tsSig) patternNames(n *ts.Node) []Local {
	var out []Local
	stack := []*ts.Node{n}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch r.typ(x) {
		case "identifier", "shorthand_property_identifier_pattern":
			out = append(out, Local{Name: r.text(x)})
			continue
		case "type_annotation", "object_assignment_pattern":
			if r.typ(x) == "object_assignment_pattern" {
				if l := r.field(x, "left"); l != nil {
					stack = append(stack, l)
				}
			}
			continue
		case "pair_pattern":
			if v := r.field(x, "value"); v != nil {
				stack = append(stack, v)
			}
			continue
		case "assignment_pattern":
			if l := r.field(x, "left"); l != nil {
				stack = append(stack, l)
			}
			continue
		}
		for i := x.NamedChildCount() - 1; i >= 0; i-- {
			stack = append(stack, x.NamedChild(i))
		}
	}
	return out
}

// importNames is the names an import clause binds: the default, the named ones (under their
// aliases) and a namespace.
func (r *tsSig) importNames(cl *ts.Node) []Local {
	var out []Local
	for i := 0; i < cl.NamedChildCount(); i++ {
		c := cl.NamedChild(i)
		switch r.typ(c) {
		case "identifier":
			out = append(out, Local{Name: r.text(c)})
		case "namespace_import":
			for j := 0; j < c.NamedChildCount(); j++ {
				if id := c.NamedChild(j); r.typ(id) == "identifier" {
					out = append(out, Local{Name: r.text(id)})
				}
			}
		case "named_imports":
			for j := 0; j < c.NamedChildCount(); j++ {
				sp := c.NamedChild(j)
				if r.typ(sp) != "import_specifier" {
					continue
				}
				nm := r.field(sp, "alias")
				if nm == nil {
					nm = r.field(sp, "name")
				}
				if nm != nil {
					out = append(out, Local{Name: r.text(nm)})
				}
			}
		}
	}
	return out
}
