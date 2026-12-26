package packtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/treekey"
	"jumpkick.build/jk/protocol"
)

// KeyKinds are the kinds of thing a pack's keys hold, as its source writes them, and which of them a
// test table has covered. A table edits one input a row and says which kinds move (Moved); Done fails
// for a kind no row moved, so an input added to a pack cannot be left out of its table.
//
// A kind is spelled by what it is: "source files" (a protocol.Input of that role with a glob),
// "module file" (a path), "env variable", "modules output" (another action's),
// "source digest vendor:*" (a digest, by its name; * where the source does not write it out),
// "tree tree", "x names", "dependency package"; "key command" (a protocol.KeyItem or
// packsdk's Value or Personal, by its name);
// "toolchain" and "target".
type KeyKinds struct {
	at      map[string]string // kind -> where the source writes it
	covered map[string]bool
}

// ReadKeyKinds reads the kinds from the pack's Go source in dir, its tests left out. A role or a name
// is a string, a constant, a string with a value appended, or a parameter its callers write one for;
// one written any other way fails the test, for its kind cannot be told.
func ReadKeyKinds(t testing.TB, dir string) *KeyKinds {
	t.Helper()
	r := &kindReader{fset: token.NewFileSet(), consts: map[string]string{}, at: map[string]string{}}
	names, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(r.fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		r.files = append(r.files, f)
	}
	r.read()
	for _, p := range r.problems {
		t.Error(p)
	}
	if len(r.at) == 0 {
		t.Fatalf("no key input is written in %s", dir)
	}
	return NewKeyKinds(r.at)
}

// NewKeyKinds is KeyKinds over kinds a caller read, each with where it is written: a pack in another
// language reads its own source.
func NewKeyKinds(at map[string]string) *KeyKinds {
	return &KeyKinds{at: at, covered: map[string]bool{}}
}

// Moved checks that an edit moved the kinds a row names: before and after are the actions' KeyItems.
// Each kind is one the source writes, and is covered from now on. An item moves when an action both
// sides plan has it otherwise, or when an action that came or went has one no other action has: that it
// came says nothing of what it shares with those that stayed.
func (k *KeyKinds) Moved(t testing.TB, before, after Items, kinds ...string) {
	t.Helper()
	moved := map[string]bool{}
	for _, sides := range [][2]Items{{before, after}, {after, before}} {
		one, other := sides[0], sides[1]
		for id, items := range one {
			for label, content := range items {
				kind := k.of(label)
				if kind == "" {
					t.Errorf("a key holds %q, which was not found in the source", label)
				}
				if theirs, planned := other[id]; planned && theirs[label] != content || !planned && !other.hold(label, content) {
					moved[kind] = true
				}
			}
		}
	}
	for _, kind := range kinds {
		k.Cover(t, kind)
		if !moved[kind] {
			t.Errorf("%s did not move; what did: %v", kind, slices.Sorted(maps.Keys(moved)))
		}
	}
}

// Cover says kinds are proved elsewhere, by the test the caller is or names.
func (k *KeyKinds) Cover(t testing.TB, kinds ...string) {
	t.Helper()
	for _, kind := range kinds {
		if k.at[kind] == "" {
			t.Errorf("the source writes no %q; it writes %q", kind, slices.Sorted(maps.Keys(k.at)))
		}
		k.covered[kind] = true
	}
}

// Done fails for each kind no row covered. Call it after a table that ran whole.
func (k *KeyKinds) Done(t testing.TB) {
	t.Helper()
	for _, kind := range slices.Sorted(maps.Keys(k.at)) {
		if !k.covered[kind] {
			t.Errorf("%s: %q is in a key and no row of the table edits it: add one", k.at[kind], kind)
		}
	}
}

// of is the kind of a label KeyItems gives: the kind so named, else the longest that is it but for its *.
func (k *KeyKinds) of(label string) string {
	if k.at[label] != "" {
		return label
	}
	best := ""
	for kind := range k.at {
		from, to, open := strings.Cut(kind, "*")
		if open && strings.HasPrefix(label, from) && strings.HasSuffix(label, to) && len(kind) > len(best) {
			best = kind
		}
	}
	return best
}

// Keyed says where the actions a test planned read their inputs.
type Keyed struct {
	Root string // the workspace's root
	Dir  string // the member's directory; Dirs has another member's
	Dirs map[string]string
	Env  map[string]string // the job's environment
}

// Items is what the keys of planned actions hold: by action, then by a label that begins with its kind.
type Items map[string]map[string]string

// Merge adds what another plan's actions hold, told from i's by the plan's name.
func (i Items) Merge(plan string, other Items) {
	for id, items := range other {
		i[plan+" "+id] = items
	}
}

func (i Items) hold(label, content string) bool {
	for _, items := range i {
		if had, ok := items[label]; ok && had == content {
			return true
		}
	}
	return false
}

// KeyItems is what the actions' keys hold now, each item's content read from the files, environment and
// other actions it names as jkd reads them.
func (k Keyed) KeyItems(t testing.TB, actions ...protocol.Action) Items {
	t.Helper()
	out := Items{}
	for i := range actions {
		out[actions[i].ID] = k.items(t, &actions[i], actions, 0)
	}
	return out
}

func (k Keyed) items(t testing.TB, a *protocol.Action, all []protocol.Action, depth int) map[string]string {
	t.Helper()
	out := map[string]string{}
	dir := k.Dir
	if d := k.Dirs[a.Member]; d != "" {
		dir = d
	}
	for _, in := range a.Inputs {
		base := dir
		if in.Base == protocol.BaseWorkspace {
			base = k.Root
		}
		at := filepath.Join(base, filepath.FromSlash(in.Path))
		switch {
		case in.Tree:
			out[in.Role+" tree"] += filesUnder(t, at, "**", in.Exclude, true)
		case in.Names:
			out[in.Role+" names"] += filesUnder(t, at, "**", in.Exclude, false)
		case in.Path != "":
			out[in.Role+" file"] += in.Path + " " + treekey.FileSum(at) + "\n"
		case in.Glob != "":
			out[in.Role+" files"] += filesUnder(t, base, in.Glob, in.Exclude, true)
		case in.State:
			// The producer's own state is a hint, never keyed.
		case in.Action != "":
			made := "not planned"
			for i := range all {
				if all[i].ID == in.Action && depth < 10 {
					b, _ := json.Marshal(k.items(t, &all[i], all, depth+1))
					sum := sha256.Sum256(b)
					made = hex.EncodeToString(sum[:8])
				}
			}
			out[in.Role+" output"] += in.Action + "/" + in.Output + " " + made + "\n"
		case in.Package != "":
			out[in.Role+" package"] += in.Package + "@" + in.Version + "\n"
		case in.Env != "":
			v, set := k.Env[in.Env]
			out[in.Role+" variable"] += fmt.Sprintf("%s=%q %v\n", in.Env, v, set)
		case in.Digest != "":
			out[in.Role+" digest "+in.Name] += in.Digest + "\n"
		}
	}
	for _, m := range a.Key.Material {
		text := m.Digest
		if m.Value != nil {
			text = *m.Value
		}
		out["key "+m.Name] += text + "\n"
	}
	if a.Toolchain != "" {
		out["toolchain"] = a.Toolchain
	}
	if a.Target != nil {
		out["target"] = fmt.Sprint(*a.Target)
	}
	return out
}

// filesUnder lists the files of dir that glob matches and exclude does not, with their content.
func filesUnder(t testing.TB, dir, glob string, exclude []string, content bool) string {
	t.Helper()
	var b strings.Builder
	pattern := strings.Split(glob, "/")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		names := strings.Split(rel, "/")
		if d.Name() == ".git" || slices.ContainsFunc(exclude, func(x string) bool { return globMatch(strings.Split(x, "/"), names) }) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !globMatch(pattern, names) {
			return nil
		}
		b.WriteString(rel)
		if content {
			b.WriteString(" " + treekey.FileSum(p))
		}
		b.WriteByte('\n')
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return b.String()
}

func globMatch(pattern, names []string) bool {
	if len(pattern) == 0 {
		return len(names) == 0
	}
	if pattern[0] == "**" {
		return globMatch(pattern[1:], names) || len(names) > 0 && globMatch(pattern, names[1:])
	}
	if len(names) == 0 {
		return false
	}
	ok, _ := path.Match(pattern[0], names[0])
	return ok && globMatch(pattern[1:], names[1:])
}

// kindReader reads the kinds out of a package's syntax.
type kindReader struct {
	fset     *token.FileSet
	files    []*ast.File
	consts   map[string]string
	at       map[string]string
	problems []string
}

func (r *kindReader) read() {
	for _, f := range r.files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				for i, n := range v.Names {
					if i < len(v.Values) {
						if text, ok := stringLit(v.Values[i]); ok {
							r.consts[n.Name] = text
						}
					}
				}
			}
		}
	}
	item := func(n ast.Node, name ast.Expr, above []ast.Node) {
		for _, name := range r.texts(name, above, 0) {
			if name == "*" {
				r.problem(n, "a KeyItem whose name the source does not say")
			} else {
				r.add(n, "key "+name)
			}
		}
	}
	r.walk(func(n ast.Node, above []ast.Node) {
		if call, ok := n.(*ast.CallExpr); ok {
			switch selected("packsdk", call.Fun) {
			case "Value", "Personal":
				item(call, call.Args[0], above)
			}
		}
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return
		}
		typ := lit.Type
		if typ == nil && len(above) > 0 { // {…} in a []protocol.Input{…}
			if list, ok := above[len(above)-1].(*ast.CompositeLit); ok {
				if arr, ok := list.Type.(*ast.ArrayType); ok {
					typ = arr.Elt
				}
			}
		}
		fields := map[string]ast.Expr{}
		for _, e := range lit.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				if id, ok := kv.Key.(*ast.Ident); ok {
					fields[id.Name] = kv.Value
				}
			}
		}
		switch selected("protocol", typ) {
		case "Input":
			r.input(lit, fields, above)
		case "KeyItem":
			item(lit, fields["Name"], above)
		case "Action":
			if fields["Toolchain"] != nil {
				r.add(lit, "toolchain")
			}
			if fields["Target"] != nil {
				r.add(lit, "target")
			}
		}
	})
}

// input adds the kind of a protocol.Input literal; an empty one is a value to fill in, not an input.
func (r *kindReader) input(lit *ast.CompositeLit, fields map[string]ast.Expr, above []ast.Node) {
	if len(fields) == 0 || fields["State"] != nil { // another action's state is a hint, never keyed
		return
	}
	forms := []string{""}
	for _, f := range [][2]string{{"Tree", "tree"}, {"Names", "names"}, {"Path", "file"}, {"Glob", "files"}, {"Action", "output"}, {"Package", "package"}, {"Env", "variable"}, {"Digest", "digest"}} {
		if fields[f[0]] == nil {
			continue
		}
		forms = []string{f[1]}
		if f[0] == "Digest" {
			forms = nil
			for _, name := range r.texts(fields["Name"], above, 0) {
				forms = append(forms, "digest "+name)
			}
		}
		break
	}
	for _, role := range r.texts(fields["Role"], above, 0) {
		for _, form := range forms {
			if role == "*" || form == "" {
				r.problem(lit, "a protocol.Input whose role or form the source does not say")
				continue
			}
			r.add(lit, role+" "+form)
		}
	}
}

func (r *kindReader) add(n ast.Node, kind string) {
	if r.at[kind] == "" {
		p := r.fset.Position(n.Pos())
		r.at[kind] = fmt.Sprintf("%s:%d", filepath.Base(p.Filename), p.Line)
	}
}

func (r *kindReader) problem(n ast.Node, what string) {
	p := r.fset.Position(n.Pos())
	r.problems = append(r.problems, fmt.Sprintf("%s:%d: %s: write it as a string, or as a parameter its callers write one for", filepath.Base(p.Filename), p.Line, what))
}

// walk calls f with each node and those above it, outermost first.
func (r *kindReader) walk(f func(ast.Node, []ast.Node)) {
	for _, file := range r.files {
		var above []ast.Node
		ast.Inspect(file, func(n ast.Node) bool {
			if n == nil {
				above = above[:len(above)-1]
				return true
			}
			f(n, above)
			above = append(above, n)
			return true
		})
	}
}

// texts are the strings e can be, with * where one goes on with a value the source does not say.
func (r *kindReader) texts(e ast.Expr, above []ast.Node, depth int) []string {
	unknown := []string{"*"}
	if e == nil || depth > 5 {
		return unknown
	}
	if text, ok := stringLit(e); ok {
		return []string{text}
	}
	switch e := e.(type) {
	case *ast.BinaryExpr:
		var out []string
		for _, text := range r.texts(e.X, above, depth) {
			out = append(out, strings.TrimSuffix(text, "*")+"*")
		}
		return out
	case *ast.Ident:
		for i := len(above) - 1; i >= 0; i-- {
			name, params, within := function(above, i)
			at := slices.Index(params, e.Name)
			if at < 0 {
				continue
			}
			var out []string
			r.walk(func(n ast.Node, over []ast.Node) {
				call, ok := n.(*ast.CallExpr)
				if !ok || at >= len(call.Args) || calledName(call) != name || within != nil && !slices.Contains(over, within) {
					return
				}
				for _, text := range r.texts(call.Args[at], slices.Clone(over), depth+1) {
					if !slices.Contains(out, text) {
						out = append(out, text)
					}
				}
			})
			return out
		}
		if text, ok := r.consts[e.Name]; ok {
			return []string{text}
		}
	case *ast.SelectorExpr:
		if selected("protocol", e) == "RoleEmbed" { // the one role the contract names
			return []string{protocol.RoleEmbed}
		}
	}
	return unknown
}

// function is the function above[i] is, if it is one: its name, its parameters, and the node its calls
// are in (nil: anywhere in the package).
func function(above []ast.Node, i int) (name string, params []string, within ast.Node) {
	var typ *ast.FuncType
	switch f := above[i].(type) {
	case *ast.FuncDecl:
		name, typ = f.Name.Name, f.Type
	case *ast.FuncLit:
		typ = f.Type
		if i == 0 {
			return "", nil, nil
		}
		if set, ok := above[i-1].(*ast.AssignStmt); ok && len(set.Lhs) == 1 {
			if id, ok := set.Lhs[0].(*ast.Ident); ok {
				name = id.Name
			}
		}
		for _, n := range above[:i] {
			if d, ok := n.(*ast.FuncDecl); ok {
				within = d
			}
		}
	default:
		return "", nil, nil
	}
	for _, p := range typ.Params.List {
		for _, n := range p.Names {
			params = append(params, n.Name)
		}
	}
	return name, params, within
}

func calledName(call *ast.CallExpr) string {
	switch f := call.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// selected is the name of what e names in package pkg, "" for anything else.
func selected(pkg string, e ast.Expr) string {
	if s, ok := e.(*ast.SelectorExpr); ok {
		if p, ok := s.X.(*ast.Ident); ok && p.Name == pkg {
			return s.Sel.Name
		}
	}
	return ""
}

func stringLit(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}
