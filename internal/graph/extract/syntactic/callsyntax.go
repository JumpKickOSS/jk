package syntactic

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	ts "github.com/odvcencio/gotreesitter"
)

// The syntax a change of a function's parameters edits: a declaration's parameter list and the
// argument list of each call, as byte ranges of the file. Which declaration and which uses are
// the function's is the exact tier's answer (the compiler's references); this reads only where
// their lists begin and end, which the facts do not carry, at the time of the change, from the
// files it edits. Go parses with go/parser, Java, TypeScript, TSX and JavaScript with tree-sitter.

// ErrNoSignatureSyntax is a file of a language whose parameter and argument lists this does not
// read.
var ErrNoSignatureSyntax = errors.New("no reader of parameter and argument lists for this file's language")

// Range is a byte range [Start, End) of a file.
type Range struct{ Start, End int }

// Param is one declared parameter.
type Param struct {
	Range
	Name     string // "" for a pattern (a destructured parameter) or a parameter written as its type alone
	Variadic bool   // it takes the rest of the arguments
	Optional bool   // a call may leave it out (marked optional, or with a default)
	// Pattern is where its name or destructuring pattern is written (a rest parameter's dots
	// included); empty for a parameter written as its type alone. Type is where its type is
	// written, empty when it has none.
	Pattern, Type Range
	// Decl is the parameter declared alone, where its range is not that ("a int" of a, b int);
	// "" when it is the range's text.
	Decl string
}

// ParamList is a declaration's parameter list.
type ParamList struct {
	// Found is false when no function is declared at the name; Why then says what is.
	Found bool
	Why   string
	// Open and Close are where the list's text is: just after its opening delimiter and at its
	// closing one. Insert is where a first parameter goes when Items is empty (after a receiver
	// parameter no call passes).
	Open, Close, Insert int
	Items               []Param
	// Whole says the list is rewritten whole rather than item by item: some items share one
	// declaration (a, b int), or it has no delimiters (a single parameter written bare).
	Whole bool
	// Bare says the list has no delimiters: a rewrite adds them.
	Bare bool
	// Modifiers is what every parameter of the declaration writes before its type (Java's final),
	// which a new one declared without it is written with there too; "" for none.
	Modifiers string
	// Unnamed says what may implement the function without naming it (a lambda implementing an
	// interface's one abstract method), which no fact records and no change edits; "" for nothing.
	Unnamed string
}

// UseKind is what a use of a function's name is.
type UseKind int

const (
	// UseValue is a use that is no call of it: passed, assigned, called through another
	// function (call, apply, bind), a tagged template.
	UseValue UseKind = iota
	// UseCall is a call of it with an argument list.
	UseCall
	// UseNamed names it without using it as a value: an import or export list, a comment, a
	// type query, a string key. Nothing there passes arguments.
	UseNamed
	// UseType names its type (typeof f, Mailer["send"], Parameters<typeof f>) for a value or a type
	// that nothing binds to it: what is written there keeps the old parameters.
	UseType
	// UseDoc is a documentation link that names it with its parameters' types ({@link #m(int)}):
	// Args are those types, which the change rewrites to the new list's.
	UseDoc
)

// Arg is one argument of a call.
type Arg struct {
	Range
	Spread bool // it spreads a list into the arguments
}

// Call is a use of a function's name.
type Call struct {
	Kind UseKind
	Why  string // for a value or a named use: what it is, in a few words
	// Fixed says a value use's context fixes the function's parameters (a method reference: the
	// functional interface it implements): only a change that keeps each parameter in its place
	// can keep it.
	Fixed bool
	// Open and Close delimit the argument list's text, as ParamList's do.
	Open, Close int
	Args        []Arg
	// Scoped says Scope and Encl were read (a call of a language whose scopes this reads): Scope
	// is the names declared inside the functions around the call that it sees, outermost first
	// (a later one shadows an earlier one of its name); Encl is the name offset of the innermost
	// named function declaration around it, -1 for none.
	Scoped bool
	Scope  []Local
	Encl   int
	// InLiteral says the call is inside a function literal within Encl's body (a callback, a
	// goroutine), which may run after Encl returns.
	InLiteral bool
}

// Local is a name declared inside a function that a call there sees: a parameter, a named result,
// a receiver, or a variable declared before the call in a block around it. Type is its type as
// written, "" when it is not written (inferred from a value).
type Local struct {
	Name, Type string
}

// SignatureLanguage reports whether the file at p is in a language whose lists this reads.
func SignatureLanguage(p string) bool { return sigLang(p) != 0 }

func sigLang(p string) language {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return langGo
	case ".java":
		return langJava
	case ".ts", ".mts", ".cts":
		return langTS
	case ".tsx":
		return langTSX
	case ".js", ".mjs", ".cjs", ".jsx":
		return langJS
	}
	return 0
}

// SignatureSyntax reads, in the file p holding src, the parameter list of the function declared
// at each of decls (the byte offset its name starts at) and what the use at each of uses (the
// byte offset of the name) is, with its arguments when it is a call. A file with a syntax error
// is read as far as its tree goes.
func SignatureSyntax(p string, src []byte, decls, uses []int) ([]ParamList, []Call, error) {
	l := sigLang(p)
	switch l {
	case 0:
		return nil, nil, ErrNoSignatureSyntax
	case langGo:
		return goSignatureSyntax(p, src, decls, uses)
	}
	tree, lang, release, err := parseFor(l, src)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	root := tree.RootNode()
	var ps []ParamList
	var cs []Call
	if l == langJava {
		r := &javaSig{tsSig: tsSig{src: src, lang: lang}, path: p}
		for _, d := range decls {
			ps = append(ps, r.decl(root, d))
		}
		for _, u := range uses {
			cs = append(cs, r.use(root, u))
		}
		return ps, cs, nil
	}
	r := &tsSig{src: src, lang: lang}
	for _, d := range decls {
		ps = append(ps, r.decl(root, d))
	}
	for _, u := range uses {
		cs = append(cs, r.use(root, u))
	}
	return ps, cs, nil
}

// ParamDecl is one parameter's declaration read alone: its name ("" for a pattern), the texts of
// its name or pattern and of its type ("" when it has none), and whether it takes the rest of the
// arguments.
type ParamDecl struct {
	Name, Pattern, Type string
	Variadic            bool
}

// ReadParam reads text as one parameter's declaration in the language of the file p; ok is false
// when text is not one named parameter. err is a parse a limit stopped, which says nothing about
// text.
func ReadParam(p, text string) (d ParamDecl, ok bool, err error) {
	switch l := sigLang(p); l {
	case 0:
		return ParamDecl{}, false, nil
	case langGo:
		src := "package p\nfunc f(" + text + ") {}\n"
		f, perr := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
		if perr != nil || len(f.Decls) != 1 {
			return ParamDecl{}, false, nil
		}
		fn, isFn := f.Decls[0].(*ast.FuncDecl)
		if !isFn || len(fn.Type.Params.List) != 1 || len(fn.Type.Params.List[0].Names) != 1 {
			return ParamDecl{}, false, nil
		}
		fd := fn.Type.Params.List[0]
		_, variadic := fd.Type.(*ast.Ellipsis)
		at := func(n ast.Node) string { return src[n.Pos()-1 : n.End()-1] }
		return ParamDecl{Name: fd.Names[0].Name, Pattern: fd.Names[0].Name, Type: at(fd.Type), Variadic: variadic}, true, nil
	case langJava:
		return javaReadParam(text)
	default:
		src := []byte("function f(" + text + ") {}\n")
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return ParamDecl{}, false, err
		}
		defer release()
		root := tree.RootNode()
		if root == nil || root.HasError() {
			return ParamDecl{}, false, nil
		}
		r := &tsSig{src: src, lang: lang}
		pl := r.decl(root, len("function "))
		if !pl.Found || len(pl.Items) != 1 {
			return ParamDecl{}, false, nil
		}
		it := pl.Items[0]
		return ParamDecl{Name: it.Name, Pattern: string(src[it.Pattern.Start:it.Pattern.End]), Type: string(src[it.Type.Start:it.Type.End]), Variadic: it.Variadic}, true, nil
	}
}

// ArgExpr reports whether text is one argument of a call in the language of the file p: an
// expression, or the spread of one where the language spreads into a call ("...xs", Go's
// "xs..."). An elision ("[...]", "{...}", "(...)", "/* same */") is none, nor are two arguments.
// A language this does not read is not judged (true). err is a parse a limit stopped.
func ArgExpr(p, text string) (bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, nil
	}
	switch l := sigLang(p); l {
	case 0:
		return true, nil
	case langGo:
		// "...xs" (another language's spread) reads as Go's xs... where a rest parameter is passed.
		e, err := parser.ParseExpr("f(" + strings.TrimPrefix(text, "...") + ")")
		if err != nil {
			return false, nil
		}
		// The one argument of the call of f, which ends the text: "x)(y" is f(x) called with y.
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return false, nil
		}
		f, named := c.Fun.(*ast.Ident)
		return named && f.Name == "f" && len(c.Args) == 1, nil
	case langJava:
		return argOfCall(l, "class A { void m() { f(", text, "); } }\n")
	default:
		return argOfCall(l, "f(", text, ");\n")
	}
}

// argOfCall reports whether text, written between head (ending in a call's name and its opening
// parenthesis) and tail, parses whole as that call's one argument.
func argOfCall(l language, head, text, tail string) (bool, error) {
	return withArg(l, head, text, tail, func(*tsSig, *ts.Node) bool { return true })
}

// withArg is is(the argument node) where text, written between head and tail, parses whole as
// the call's one argument; false where it does not.
func withArg(l language, head, text, tail string, is func(r *tsSig, arg *ts.Node) bool) (bool, error) {
	src := []byte(head + text + tail)
	tree, lang, release, err := parseFor(l, src)
	if err != nil {
		return false, err
	}
	defer release()
	root := tree.RootNode()
	if root == nil || root.HasError() {
		return false, nil
	}
	r := &tsSig{src: src, lang: lang}
	args := r.nameAt(root, len(head)-1)
	for args != nil && r.typ(args) != "arguments" && r.typ(args) != "argument_list" {
		args = args.Parent()
	}
	if args == nil {
		return false, nil
	}
	// One argument, spanning the text whole: "a); g(b" is f(a) and another statement.
	var arg *ts.Node
	n := 0
	for i := 0; i < args.NamedChildCount(); i++ {
		if c := args.NamedChild(i); !strings.Contains(r.typ(c), "comment") {
			arg = c
			n++
		}
	}
	if n != 1 || int(arg.StartByte()) != len(head) || int(arg.EndByte()) != len(head)+len(text) {
		return false, nil
	}
	return is(r, arg), nil
}

// paramNameRE is a parameter's name in every language the declaration forms below are of.
var paramNameRE = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{N}_$]*$`)

// ParamSpellings is text, one parameter's declaration in another language's form ("name: Type",
// "Type name", "name Type"), written in the form of the language of the file p, for each reading
// of text that declares one parameter there: "Type name" first, text itself never. None for a
// language that declares no types, or a declaration with a rest parameter's dots (the forms
// differ in more than the order).
func ParamSpellings(p, text string) []string {
	l := sigLang(p)
	if l == 0 || l == langJS || strings.Contains(text, "...") {
		return nil
	}
	text = strings.TrimSpace(text)
	type reading struct{ name, typ string }
	var reads []reading
	if i := strings.LastIndexAny(text, " \t"); i > 0 && paramNameRE.MatchString(text[i+1:]) {
		reads = append(reads, reading{text[i+1:], strings.TrimSpace(text[:i])})
	}
	if i := strings.IndexAny(text, " \t"); i > 0 && paramNameRE.MatchString(text[:i]) {
		reads = append(reads, reading{text[:i], strings.TrimSpace(text[i:])})
	}
	if name, typ, ok := strings.Cut(text, ":"); ok && paramNameRE.MatchString(strings.TrimSpace(name)) {
		reads = append(reads, reading{strings.TrimSpace(name), strings.TrimSpace(typ)})
	}
	var out []string
	for _, r := range reads {
		if r.typ == "" {
			continue
		}
		var s string
		switch l {
		case langGo:
			s = r.name + " " + r.typ
		case langJava:
			s = r.typ + " " + r.name
		default:
			s = r.name + ": " + r.typ
		}
		if s == text || slices.Contains(out, s) {
			continue
		}
		if d, ok, err := ReadParam(p, s); err == nil && ok && d.Name == r.name {
			out = append(out, s)
		}
	}
	if len(out) > 1 {
		// A reading that names the parameter after one of the language's own types is not the one
		// meant where another reads.
		out = slices.DeleteFunc(out, func(s string) bool {
			d, _, _ := ReadParam(p, s)
			return !PlausibleParam(p, d)
		})
	}
	return out
}

// predeclared is each language's types a declaration names without declaring them.
var predeclared = map[language]map[string]bool{
	langGo: setOf("bool", "byte", "complex64", "complex128", "error", "float32", "float64", "int", "int8", "int16",
		"int32", "int64", "rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "any"),
	langJava: setOf("boolean", "byte", "char", "short", "int", "long", "float", "double", "String", "Object"),
	langTS:   setOf("string", "number", "boolean", "bigint", "symbol", "object", "any", "unknown", "never", "void"),
	langTSX:  setOf("string", "number", "boolean", "bigint", "symbol", "object", "any", "unknown", "never", "void"),
}

// PlausibleParam reports whether d, read in the language of the file p, is a declaration a
// person means: false when its name is one of the language's own types ("int count" read as Go
// declares a parameter named int).
func PlausibleParam(p string, d ParamDecl) bool {
	return !predeclared[sigLang(p)][d.Name]
}

// ListOf is the expression, in the language of the file p, for the one list a rest parameter
// holds when a call passes it args (each as written, a spread one with its dots): what a call
// passes where the parameter becomes one that takes the list. typ is the rest parameter's type as
// declared ("...string", "string[]"; Java's element type, "String"); "" when the language has no such
// expression or typ is not a rest parameter's, or the call's arguments do not say which list it is.
func ListOf(p, typ string, args []string) string {
	switch sigLang(p) {
	case 0:
		return ""
	case langGo:
		elem, ok := strings.CutPrefix(strings.TrimSpace(typ), "...")
		if !ok || elem == "" {
			return ""
		}
		if len(args) == 1 && strings.HasSuffix(args[0], "...") {
			return strings.TrimSpace(strings.TrimSuffix(args[0], "..."))
		}
		for _, a := range args {
			if strings.HasSuffix(a, "...") {
				return "" // a spread is a call's last and only rest argument
			}
		}
		return "[]" + elem + "{" + strings.Join(args, ", ") + "}"
	case langJava:
		return javaListOf(typ, args)
	default:
		return "[" + strings.Join(args, ", ") + "]"
	}
}

// ListParam is decl, a rest parameter's declaration in the language of the file p ("...xs:
// string[]", "xs ...string"), as one that takes the list ("xs: string[]", "xs []string"); "" when
// decl is not one or the language has none.
func ListParam(p, decl string) string {
	i := strings.Index(decl, "...")
	if i < 0 {
		return ""
	}
	switch sigLang(p) {
	case 0:
		return ""
	case langGo, langJava:
		return decl[:i] + "[]" + decl[i+3:]
	default:
		return decl[:i] + decl[i+3:]
	}
}

// SpreadOf is expr, a list, spread into the arguments of a call in the language of the file p:
// what a call passes where the parameter it passed a list for becomes a rest parameter. "" when
// the language has none.
func SpreadOf(p, expr string) string {
	switch sigLang(p) {
	case 0:
		return ""
	case langGo:
		return expr + "..."
	case langJava:
		return expr // an array passed where the rest of the arguments go is spread
	default:
		return "..." + expr
	}
}

// ReadsWhole reports whether the file p holding src parses with no syntax error, read whole under
// [signatureParseLimit], not the indexing limit: a refactoring's check of a file the graph's last
// parse of was cut short. known is false for a language this does not parse, or a parse a limit
// stopped anyway (err then says so).
func ReadsWhole(p string, src []byte) (whole, known bool, err error) {
	switch l := sigLang(p); l {
	case 0:
		return false, false, nil
	case langGo:
		_, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		return err == nil, true, nil
	default:
		tree, _, release, err := parseFor(l, src)
		if err != nil {
			return false, false, err
		}
		defer release()
		root := tree.RootNode()
		return root != nil && !root.HasError() && !tree.ParseStoppedEarly(), true, nil
	}
}

// signatureParseLimit is the CPU time a parse of a file a change of parameters edits may take:
// far past the indexing limit ([Options.DeadlineFor]), which a busy machine or a large file can
// reach. A change acts on a handful of files and must read each whole; the bound only keeps a
// pathological file from holding the change for ever.
const signatureParseLimit = time.Minute

// sigParser, when set (by a test), is applied to each parser before its parse.
var sigParser func(*ts.Parser)

// parseFor parses src with the tree-sitter grammar of l, in a parse slot, under
// [signatureParseLimit]. A tree a limit (time, memory, work, cancellation) cut short is an error
// that says so: nothing is read off a partial tree.
func parseFor(l language, src []byte) (*ts.Tree, *ts.Language, func(), error) {
	lang := grammar(l)
	release := acquireSlot(len(src))
	parser := ts.NewParser(lang)
	if sigParser != nil {
		sigParser(parser)
	}
	tree, err := parseTree(parser, src, signatureParseLimit)
	switch {
	case err == nil && tree == nil:
		err = errors.New("the parse gave no tree")
	case err == nil && limitStopped(tree):
		err = fmt.Errorf("its parse stopped before the end of the file (%s)", stopReason(tree))
	}
	if err != nil {
		if tree != nil {
			tree.Release()
		}
		release()
		return nil, nil, nil, err
	}
	return tree, lang, func() { tree.Release(); release() }, nil
}

// stopReason is why a limit stopped a parse, in words.
func stopReason(tree *ts.Tree) string {
	r := tree.ParseStopReason()
	if r == ts.ParseStopAccepted || r == ts.ParseStopNone {
		r = tree.RetryStopReason()
	}
	return "stopped: " + string(r)
}

// tsSig reads lists off a TypeScript, TSX or JavaScript tree.
type tsSig struct {
	src  []byte
	lang *ts.Language
}

func (r *tsSig) typ(n *ts.Node) string {
	if n == nil {
		return ""
	}
	return n.Type(r.lang)
}

func (r *tsSig) field(n *ts.Node, name string) *ts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(name, r.lang)
}

func (r *tsSig) text(n *ts.Node) string { return string(r.src[n.StartByte():n.EndByte()]) }

func same(a, b *ts.Node) bool {
	return a != nil && b != nil && a.StartByte() == b.StartByte() && a.EndByte() == b.EndByte()
}

// nameAt is the smallest named node starting at off.
func (r *tsSig) nameAt(root *ts.Node, off int) *ts.Node {
	if root == nil || off < 0 || off >= len(r.src) {
		return nil
	}
	end := off
	for end < len(r.src) && isIdentByte(r.src[end]) {
		end++
	}
	if end == off {
		end = off + 1
	}
	return root.NamedDescendantForByteRange(uint32(off), uint32(end))
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// tsFuncDecls are the declarations whose name field names a function and whose parameters field
// is its list.
var tsFuncDecls = setOf("function_declaration", "generator_function_declaration", "method_definition",
	"method_signature", "abstract_method_signature", "function_signature", "function_expression",
	"generator_function")

// tsFuncValues are the values a name may be bound to that are functions.
var tsFuncValues = setOf("arrow_function", "function_expression", "function", "generator_function")

func (r *tsSig) decl(root *ts.Node, off int) ParamList {
	n := r.nameAt(root, off)
	if n == nil {
		return ParamList{Why: "no declaration at its name"}
	}
	p := n.Parent()
	switch t := r.typ(p); {
	case t == "method_definition" && r.accessor(p):
		return ParamList{Why: "it is an accessor, which gives the function"}
	case tsFuncDecls[t] && same(r.field(p, "name"), n):
		return r.params(p)
	case t == "property_signature" && same(r.field(p, "name"), n):
		if f := r.functionType(p); f != nil {
			return r.params(f)
		}
		return ParamList{Why: "it is declared with a type that is written elsewhere"}
	case t == "variable_declarator" || t == "public_field_definition" || t == "field_definition":
		if v := r.field(p, "value"); v != nil && tsFuncValues[r.typ(v)] {
			return r.params(v)
		}
		return ParamList{Why: "it is declared as a variable or field whose value is no function literal"}
	case t == "pair":
		if v := r.field(p, "value"); v != nil && tsFuncValues[r.typ(v)] {
			return r.params(v)
		}
	}
	return ParamList{Why: "no function is declared at its name (" + r.typ(p) + ")"}
}

// accessor reports whether the method definition m is a getter or a setter.
func (r *tsSig) accessor(m *ts.Node) bool {
	for i := 0; i < m.ChildCount(); i++ {
		if t := r.typ(m.Child(i)); t == "get" || t == "set" {
			return true
		}
	}
	return false
}

// functionType is the function type that the property signature p is declared with, nil for none.
func (r *tsSig) functionType(p *ts.Node) *ts.Node {
	n := r.field(p, "type")
	for n != nil && (r.typ(n) == "type_annotation" || r.typ(n) == "parenthesized_type") && n.NamedChildCount() == 1 {
		n = n.NamedChild(0)
	}
	if r.typ(n) != "function_type" {
		return nil
	}
	return n
}

// LeavesOut reports whether, in the language of the file p, what implements a function may declare
// fewer parameters than it (the last ones left out).
func LeavesOut(p string) bool {
	switch sigLang(p) {
	case langTS, langTSX, langJS:
		return true
	}
	return false
}

// Untyped reports whether the language of the file p writes no types.
func Untyped(p string) bool { return sigLang(p) == langJS }

// params reads the parameter list of the function node fn.
func (r *tsSig) params(fn *ts.Node) ParamList {
	list := r.field(fn, "parameters")
	if list == nil {
		if one := r.field(fn, "parameter"); one != nil {
			return ParamList{Found: true, Open: int(one.StartByte()), Close: int(one.EndByte()), Insert: int(one.StartByte()),
				Items: []Param{{Range: Range{int(one.StartByte()), int(one.EndByte())}, Name: r.text(one), Pattern: Range{int(one.StartByte()), int(one.EndByte())}}}, Whole: true, Bare: true}
		}
		return ParamList{Why: "its parameter list did not parse"}
	}
	pl := ParamList{Found: true, Open: int(list.StartByte()) + 1, Close: int(list.EndByte()) - 1}
	pl.Insert = pl.Open
	if pl.Close < pl.Open || r.src[pl.Close] != ')' {
		return ParamList{Why: "its parameter list did not parse"}
	}
	for i := 0; i < list.ChildCount(); i++ {
		c := list.Child(i)
		if !c.IsNamed() || isComment(r.typ(c)) {
			continue
		}
		if c.IsError() || c.IsMissing() {
			return ParamList{Why: "its parameter list has a syntax error"}
		}
		if r.typ(c) == "decorator" {
			continue
		}
		pr := Param{Range: Range{int(c.StartByte()), int(c.EndByte())}}
		pat := c
		switch r.typ(c) {
		case "required_parameter", "optional_parameter":
			pat = r.field(c, "pattern")
			pr.Optional = r.typ(c) == "optional_parameter" || r.field(c, "value") != nil
			if ta := r.field(c, "type"); ta != nil && ta.NamedChildCount() > 0 {
				t := ta.NamedChild(0)
				pr.Type = Range{int(t.StartByte()), int(t.EndByte())}
			}
		case "assignment_pattern":
			pat = r.field(c, "left")
			pr.Optional = true
		}
		if pat != nil {
			pr.Pattern = Range{int(pat.StartByte()), int(pat.EndByte())}
		}
		if r.typ(pat) == "this" {
			pl.Insert = int(c.EndByte())
			continue // a receiver no call passes
		}
		if r.typ(pat) == "rest_pattern" {
			pr.Variadic = true
			for j := 0; j < pat.NamedChildCount(); j++ {
				if k := pat.NamedChild(j); r.typ(k) == "identifier" {
					pr.Name = r.text(k)
				}
			}
		} else if r.typ(pat) == "identifier" {
			pr.Name = r.text(pat)
		}
		pl.Items = append(pl.Items, pr)
	}
	return pl
}

// callee climbs from a function's name to the expression that names it whole: through a member
// access whose property it is, a non-null assertion, parentheses or a type instantiation.
func (r *tsSig) callee(n *ts.Node) *ts.Node {
	for {
		p := n.Parent()
		switch r.typ(p) {
		case "member_expression":
			if !same(r.field(p, "property"), n) {
				return n
			}
		case "subscript_expression":
			if !same(r.field(p, "index"), n) {
				return n
			}
		case "non_null_expression", "parenthesized_expression", "instantiation_expression":
		default:
			return n
		}
		n = p
	}
}

var tsNamed = setOf("import_specifier", "export_specifier", "namespace_import", "import_clause", "namespace_export",
	"type_query", "string", "string_fragment", "template_string", "comment", "property_signature",
	"literal_type", "shorthand_property_identifier_pattern")

func (r *tsSig) use(root *ts.Node, off int) Call {
	n := r.nameAt(root, off)
	if n == nil {
		return Call{Kind: UseNamed, Why: "no name at the use"}
	}
	if r.typ(n) == "string_fragment" {
		n = n.Parent()
	}
	if r.typeOf(n) {
		return Call{Kind: UseType, Why: "its type is used here: what is written for it keeps the old parameters"}
	}
	switch t := r.typ(n); {
	case t == "string" && r.typ(n.Parent()) == "subscript_expression": // m["send"]
	case t == "string" && (r.typ(n.Parent()) == "pair" || r.typ(n.Parent()) == "computed_property_name"): // { "send": f }
		return Call{Kind: UseValue, Why: "used as a value"}
	case isComment(t) || t == "string" || t == "template_string":
		return Call{Kind: UseNamed, Why: "in a " + strings.ReplaceAll(t, "_", " ")}
	}
	if d := n.Parent(); r.typ(d) == "method_definition" && r.typ(d.Parent()) == "object" && same(r.field(d, "name"), n) {
		return Call{Kind: UseValue, Why: "an object gives its own"} // an accessor's: a method is edited as a declaration
	}
	if d := n.Parent(); (tsFuncDecls[r.typ(d)] || r.typ(d) == "variable_declarator" || r.typ(d) == "public_field_definition") && same(r.field(d, "name"), n) {
		return Call{Kind: UseNamed, Why: "a declaration"}
	}
	e := r.callee(n)
	p := e.Parent()
	switch t := r.typ(p); {
	case (t == "call_expression" || t == "new_expression") && (same(r.field(p, "function"), e) || same(r.field(p, "constructor"), e)):
		args := r.field(p, "arguments")
		if args == nil || r.typ(args) != "arguments" {
			return Call{Kind: UseValue, Why: "a tagged template"}
		}
		c := Call{Kind: UseCall, Open: int(args.StartByte()) + 1, Close: int(args.EndByte()) - 1}
		for i := 0; i < args.ChildCount(); i++ {
			a := args.Child(i)
			if !a.IsNamed() || isComment(r.typ(a)) {
				continue
			}
			if a.IsError() || a.IsMissing() {
				return Call{Kind: UseValue, Why: "a call with a syntax error in its arguments"}
			}
			c.Args = append(c.Args, Arg{Range: Range{int(a.StartByte()), int(a.EndByte())}, Spread: r.typ(a) == "spread_element"})
		}
		c.Scoped = true
		c.Scope, c.Encl, c.InLiteral = r.scopeAt(p)
		return c
	case t == "member_expression" && same(r.field(p, "object"), e):
		if prop := r.field(p, "property"); prop != nil {
			switch name := r.text(prop); name {
			case "call", "apply", "bind":
				return Call{Kind: UseValue, Why: "called through ." + name}
			}
		}
		return Call{Kind: UseValue, Why: "a property of it is read"}
	case tsNamed[t]:
		return Call{Kind: UseNamed, Why: "in " + strings.ReplaceAll(t, "_", " ")}
	}
	for a := p; a != nil; a = a.Parent() {
		if t := r.typ(a); t == "type_annotation" || t == "type_query" || t == "type_arguments" || t == "import_statement" || t == "export_statement" && r.field(a, "source") != nil {
			return Call{Kind: UseNamed, Why: "in a type or an import"}
		}
		if t := r.typ(a); strings.HasSuffix(t, "_statement") || strings.HasSuffix(t, "_declaration") {
			break
		}
	}
	return Call{Kind: UseValue, Why: "used as a value"}
}

// typeOf reports whether n names a function to say its type: typeof f, Mailer["send"]. The type it
// returns, asked for alone (ReturnType<typeof f>), has none of its parameters.
func (r *tsSig) typeOf(n *ts.Node) bool {
	found := false
	for a := n.Parent(); a != nil; a = a.Parent() {
		switch t := r.typ(a); {
		case t == "type_query" || t == "lookup_type":
			found = true
		case t == "generic_type" && found:
			if name := r.field(a, "name"); name != nil && r.text(name) == "ReturnType" {
				return false
			}
		case strings.HasSuffix(t, "_statement") || strings.HasSuffix(t, "_declaration") || strings.HasSuffix(t, "_body") || t == "statement_block":
			return found
		}
	}
	return found
}

// goSignatureSyntax is SignatureSyntax for Go.
func goSignatureSyntax(p string, src []byte, decls, uses []int) ([]ParamList, []Call, error) {
	fset := token.NewFileSet()
	f, _ := parser.ParseFile(fset, p, src, goParseMode)
	if f == nil {
		return nil, nil, errors.New("the file did not parse")
	}
	tf := fset.File(f.Pos())
	off := func(pos token.Pos) int { return tf.Offset(pos) }
	// Every identifier with the path of nodes above it.
	type at struct {
		id    *ast.Ident
		stack []ast.Node
	}
	idents := map[int]at{}
	var stack []ast.Node
	ast.Inspect(f, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		if id, ok := n.(*ast.Ident); ok {
			idents[off(id.Pos())] = at{id, append([]ast.Node(nil), stack...)}
		}
		stack = append(stack, n)
		return true
	})
	goParams := func(ft *ast.FuncType) ParamList {
		if ft.Params == nil || !ft.Params.Opening.IsValid() || !ft.Params.Closing.IsValid() {
			return ParamList{Why: "its parameter list did not parse"}
		}
		pl := ParamList{Found: true, Open: off(ft.Params.Opening) + 1, Close: off(ft.Params.Closing)}
		pl.Insert = pl.Open
		for _, fd := range ft.Params.List {
			_, variadic := fd.Type.(*ast.Ellipsis)
			typ := string(src[off(fd.Type.Pos()):off(fd.Type.End())])
			tr := Range{off(fd.Type.Pos()), off(fd.Type.End())}
			if len(fd.Names) == 0 {
				pl.Items = append(pl.Items, Param{Range: Range{off(fd.Pos()), off(fd.End())}, Variadic: variadic, Type: tr})
				continue
			}
			if len(fd.Names) > 1 {
				pl.Whole = true
			}
			for _, nm := range fd.Names {
				r := Range{off(nm.Pos()), off(fd.End())}
				pr := Param{Range: r, Name: nm.Name, Variadic: variadic, Pattern: Range{off(nm.Pos()), off(nm.End())}, Type: tr}
				if len(fd.Names) > 1 {
					pr.Range = Range{off(nm.Pos()), off(nm.End())}
					pr.Decl = nm.Name + " " + typ
				}
				pl.Items = append(pl.Items, pr)
			}
		}
		return pl
	}
	var ps []ParamList
	for _, d := range decls {
		a, ok := idents[d]
		if !ok || len(a.stack) == 0 {
			ps = append(ps, ParamList{Why: "no declaration at its name"})
			continue
		}
		switch parent := a.stack[len(a.stack)-1].(type) {
		case *ast.FuncDecl:
			ps = append(ps, goParams(parent.Type))
		case *ast.Field:
			if ft, ok := parent.Type.(*ast.FuncType); ok {
				ps = append(ps, goParams(ft))
				continue
			}
			ps = append(ps, ParamList{Why: "it is a field whose type is no function"})
		default:
			ps = append(ps, ParamList{Why: "no function is declared at its name"})
		}
	}
	var cs []Call
	for _, u := range uses {
		a, ok := idents[u]
		if !ok || len(a.stack) == 0 {
			cs = append(cs, Call{Kind: UseNamed, Why: "no name at the use"})
			continue
		}
		var e ast.Node = a.id
		i := len(a.stack) - 1
		for ; i >= 0; i-- {
			switch x := a.stack[i].(type) {
			case *ast.SelectorExpr:
				if x.Sel == a.id {
					e = x
					continue
				}
			case *ast.ParenExpr, *ast.IndexExpr, *ast.IndexListExpr:
				if x.(ast.Expr) != e && isFun(x, e) {
					e = x
					continue
				}
			}
			break
		}
		if i < 0 {
			cs = append(cs, Call{Kind: UseValue, Why: "used as a value"})
			continue
		}
		call, ok := a.stack[i].(*ast.CallExpr)
		if !ok || call.Fun != e {
			why := "used as a value"
			if _, isDecl := a.stack[i].(*ast.FuncDecl); isDecl {
				cs = append(cs, Call{Kind: UseNamed, Why: "its declaration"})
				continue
			}
			cs = append(cs, Call{Kind: UseValue, Why: why})
			continue
		}
		c := Call{Kind: UseCall, Open: off(call.Lparen) + 1, Close: off(call.Rparen)}
		for j, arg := range call.Args {
			c.Args = append(c.Args, Arg{Range: Range{off(arg.Pos()), off(arg.End())}, Spread: j == len(call.Args)-1 && call.Ellipsis.IsValid()})
		}
		if call.Ellipsis.IsValid() && len(c.Args) > 0 {
			c.Args[len(c.Args)-1].End = off(call.Ellipsis) + len("...")
		}
		c.Scoped = true
		c.Scope, c.Encl, c.InLiteral = goScopeAt(a.stack, call.Pos(), src, off)
		cs = append(cs, c)
	}
	return ps, cs, nil
}

// isFun reports whether e is the operand x wraps (a parenthesis or a type instantiation).
func isFun(x ast.Node, e ast.Node) bool {
	switch x := x.(type) {
	case *ast.ParenExpr:
		return x.X == e
	case *ast.IndexExpr:
		return x.X == e
	case *ast.IndexListExpr:
		return x.X == e
	}
	return false
}
