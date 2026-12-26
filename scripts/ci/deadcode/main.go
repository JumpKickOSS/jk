// Command deadcode fails on a Go function of this repository that no executable reaches on Linux,
// macOS or Windows. One whose only callers are tests is unreachable too: it looks like a feature,
// and proves nothing about the product.
//
//	go run ./scripts/ci/deadcode [-base <commit>] [-write]
//
// allow.txt beside it names the functions still so, one a line; a package no executable imports
// (test support) is one line, its path and "/...". The list only shrinks: a function that is
// reached again or gone must leave it (-write takes such lines out, and adds none), and a line the
// list at the merge base with -base does not have is refused.
//
// Reachability is Rapid Type Analysis from every main package of the module, as
// golang.org/x/tools/cmd/deadcode computes it (that command needs a module go.mod does not have).
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/tools/go/callgraph/rta"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

const allowFile = "scripts/ci/deadcode/allow.txt"

func main() {
	base := flag.String("base", "", "refuse lines the allow list at the merge base with this commit does not have")
	write := flag.Bool("write", false, "take the lines that no longer hold out of the allow list")
	flag.Parse()
	problems, err := run(".", *base, *write)
	if err != nil {
		fmt.Fprintln(os.Stderr, "deadcode:", err)
		os.Exit(2)
	}
	for _, p := range problems {
		fmt.Println(p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
}

func run(root, base string, write bool) ([]string, error) {
	file := filepath.Join(root, filepath.FromSlash(allowFile))
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	dead, err := unreachable(root, "linux", "darwin", "windows")
	if err != nil {
		return nil, err
	}
	head, allowed := parse(text)
	if write {
		allowed = slices.DeleteFunc(allowed, func(l string) bool { _, ok := dead[l]; return !ok })
		if err := os.WriteFile(file, []byte(head+strings.Join(allowed, "\n")+"\n"), 0o644); err != nil {
			return nil, err
		}
	}
	problems := judge(dead, allowed)
	if base != "" {
		old, ok, err := atBase(root, base)
		if err != nil {
			return nil, err
		}
		if ok {
			problems = append(problems, grown(old, allowed)...)
		}
	}
	return problems, nil
}

// parse is the allow list's head (its comment) and its lines.
func parse(text []byte) (head string, lines []string) {
	for l := range strings.Lines(string(text)) {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") {
			head += l
		} else if t != "" {
			lines = append(lines, t)
		}
	}
	return head, lines
}

// judge is what is wrong between the dead functions, by name with their place, and the allow list.
func judge(dead map[string]string, allowed []string) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(dead)) {
		if !slices.Contains(allowed, n) {
			out = append(out, fmt.Sprintf("%s: %s: no executable reaches it: delete it, or call it from the product (what only tests use belongs in a _test.go file)", dead[n], n))
		}
	}
	for _, n := range allowed {
		if _, ok := dead[n]; !ok {
			out = append(out, fmt.Sprintf("%s: %s is reached or gone: take the line out (go run ./scripts/ci/deadcode -write)", allowFile, n))
		}
	}
	return out
}

// grown is the lines of the allow list that old, the list before, does not have.
func grown(old, now []string) []string {
	var out []string
	for _, n := range now {
		if !slices.Contains(old, n) {
			out = append(out, fmt.Sprintf("%s: %s is a new line: the list only shrinks", allowFile, n))
		}
	}
	return out
}

// atBase is the allow list at the merge base with base; false when it did not exist there.
func atBase(root, base string) ([]string, bool, error) {
	git := func(args ...string) ([]byte, error) {
		return exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	}
	at, err := git("merge-base", base, "HEAD")
	if err != nil {
		return nil, false, fmt.Errorf("no merge base with %s: %w", base, err)
	}
	commit := string(bytes.TrimSpace(at))
	listed, err := git("ls-tree", "--name-only", commit, "--", allowFile)
	if err != nil {
		return nil, false, fmt.Errorf("reading the tree of %s: %w", commit, err)
	}
	if len(bytes.TrimSpace(listed)) == 0 {
		return nil, false, nil
	}
	text, err := git("show", commit+":"+allowFile)
	if err != nil {
		return nil, false, fmt.Errorf("reading %s at %s: %w", allowFile, commit, err)
	}
	_, lines := parse(text)
	return lines, true, nil
}

// unreachable is the functions of the module at root that no main package of it reaches on any of
// systems, each with a place it is declared.
func unreachable(root string, systems ...string) (map[string]string, error) {
	dead, live := map[string]string{}, map[string]bool{}
	for _, goos := range systems {
		if err := analyze(root, goos, dead, live); err != nil {
			return nil, fmt.Errorf("%s: %w", goos, err)
		}
	}
	maps.DeleteFunc(dead, func(n, _ string) bool { return live[n] })
	return dead, nil
}

// analyze adds goos's declared functions to dead and those it reaches to live.
func analyze(root, goos string, dead map[string]string, live map[string]bool) error {
	dir, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	initial, err := packages.Load(&packages.Config{
		Dir:  dir,
		Mode: packages.LoadAllSyntax | packages.NeedModule,
		Env:  append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=0"),
	}, "./...")
	if err != nil {
		return err
	}
	if len(initial) == 0 {
		return errors.New("no packages")
	}
	var bad []error
	packages.Visit(initial, nil, func(p *packages.Package) {
		for _, e := range p.Errors {
			bad = append(bad, e)
		}
	})
	if len(bad) > 0 {
		return errors.Join(bad...)
	}
	prog, pkgs := ssautil.AllPackages(initial, ssa.InstantiateGenerics)
	var roots []*ssa.Function
	for _, m := range ssautil.MainPackages(pkgs) {
		roots = append(roots, m.Func("init"), m.Func("main"))
	}
	if len(roots) == 0 {
		return errors.New("no main package")
	}
	shipped := map[string]bool{} // the packages some executable imports
	packages.Visit(slices.DeleteFunc(slices.Clone(initial), func(p *packages.Package) bool { return p.Name != "main" }),
		func(p *packages.Package) bool { shipped[p.PkgPath] = true; return true }, nil)
	type declared struct {
		name string
		at   token.Position
	}
	var funcs []declared
	for _, p := range initial {
		module := ""
		if p.Module != nil {
			module = p.Module.Path + "/"
		}
		pkg := strings.TrimPrefix(p.PkgPath, module)
		for _, f := range p.Syntax {
			if ast.IsGenerated(f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Name.Name == "_" || fd.Name.Name == "init" && fd.Recv == nil {
					continue
				}
				fn, ok := p.TypesInfo.Defs[fd.Name].(*types.Func)
				if !ok || marker(fd) {
					continue
				}
				at := p.Fset.Position(fd.Name.Pos())
				if rel, err := filepath.Rel(dir, at.Filename); err == nil {
					dead[nameOf(pkg, fn, shipped[p.PkgPath])] = fmt.Sprintf("%s:%d", filepath.ToSlash(rel), at.Line)
				}
				funcs = append(funcs, declared{nameOf(pkg, fn, shipped[p.PkgPath]), at})
			}
		}
	}
	prog.Build()
	reached := map[token.Position]bool{}
	for fn := range rta.Analyze(roots, false).Reachable {
		if fn.Pos().IsValid() {
			reached[prog.Fset.Position(fn.Pos())] = true
		}
	}
	for _, f := range funcs {
		if reached[f.at] {
			live[f.name] = true
		}
	}
	return nil
}

// marker reports whether d is a method that only marks its type for an interface: it does nothing,
// takes nothing and returns nothing, so no call of it is expected.
func marker(d *ast.FuncDecl) bool {
	return d.Recv != nil && !d.Name.IsExported() && d.Body != nil && len(d.Body.List) == 0 &&
		d.Type.Params.NumFields() == 0 && d.Type.Results.NumFields() == 0
}

// nameOf is a function's line in the allow list: "internal/x F", "internal/x T.M"; "internal/x/..."
// for any of a package no executable imports.
func nameOf(pkg string, fn *types.Func, shipped bool) string {
	if !shipped {
		return pkg + "/..."
	}
	recv := fn.Signature().Recv()
	if recv == nil {
		return pkg + " " + fn.Name()
	}
	t := recv.Type()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	if n, ok := t.(*types.Named); ok {
		return pkg + " " + n.Obj().Name() + "." + fn.Name()
	}
	return pkg + " " + t.String() + "." + fn.Name()
}
