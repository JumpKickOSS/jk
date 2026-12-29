// Package gomove computes the change that moves Go declarations to another package: a file moved
// to another directory (every declaration in it), or a type moved with its methods and
// constructors (a rename of the type to another package's qualified name). It reads the module's
// packages and their tests from source with go/types (golang.org/x/tools/go/packages), with those
// of the workspace's other modules that import the old package (apart.go), as this platform and the member's tags build them, and answers the whole change or a refusal that says
// why and what to do: the declarations' text in their new file with its package clause and
// imports, every use requalified (a qualifier naming the old package names the new one, an
// unqualified use in the old package gains one, a use in the new package loses it) with the
// imports each file then needs and no longer needs, and doc links. What would not compile, or
// what jk cannot see, is refused before anything is written: an unexported name used across the
// new boundary, an import cycle, a name the new package declares already, a file this platform
// does not build that names what moves, cgo, a moved file's //go:embed or //go:generate lines.
// The answer is edits by line (each touched file formatted as gofmt does), files written new,
// moved whole or deleted; jkd writes it and proves it by a build.
package gomove

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// Loader is how the module's packages are read: the member's go binary, environment, build flags
// and tags, the workspace root (the answer's paths are relative to it) and the member's
// directory (its module).
//
// Paths take one form: the root's, as the caller spells it, links and all. The member's
// directory is first spelled under the root (respelled: it may come through a link the root does
// not, or the other way round), and the go command runs there with PWD naming it, so every path
// it reports shares the root's spelling (it otherwise resolves every link, as os.Getwd does when
// PWD names another directory: macOS's /var is /private/var). Directories are compared as files,
// never as strings.
type Loader struct {
	GoBin      string
	Env        []string
	BuildFlags []string
	Tags       []string
	Root, Dir  string
}

// Change is a move's answer: edits by the path each file has before any move, files moved whole,
// written new and deleted, and lines saying what moved with the type.
type Change struct {
	Edits   []protocol.SpanEdit
	Moves   []protocol.PathMove
	Creates []protocol.NewFile
	Deletes []string
	Notes   []string
}

// Refusal is a move refused: Msg says why and, on its last line, what to try.
type Refusal struct{ Msg string }

func (r *Refusal) Error() string { return r.Msg }

func refuse(format string, a ...any) error { return &Refusal{fmt.Sprintf(format, a...)} }

// IsRefusal reports whether err is a refusal, and its message.
func IsRefusal(err error) (string, bool) {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Msg, true
	}
	return "", false
}

// unit is one package as loaded (a test variant is its own unit).
type unit struct {
	pkg   *packages.Package
	files map[string]*ast.File // absolute file name → its syntax in this unit
	// names are the paths its module imports the moved one by; apart says its module is another the
	// moved one's builds do not hold (loadApart).
	names []string
	apart bool
}

// module is the loaded module: every unit, and each file's primary unit (the plain package for
// a file of it, else the test variant holding it).
type module struct {
	ld      Loader
	fset    *token.FileSet
	units   []*unit
	primary map[string]*unit // absolute file name → unit
	src     map[string][]byte
	ignored []string // absolute names of .go files no unit of this platform builds
	// ignoredNames are, for one of them in a module apart, that module's unit.names.
	ignoredNames map[string][]string
	modPath      string
	modDir       string
	// mods are the workspace's main modules: path → directory.
	mods map[string]string
	// broken are the packages that do not compile, in no unit.
	broken []broken
}

// broken is a package that does not compile: a move of what it declares or imports is refused (err).
type broken struct {
	path, name, dir string
	files           []string
	err             error
}

// brokenIn is the refusal for a package in dir that does not compile, nil for none.
func (m *module) brokenIn(dir string) error {
	for _, b := range m.broken {
		if filepath.Clean(b.dir) == filepath.Clean(dir) {
			return b.err
		}
	}
	return nil
}

const loadMode = packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
	packages.NeedTypes | packages.NeedSyntax | packages.NeedTypesInfo | packages.NeedModule

func (ld Loader) env() []string {
	env := append(netproxy.Without(os.Environ()), "GOTOOLCHAIN=local")
	return golist.CommandEnv(ld.GoBin, append(env, ld.Env...))
}

func (ld Loader) flags() []string {
	flags := slices.Clone(ld.BuildFlags)
	if len(ld.Tags) > 0 {
		flags = append(flags, "-tags="+strings.Join(ld.Tags, ","))
	}
	return flags
}

// mainModules are the main modules the go command sees from dir (one, or a go.work's every
// module): path → directory.
func (ld Loader) mainModules(ctx context.Context) (map[string]string, error) {
	goBin := ld.GoBin
	if goBin == "" {
		goBin = "go"
	}
	cmd := proc.CommandContext(ctx, goBin, "list", "-m", "-f", "{{.Path}}\t{{.Dir}}")
	proc.In(cmd, ld.Dir)
	cmd.Env = ld.env()
	if runtime.GOOS != "windows" {
		cmd.Env = append(cmd.Env, "PWD="+ld.Dir) // as go/packages sets it for its own go list
	}
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, fmt.Errorf("go list -m: %s", strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	mods := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p, d, ok := strings.Cut(l, "\t")
		if ok && d != "" {
			mods[p] = d
		}
	}
	return mods, nil
}

// load reads every package of the main modules the module of file (a workspace path) is built with,
// with their tests, from source.
func (ld Loader) load(ctx context.Context, file string) (*module, error) {
	ld = ld.respelled()
	for d := filepath.Dir(filepath.Join(ld.Root, filepath.FromSlash(file))); osfile.Holds(ld.Root, d); d = filepath.Dir(d) {
		if exists(filepath.Join(d, "go.mod")) {
			ld.Dir = d
			break
		}
		if d == filepath.Dir(d) {
			break
		}
	}
	apart, err := gomod.Apart(ld.env(), ld.Dir)
	if err != nil {
		return nil, err
	}
	ld.Env = append(slices.Clone(ld.Env), apart...)
	mods, err := ld.mainModules(ctx)
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, d := range mods {
		patterns = append(patterns, filepath.Join(d, "...")) // a directory pattern: every package under it
	}
	slices.Sort(patterns)
	fset := token.NewFileSet()
	pkgs, err := ld.packages(ctx, fset, patterns)
	if err != nil {
		return nil, err
	}
	if beside := passedOver(ld.Root, pkgs); len(beside) > 0 {
		// One load of them all: two share no types.
		fset = token.NewFileSet()
		if pkgs, err = ld.packages(ctx, fset, append(patterns, beside...)); err != nil {
			return nil, err
		}
	}
	m := &module{ld: ld, fset: fset, primary: map[string]*unit{}, src: map[string][]byte{}, mods: mods, ignoredNames: map[string][]string{}}
	ign := map[string]bool{}
	for _, p := range pkgs {
		u, err := m.unit(p)
		if err != nil {
			b := broken{path: p.PkgPath, name: p.Name, files: p.GoFiles, err: err}
			if b.dir = p.Dir; len(b.files) > 0 {
				b.dir = filepath.Dir(b.files[0])
			}
			if b.dir == "" {
				return nil, err // it names nothing: no telling what it uses
			}
			m.broken = append(m.broken, b)
			continue
		}
		if u == nil {
			continue
		}
		if p.Module != nil && p.Module.Main && gomod.SameDir(p.Module.Dir, ld.Dir) {
			m.modPath, m.modDir = p.Module.Path, p.Module.Dir
		}
		m.add(u)
		for _, f := range p.IgnoredFiles {
			if strings.HasSuffix(f, ".go") {
				ign[f] = true
			}
		}
	}
	for f := range ign {
		if _, built := m.primary[f]; !built {
			m.ignored = append(m.ignored, f)
		}
	}
	slices.Sort(m.ignored)
	if m.modPath == "" {
		for p, d := range mods {
			if gomod.SameDir(d, ld.Dir) {
				m.modPath, m.modDir = p, d
			}
		}
	}
	if m.modPath == "" {
		return nil, fmt.Errorf("no module at %s", ld.Dir)
	}
	return m, nil
}

// passedOver are the directories of the main modules' packages that pkgs import, through any number
// of others, and ./... passes over (testdata): the compiler reads them as any other.
func passedOver(root string, pkgs []*packages.Package) []string {
	var out []string
	packages.Visit(pkgs, func(p *packages.Package) bool {
		if p.Module != nil && p.Module.Main && len(p.GoFiles) > 0 {
			if d := filepath.Dir(p.GoFiles[0]); gograph.SkippedBelow(root, d) && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
		return true
	}, nil)
	slices.Sort(out)
	return out
}

// unit is package p with its files; nil for the generated test main, and a refusal for one that does
// not compile.
func (m *module) unit(p *packages.Package) (*unit, error) {
	if strings.HasSuffix(p.PkgPath, ".test") || p.Name == "" {
		return nil, nil
	}
	for _, e := range p.Errors {
		if e.Kind != packages.ListError || !strings.Contains(e.Msg, "no Go files") {
			return nil, refuse("%s does not compile here (%s), so its uses cannot be read.\nTry: jk build, fix what it reports, and ask again.", p.PkgPath, e.Msg)
		}
	}
	u := &unit{pkg: p, files: map[string]*ast.File{}}
	for i, f := range p.Syntax {
		if i >= len(p.CompiledGoFiles) {
			break
		}
		fn := p.CompiledGoFiles[i]
		if tf := m.fset.File(f.Pos()); tf != nil {
			fn = tf.Name()
		}
		u.files[fn] = f
	}
	return u, nil
}

// add takes unit u in, the primary of each of its files no plainer one holds.
func (m *module) add(u *unit) {
	p := u.pkg
	for fn := range u.files {
		if cur, ok := m.primary[fn]; !ok || cur.pkg.ForTest != "" && p.ForTest == "" || strings.Contains(cur.pkg.ID, " [") && !strings.Contains(p.ID, " [") {
			m.primary[fn] = u
		}
	}
	m.units = append(m.units, u)
}

// respelled is ld with Dir spelled under Root when it is the same directory as one under Root
// with links resolved; else ld as it is.
func (ld Loader) respelled() Loader {
	if ld.Root == "" || osfile.Holds(ld.Root, ld.Dir) {
		return ld
	}
	root, err := osfile.EvalLinks(ld.Root)
	if err != nil {
		return ld
	}
	dir, err := osfile.EvalLinks(ld.Dir)
	if err != nil || !osfile.Holds(root, dir) {
		return ld
	}
	r, _ := filepath.Rel(root, dir)
	ld.Dir = filepath.Join(ld.Root, r)
	return ld
}

// read is the bytes of file fn, read once.
func (m *module) read(fn string) ([]byte, error) {
	if b, ok := m.src[fn]; ok {
		return b, nil
	}
	b, err := os.ReadFile(fn)
	if err != nil {
		return nil, err
	}
	m.src[fn] = b
	return b, nil
}

// rel is fn relative to the workspace root, slash-separated.
func (m *module) rel(fn string) string {
	r, err := filepath.Rel(m.ld.Root, fn)
	if err != nil {
		return filepath.ToSlash(fn)
	}
	return filepath.ToSlash(r)
}

// abs is the absolute name of workspace path p.
func (m *module) abs(p string) string { return filepath.Join(m.ld.Root, filepath.FromSlash(p)) }

// importPathOf is the import path of directory dir (absolute) in the workspace's main modules,
// or "" when no main module holds it.
func (m *module) importPathOf(dir string) string {
	best, bestDir := "", ""
	for p, d := range m.mods {
		r, ok := osfile.Below(d, dir)
		if !ok {
			continue
		}
		if len(d) > len(bestDir) {
			if r == "." {
				best = p
			} else {
				best = path.Join(p, filepath.ToSlash(r))
			}
			bestDir = d
		}
	}
	return best
}

// unitsOf are the units of import path p that are not external tests (the package, its test
// variant).
func (m *module) unitsOf(p string) []*unit {
	var out []*unit
	for _, u := range m.units {
		if !u.apart && u.pkg.PkgPath == p && !strings.HasSuffix(u.pkg.Name, "_test") {
			out = append(out, u)
		}
	}
	return out
}

// plainUnit is import path p's package as built without tests, or nil.
func (m *module) plainUnit(p string) *unit {
	for _, u := range m.units {
		if !u.apart && u.pkg.PkgPath == p && u.pkg.ForTest == "" && !strings.HasSuffix(u.pkg.Name, "_test") {
			return u
		}
	}
	return nil
}

// sortedFiles is the units' every file, sorted, once each.
func (m *module) sortedFiles() []string {
	out := make([]string, 0, len(m.primary))
	for f := range m.primary {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

// isPkgLevel reports whether obj is declared at its package's scope.
func isPkgLevel(obj types.Object) bool {
	return obj != nil && obj.Pkg() != nil && obj.Parent() == obj.Pkg().Scope()
}

// tf is f's token.File.
func (m *module) tf(f *ast.File) *token.File { return m.fset.File(f.Pos()) }
