package gopack

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// goTest is every go test's start. -fullpath has testing.T print a file's path, not its base name
// alone, which names no file once two packages, or a dependency, have one of that name; the go
// command caches a test's result under it as without it. What a person is shown keeps the base
// name (testjson).
var goTest = []string{"test", "-json", "-fullpath"}

// sources finds the file a go test run names in a member: by its absolute path, or with -trimpath
// by its module's path and what follows it.
type sources struct {
	root string // the workspace's
	dir  string // the member's: its module's root
	// modules are the workspace's modules a -trimpath build may name: the member's and its go.work's,
	// the longest path first.
	modules []module
}

type module struct{ path, dir string }

func newSources(root, dir string) *sources {
	s := &sources{root: root, dir: dir}
	add := func(dir string) {
		if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			if mf, err := ParseModFile("go.mod", b); err == nil && mf.Module != "" {
				s.modules = append(s.modules, module{mf.Module, dir})
			}
		}
	}
	add(dir)
	for d := dir; ; d = filepath.Dir(d) {
		if b, err := os.ReadFile(filepath.Join(d, "go.work")); err == nil {
			if mf, err := ParseModFile("go.work", b); err == nil {
				for _, use := range mf.Use {
					if use = filepath.FromSlash(use); !filepath.IsAbs(use) {
						use = filepath.Join(d, use)
					}
					add(use)
				}
			}
			break
		}
		if d == root || d == filepath.Dir(d) {
			break
		}
	}
	slices.SortStableFunc(s.modules, func(a, b module) int { return len(b.path) - len(a.path) })
	return s
}

// locate is file, as a test printed it, as a path relative to the member's directory with forward
// slashes; "" when it is no file of the workspace's own (the standard library's, a dependency's),
// has no such line, or is a base name alone (-fullpath=false in the project's flags).
func (s *sources) locate(file string, line int) string {
	abs := filepath.FromSlash(file)
	if !filepath.IsAbs(abs) {
		i := slices.IndexFunc(s.modules, func(m module) bool { return strings.HasPrefix(file, m.path+"/") })
		if i < 0 {
			return ""
		}
		m := s.modules[i]
		abs = filepath.Join(m.dir, filepath.FromSlash(file[len(m.path)+1:]))
	}
	rel := s.relative(abs)
	if rel == "" || !hasLine(abs, line) {
		return ""
	}
	return rel
}

// relative is abs relative to the member's directory when it is a file of the workspace's own,
// else "".
func (s *sources) relative(abs string) string {
	if st, err := os.Stat(abs); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	if r, ok := under(s.root, s.dir, abs); ok {
		return r
	}
	// The go command names files by their real path, the workspace may be asked for by a link.
	root, err1 := osfile.EvalLinks(s.root)
	dir, err2 := osfile.EvalLinks(s.dir)
	real, err3 := osfile.EvalLinks(abs)
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	r, _ := under(root, dir, real)
	return r
}

// under is abs relative to dir when it is a file of the workspace's own below root: not one in a
// directory that holds others' code there, a vendored dependency, a module cache's
// module@version, or a hidden directory (a tool's home, with a toolchain or a cache in it).
func under(root, dir, abs string) (string, bool) {
	r, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(r) {
		return "", false
	}
	dirs := strings.Split(filepath.ToSlash(filepath.Dir(r)), "/")
	if slices.ContainsFunc(dirs, func(d string) bool {
		return d == "vendor" || strings.Contains(d, "@v") || strings.HasPrefix(d, ".") && d != "."
	}) {
		return "", false
	}
	r, err = filepath.Rel(dir, abs)
	return filepath.ToSlash(r), err == nil
}

// hasLine reports whether file has a line n.
func hasLine(file string, n int) bool {
	b, err := os.ReadFile(file)
	if err != nil || n < 1 {
		return false
	}
	lines := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		lines++
	}
	return n <= lines
}
