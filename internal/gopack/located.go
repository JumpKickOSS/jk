package gopack

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// sources finds the file a go test run names in a member: testing.T prints a file by its base
// name alone, whatever package it is in, and a stack names it by its absolute path, or with
// -trimpath by its package's import path.
type sources struct {
	root   string // the workspace's
	dir    string // the member's: its module's root
	module string // the module's path
	// named are the workspace's Go files by base name, read at the first line whose file is not
	// in the package that printed it.
	named map[string][]string
}

func newSources(root, dir string) *sources {
	s := &sources{root: root, dir: dir}
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		if mf, err := ParseModFile("go.mod", b); err == nil {
			s.module = mf.Module
		}
	}
	return s
}

// locate is file, as a test of package pkg printed it, as a path relative to the member's
// directory with forward slashes; "" when it is no file of the workspace (the standard library's,
// a dependency's) or nothing says which of several it is.
func (s *sources) locate(pkg, file string) string {
	native := filepath.FromSlash(file)
	if filepath.IsAbs(native) {
		return s.relative(native)
	}
	if strings.Contains(file, "/") {
		if rest, ok := s.inModule(file); ok {
			return s.relative(filepath.Join(s.dir, filepath.FromSlash(rest)))
		}
		return ""
	}
	if rest, ok := s.inModule(pkg); ok {
		if r := s.relative(filepath.Join(s.dir, filepath.FromSlash(rest), native)); r != "" {
			return r
		}
	}
	// A helper of another package that does not call t.Helper: its own file is printed.
	if s.named == nil {
		s.named = goFiles(s.root)
	}
	if fs := s.named[file]; len(fs) == 1 {
		return s.relative(fs[0])
	}
	return ""
}

// inModule is what follows the module's path in an import path or a file under one.
func (s *sources) inModule(path string) (string, bool) {
	if s.module == "" {
		return "", false
	}
	if path == s.module {
		return "", true
	}
	return strings.CutPrefix(path, s.module+"/")
}

// relative is abs relative to the member's directory when it is a file of the workspace, else "".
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
	if err1 == nil && err2 == nil && err3 == nil {
		if r, ok := under(root, dir, real); ok {
			return r
		}
	}
	return ""
}

func under(root, dir, abs string) (string, bool) {
	if r, err := filepath.Rel(root, abs); err != nil || !filepath.IsLocal(r) {
		return "", false
	}
	r, err := filepath.Rel(dir, abs)
	return filepath.ToSlash(r), err == nil
}

// goFiles are the Go files below root by base name, but for those the go command does not read
// (hidden, vendor and testdata directories) and a Node package's.
func goFiles(root string) map[string][]string {
	out := map[string][]string{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a directory that cannot be read names no file
		}
		name := d.Name()
		if d.IsDir() {
			if p != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "vendor" || name == "testdata" || name == "node_modules") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			out[name] = append(out[name], p)
		}
		return nil
	})
	return out
}
