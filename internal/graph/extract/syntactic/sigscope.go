package syntactic

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	ts "github.com/odvcencio/gotreesitter"
)

// What a change of a function's parameters needs to know of a file beyond its lists: the names
// written in it (an argument a call is to pass must name something the call can see), the names
// every file sees (a language's globals), what it imports and how a qualifier is added or dropped
// (a new parameter's type, or an argument, may name another package), whether a generator wrote
// it, and the forwarding lists inside a declaration's body (a generated mock passes its own
// parameters on).

// generatedRE is the line a generator writes to say a file is its output (Go's convention, which
// other languages' generators follow).
var (
	generatedRE = regexp.MustCompile(`(?m)^// Code generated .* DO NOT EDIT\.\s*$`)
	packageRE   = regexp.MustCompile(`(?m)^package `)
)

// Generated reports whether src says a generator wrote it.
func Generated(src []byte) bool {
	head := src
	if loc := packageRE.FindIndex(src); loc != nil {
		head = src[:loc[0]]
	}
	return generatedRE.Match(head)
}

// Names is every name written in the file p holding src where a value is named or declared (not
// a member after a dot, nor a key): what an expression placed in the file may name and see. In
// Java, where a local is seen only in its block, the names the file declares or imports and the
// types it writes. A language this does not read gives nil.
func Names(p string, src []byte) (map[string]bool, error) {
	switch l := sigLang(p); l {
	case 0:
		return nil, nil
	case langGo:
		f, _ := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
		if f == nil {
			return nil, nil
		}
		out := map[string]bool{}
		skip := map[*ast.Ident]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				skip[x.Sel] = true
			case *ast.Ident:
				if !skip[x] {
					out[x.Name] = true
				}
			}
			return true
		})
		return out, nil
	case langJava:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return nil, err
		}
		defer release()
		r := &javaSig{tsSig: tsSig{src: src, lang: lang}, path: p}
		return r.names(tree.RootNode()), nil
	default:
		tree, lang, release, err := parseFor(l, src)
		if err != nil {
			return nil, err
		}
		defer release()
		out := map[string]bool{}
		stack := []*ts.Node{tree.RootNode()}
		for len(stack) > 0 {
			n := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if n == nil {
				continue
			}
			switch n.Type(lang) {
			case "identifier", "shorthand_property_identifier", "shorthand_property_identifier_pattern":
				out[string(src[n.StartByte():n.EndByte()])] = true
			}
			for i := 0; i < n.NamedChildCount(); i++ {
				stack = append(stack, n.NamedChild(i))
			}
		}
		return out, nil
	}
}

var (
	goUniverse = setOf("bool", "byte", "complex64", "complex128", "error", "float32", "float64", "int", "int8",
		"int16", "int32", "int64", "rune", "string", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "any",
		"comparable", "true", "false", "iota", "nil", "append", "cap", "clear", "close", "complex", "copy", "delete",
		"imag", "len", "make", "max", "min", "new", "panic", "print", "println", "real", "recover", "func", "struct",
		"map", "chan", "interface")
	// tsWords are the keywords and literals an expression may hold that no file declares.
	tsWords = setOf("null", "true", "false", "this", "super", "new", "typeof", "void", "instanceof", "in", "of",
		"as", "await", "yield", "async", "function", "class", "delete", "keyof", "satisfies")
)

// Global reports whether name is seen by every file of p's language without being declared there.
func Global(p, name string) bool {
	switch sigLang(p) {
	case langGo:
		return goUniverse[name]
	case langJava:
		return javaWords[name] || javaLang[name]
	case 0:
		return false
	}
	return tsGlobals[name] || tsWords[name]
}

// Import is one import of a file: the name its code uses (the one written, else the one the path
// suggests), the path, and whether the name is written.
type Import struct {
	Name, Path string
	Explicit   bool
}

// Qualified reports whether files of p's language name another package's members through a
// qualifier the file imports (Imports and ImportEdits then read and write their imports).
func Qualified(p string) bool { return sigLang(p) == langGo }

// Imports is the package clause's name and the imports of the file p holding src; ok is false for
// a language whose imports this does not read, or a file that does not parse.
func Imports(p string, src []byte) (pkg string, imps []Import, ok bool) {
	if sigLang(p) != langGo {
		return "", nil, false
	}
	f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil || f == nil {
		return "", nil, false
	}
	for _, s := range f.Imports {
		path, err := strconv.Unquote(s.Path.Value)
		if err != nil {
			continue
		}
		im := Import{Path: path, Name: AssumedName(path)}
		if s.Name != nil {
			im.Name, im.Explicit = s.Name.Name, true
		}
		imps = append(imps, im)
	}
	return f.Name.Name, imps, true
}

// AssumedName is the name a package at path is used by when its import names none: its last
// element, without a major version suffix or a "go-" prefix, cut at the first byte no name has.
func AssumedName(path string) string {
	parts := strings.Split(path, "/")
	last := parts[len(parts)-1]
	if len(parts) > 1 && len(last) > 1 && last[0] == 'v' && strings.Trim(last[1:], "0123456789") == "" {
		last = parts[len(parts)-2]
	}
	if i := strings.Index(last, ".v"); i > 0 && strings.Trim(last[i+2:], "0123456789") == "" {
		last = last[:i]
	}
	last = strings.TrimPrefix(last, "go-")
	if i := strings.IndexFunc(last, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' }); i >= 0 {
		last = last[:i]
	}
	return last
}

// Qualifiers is the qualifiers written in the file p holding src: each name a member is read
// through (x of x.y) with how many times.
func Qualifiers(p string, src []byte) map[string]int {
	if sigLang(p) != langGo {
		return nil
	}
	f, _ := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
	if f == nil {
		return nil
	}
	out := map[string]int{}
	ast.Inspect(f, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := s.X.(*ast.Ident); ok {
				out[id.Name]++
			}
		}
		return true
	})
	return out
}

// TextEdit replaces a range of a file with New.
type TextEdit struct {
	Range
	New string
}

// ImportEdits is the edits to the file p holding src that import add and drop the imports of
// the paths in drop. Each is in the import declarations or just after the package clause, apart
// from every list. A file that does not parse gives none.
func ImportEdits(p string, src []byte, add []Import, drop []string) []TextEdit {
	if sigLang(p) != langGo || len(add) == 0 && len(drop) == 0 {
		return nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, p, src, parser.ImportsOnly|parser.ParseComments)
	if err != nil || f == nil {
		return nil
	}
	tf := fset.File(f.Pos())
	off := func(pos token.Pos) int { return tf.Offset(pos) }
	dropped := map[string]bool{}
	for _, d := range drop {
		dropped[d] = true
	}
	// lineOf widens [s, e) to its whole line, its end of line (LF or CRLF) included, when nothing
	// else stands on it.
	lineOf := func(s, e int) (int, int) {
		ls := bytes.LastIndexByte(src[:s], '\n') + 1
		le := e
		for le < len(src) && (src[le] == ' ' || src[le] == '\t') {
			le++
		}
		if le+1 < len(src) && src[le] == '\r' && src[le+1] == '\n' {
			le++
		}
		if strings.TrimSpace(string(src[ls:s])) == "" && (le == len(src) || src[le] == '\n') {
			return ls, min(le+1, len(src))
		}
		return s, e
	}
	var out []TextEdit
	var group *ast.GenDecl
	lone := -1            // the edit dropping an import declaration of one spec, unparenthesized
	var kept *ast.GenDecl // an unparenthesized import declaration kept
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.IMPORT {
			continue
		}
		if g.Lparen.IsValid() && group == nil {
			group = g
		}
		if !g.Lparen.IsValid() && kept == nil && len(g.Specs) == 1 {
			if path, _ := strconv.Unquote(g.Specs[0].(*ast.ImportSpec).Path.Value); !dropped[path] {
				kept = g
			}
		}
		for _, sp := range g.Specs {
			is := sp.(*ast.ImportSpec)
			path, _ := strconv.Unquote(is.Path.Value)
			if !dropped[path] {
				continue
			}
			var s, e int
			if g.Lparen.IsValid() {
				s, e = off(is.Pos()), off(is.End())
				if is.Doc != nil {
					s = off(is.Doc.Pos())
				}
				if is.Comment != nil {
					e = off(is.Comment.End())
				}
			} else {
				s, e = off(g.Pos()), off(g.End())
			}
			s, e = lineOf(s, e)
			if !g.Lparen.IsValid() && lone < 0 {
				lone = len(out)
			}
			out = append(out, TextEdit{Range{s, e}, ""})
		}
	}
	if len(add) == 0 {
		return out
	}
	var lines []string
	for _, im := range add {
		if im.Explicit {
			lines = append(lines, im.Name+" "+strconv.Quote(im.Path))
		} else {
			lines = append(lines, strconv.Quote(im.Path))
		}
	}
	if group != nil {
		// Each import goes where gofmt's grouping would put it: in sorted place in the first
		// run of specs (runs part at blank lines) of its kind (the standard library or not),
		// else in a run of its own at the group's end.
		type spec struct {
			path       string
			start, end int // its line
		}
		var runs [][]spec
		prevLine := -1
		for _, sp := range group.Specs {
			is := sp.(*ast.ImportSpec)
			path, _ := strconv.Unquote(is.Path.Value)
			s := is.Pos()
			if is.Doc != nil {
				s = is.Doc.Pos()
			}
			line := tf.Line(s)
			ls := bytes.LastIndexByte(src[:off(s)], '\n') + 1
			le := off(is.End())
			if i := bytes.IndexByte(src[le:], '\n'); i >= 0 {
				le += i + 1
			}
			if len(runs) == 0 || line > prevLine+1 {
				runs = append(runs, nil)
			}
			runs[len(runs)-1] = append(runs[len(runs)-1], spec{path, ls, le})
			prevLine = tf.Line(is.End())
		}
		std := func(p string) bool { return !strings.Contains(strings.Split(p, "/")[0], ".") }
		var tail []string
		for i, im := range add {
			placed := false
			for _, run := range runs {
				kind := std(run[0].path)
				same := true
				for _, x := range run {
					same = same && std(x.path) == kind
				}
				if !same || kind != std(im.Path) {
					continue
				}
				at := run[len(run)-1].end
				for _, x := range run {
					if x.path > im.Path {
						at = x.start
						break
					}
				}
				if at <= len(src) && (at == 0 || src[at-1] == '\n') {
					out = append(out, TextEdit{Range{at, at}, "\t" + lines[i] + "\n"})
					placed = true
				}
				break
			}
			if !placed {
				tail = append(tail, lines[i])
			}
		}
		if len(tail) == 0 {
			return out
		}
		at := off(group.Rparen)
		lead := "\n"
		if len(group.Specs) == 0 {
			lead = ""
		}
		if ls := bytes.LastIndexByte(src[:at], '\n') + 1; strings.TrimSpace(string(src[ls:at])) == "" {
			out = append(out, TextEdit{Range{ls, ls}, strings.TrimPrefix(lead, "\n") + "\n\t" + strings.Join(tail, "\n\t") + "\n"})
		} else {
			out = append(out, TextEdit{Range{at, at}, lead + "\t" + strings.Join(tail, "\n\t") + "\n"})
		}
		return out
	}
	if lone >= 0 {
		// The dropped declaration's place takes the added ones.
		out[lone].New = "import (\n\t" + strings.Join(lines, "\n\t") + "\n)\n"
		return out
	}
	if kept != nil {
		// import "x" becomes a group of it and the added ones, the standard library's first.
		is := kept.Specs[0].(*ast.ImportSpec)
		all := append([]string{string(src[off(is.Pos()):off(is.End())])}, lines...)
		isStd := func(l string) bool {
			q := l[strings.IndexByte(l, '"')+1:]
			return !strings.Contains(strings.Split(q, "/")[0], ".")
		}
		var std, other []string
		for _, l := range all {
			if isStd(l) {
				std = append(std, l)
			} else {
				other = append(other, l)
			}
		}
		byPath := func(a, b string) int {
			return strings.Compare(a[strings.IndexByte(a, '"'):], b[strings.IndexByte(b, '"'):])
		}
		slices.SortFunc(std, byPath)
		slices.SortFunc(other, byPath)
		body := strings.Join(std, "\n\t")
		if len(std) > 0 && len(other) > 0 {
			body += "\n\n\t"
		}
		body += strings.Join(other, "\n\t")
		return append(out, TextEdit{Range{off(kept.Pos()), off(kept.End())}, "import (\n\t" + body + "\n)"})
	}
	at := off(f.Name.End())
	if len(lines) == 1 {
		return append(out, TextEdit{Range{at, at}, "\n\nimport " + lines[0]})
	}
	return append(out, TextEdit{Range{at, at}, "\n\nimport (\n\t" + strings.Join(lines, "\n\t") + "\n)"})
}

// BodyLists is, inside the body of the function declared at the name offset decl in the file p
// holding src, the argument list of each call and the parameter list of each function type
// written there: what forwards the function's own parameters (a generated mock passes them on).
// A language this does not read, or a name no function is declared at, gives nothing.
func BodyLists(p string, src []byte, decl int) (calls []Call, types []ParamList) {
	if sigLang(p) != langGo {
		return nil, nil
	}
	fset := token.NewFileSet()
	f, _ := parser.ParseFile(fset, p, src, goParseMode)
	if f == nil {
		return nil, nil
	}
	tf := fset.File(f.Pos())
	off := func(pos token.Pos) int { return tf.Offset(pos) }
	var body *ast.BlockStmt
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && off(fd.Name.Pos()) == decl {
			body = fd.Body
		}
	}
	if body == nil {
		return nil, nil
	}
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CallExpr:
			if x.Ellipsis.IsValid() {
				return true
			}
			c := Call{Kind: UseCall, Open: off(x.Lparen) + 1, Close: off(x.Rparen)}
			for _, a := range x.Args {
				c.Args = append(c.Args, Arg{Range: Range{off(a.Pos()), off(a.End())}})
			}
			calls = append(calls, c)
		case *ast.FuncType:
			if x.Params == nil || !x.Params.Opening.IsValid() {
				return true
			}
			pl := ParamList{Found: true, Open: off(x.Params.Opening) + 1, Close: off(x.Params.Closing)}
			pl.Insert = pl.Open
			for _, fd := range x.Params.List {
				tr := Range{off(fd.Type.Pos()), off(fd.Type.End())}
				if len(fd.Names) == 0 {
					pl.Items = append(pl.Items, Param{Range: Range{off(fd.Pos()), off(fd.End())}, Type: tr})
					continue
				}
				if len(fd.Names) > 1 {
					pl.Whole = true
				}
				for _, nm := range fd.Names {
					pl.Items = append(pl.Items, Param{Range: Range{off(nm.Pos()), off(fd.End())}, Name: nm.Name,
						Pattern: Range{off(nm.Pos()), off(nm.End())}, Type: tr})
				}
			}
			types = append(types, pl)
		}
		return true
	})
	return calls, types
}

// PackagePath is the import path of the package the file p (relative to root) is in, read off
// the module file above it; "" for a language this does not read, or no module file.
func PackagePath(root, p string) string {
	if sigLang(p) != langGo {
		return ""
	}
	dir := path.Dir(p)
	for d := dir; ; d = path.Dir(d) {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(d), "go.mod"))
		if err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if f := strings.Fields(line); len(f) >= 2 && f[0] == "module" {
					mod := strings.Trim(f[1], `"`)
					if rel := strings.TrimPrefix(strings.TrimPrefix(dir, d), "/"); rel != "" && rel != "." {
						return mod + "/" + rel
					}
					return mod
				}
			}
			return ""
		}
		if d == "." || d == "/" || d == "" {
			return ""
		}
	}
}
