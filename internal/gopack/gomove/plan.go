package gomove

import (
	"cmp"
	"context"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/osfile"
)

// span is a byte range [s, e) of a file.
type span struct{ s, e int }

// tedit replaces bytes [s, e) of a file's original text with text.
type tedit struct {
	s, e int
	text string
}

// job is one move being planned.
type job struct {
	m                  *module
	pPath, pName, pDir string // the old package (pDir absolute)
	qPath, qName, qDir string // the new package
	qExists            bool
	external           bool            // the moved declarations are an external test package's
	names              map[string]bool // the package-level names that move
	extents            map[string][]span
	whole, wholeTo     string // a file moved whole (absolute) and its new workspace path
	dest               string // the file the declarations land in, when not moved whole (absolute)
	what               string // what moves, for the answers ("inventory.Inventory", "inventory/inventory.go")
	typeName           string
	movedTypes         []*types.TypeName
	notes              []string
	edits              map[string][]tedit
	adds               map[string]map[string]string // file → import path → name ("" for the package's own)
	drops              map[string]map[string]bool   // file → import paths to drop if unused
	destImports        map[string]string            // the moved code's imports: path → name
	needP              bool                         // the moved code names the old package
	pQual              string                       // its qualifier there
	usesOfP            []string                     // the old package's names the moved code uses
	qquals             map[occImport]string         // file and the path it imports the new package by → its qualifier there
	unexported         []string                     // refusals' sites
	seen               map[occKey]bool
	pIn, qIn           string   // the two packages' directories in their module ("" its root)
	ownNames           []string // the paths the modules it is built with import it by
	modNames           []string // every path the module is imported by (unit.names)
}

type occKey struct {
	file string
	off  int
}

// occImport is an import path in a file.
type occImport struct{ file, path string }

// MoveFile is the change moving the file from to to (workspace-relative paths): every
// declaration in it to the package of to's directory.
func MoveFile(ctx context.Context, ld Loader, from, to string) (*Change, error) {
	if path.Dir(from) == path.Dir(to) {
		return &Change{}, nil // within its package: nothing names a file
	}
	m, err := ld.load(ctx, from)
	if err != nil {
		return nil, err
	}
	fn := m.abs(from)
	if err := m.brokenIn(filepath.Dir(fn)); err != nil {
		return nil, err
	}
	u := m.primary[fn]
	if u == nil {
		if slices.Contains(m.ignored, fn) {
			return nil, refuse("%s is not built on this platform (a build constraint), so jk cannot read what it declares or who uses it.\nTry: move it by hand.", from)
		}
		return nil, refuse("%s is in no package jk reads.\nTry: move it by hand.", from)
	}
	f := u.files[fn]
	j := m.newJob()
	j.what = from
	j.pPath, j.pName, j.pDir = u.pkg.PkgPath, f.Name.Name, filepath.Dir(fn)
	j.external = strings.HasSuffix(j.pName, "_test")
	if err := j.resolveDir(filepath.Dir(m.abs(to)), true); err != nil {
		return nil, err
	}
	if j.external {
		j.pName = strings.TrimSuffix(j.pName, "_test")
	}
	j.whole, j.wholeTo = fn, to
	if err := j.fileMoveSet(u, f, fn); err != nil {
		return nil, err
	}
	return j.plan(ctx)
}

// MoveType is the change moving the type symbol (a graph id, declared in file) to to, a qualified
// name: the new package ("stock", "internal/stock" from the module's root, or an import path)
// and the type's name, kept.
func MoveType(ctx context.Context, ld Loader, symbol, file, to string) (*Change, error) {
	sym, err := graph.ParseSymbol(symbol)
	if err != nil || len(sym.Descriptors) != 2 || sym.Descriptors[1].Kind != graph.Type {
		return nil, refuse("%s is not a package-level type.\nTry: give the type by its package and name (inventory.Inventory).", symbol)
	}
	pPath, tName := sym.Descriptors[0].Name, sym.Descriptors[1].Name
	i := strings.LastIndexByte(to, '.')
	if i <= 0 || i == len(to)-1 {
		return nil, refuse("%s is not a qualified name.\nTry: give the new package and the type's name (stock.%s).", to, tName)
	}
	qSpec, name := to[:i], to[i+1:]
	if name != tName {
		return nil, refuse("a move keeps the type's name (%s), and %s names it %s.\nTry: move it as %s.%s, then rename it in place.", tName, to, name, qSpec, tName)
	}
	m, err := ld.load(ctx, file)
	if err != nil {
		return nil, err
	}
	if err := m.brokenIn(filepath.Dir(m.abs(file))); err != nil {
		return nil, err
	}
	pu := m.plainUnit(pPath)
	if pu == nil {
		return nil, refuse("package %s is not one this platform builds in this module.\nTry: move %s by hand.", pPath, tName)
	}
	obj, _ := pu.pkg.Types.Scope().Lookup(tName).(*types.TypeName)
	if obj == nil {
		return nil, refuse("package %s declares no type %s.\nTry: jk code find %s.", pPath, tName, tName)
	}
	j := m.newJob()
	j.what = pu.pkg.Name + "." + tName
	j.typeName = tName
	j.pPath, j.pName = pPath, pu.pkg.Name
	j.pDir = filepath.Dir(m.fset.Position(obj.Pos()).Filename)
	if err := j.resolveSpec(qSpec); err != nil {
		return nil, err
	}
	if err := j.typeMoveSet(pu, obj); err != nil {
		return nil, err
	}
	return j.plan(ctx)
}

func (m *module) newJob() *job {
	return &job{m: m, names: map[string]bool{}, extents: map[string][]span{}, edits: map[string][]tedit{},
		adds: map[string]map[string]string{}, drops: map[string]map[string]bool{}, destImports: map[string]string{},
		qquals: map[occImport]string{}, seen: map[occKey]bool{}}
}

// ---- the new package ----

// resolveSpec finds the new package a qualified name's package part names: an import path, a
// directory from the module's root, or a package name (an existing package's, else a new
// directory beside the old package's).
func (j *job) resolveSpec(spec string) error {
	m := j.m
	spec = strings.Trim(strings.ReplaceAll(spec, `\`, "/"), "/")
	byPath := map[string]*unit{}
	for _, u := range m.units {
		if u.pkg.ForTest == "" && !strings.HasSuffix(u.pkg.Name, "_test") {
			byPath[u.pkg.PkgPath] = u
		}
	}
	if u := byPath[spec]; u != nil && len(u.pkg.GoFiles) > 0 {
		return j.resolveDir(filepath.Dir(u.pkg.GoFiles[0]), false)
	}
	for p, d := range m.mods {
		if strings.HasPrefix(spec, p+"/") {
			return j.resolveDir(filepath.Join(d, filepath.FromSlash(strings.TrimPrefix(spec, p+"/"))), false)
		}
	}
	if strings.Contains(spec, "/") {
		// An import path no module of the workspace holds (its first element a host's name), not a
		// directory to make in this one.
		first, _, _ := strings.Cut(spec, "/")
		if _, err := os.Stat(filepath.Join(m.modDir, first)); err != nil && strings.Index(first, ".") > 0 {
			return refuse("%s is an import path outside module %s.\nTry: give a package under it (%s/%s.%s), or a directory from its root.", spec, m.modPath, m.modPath, path.Base(spec), j.typeName)
		}
		return j.resolveDir(filepath.Join(m.modDir, filepath.FromSlash(spec)), false)
	}
	var hits []string
	for p, u := range byPath {
		if u.pkg.Name == spec || path.Base(p) == spec {
			hits = append(hits, p)
		}
	}
	for _, b := range m.broken {
		if b.name == spec || path.Base(b.path) == spec {
			return b.err
		}
	}
	slices.Sort(hits)
	switch len(hits) {
	case 0:
		parent := filepath.Dir(j.pDir)
		if !osfile.Holds(m.modDir, parent) {
			parent = m.modDir
		}
		return j.resolveDir(filepath.Join(parent, spec), false)
	case 1:
		return j.resolveDir(filepath.Dir(byPath[hits[0]].pkg.GoFiles[0]), false)
	}
	return refuse("%s names %d packages: %s.\nTry: give its import path, as %s.%s.", spec, len(hits), strings.Join(hits, ", "), hits[0], j.typeName)
}

// resolveDir makes dir (absolute) the new package's directory: an existing package there, or a
// new one named for the directory. file says a file moves there (an external test stays one).
func (j *job) resolveDir(dir string, file bool) error {
	m := j.m
	dir = filepath.Clean(dir)
	rel := m.rel(dir)
	if !osfile.Holds(m.modDir, dir) {
		return refuse("%s is outside module %s.\nTry: move it by hand.", rel, m.modPath)
	}
	for d := dir; d != filepath.Clean(m.modDir); d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return refuse("%s is in another module (%s), and jk moves declarations within one module.\nTry: move it by hand.", rel, m.rel(filepath.Join(d, "go.mod")))
		}
		if b := filepath.Base(d); b == "testdata" || b == "vendor" || strings.HasPrefix(b, "_") || strings.HasPrefix(b, ".") {
			return refuse("the go command ignores %s (%s).\nTry: give another directory.", rel, b)
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := m.brokenIn(dir); err != nil {
		return err
	}
	j.qDir = dir
	j.qPath = m.importPathOf(dir)
	if j.qPath == "" {
		return refuse("%s is in no module of this workspace.\nTry: give a directory inside module %s.", rel, m.modPath)
	}
	if filepath.Clean(dir) == filepath.Clean(j.pDir) && !file {
		return refuse("%s is already in package %s.\nTry: give another package.", j.what, j.pPath)
	}
	// The package there: what this platform builds, else what its files say.
	for _, u := range m.units {
		if u.pkg.PkgPath == j.qPath && !strings.HasSuffix(u.pkg.Name, "_test") {
			j.qName, j.qExists = u.pkg.Name, true
			break
		}
	}
	if !j.qExists {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".go") && !e.IsDir() {
				fn := filepath.Join(dir, e.Name())
				if f, err := parser.ParseFile(token.NewFileSet(), fn, nil, parser.PackageClauseOnly); err == nil && !strings.HasSuffix(f.Name.Name, "_test") {
					return refuse("%s holds package %s, which this platform does not build, so jk cannot see what it declares.\nTry: move it by hand.", rel, f.Name.Name)
				}
			}
		}
		j.qName = filepath.Base(dir)
		if !token.IsIdentifier(j.qName) || j.qName == "_" {
			return refuse("a new package in %s would be named %q, which is not a Go identifier.\nTry: give a directory whose name is one (lower case, no dashes).", rel, j.qName)
		}
		j.notes = append(j.notes, fmt.Sprintf("New package %s in %s.", j.qName, rel))
	}
	if j.qName == "main" && !file {
		return refuse("%s is a package main, which no package can import.\nTry: move it to another package.", rel)
	}
	return nil
}

// ---- what moves ----

// fileMoveSet makes every declaration of file fn (in unit u) the moved set.
func (j *job) fileMoveSet(u *unit, f *ast.File, fn string) error {
	src, err := j.m.read(fn)
	if err != nil {
		return err
	}
	rel := j.m.rel(fn)
	for _, line := range directives(j.m.tf(f), f) {
		switch {
		case strings.HasPrefix(line.text, "//go:embed"):
			return refuse("%s has a //go:embed line (line %d), whose patterns name files beside it, which do not move.\nTry: move the embedded files and the variable by hand.", rel, line.line)
		case strings.HasPrefix(line.text, "//go:generate"):
			return refuse("%s has a //go:generate line (line %d), whose command runs in the file's directory.\nTry: move that line to a file that stays, then move %s.", rel, line.line, rel)
		}
	}
	if cgo(f) {
		return refuse("%s uses cgo (import \"C\"), and jk does not move cgo code.\nTry: move it by hand.", rel)
	}
	info := u.pkg.TypesInfo
	declared := map[string]bool{} // the types declared in the file
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					declared[s.Name.Name] = true
					j.addName(s.Name.Name)
					if tn, ok := info.Defs[s.Name].(*types.TypeName); ok {
						j.movedTypes = append(j.movedTypes, tn)
					}
				case *ast.ValueSpec:
					for _, n := range s.Names {
						j.addName(n.Name)
					}
				}
			}
		case *ast.FuncDecl:
			if d.Recv == nil {
				if d.Name.Name != "init" {
					j.addName(d.Name.Name)
				}
				continue
			}
			if t := recvName(d); !declared[t] && !declaredIn(f, t) {
				return refuse("%s declares methods of %s (%s), which is declared in another file of package %s, and a method stays in its type's package.\nTry: move the type with rename %s.%s %s.%s, or move the methods to its file first.",
					rel, t, d.Name.Name, j.pName, j.pName, t, j.qName, t)
			}
		}
	}
	// A type declared here takes its every method: they must be here too.
	for _, other := range j.m.sortedFiles() {
		if other == fn || j.m.primary[other].pkg.PkgPath != j.pPath || filepath.Dir(other) != j.pDir {
			continue
		}
		of := j.m.primary[other].files[other]
		if of.Name.Name != f.Name.Name {
			continue
		}
		for _, d := range of.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv != nil && declared[recvName(fd)] {
				return refuse("%s declares %s, and %s declares its method %s, which must stay in its type's package.\nTry: move the type with rename %s.%s %s.%s, which takes its methods, or move %s's methods into %s first.",
					rel, recvName(fd), j.m.rel(other), fd.Name.Name, j.pName, recvName(fd), j.qName, recvName(fd), recvName(fd), rel)
			}
		}
	}
	j.extents[fn] = []span{{0, len(src)}}
	return nil
}

func (j *job) addName(n string) {
	if n != "_" {
		j.names[n] = true
	}
}

// declaredIn reports whether file f declares type t.
func declaredIn(f *ast.File, t string) bool {
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok {
			for _, s := range g.Specs {
				if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.Name == t {
					return true
				}
			}
		}
	}
	return false
}

// typeMoveSet makes type obj, its methods and its constructors (New, New<Type>: functions of its
// package returning it) the moved set.
func (j *job) typeMoveSet(pu *unit, obj *types.TypeName) error {
	m := j.m
	tName := obj.Name()
	j.names[tName] = true
	j.movedTypes = []*types.TypeName{obj}
	declFile := m.fset.Position(obj.Pos()).Filename
	var methods, ctors []string
	files := map[string]bool{}
	for _, fn := range m.sortedFiles() {
		u := m.primary[fn]
		if u.pkg.PkgPath != j.pPath || filepath.Dir(fn) != j.pDir {
			continue
		}
		f := u.files[fn]
		if f.Name.Name != j.pName {
			continue // the external tests
		}
		src, err := m.read(fn)
		if err != nil {
			return err
		}
		test := strings.HasSuffix(fn, "_test.go")
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.GenDecl:
				if d.Tok != token.TYPE {
					continue
				}
				for _, s := range d.Specs {
					ts := s.(*ast.TypeSpec)
					if ts.Name.Name != tName || fn != declFile {
						continue
					}
					if len(d.Specs) == 1 {
						j.extents[fn] = append(j.extents[fn], declSpan(m.tf(f), src, d.Doc, d))
					} else {
						j.extents[fn] = append(j.extents[fn], declSpan(m.tf(f), src, ts.Doc, ts))
						// One of a type ( … ) group: alone, it needs the word.
						at := m.tf(f).Offset(ts.Pos())
						j.edits[fn] = append(j.edits[fn], tedit{at, at, "type "})
					}
					files[fn] = true
				}
			case *ast.FuncDecl:
				isMethod := d.Recv != nil && recvName(d) == tName
				isCtor := d.Recv == nil && !test && (d.Name.Name == "New" || d.Name.Name == "New"+tName) && returns(u.pkg.TypesInfo, d, obj)
				if !isMethod && !isCtor {
					continue
				}
				if test {
					return refuse("%s declares %s's method %s in a test file, which cannot move into package %s's code.\nTry: move that method to a file of %s that is not a test, then move the type.", m.rel(fn), tName, d.Name.Name, j.qName, j.pName)
				}
				if generated(f) {
					return refuse("%s is generated (Code generated ... DO NOT EDIT) and declares %s's method %s.\nTry: delete %s, move %s, then run go generate in %s.", m.rel(fn), tName, d.Name.Name, m.rel(fn), tName, m.rel(j.qDir))
				}
				j.extents[fn] = append(j.extents[fn], declSpan(m.tf(f), src, d.Doc, d))
				files[fn] = true
				if isMethod {
					methods = append(methods, d.Name.Name)
				} else {
					ctors = append(ctors, d.Name.Name)
					j.names[d.Name.Name] = true
				}
			}
		}
	}
	if len(j.extents[declFile]) == 0 {
		return refuse("the declaration of %s is not in a file this platform builds.\nTry: move it by hand.", tName)
	}
	for fn := range files {
		f := m.primary[fn].files[fn]
		if cgo(f) {
			return refuse("%s uses cgo (import \"C\"), and jk does not move cgo code.\nTry: move %s by hand.", m.rel(fn), tName)
		}
		if constrained(f, fn) {
			return refuse("%s is built only under a build constraint, which a new file would not keep.\nTry: move the whole file with rename file:%s %s.", m.rel(fn), m.rel(fn), path.Join(m.rel(j.qDir), filepath.Base(fn)))
		}
		for _, e := range j.extents[fn] {
			for _, d := range directives(j.m.tf(f), f) {
				if d.off >= e.s && d.off < e.e && (strings.HasPrefix(d.text, "//go:generate") || strings.HasPrefix(d.text, "//go:embed") || strings.HasPrefix(d.text, "//go:linkname")) {
					return refuse("%s:%d has %s inside what moves.\nTry: move that line out of %s's declarations first.", m.rel(fn), d.line, strings.Fields(d.text)[0], tName)
				}
			}
		}
		slices.SortFunc(j.extents[fn], func(a, b span) int { return a.s - b.s })
	}
	if len(methods) > 0 {
		j.notes = append(j.notes, fmt.Sprintf("With it: its method%s %s.", plural(len(methods)), strings.Join(methods, ", ")))
	}
	if len(ctors) > 0 {
		j.notes = append(j.notes, fmt.Sprintf("With it: its constructor%s %s (a function of package %s returning it).", plural(len(ctors)), strings.Join(ctors, ", "), j.pName))
	}
	// Moved whole: the type's file holds nothing else, and no other file gives it anything.
	if len(files) == 1 {
		src, err := m.read(declFile)
		if err != nil {
			return err
		}
		f := m.primary[declFile].files[declFile]
		to := path.Join(m.rel(j.qDir), filepath.Base(declFile))
		if onlyMoved(m.tf(f), f, j.extents[declFile]) && !exists(m.abs(to)) {
			j.whole, j.wholeTo = declFile, to
			j.extents[declFile] = []span{{0, len(src)}}
			return nil
		}
	}
	j.dest = filepath.Join(j.qDir, snake(tName)+".go")
	return nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func exists(fn string) bool {
	_, err := os.Lstat(fn)
	return err == nil
}

// returns reports whether function d's first result is t or a pointer to it.
func returns(info *types.Info, d *ast.FuncDecl, t *types.TypeName) bool {
	fn, _ := info.Defs[d.Name].(*types.Func)
	if fn == nil {
		return false
	}
	sig := fn.Type().(*types.Signature)
	if sig.Results().Len() == 0 {
		return false
	}
	r := sig.Results().At(0).Type()
	if p, ok := r.(*types.Pointer); ok {
		r = p.Elem()
	}
	n, ok := types.Unalias(r).(*types.Named)
	return ok && n.Obj() == t
}

// recvName is the name of the type a method's receiver names.
func recvName(d *ast.FuncDecl) string {
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return ""
	}
	x := d.Recv.List[0].Type
	for {
		switch t := x.(type) {
		case *ast.StarExpr:
			x = t.X
		case *ast.ParenExpr:
			x = t.X
		case *ast.IndexExpr:
			x = t.X
		case *ast.IndexListExpr:
			x = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// declSpan is a declaration's lines with its doc comment and the comment ending its last line.
func declSpan(tf *token.File, src []byte, doc *ast.CommentGroup, n ast.Node) span {
	s := tf.Offset(n.Pos())
	if doc != nil {
		s = tf.Offset(doc.Pos())
	}
	if g, ok := n.(*ast.GenDecl); ok && g.Doc != nil {
		s = tf.Offset(g.Doc.Pos())
	}
	e := tf.Offset(n.End())
	for s > 0 && src[s-1] != '\n' {
		s--
	}
	for e < len(src) && src[e] != '\n' {
		e++
	}
	if e < len(src) {
		e++
	}
	return span{s, e}
}

// onlyMoved reports whether the extents of file f cover every declaration in it.
func onlyMoved(tf *token.File, f *ast.File, ex []span) bool {
	for _, d := range f.Decls {
		if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.IMPORT {
			continue
		}
		o := tf.Offset(d.Pos())
		if !slices.ContainsFunc(ex, func(e span) bool { return o >= e.s && o < e.e }) {
			return false
		}
	}
	return true
}

type directive struct {
	text string
	line int
	off  int
}

// directives are the //go: lines of f.
func directives(tf *token.File, f *ast.File) []directive {
	var out []directive
	for _, g := range f.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") {
				out = append(out, directive{text: c.Text, line: tf.Line(c.Pos()), off: tf.Offset(c.Pos())})
			}
		}
	}
	return out
}

func cgo(f *ast.File) bool {
	return slices.ContainsFunc(f.Imports, func(s *ast.ImportSpec) bool { return s.Path.Value == `"C"` })
}

// generated reports whether f carries the generated-code header.
func generated(f *ast.File) bool { return ast.IsGenerated(f) }

var platformSuffix = regexp.MustCompile(`_(aix|android|darwin|dragonfly|freebsd|hurd|illumos|ios|js|linux|nacl|netbsd|openbsd|plan9|solaris|wasip1|windows|zos|386|amd64|arm|arm64|loong64|mips|mipsle|mips64|mips64le|ppc64|ppc64le|riscv64|s390x|wasm)(_test)?\.go$`)

// constrained reports whether file fn (syntax f) builds only under a constraint.
func constrained(f *ast.File, fn string) bool {
	if platformSuffix.MatchString(filepath.Base(fn)) {
		return true
	}
	for _, g := range f.Comments {
		if g.Pos() > f.Package {
			break
		}
		for _, c := range g.List {
			if constraint.IsGoBuild(c.Text) || constraint.IsPlusBuild(c.Text) {
				return true
			}
		}
	}
	return false
}

// snake is a type's name as a file's base name: OrderService → order_service.
func snake(name string) string {
	var b strings.Builder
	rs := []rune(name)
	for i, r := range rs {
		if unicode.IsUpper(r) {
			if i > 0 && (unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1])) {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ---- the plan ----

func (j *job) inMoved(fn string, off int) bool {
	return slices.ContainsFunc(j.extents[fn], func(e span) bool { return off >= e.s && off < e.e })
}

// declaredMoved reports whether obj (from source) is declared inside what moves.
func (j *job) declaredMoved(obj types.Object) bool {
	if obj == nil || !obj.Pos().IsValid() {
		return false
	}
	p := j.m.fset.Position(obj.Pos())
	return j.inMoved(p.Filename, p.Offset)
}

// isP reports whether p is a path unit u imports the old package by.
func (j *job) isP(u *unit, p string) bool {
	return slices.ContainsFunc(u.names, func(n string) bool { return p == path.Join(n, j.pIn) })
}

// newPath is the new package's path where the old one is imported as p: of the module as p names it.
func (j *job) newPath(p string) string {
	return path.Join(strings.TrimSuffix(strings.TrimSuffix(p, j.pIn), "/"), j.qIn)
}

// canon is p, or for a path the old or the new package is imported by, the one its module gives it.
func (j *job) canon(p string) string {
	for _, n := range j.modNames {
		switch p {
		case path.Join(n, j.pIn):
			return j.pPath
		case path.Join(n, j.qIn):
			return j.qPath
		}
	}
	return p
}

// movedObj reports whether obj, as unit u names it, is a package-level object that moves.
func (j *job) movedObj(u *unit, obj types.Object) bool {
	return isPkgLevel(obj) && j.isP(u, obj.Pkg().Path()) && j.names[obj.Name()]
}

// inP reports whether file f of unit u is the old package's (not its external tests).
func (j *job) inP(u *unit, f *ast.File) bool {
	return !u.apart && u.pkg.PkgPath == j.pPath && f.Name.Name == j.pName
}

// inQ reports whether file f of unit u is the new package's (not its external tests).
func (j *job) inQ(u *unit, f *ast.File) bool {
	return !u.apart && u.pkg.PkgPath == j.qPath && f.Name.Name == j.qName
}

func (j *job) plan(ctx context.Context) (*Change, error) {
	m := j.m
	if err := j.loadApart(ctx); err != nil {
		return nil, err
	}
	if err := j.checkIgnored(); err != nil {
		return nil, err
	}
	if err := j.checkClashes(); err != nil {
		return nil, err
	}
	// The qualifier the moved code names the old package by, decided before any use is read.
	j.pQual = j.freeQualForDest()
	// Every use the type checker resolved, once per file position.
	for _, u := range m.units {
		info := u.pkg.TypesInfo
		sels := map[*ast.Ident]*ast.SelectorExpr{}
		for _, f := range u.files {
			ast.Inspect(f, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok {
					sels[s.Sel] = s
				}
				return true
			})
		}
		for id, obj := range info.Uses {
			tf := m.fset.File(id.Pos())
			if tf == nil {
				continue
			}
			fn := tf.Name()
			f := u.files[fn]
			if f == nil {
				continue
			}
			k := occKey{fn, tf.Offset(id.Pos())}
			if j.seen[k] {
				continue
			}
			j.seen[k] = true
			if err := j.use(u, f, fn, id, obj, sels[id]); err != nil {
				return nil, err
			}
		}
		if err := j.literals(u); err != nil {
			return nil, err
		}
	}
	if len(j.unexported) > 0 {
		slices.Sort(j.unexported)
		j.unexported = slices.Compact(j.unexported)
		more := ""
		if len(j.unexported) > 6 {
			more = fmt.Sprintf(" and %d more", len(j.unexported)-6)
			j.unexported = j.unexported[:6]
		}
		return nil, refuse("moving %s to package %s would cut unexported names from their uses: %s%s.\nTry: export them first (jk code rename), or move what uses them too.", j.what, j.qName, strings.Join(j.unexported, "; "), more)
	}
	if j.needP && j.pName == "main" {
		return nil, refuse("%s uses names of package main (%s), which no package can import.\nTry: move those names out of package main first.", j.what, strings.Join(j.usesOfP, ", "))
	}
	return j.write()
}

// use handles one resolved identifier.
func (j *job) use(u *unit, f *ast.File, fn string, id *ast.Ident, obj types.Object, sel *ast.SelectorExpr) error {
	m := j.m
	tf := m.fset.File(id.Pos())
	off := tf.Offset(id.Pos())
	moved := j.inMoved(fn, off)
	if pn, ok := obj.(*types.PkgName); ok {
		if moved {
			p := pn.Imported().Path()
			if p == j.qPath && !j.external {
				return nil // its qualified uses lose the qualifier
			}
			name := ""
			if pn.Name() != pn.Imported().Name() {
				name = pn.Name()
			}
			if was, ok := j.destImports[p]; ok && was != name {
				return refuse("%s imports %s under two names (%s, %s).\nTry: import it under one name, then move it.", j.what, p, orDefault(was, pn.Imported().Name()), orDefault(name, pn.Imported().Name()))
			}
			j.destImports[p] = name
		}
		return nil
	}
	if obj.Pkg() == nil {
		return nil // the universe
	}
	if j.external {
		// An external test file: what it names of its package's other files, and what they name
		// of it, would be cut apart; its qualified uses stay as they are.
		own := obj.Pkg().Path() == j.pPath
		switch {
		case moved && own && !j.declaredMoved(obj):
			return refuse("%s uses %s, which %s declares in the same test package, and that file stays.\nTry: move %s too, or move %s into %s first.", j.site(fn, off), obj.Name(), j.declSite(obj), j.declSite(obj), obj.Name(), m.rel(j.whole))
		case !moved && own && j.declaredMoved(obj):
			return refuse("%s uses %s, which %s declares, and a test file's declarations are seen only by its own package's tests.\nTry: move %s too, or move %s to a file that stays.", j.site(fn, off), obj.Name(), m.rel(j.whole), m.rel(fn), obj.Name())
		}
		return nil
	}
	if moved {
		if j.inP(u, f) && obj.Pkg().Path() == j.pPath && !j.declaredMoved(obj) {
			if !obj.Exported() {
				j.unexported = append(j.unexported, fmt.Sprintf("%s uses %s (%s)", j.site(fn, off), obj.Name(), j.declSite(obj)))
				return nil
			}
			if isPkgLevel(obj) && (sel == nil || sel.Sel != id) {
				j.needP = true
				if !slices.Contains(j.usesOfP, obj.Name()) {
					j.usesOfP = append(j.usesOfP, obj.Name())
				}
				j.edit(fn, off, off, j.pQual+".")
			}
			return nil
		}
		if obj.Pkg().Path() == j.qPath && isPkgLevel(obj) && sel != nil && sel.Sel == id {
			if x, ok := sel.X.(*ast.Ident); ok {
				if _, isPkg := u.pkg.TypesInfo.Uses[x].(*types.PkgName); isPkg {
					j.edit(fn, tf.Offset(x.Pos()), off, "")
				}
			}
		}
		return nil
	}
	// A use outside what moves.
	if j.inP(u, f) && j.declaredMoved(obj) && !obj.Exported() {
		j.unexported = append(j.unexported, fmt.Sprintf("%s uses %s (%s)", j.site(fn, off), obj.Name(), j.declSite(obj)))
		return nil
	}
	if !j.movedObj(u, obj) {
		return nil
	}
	if j.whole != "" && strings.HasSuffix(j.whole, "_test.go") {
		return refuse("%s uses %s, which %s declares, and a test file's declarations are seen only by its own package's tests.\nTry: move %s too, or move %s to a file that stays.", j.site(fn, off), obj.Name(), m.rel(j.whole), m.rel(fn), obj.Name())
	}
	switch {
	case j.inQ(u, f):
		if sel != nil && sel.Sel == id {
			if x, ok := sel.X.(*ast.Ident); ok {
				j.edit(fn, tf.Offset(x.Pos()), off, "")
				j.drop(fn, obj.Pkg().Path())
			}
		}
	case j.inP(u, f):
		if sel != nil && sel.Sel == id {
			return nil // a field or method selection named like it: not a qualified use
		}
		q := j.qualIn(u, f, fn, j.qPath)
		j.edit(fn, off, off, q+".")
		j.add(fn, j.qPath, q)
	default:
		if sel == nil || sel.Sel != id {
			return refuse("%s names %s without a qualifier (a dot import of %s).\nTry: import %s by name there, then move.", j.site(fn, off), obj.Name(), j.pPath, j.pPath)
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return nil
		}
		as := obj.Pkg().Path()
		to := j.newPath(as)
		if in, ok := internalTo(to); ok && !strings.HasPrefix(j.importer(u)+"/", in+"/") {
			return refuse("%s uses %s, and %s would be internal to %s, which its package is outside of.\nTry: move it to a package that is not under an internal directory.", j.site(fn, off), obj.Name(), to, in)
		}
		q := j.qualIn(u, f, fn, to)
		j.edit(fn, tf.Offset(x.Pos()), tf.Offset(x.End()), q)
		j.add(fn, to, q)
		j.drop(fn, as)
	}
	return nil
}

// internalTo is the path whose packages alone may import p, when p is under an internal directory.
func internalTo(p string) (string, bool) {
	i := strings.LastIndex("/"+p+"/", "/internal/")
	if i < 0 {
		return "", false
	}
	return p[:max(i-1, 0)], true
}

// importer is the path the go command knows unit u's package by where it says who may import it.
func (j *job) importer(u *unit) string {
	return cmp.Or(u.pkg.ForTest, u.pkg.PkgPath)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// literals refuses an unkeyed composite literal, outside what moves, of a moved type with
// unexported fields: its fields cannot be set from another package.
func (j *job) literals(u *unit) error {
	if u.pkg.PkgPath != j.pPath {
		return nil
	}
	m := j.m
	for fn, f := range u.files {
		if !j.inP(u, f) {
			continue
		}
		var err error
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok || err != nil || len(lit.Elts) == 0 {
				return err == nil
			}
			if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); keyed {
				return true
			}
			off := m.fset.File(lit.Pos()).Offset(lit.Pos())
			if j.inMoved(fn, off) {
				return true
			}
			t := u.pkg.TypesInfo.TypeOf(lit)
			if t == nil {
				return true
			}
			if p, ok := t.(*types.Pointer); ok {
				t = p.Elem()
			}
			nt, ok := types.Unalias(t).(*types.Named)
			if !ok || !j.movedObj(u, nt.Obj()) {
				return true
			}
			if st, ok := nt.Underlying().(*types.Struct); ok {
				for i := range st.NumFields() {
					if !st.Field(i).Exported() {
						j.unexported = append(j.unexported, fmt.Sprintf("%s sets %s's fields by position (%s unexported)", j.site(fn, off), nt.Obj().Name(), st.Field(i).Name()))
						return true
					}
				}
			}
			return true
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (j *job) site(fn string, off int) string {
	src, _ := j.m.read(fn)
	return fmt.Sprintf("%s:%d", j.m.rel(fn), 1+strings.Count(string(src[:min(off, len(src))]), "\n"))
}

func (j *job) declSite(obj types.Object) string {
	p := j.m.fset.Position(obj.Pos())
	return fmt.Sprintf("%s:%d", j.m.rel(p.Filename), p.Line)
}

func (j *job) edit(fn string, s, e int, text string) {
	j.edits[fn] = append(j.edits[fn], tedit{s, e, text})
}

func (j *job) add(fn, p, name string) {
	if j.adds[fn] == nil {
		j.adds[fn] = map[string]string{}
	}
	j.adds[fn][p] = name
}

func (j *job) drop(fn, p string) {
	if j.drops[fn] == nil {
		j.drops[fn] = map[string]bool{}
	}
	j.drops[fn][p] = true
}

// qualIn is the name file fn (of unit u) names the new package, imported as to, by: its import's, or the package's
// name unless the file or its package uses that name for something else.
func (j *job) qualIn(u *unit, f *ast.File, fn, to string) string {
	if q, ok := j.qquals[occImport{fn, to}]; ok {
		return q
	}
	for _, s := range f.Imports {
		if p, _ := strconv.Unquote(s.Path.Value); p == to {
			q := j.qName
			if s.Name != nil {
				q = s.Name.Name
			}
			j.qquals[occImport{fn, to}] = q
			return q
		}
	}
	taken := func(n string) bool {
		return u.pkg.Types.Scope().Lookup(n) != nil || declares(u, f, n, nil) || importsAs(u, f, n)
	}
	q := free(j.qName, taken)
	j.qquals[occImport{fn, to}] = q
	return q
}

// freeQualForDest is the name the moved code names the old package by in its new file.
func (j *job) freeQualForDest() string {
	m := j.m
	taken := func(n string) bool {
		if j.qExists {
			for _, u := range m.unitsOf(j.qPath) {
				if u.pkg.Types.Scope().Lookup(n) != nil {
					return true
				}
			}
		}
		for fn := range j.extents {
			u := m.primary[fn]
			if importsAs(u, u.files[fn], n) || declares(u, u.files[fn], n, func(off int) bool { return j.inMoved(fn, off) }) {
				return true
			}
		}
		if j.dest != "" && exists(j.dest) {
			if u := m.primary[j.dest]; u != nil {
				for _, s := range u.files[j.dest].Imports {
					if s.Name != nil && s.Name.Name == n {
						return true
					}
				}
			}
		}
		return false
	}
	return free(j.pName, taken)
}

// free is base, or base with a number, whichever taken says is free.
func free(base string, taken func(string) bool) string {
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		if n := base + strconv.Itoa(i); !taken(n) {
			return n
		}
	}
}

// checkClashes refuses a moved name the new package declares already.
func (j *job) checkClashes() error {
	if !j.qExists {
		return nil
	}
	for _, u := range j.m.units {
		own := u.pkg.PkgPath == j.qPath && !strings.HasSuffix(u.pkg.Name, "_test")
		if j.external {
			own = u.pkg.PkgPath == j.qPath+"_test"
		}
		if !own {
			continue
		}
		for n := range j.names {
			if obj := u.pkg.Types.Scope().Lookup(n); obj != nil && !j.declaredMoved(obj) {
				return refuse("package %s declares %s already (%s).\nTry: rename one of them first (jk code rename).", u.pkg.Name, n, j.declSite(obj))
			}
		}
	}
	return nil
}

// checkIgnored refuses when a file this platform does not build names what moves: jk cannot edit
// it with the compiler's facts.
func (j *job) checkIgnored() error {
	m := j.m
	for _, fn := range m.ignored {
		f, err := parser.ParseFile(token.NewFileSet(), fn, nil, parser.SkipObjectResolution)
		if err != nil {
			continue
		}
		dir := filepath.Dir(fn)
		inP := dir == j.pDir
		names, apart := m.ignoredNames[fn]
		if !apart {
			names = j.ownNames
		}
		importsP := importsAny(f, names, j.pIn)
		inQ := dir == j.qDir
		if !inP && !importsP && !inQ {
			continue
		}
		var hit string
		ast.Inspect(f, func(x ast.Node) bool {
			if id, ok := x.(*ast.Ident); ok && j.names[id.Name] {
				hit = id.Name
			}
			return hit == ""
		})
		if hit != "" {
			return refuse("%s is not built on this platform (a build constraint) and names %s, so jk cannot see its uses.\nTry: move it by hand, or change %s so it does not name %s first.", m.rel(fn), hit, m.rel(fn), hit)
		}
	}
	return nil
}

// declares reports whether file f (of unit u) declares n anywhere a qualifier n would then
// name it instead of a package (where at, when given, says the offset counts): not a field or a
// method, which a selector names.
func declares(u *unit, f *ast.File, n string, at func(off int) bool) bool {
	tf := u.pkg.Fset.File(f.Pos())
	for id, obj := range u.pkg.TypesInfo.Defs {
		if id.Name != n || obj == nil || tf == nil || u.pkg.Fset.File(id.Pos()) != tf {
			continue
		}
		if v, ok := obj.(*types.Var); ok && v.IsField() {
			continue
		}
		if fn, ok := obj.(*types.Func); ok && fn.Type().(*types.Signature).Recv() != nil {
			continue
		}
		if at == nil || at(tf.Offset(id.Pos())) {
			return true
		}
	}
	return false
}

// importsAs reports whether file f (of unit u) names a package it imports n.
func importsAs(u *unit, f *ast.File, n string) bool {
	return slices.ContainsFunc(f.Imports, func(s *ast.ImportSpec) bool {
		if s.Name != nil {
			return s.Name.Name == n
		}
		pn, ok := u.pkg.TypesInfo.Implicits[s].(*types.PkgName)
		return ok && pn.Name() == n
	})
}
