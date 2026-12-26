package gopack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/treekey"
)

// moduleFiles are the files outside the member's own go.mod and go.sum that take part in choosing
// what it is built from, sorted: the go.work it builds under with its go.work.sum, the go.mod and
// go.sum of every module that names, imported or not (each one's requirements choose versions for
// all), and the go.mod of every local directory a replace of any of them leads to (its go line is its
// language version, its requirements choose versions too). Absent ones are named as well, since one
// made later counts. work is "" outside a workspace.
func moduleFiles(dir, work string) []string {
	seen := map[string]bool{filepath.Join(dir, "go.mod"): true, filepath.Join(dir, "go.sum"): true}
	var out []string
	add := func(f string) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	replaced := func(base string, mf *ModFile) {
		for _, r := range mf.Replace {
			if r.IsLocal() {
				add(filepath.Join(atBase(base, r.New), "go.mod"))
			}
		}
	}
	mains := []string{dir}
	if work != "" {
		add(work)
		add(work + ".sum")
		mf := readModFile(work)
		base := filepath.Dir(work)
		for _, u := range mf.Use {
			mains = append(mains, atBase(base, u))
		}
		replaced(base, mf)
	}
	for _, m := range mains {
		add(filepath.Join(m, "go.mod"))
		add(filepath.Join(m, "go.sum"))
		replaced(m, readModFile(filepath.Join(m, "go.mod")))
	}
	slices.Sort(out)
	return out
}

// atBase is the directory p, as a module file in base writes it.
func atBase(base, p string) string {
	p = filepath.FromSlash(p)
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

// isModuleFile reports whether p is a file moduleFiles names, or the member's own of that kind. A
// workspace file has any name GOWORK gives it, ending in .work.
func isModuleFile(p string) bool {
	switch b := filepath.Base(p); b {
	case "go.mod", "go.sum":
		return true
	default:
		return strings.HasSuffix(b, ".work") || strings.HasSuffix(b, ".work.sum")
	}
}

// parsedModules remembers what each go.mod and go.work says while its content holds: a plan of an
// unchanged workspace of many modules costs a stat per file.
var parsedModules struct {
	sync.Mutex
	m map[string]parsedModule
}

type parsedModule struct {
	sum string
	mf  *ModFile
}

// readModFile is the module or workspace file at p; empty when it cannot be read or parsed (the go
// command then says why).
func readModFile(p string) *ModFile {
	sum := treekey.FileSum(p)
	parsedModules.Lock()
	e, ok := parsedModules.m[p]
	parsedModules.Unlock()
	if ok && e.sum == sum {
		return e.mf
	}
	mf := &ModFile{}
	if b, err := os.ReadFile(p); err == nil {
		if got, err := ParseModFile(p, b); err == nil {
			mf = got
		}
	}
	parsedModules.Lock()
	if parsedModules.m == nil || len(parsedModules.m) > 10_000 {
		parsedModules.m = map[string]parsedModule{}
	}
	parsedModules.m[p] = parsedModule{sum: sum, mf: mf}
	parsedModules.Unlock()
	return mf
}
