package syntactic

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

// Literal reports whether text, read as one argument of a call in the language of the file p, is
// a literal by its syntax tree: a number, a string or character with no substitution in it, a
// boolean, the language's null (nil, null), or a minus before a number. Nothing else is: no name
// (the language's this or super, a constant's, an enum member's, JavaScript's undefined, which a
// scope may declare), no call, no new, no composite, array, object or function literal, no
// template with a substitution. It is what a value means the same wherever it is written, but for
// a literal written as a name a scope may declare (Shadowable).
func Literal(p, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	switch l := sigLang(p); l {
	case 0:
		return false
	case langGo:
		e, err := parser.ParseExpr("f(" + text + ")")
		if err != nil {
			return false
		}
		c, ok := e.(*ast.CallExpr)
		if !ok || len(c.Args) != 1 {
			return false
		}
		if f, named := c.Fun.(*ast.Ident); !named || f.Name != "f" {
			return false
		}
		return goLiteralArg(c.Args[0])
	case langJava:
		ok, _ := withArg(l, "class A { void m() { f(", text, "); } }\n", literalNode)
		return ok
	default:
		ok, _ := withArg(l, "f(", text, ");\n", literalNode)
		return ok
	}
}

func goLiteralArg(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.Ident:
		return x.Name == "true" || x.Name == "false" || x.Name == "nil"
	case *ast.UnaryExpr:
		b, ok := x.X.(*ast.BasicLit)
		return ok && x.Op == token.SUB && b.Kind != token.STRING && b.Kind != token.CHAR
	}
	return false
}

// literalTypes are the tree-sitter grammars' literal nodes: TypeScript's and JavaScript's, then
// Java's.
var literalTypes = setOf("number", "string", "true", "false", "null",
	"decimal_integer_literal", "hex_integer_literal", "octal_integer_literal", "binary_integer_literal",
	"decimal_floating_point_literal", "hex_floating_point_literal", "string_literal", "character_literal",
	"null_literal")

var numberTypes = setOf("number", "decimal_integer_literal", "hex_integer_literal", "octal_integer_literal",
	"binary_integer_literal", "decimal_floating_point_literal", "hex_floating_point_literal")

func literalNode(r *tsSig, n *ts.Node) bool {
	switch t := r.typ(n); {
	case t == "template_string":
		for i := 0; i < n.NamedChildCount(); i++ {
			if r.typ(n.NamedChild(i)) == "template_substitution" {
				return false
			}
		}
		return true
	case t == "string_literal":
		for i := 0; i < n.NamedChildCount(); i++ {
			if strings.Contains(r.typ(n.NamedChild(i)), "interpolation") {
				return false
			}
		}
		return true
	case literalTypes[t]:
		return true
	case t == "unary_expression":
		op := r.field(n, "operator")
		arg := r.field(n, "argument")
		if arg == nil {
			arg = r.field(n, "operand")
		}
		return op != nil && r.text(op) == "-" && arg != nil && numberTypes[r.typ(arg)]
	}
	return false
}

// Predeclared reports whether name is one of the types a declaration in the language of the
// file p names without declaring or importing it (Go's int, Java's String, TypeScript's string).
func Predeclared(p, name string) bool { return predeclared[sigLang(p)][name] }

// Substitutes reports whether a string in the language of the file p may hold code: a template
// literal's ${...}, whose names are read where the string is.
func Substitutes(p string) bool {
	switch sigLang(p) {
	case langTS, langTSX, langJS:
		return true
	}
	return false
}

// ArgumentsName is the name a function body of the language of the file p reads every argument a
// call passed it by, whatever the parameters ("arguments"); "" for a language with none.
func ArgumentsName(p string) string {
	if Substitutes(p) {
		return "arguments"
	}
	return ""
}

// Shadowable is the name the literal text is written as where the language of the file p lets a
// scope declare that name (Go's true, false and nil are predeclared names, not keywords), "" when
// it is written as no such name.
func Shadowable(p, text string) string {
	if sigLang(p) != langGo {
		return ""
	}
	switch t := strings.TrimSpace(text); t {
	case "true", "false", "nil":
		return t
	}
	return ""
}

// DeclaresName reports whether the file p holding src declares name anywhere by its syntax tree:
// a variable, constant, type, function, parameter, result, field, type parameter or import name.
// A file that does not parse declares every name. It is for the names Shadowable gives.
func DeclaresName(p string, src []byte, name string) bool {
	if sigLang(p) != langGo {
		return false
	}
	f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
	if err != nil {
		return true
	}
	found := false
	is := func(e ast.Expr) {
		if id, ok := e.(*ast.Ident); ok && id.Name == name {
			found = true
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ValueSpec:
			for _, id := range x.Names {
				is(id)
			}
		case *ast.TypeSpec:
			is(x.Name)
		case *ast.FuncDecl:
			is(x.Name)
		case *ast.Field:
			for _, id := range x.Names {
				is(id)
			}
		case *ast.ImportSpec:
			if x.Name != nil {
				is(x.Name)
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, e := range x.Lhs {
					is(e)
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				if x.Key != nil {
					is(x.Key)
				}
				if x.Value != nil {
					is(x.Value)
				}
			}
		}
		return !found
	})
	return found
}
