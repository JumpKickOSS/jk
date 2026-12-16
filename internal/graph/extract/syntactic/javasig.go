package syntactic

import (
	"regexp"
	"strings"

	ts "github.com/odvcencio/gotreesitter"
)

// Java's lists for a change of a method's parameters, read off tree-sitter's Java tree: a method's
// formal parameters (a receiver parameter is none a call passes), each call's arguments (a call
// named alone, through an object, super, this or an outer this, with type arguments or not), and
// the uses that are no call: a method reference (the functional interface it implements fixes its
// parameters), a static import, a documentation link ({@link #m(int)}, whose parameter types a
// change rewrites). A generated source, and a method with java.lang.Object's signature (javac's
// facts record no override of Object), are read as no declaration, with why.

// javaSig reads lists off a Java tree.
type javaSig struct {
	tsSig
	path string
}

// javaObjectMethods are java.lang.Object's methods a class may override, by name, with their
// number of parameters: javac's facts name no override of them, so the method's family is not
// all in the workspace.
var javaObjectMethods = map[string]int{"equals": 1, "hashCode": 0, "toString": 0, "clone": 0, "finalize": 0}

// javaGeneratedRE finds the annotation a generator writes on its output (javax.annotation, its
// processing package, jakarta, or imported).
var javaGeneratedRE = regexp.MustCompile(`@(?:(?:javax|jakarta)\.annotation\.(?:processing\.)?)?Generated\b`)

// javaGenerated reports whether the Java file at p holding src is a generator's output: under a
// build's generated-sources directory, or annotated @Generated, or with Go's generated line.
func javaGenerated(p string, src []byte) bool {
	if strings.Contains("/"+p, "/generated-sources/") || strings.Contains("/"+p, "/generated-test-sources/") {
		return true
	}
	return Generated(src) || javaGeneratedRE.Match(src)
}

func (r *javaSig) decl(root *ts.Node, off int) ParamList {
	n := r.nameAt(root, off)
	if n == nil {
		return ParamList{Why: "no declaration at its name"}
	}
	p := n.Parent()
	if !same(r.field(p, "name"), n) {
		return ParamList{Why: "no method is declared at its name (" + r.typ(p) + ")"}
	}
	switch r.typ(p) {
	case "method_declaration", "constructor_declaration":
	case "compact_constructor_declaration":
		return ParamList{Why: "it is a record's compact constructor, whose parameters are the record's components (its fields and accessors)"}
	default:
		return ParamList{Why: "no method is declared at its name (" + r.typ(p) + ")"}
	}
	if javaGenerated(r.path, r.src) {
		return ParamList{Why: "it is declared in a generated source; change what generates it"}
	}
	pl := r.params(p)
	if !pl.Found {
		return pl
	}
	switch {
	case r.typ(p) != "method_declaration" || r.typ(p.Parent()) != "interface_body" || !r.abstract(p):
	case r.functional(p):
		pl.Unnamed = "it is the one abstract method of its interface, which a lambda or a method reference implements without naming it"
	default:
		pl.Unnamed = "it is an abstract method of an interface, which a lambda of an interface extending it implements without naming it where that one gives the others"
	}
	if k, ok := javaObjectMethods[r.text(n)]; ok && k == len(pl.Items) && r.typ(p) == "method_declaration" {
		if k == 0 || strings.TrimPrefix(string(r.src[pl.Items[0].Type.Start:pl.Items[0].Type.End]), "java.lang.") == "Object" {
			return ParamList{Why: "it overrides java.lang.Object's " + r.text(n) + ", which is outside the workspace; its parameters cannot change with it"}
		}
	}
	return pl
}

// params reads the formal parameters of the method or constructor node fn.
func (r *javaSig) params(fn *ts.Node) ParamList {
	list := r.field(fn, "parameters")
	if list == nil || r.typ(list) != "formal_parameters" {
		return ParamList{Why: "its parameter list did not parse"}
	}
	pl := ParamList{Found: true, Open: int(list.StartByte()) + 1, Close: int(list.EndByte()) - 1}
	pl.Insert = pl.Open
	if pl.Close < pl.Open || r.src[pl.Close] != ')' {
		return ParamList{Why: "its parameter list did not parse"}
	}
	allFinal := true
	for i := 0; i < list.ChildCount(); i++ {
		c := list.Child(i)
		if !c.IsNamed() || isComment(r.typ(c)) {
			continue
		}
		if c.IsError() || c.IsMissing() || c.HasError() {
			return ParamList{Why: "its parameter list has a syntax error"}
		}
		switch r.typ(c) {
		case "receiver_parameter":
			pl.Insert = int(c.EndByte())
			continue // a receiver no call passes
		case "formal_parameter", "spread_parameter":
		default:
			return ParamList{Why: "its parameter list holds a " + strings.ReplaceAll(r.typ(c), "_", " ")}
		}
		pr := Param{Range: Range{int(c.StartByte()), int(c.EndByte())}}
		name, typ, mods := r.paramParts(c)
		if name != nil {
			pr.Name = r.text(name)
			pr.Pattern = Range{int(name.StartByte()), int(name.EndByte())}
		}
		if typ != nil {
			pr.Type = Range{int(typ.StartByte()), int(typ.EndByte())}
		}
		pr.Variadic = r.typ(c) == "spread_parameter"
		allFinal = allFinal && mods != nil && hasWord(r.text(mods), "final")
		pl.Items = append(pl.Items, pr)
	}
	if allFinal && len(pl.Items) > 0 {
		pl.Modifiers = "final"
	}
	return pl
}

// functional reports whether the method m is the one abstract method of an interface (one a
// lambda may implement): declared in an interface's body with no body, default, static or private,
// the interface declaring no other such method but java.lang.Object's, or annotated
// @FunctionalInterface.
func (r *javaSig) functional(m *ts.Node) bool {
	body := m.Parent()
	if body == nil || r.typ(body) != "interface_body" || !r.abstract(m) {
		return false
	}
	if iface := body.Parent(); iface != nil {
		for i := 0; i < iface.NamedChildCount(); i++ {
			if c := iface.NamedChild(i); r.typ(c) == "modifiers" && strings.Contains(r.text(c), "FunctionalInterface") {
				return true
			}
		}
	}
	n := 0
	for i := 0; i < body.NamedChildCount(); i++ {
		c := body.NamedChild(i)
		if r.typ(c) != "method_declaration" || !r.abstract(c) {
			continue
		}
		name := r.field(c, "name")
		if k, ok := javaObjectMethods[r.text(name)]; ok && k == len(r.params(c).Items) && r.text(name) != "clone" && r.text(name) != "finalize" {
			continue
		}
		n++
	}
	return n == 1
}

// abstract reports whether the interface method m is abstract: no body, nor default, static or
// private.
func (r *javaSig) abstract(m *ts.Node) bool {
	return r.field(m, "body") == nil && !r.modified(m, "default") && !r.modified(m, "static") && !r.modified(m, "private")
}

// paramParts is a formal or spread parameter's name, type (a spread one's element type) and
// modifiers (nil when it writes none).
func (r *javaSig) paramParts(c *ts.Node) (name, typ, mods *ts.Node) {
	if r.typ(c) == "formal_parameter" {
		name, typ = r.field(c, "name"), r.field(c, "type")
	}
	for j := 0; j < c.NamedChildCount(); j++ {
		k := c.NamedChild(j)
		switch t := r.typ(k); {
		case t == "modifiers":
			mods = k
		case t == "variable_declarator":
			if name == nil {
				name = r.field(k, "name")
			}
		case typ == nil && !isComment(t) && name == nil:
			typ = k
		}
	}
	return name, typ, mods
}

func hasWord(s, w string) bool {
	for _, f := range strings.Fields(s) {
		if f == w {
			return true
		}
	}
	return false
}

func (r *javaSig) use(root *ts.Node, off int) Call {
	n := r.nameAt(root, off)
	if n == nil {
		return Call{Kind: UseNamed, Why: "no name at the use"}
	}
	switch t := r.typ(n); {
	case isComment(t):
		return r.docLink(n, off)
	case t == "string_literal" || t == "string_fragment" || t == "text_block":
		return Call{Kind: UseNamed, Why: "in a string"}
	}
	if javaGenerated(r.path, r.src) {
		return Call{Kind: UseValue, Why: "in a generated source: regenerate it"}
	}
	p := n.Parent()
	switch t := r.typ(p); {
	case t == "method_invocation" && same(r.field(p, "name"), n):
		args := r.field(p, "arguments")
		if args == nil || r.typ(args) != "argument_list" {
			return Call{Kind: UseValue, Why: "a call whose arguments did not parse"}
		}
		c := Call{Kind: UseCall, Open: int(args.StartByte()) + 1, Close: int(args.EndByte()) - 1}
		for i := 0; i < args.ChildCount(); i++ {
			a := args.Child(i)
			if !a.IsNamed() || isComment(r.typ(a)) {
				continue
			}
			if a.IsError() || a.IsMissing() || a.HasError() {
				return Call{Kind: UseValue, Why: "a call with a syntax error in its arguments"}
			}
			c.Args = append(c.Args, Arg{Range: Range{int(a.StartByte()), int(a.EndByte())}})
		}
		c.Scoped = true
		c.Scope, c.Encl, c.InLiteral = r.scopeAt(p)
		return c
	case t == "method_reference":
		return Call{Kind: UseValue, Fixed: true, Why: "a method reference, whose functional interface fixes its parameters"}
	case t == "method_declaration" || t == "constructor_declaration":
		return Call{Kind: UseNamed, Why: "a declaration"}
	}
	for a := p; a != nil; a = a.Parent() {
		if r.typ(a) == "import_declaration" {
			return Call{Kind: UseNamed, Why: "in an import"}
		}
	}
	return Call{Kind: UseValue, Why: "used other than in a call"}
}

// docLink reads the use at off inside the comment n: a documentation link that names the
// method's parameter types ({@link #m(int, String)}, @see A#m(int)) is a UseDoc of them; any other
// mention is named only.
func (r *javaSig) docLink(n *ts.Node, off int) Call {
	end := off
	for end < len(r.src) && isIdentByte(r.src[end]) {
		end++
	}
	if end >= int(n.EndByte()) || r.src[end] != '(' {
		return Call{Kind: UseNamed, Why: "in a comment"}
	}
	close := strings.IndexByte(string(r.src[end:n.EndByte()]), ')')
	if close < 0 {
		return Call{Kind: UseNamed, Why: "in a comment"}
	}
	c := Call{Kind: UseDoc, Open: end + 1, Close: end + close}
	text := string(r.src[c.Open:c.Close])
	if strings.ContainsAny(text, "\n*@{}") {
		return Call{Kind: UseValue, Why: "a documentation link whose parameter types span lines"}
	}
	if strings.TrimSpace(text) == "" {
		return c
	}
	at := c.Open
	for _, part := range strings.Split(text, ",") {
		lead := len(part) - len(strings.TrimLeft(part, " \t"))
		s := at + lead
		c.Args = append(c.Args, Arg{Range: Range{s, s + len(strings.TrimSpace(part))}})
		at += len(part) + 1
	}
	return c
}

// javaFuncs are the nodes whose parameters a call inside them sees.
var javaFuncs = setOf("method_declaration", "constructor_declaration", "compact_constructor_declaration", "lambda_expression")

// scopeAt is the names the call node sees: the parameters and locals declared before it in the
// methods, lambdas and blocks around it, and the fields, enum constants and record components of
// the types around it (a static method's type: its static ones), outermost first; with the name
// offset of the innermost named method around it, and whether a lambda or an anonymous class
// stands between them.
func (r *javaSig) scopeAt(call *ts.Node) ([]Local, int, bool) {
	encl := -1
	lit := false
	static := false
	pos := int(call.StartByte())
	var levels [][]Local
	for a := call.Parent(); a != nil; a = a.Parent() {
		var ls []Local
		switch t := r.typ(a); {
		case javaFuncs[t]:
			if t == "lambda_expression" {
				ls = r.lambdaParams(a)
				if encl < 0 {
					lit = true
				}
				break
			}
			if t != "compact_constructor_declaration" {
				for _, it := range r.params(a).Items {
					if it.Name == "" {
						continue
					}
					typ := string(r.src[it.Type.Start:it.Type.End])
					if it.Variadic {
						typ += "[]"
					}
					ls = append(ls, Local{Name: it.Name, Type: typ})
				}
			}
			if anonymous(r, a) {
				// An anonymous class's method, like a lambda: it may run after the one around it
				// returns.
				if encl < 0 {
					lit = true
				}
				break
			}
			if encl < 0 {
				if nm := r.field(a, "name"); nm != nil {
					encl = int(nm.StartByte())
				}
				static = r.modified(a, "static")
			}
		case t == "block" || t == "constructor_body" || t == "switch_block_statement_group":
			for i := 0; i < a.NamedChildCount(); i++ {
				if c := a.NamedChild(i); r.typ(c) == "local_variable_declaration" && int(c.EndByte()) <= pos {
					ls = append(ls, r.varNames(c)...)
				}
			}
		case t == "for_statement":
			if in := r.field(a, "init"); in != nil && r.typ(in) == "local_variable_declaration" {
				ls = r.varNames(in)
			}
		case t == "enhanced_for_statement":
			if nm, ty := r.field(a, "name"), r.field(a, "type"); nm != nil && ty != nil {
				ls = []Local{{Name: r.text(nm), Type: r.text(ty)}}
			}
		case t == "catch_clause":
			for i := 0; i < a.NamedChildCount(); i++ {
				if c := a.NamedChild(i); r.typ(c) == "catch_formal_parameter" {
					if nm := r.field(c, "name"); nm != nil {
						ls = append(ls, Local{Name: r.text(nm)})
					}
				}
			}
		case t == "try_with_resources_statement":
			if rs := r.field(a, "resources"); rs != nil {
				for i := 0; i < rs.NamedChildCount(); i++ {
					c := rs.NamedChild(i)
					if nm, ty := r.field(c, "name"), r.field(c, "type"); nm != nil && int(c.EndByte()) <= pos {
						typ := ""
						if ty != nil && r.text(ty) != "var" {
							typ = r.text(ty)
						}
						ls = append(ls, Local{Name: r.text(nm), Type: typ})
					}
				}
			}
		case t == "class_body" || t == "interface_body" || t == "enum_body" || t == "enum_body_declarations":
			ls = r.members(a, static)
			if owner := a.Parent(); owner != nil && r.typ(owner) == "record_declaration" {
				for _, it := range r.params(owner).Items {
					ls = append(ls, Local{Name: it.Name, Type: string(r.src[it.Type.Start:it.Type.End])})
				}
			}
			if r.typ(a.Parent()) != "object_creation_expression" {
				static = r.modified(a.Parent(), "static") || r.typ(a.Parent()) != "class_declaration"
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

// anonymous reports whether the method node m is an anonymous class's.
func anonymous(r *javaSig, m *ts.Node) bool {
	b := m.Parent()
	return b != nil && r.typ(b) == "class_body" && r.typ(b.Parent()) == "object_creation_expression"
}

// modified reports whether the declaration n writes the modifier m.
func (r *javaSig) modified(n *ts.Node, m string) bool {
	if n == nil {
		return false
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); r.typ(c) == "modifiers" {
			return hasWord(r.text(c), m)
		}
	}
	return false
}

// lambdaParams is the parameters a lambda declares: typed, inferred or one bare name.
func (r *javaSig) lambdaParams(l *ts.Node) []Local {
	ps := r.field(l, "parameters")
	if ps == nil {
		return nil
	}
	switch r.typ(ps) {
	case "identifier":
		return []Local{{Name: r.text(ps)}}
	case "formal_parameters":
		var out []Local
		for i := 0; i < ps.NamedChildCount(); i++ {
			c := ps.NamedChild(i)
			name, typ, _ := r.paramParts(c)
			if name == nil {
				continue
			}
			lo := Local{Name: r.text(name)}
			if typ != nil && r.text(typ) != "var" {
				lo.Type = r.text(typ)
			}
			out = append(out, lo)
		}
		return out
	}
	var out []Local
	for i := 0; i < ps.NamedChildCount(); i++ {
		if c := ps.NamedChild(i); r.typ(c) == "identifier" {
			out = append(out, Local{Name: r.text(c)})
		}
	}
	return out
}

// varNames is the names a local variable or field declaration declares, with its type as written
// ("" for var).
func (r *javaSig) varNames(d *ts.Node) []Local {
	typ := ""
	if ty := r.field(d, "type"); ty != nil && r.text(ty) != "var" {
		typ = r.text(ty)
	}
	var out []Local
	for i := 0; i < d.NamedChildCount(); i++ {
		v := d.NamedChild(i)
		if r.typ(v) != "variable_declarator" {
			continue
		}
		if nm := r.field(v, "name"); nm != nil {
			t := typ
			if r.field(v, "dimensions") != nil {
				t = ""
			}
			out = append(out, Local{Name: r.text(nm), Type: t})
		}
	}
	return out
}

// members is the fields and enum constants a type's body declares (only its static ones and
// constants when static: what a static method sees).
func (r *javaSig) members(body *ts.Node, static bool) []Local {
	var out []Local
	enum := ""
	if p := body.Parent(); p != nil && r.typ(p) == "enum_declaration" {
		if nm := r.field(p, "name"); nm != nil {
			enum = r.text(nm)
		}
	}
	if r.typ(body) == "enum_body_declarations" {
		if p := body.Parent(); p != nil && p.Parent() != nil {
			if nm := r.field(p.Parent(), "name"); nm != nil {
				enum = r.text(nm)
			}
		}
	}
	iface := r.typ(body) == "interface_body"
	for i := 0; i < body.NamedChildCount(); i++ {
		c := body.NamedChild(i)
		switch r.typ(c) {
		case "field_declaration", "constant_declaration":
			if static && !iface && r.typ(c) == "field_declaration" && !r.modified(c, "static") {
				continue
			}
			out = append(out, r.varNames(c)...)
		case "enum_constant":
			if nm := r.field(c, "name"); nm != nil {
				out = append(out, Local{Name: r.text(nm), Type: enum})
			}
		}
	}
	return out
}

// javaTopNames is what code anywhere in a Java file may name without declaring it there: the
// types and methods the file declares (nested ones too), and the simple names its imports bring
// in (a type's, a static member's).
func (r *javaSig) topNames(root *ts.Node) map[string]bool {
	out := map[string]bool{}
	stack := []*ts.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch r.typ(n) {
		case "class_declaration", "interface_declaration", "enum_declaration", "record_declaration",
			"annotation_type_declaration", "method_declaration":
			if nm := r.field(n, "name"); nm != nil {
				out[r.text(nm)] = true
			}
		case "import_declaration":
			text := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(r.text(n)), ";"))
			if !strings.HasSuffix(text, "*") {
				out[text[strings.LastIndexByte(text, '.')+1:]] = true
			}
			continue
		case "block", "constructor_body":
			continue // locals: what the calls' scopes hold
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			stack = append(stack, n.NamedChild(i))
		}
	}
	return out
}

// names is topNames with every type a Java file writes (a type of its package, of java.lang) and
// every name a member is read through that is written as a type's (capitalized): what an
// expression placed anywhere in it may name.
func (r *javaSig) names(root *ts.Node) map[string]bool {
	out := r.topNames(root)
	stack := []*ts.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch r.typ(n) {
		case "type_identifier":
			out[r.text(n)] = true
		case "identifier":
			if p := n.Parent(); r.typ(p) == "field_access" && same(r.field(p, "field"), n) {
				break // a member read through something
			}
			if s := r.text(n); s != "" && s[0] >= 'A' && s[0] <= 'Z' {
				out[s] = true
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			stack = append(stack, n.NamedChild(i))
		}
	}
	return out
}

// javaWords are the keywords, literals and primitive types a Java expression may hold that no
// file declares.
var javaWords = setOf("true", "false", "null", "this", "super", "new", "instanceof", "class", "int", "long", "short",
	"byte", "char", "boolean", "float", "double", "void", "var", "switch", "case", "default", "yield")

// javaReadParam is ReadParam for Java.
func javaReadParam(text string) (ParamDecl, bool, error) {
	const head = "class A { void f("
	src := []byte(head + text + ") {} }\n")
	tree, lang, release, err := parseFor(langJava, src)
	if err != nil {
		return ParamDecl{}, false, err
	}
	defer release()
	root := tree.RootNode()
	if root == nil || root.HasError() {
		return ParamDecl{}, false, nil
	}
	r := &javaSig{tsSig: tsSig{src: src, lang: lang}}
	pl := r.decl(root, len("class A { void "))
	if !pl.Found || len(pl.Items) != 1 || pl.Items[0].Name == "" {
		return ParamDecl{}, false, nil
	}
	it := pl.Items[0]
	return ParamDecl{Name: it.Name, Pattern: it.Name, Type: string(src[it.Type.Start:it.Type.End]), Variadic: it.Variadic}, true, nil
}

var javaTypeVarRE = regexp.MustCompile(`^[A-Z][A-Z0-9]?$`)

// javaWideElems are element types a varargs call's one argument may be an array of and an element
// of alike: such a call's meaning is not read off its text.
var javaWideElems = setOf("Object", "java.lang.Object", "Serializable", "java.io.Serializable", "Cloneable", "java.lang.Cloneable")

// javaLiteralRE is an argument that is a literal of no array type (null is one of any).
var javaLiteralRE = regexp.MustCompile(`^(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)+'|-?[0-9][0-9_]*[lLfFdD]?|-?[0-9][0-9_]*\.[0-9_]*[fFdD]?|true|false)$`)

// javaListOf is ListOf for Java: the array a varargs parameter of element type elem holds for a
// call passing args. "" where an array of the type cannot be written (a type variable, a generic
// type) or where the call's one argument may be the array itself (null, or an array of a type
// whose elements an array is too).
func javaListOf(elem string, args []string) string {
	elem = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(elem), "..."))
	if elem == "" || strings.ContainsAny(elem, "<?") || javaTypeVarRE.MatchString(elem) {
		return ""
	}
	if len(args) == 1 {
		a := strings.TrimSpace(args[0])
		if a == "null" || javaWideElems[elem] && !javaLiteralRE.MatchString(a) {
			return ""
		}
	}
	if len(args) == 0 {
		return "new " + elem + "[0]"
	}
	return "new " + elem + "[] {" + strings.Join(args, ", ") + "}"
}

// DocType is the type typ (as a parameter declares it; variadic for a rest parameter's element
// type) as a documentation link in the file p names it: Java's erasure, its type arguments
// dropped. "" for a language whose links name no parameter types.
func DocType(p, typ string, variadic bool) string {
	if sigLang(p) != langJava {
		return ""
	}
	var b strings.Builder
	depth := 0
	for _, c := range typ {
		switch {
		case c == '<':
			depth++
		case c == '>':
			depth--
		case depth == 0:
			b.WriteRune(c)
		}
	}
	out := strings.Join(strings.Fields(b.String()), "")
	if variadic {
		out += "..."
	}
	return out
}
