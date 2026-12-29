package gomove

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/packages"

	"jumpkick.build/jk/internal/gopack/golist"
	"jumpkick.build/jk/internal/gopack/gomod"
	"jumpkick.build/jk/internal/osfile"
)

// The modules of the workspace the go command does not build with the moved module's (nested ones
// of a repository without a go.work, or that its go.work does not use) import it all the same,
// where they, or the workspace file they are built under, replace it by its directory. Those that
// import the old package are read as the go command builds them there, so their uses are edited like
// any other.

// names are the paths the module at modDir is imported by from the module at dir, as the go command
// builds that one: its own where a workspace file uses both (or they are one), and each one a
// replace that counts there leads to it by. apart is what the go command's environment needs there.
func (m *module) names(dir string) (names, apart []string, err error) {
	env := m.ld.env()
	work, err := gomod.Work(env, dir)
	if err != nil {
		return nil, nil, err
	}
	if apart, err = gomod.Apart(env, dir); err != nil {
		return nil, nil, err
	}
	add := func(n string) {
		if !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	replaced := func(base string, f *gomod.File) {
		for _, r := range f.Replace {
			if r.IsLocal() && gomod.SameDir(gomod.At(base, r.New), m.modDir) {
				add(r.Old)
			}
		}
	}
	mains := []string{dir}
	if work != "" && len(apart) == 0 {
		f, err := gomod.Read(work)
		if err != nil {
			return nil, nil, err
		}
		base := filepath.Dir(work)
		replaced(base, f)
		mains = nil
		for _, u := range f.Use {
			mains = append(mains, gomod.At(base, u))
		}
	}
	for _, d := range mains {
		if gomod.SameDir(d, m.modDir) {
			add(m.modPath)
		}
		f, err := gomod.Read(filepath.Join(d, "go.mod"))
		if err != nil {
			return nil, nil, err
		}
		replaced(d, f)
	}
	return names, apart, nil
}

// apartFile is a Go file of a module the load of the moved one's does not hold, that imports the
// old package.
type apartFile struct{ path, mod string }

// loadApart adds the packages of other modules that import the old package, and the files of theirs
// no build here compiles.
func (j *job) loadApart(ctx context.Context) error {
	m := j.m
	in := func(dir string) string {
		if r, ok := osfile.Below(m.modDir, dir); ok && r != "." {
			return filepath.ToSlash(r)
		}
		return ""
	}
	j.pIn, j.qIn = in(j.pDir), in(j.qDir)
	var err error
	if j.ownNames, _, err = m.names(m.modDir); err != nil {
		return err
	}
	for _, u := range m.units {
		u.names = j.ownNames
	}
	j.alsoNamed(j.ownNames)
	if err := j.passBroken(); err != nil {
		return err
	}
	if j.external || strings.HasSuffix(j.whole, "_test.go") {
		return nil // nothing imports a test file's package
	}
	mods, goFiles, err := m.others()
	if err != nil {
		return err
	}
	type apartMod struct {
		dir   string
		names []string
		apart []string
		files []string
	}
	var hit []apartMod
	for _, dir := range mods {
		names, apart, err := m.names(dir)
		if err != nil {
			return refuse("%s cannot be read (%v), so jk cannot tell whether it imports what moves.\nTry: fix it and ask again.", m.rel(filepath.Join(dir, "go.mod")), err)
		}
		if len(names) == 0 {
			continue
		}
		var files []string
		for _, fn := range goFiles[dir] {
			in, err := m.imports(fn, names, j.pIn)
			if err != nil {
				return err
			}
			if in {
				files = append(files, fn)
			}
		}
		if len(files) > 0 {
			hit = append(hit, apartMod{dir: dir, names: names, apart: apart, files: files})
			j.alsoNamed(names)
		}
	}
	units := make([][]*unit, len(hit))
	errs := make([]error, len(hit))
	limit := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, h := range hit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			limit <- struct{}{}
			defer func() { <-limit }()
			var patterns []string
			for _, fn := range h.files {
				if d := filepath.Dir(fn); !slices.Contains(patterns, d) {
					patterns = append(patterns, d)
				}
			}
			ld := m.ld
			ld.Dir, ld.Env = h.dir, append(slices.Clone(ld.Env), h.apart...)
			pkgs, err := ld.packages(ctx, m.fset, patterns)
			if err != nil {
				errs[i] = refuse("%s, which imports what moves, cannot be read (%v).\nTry: fix it and ask again.", orDefault(m.rel(h.dir), "."), err)
				return
			}
			for _, p := range pkgs {
				u, err := m.unit(p)
				if err != nil {
					errs[i] = err
					return
				}
				if u != nil {
					u.names, u.apart = h.names, true
					units[i] = append(units[i], u)
				}
			}
		}()
	}
	wg.Wait()
	for i, h := range hit {
		if errs[i] != nil {
			return errs[i]
		}
		for _, u := range units[i] {
			m.add(u)
		}
		for _, fn := range h.files {
			if m.primary[fn] == nil {
				m.ignored = append(m.ignored, fn)
				m.ignoredNames[fn] = h.names
			}
		}
	}
	slices.Sort(m.ignored)
	return nil
}

// passBroken refuses the move where a package that does not compile imports the old or the new package,
// as what it does with them cannot be read, and notes the others.
func (j *job) passBroken() error {
	m := j.m
	var by []string
	for _, b := range m.broken {
		for _, fn := range b.files {
			for _, in := range []string{j.pIn, j.qIn} {
				uses, err := m.imports(fn, j.ownNames, in)
				if err != nil {
					return err
				}
				if uses {
					return b.err
				}
			}
		}
		if d := orDefault(m.rel(b.dir), "."); !slices.Contains(by, d) {
			by = append(by, d)
		}
	}
	if len(by) > 0 {
		j.notes = append(j.notes, fmt.Sprintf("Not read, as it does not compile: %s, which imports neither package.", strings.Join(by, ", ")))
	}
	return nil
}

// alsoNamed keeps names, which the moved module is imported by.
func (j *job) alsoNamed(names []string) {
	for _, n := range names {
		if !slices.Contains(j.modNames, n) {
			j.modNames = append(j.modNames, n)
		}
	}
}

// others are the directories of the workspace's modules the load of the moved one's does not hold,
// sorted, and the Go files of each the go command would build, by its directory.
func (m *module) others() (dirs []string, files map[string][]string, err error) {
	files = map[string][]string{}
	root := orDefault(m.ld.Root, m.modDir)
	of := map[string]string{} // directory → its module's, "" for one the go command passes over
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			if mod := of[filepath.Dir(p)]; mod != "" && strings.HasSuffix(p, ".go") {
				files[mod] = append(files[mod], p)
			}
			return nil
		}
		b := d.Name()
		if p != root && (strings.HasPrefix(b, ".") || b == "vendor" || b == "node_modules") {
			return filepath.SkipDir
		}
		if exists(filepath.Join(p, "go.mod")) {
			if !m.isMain(p) {
				of[p] = p
				dirs = append(dirs, p)
			}
			return nil
		}
		if p != root && b != "testdata" && !strings.HasPrefix(b, "_") {
			of[p] = of[filepath.Dir(p)]
		}
		return nil
	})
	return dirs, files, err
}

func (m *module) isMain(dir string) bool {
	for _, d := range m.mods {
		if gomod.SameDir(d, dir) {
			return true
		}
	}
	return false
}

// imports reports whether file fn imports the package at in of the moved module, by one of names.
func (m *module) imports(fn string, names []string, in string) (bool, error) {
	b, err := os.ReadFile(fn)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(names, func(n string) bool { return bytes.Contains(b, []byte(path.Join(n, in))) }) {
		return false, nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), fn, b, parser.ImportsOnly)
	if f == nil {
		return false, err
	}
	return importsAny(f, names, in), nil
}

// importsAny reports whether f imports the package at in of a module named one of names.
func importsAny(f *ast.File, names []string, in string) bool {
	return slices.ContainsFunc(f.Imports, func(s *ast.ImportSpec) bool {
		p, _ := strconv.Unquote(s.Path.Value)
		return slices.ContainsFunc(names, func(n string) bool { return p == path.Join(n, in) })
	})
}

// packages reads the packages patterns name with their tests, from source.
func (ld Loader) packages(ctx context.Context, fset *token.FileSet, patterns []string) ([]*packages.Package, error) {
	cfg := &packages.Config{Context: ctx, Mode: loadMode, Dir: ld.Dir, Env: ld.env(), BuildFlags: ld.flags(), Tests: true, Fset: fset}
	var roots []*packages.Package
	err := golist.OnPath(ld.GoBin, func() error {
		var err error
		roots, err = packages.Load(cfg, patterns...)
		return err
	})
	return roots, err
}
