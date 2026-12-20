package syntactic

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

// A Binder is a declaration in a file that a name a function reads without declaring it (as
// UndeclaredUse finds one) refers to: where its name is, and what it is, in words an answer
// says after "the": "import", "top-level declaration", "field", "enclosing function's local".
type Binder struct {
	At   int
	What string
}

// NameBinder is the declaration of name, in the file p holding src, that the function declared
// at the name offset decl sees from outside its own body: an import, a declaration at the top of
// the file, a field of a type that encloses it (where fields are named bare), or a local or
// parameter of a function that encloses it; the innermost when several are. found is false when
// the file shows none (the name may still be declared elsewhere: another file of the package, a
// supertype, a global the language or a library declares).
func NameBinder(p string, src []byte, decl int, name string) (b Binder, found bool) {
	switch l := sigLang(p); l {
	case 0:
		return Binder{}, false
	case langGo:
		return goBinder(p, src, decl, name)
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return Binder{}, false
		}
		defer release()
		r := &tsSig{src: src, lang: lang}
		n := r.nameAt(tree.RootNode(), decl)
		if n == nil || n.Parent() == nil {
			return Binder{}, false
		}
		return r.binder(tree.RootNode(), n.Parent(), name)
	}
}

// goBinder is NameBinder in a Go file: its imports, then its top-level declarations (a Go
// function encloses no named function; a field is never named bare).
func goBinder(p string, src []byte, decl int, name string) (Binder, bool) {
	fset := token.NewFileSet()
	f, _ := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
	if f == nil {
		return Binder{}, false
	}
	tf := fset.File(f.Pos())
	for _, im := range f.Imports {
		path, err := strconv.Unquote(im.Path.Value)
		if err != nil {
			continue
		}
		as, at := AssumedName(path), im.Path.Pos()
		if im.Name != nil {
			as, at = im.Name.Name, im.Name.Pos()
		}
		if as == name {
			return Binder{tf.Offset(at), "import"}, true
		}
	}
	if at, ok := goTopLevel(f, tf, name, decl); ok {
		return Binder{at, "top-level declaration"}, true
	}
	return Binder{}, false
}

// goTopLevel is the offset of a top-level declaration of name in f (a function's, not a
// method's; a variable's, constant's or type's), but the function declared at skip.
func goTopLevel(f *ast.File, tf *token.File, name string, skip int) (int, bool) {
	for _, d := range f.Decls {
		switch x := d.(type) {
		case *ast.FuncDecl:
			if x.Recv == nil && x.Name.Name == name && tf.Offset(x.Name.Pos()) != skip {
				return tf.Offset(x.Name.Pos()), true
			}
		case *ast.GenDecl:
			for _, s := range x.Specs {
				switch sp := s.(type) {
				case *ast.ValueSpec:
					for _, id := range sp.Names {
						if id.Name == name {
							return tf.Offset(id.Pos()), true
						}
					}
				case *ast.TypeSpec:
					if sp.Name.Name == name {
						return tf.Offset(sp.Name.Pos()), true
					}
				}
			}
		}
	}
	return 0, false
}

// TopLevel is the offset of a top-level declaration of name in the file p holding src, and the
// name of its package clause, in a language whose files share their package's top-level names
// (Qualified): what another file of the package declares, which a function there sees bare.
func TopLevel(p string, src []byte, name string) (at int, pkg string, found bool) {
	if sigLang(p) != langGo {
		return 0, "", false
	}
	fset := token.NewFileSet()
	f, _ := parser.ParseFile(fset, p, src, parser.SkipObjectResolution)
	if f == nil {
		return 0, "", false
	}
	at, found = goTopLevel(f, fset.File(f.Pos()), name, -1)
	return at, f.Name.Name, found
}

// scopeKinds are the nodes a name declared in them is seen through, in the tree-sitter grammars
// read here: blocks, function-likes (their parameters), loops and catches, a type's body (the
// fields a grammar's methods name bare), the file.
var scopeKinds = setOf("statement_block", "block", "program", "class_body", "enum_body", "for_statement",
	"for_in_statement", "enhanced_for_statement", "catch_clause", "switch_body", "arrow_function", "function_declaration",
	"function_expression", "function", "generator_function_declaration", "generator_function", "method_definition",
	"method_declaration", "constructor_declaration", "lambda_expression")

// binder is NameBinder over a tree-sitter tree: of every name declared outside fn whose scope
// holds fn, the innermost. The node kinds decide, each a grammar's own: an import declaration that
// names a member (a static import), a field declaration's or enum constant's name.
func (r *tsSig) binder(root, fn *ts.Node, name string) (Binder, bool) {
	fs, fe := int(fn.StartByte()), int(fn.EndByte())
	best, bestSize := Binder{}, -1
	consider := func(at int, scope *ts.Node, what string) {
		if scope == nil || int(scope.StartByte()) > fs || int(scope.EndByte()) < fe {
			return
		}
		if size := int(scope.EndByte() - scope.StartByte()); bestSize < 0 || size < bestSize {
			best, bestSize = Binder{at, what}, size
		}
	}
	stack := []*ts.Node{root}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if same(x, fn) {
			continue // what fn declares is its own (UndeclaredUse)
		}
		if r.typ(x) == "import_declaration" {
			if at, ok := r.staticImport(x, name); ok {
				consider(at, root, "import")
			}
			continue
		}
		for i := 0; i < x.NamedChildCount(); i++ {
			c := x.NamedChild(i)
			stack = append(stack, c)
			if r.typ(c) != "identifier" || r.text(c) != name {
				continue
			}
			what, from := r.declaresHere(x, c)
			if what == "" {
				continue
			}
			scope := from
			for scope != nil && !scopeKinds[r.typ(scope)] {
				scope = scope.Parent()
			}
			if what == "local" {
				switch {
				case scope != nil && r.typ(scope) == "program":
					what = "top-level declaration"
				default:
					what = "enclosing function's local"
				}
			}
			consider(int(c.StartByte()), scope, what)
		}
	}
	return best, bestSize >= 0
}

// declaresHere says whether the identifier c, a child of x, declares a name, and what kind
// ("import", "field", "local", or "" for none), with the node its scope is looked for from: the
// declaration's parent for a function's or class's own name (it is seen beside it), else x.
func (r *tsSig) declaresHere(x, c *ts.Node) (string, *ts.Node) {
	switch r.typ(x) {
	case "import_specifier", "namespace_import", "import_clause":
		if r.typ(x) == "import_specifier" {
			if alias := r.field(x, "alias"); alias != nil && !same(alias, c) {
				return "", nil
			}
		}
		return "import", x
	case "function_declaration", "generator_function_declaration", "class_declaration", "abstract_class_declaration",
		"enum_declaration", "local_class_declaration":
		if same(c, r.field(x, "name")) {
			return "local", x.Parent()
		}
		return "", nil
	case "enum_constant":
		if same(c, r.field(x, "name")) {
			return "field", x
		}
		return "", nil
	case "variable_declarator":
		if x.Parent() != nil && (r.typ(x.Parent()) == "field_declaration" || r.typ(x.Parent()) == "constant_declaration") {
			if same(c, r.field(x, "name")) {
				return "field", x
			}
			return "", nil
		}
	}
	// A name binds here only where the syntax places its scope: an assignment through a pattern
	// binds nothing, it assigns a name declared elsewhere.
	if r.declares(x, c) {
		if _, placed := r.declScope(x); placed {
			return "local", x
		}
	}
	return "", nil
}

// staticImport is the offset of name in an import declaration x that imports a member of
// that name (import static a.B.name;); ok is false for any other import, a wildcard's included.
func (r *tsSig) staticImport(x *ts.Node, name string) (int, bool) {
	text := r.text(x)
	if !strings.Contains(text, "static") {
		return 0, false
	}
	body := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "import")), ";"))
	body = strings.TrimSpace(strings.TrimPrefix(body, "static"))
	if i := strings.LastIndexByte(body, '.'); i < 0 || body[i+1:] != name {
		return 0, false
	}
	return int(x.StartByte()) + strings.LastIndex(text, name), true
}
