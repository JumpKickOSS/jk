package gopack

import (
	"encoding/json"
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
// all), the go.mod of every local directory a replace of any of them leads to (its go line is its
// language version, its requirements choose versions too), the vendor directory's modules.txt, and
// the files GOFLAGS puts in place of others (-modfile, -overlay). Absent ones are named as well,
// since one made later counts.
func moduleFiles(dir string, ge *goEnv) []string {
	work := ge.work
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
	if f := ge.modfile(dir); f != "" {
		add(f)
		add(strings.TrimSuffix(f, ".mod") + ".sum")
		replaced(dir, readModFile(f))
	}
	if file, replaces := ge.overlay(dir); file != "" {
		add(file)
		for _, f := range replaces {
			if f != "" {
				add(f)
			}
		}
	}
	vendor := dir
	if work != "" {
		vendor = filepath.Dir(work)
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
	add(filepath.Join(vendor, "vendor", "modules.txt"))
	slices.Sort(out)
	return out
}

// modfile is the file GOFLAGS' -modfile has the go command read in place of the go.mod in dir, ""
// for none.
func (e *goEnv) modfile(dir string) string {
	if f := e.flag("modfile"); f != "" {
		return atBase(dir, f)
	}
	return ""
}

// overlay is the file GOFLAGS' -overlay names, "" for none, and what it puts in place of what: a file
// the go command is to see at a path, by that path, "" where it is to see none.
func (e *goEnv) overlay(dir string) (file string, replaces map[string]string) {
	f := e.flag("overlay")
	if f == "" {
		return "", nil
	}
	file = atBase(dir, f)
	var o struct{ Replace map[string]string }
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &o) != nil {
		return file, nil // the go command says why
	}
	replaces = make(map[string]string, len(o.Replace))
	for at, with := range o.Replace {
		if with != "" {
			with = atBase(dir, with)
		}
		replaces[atBase(dir, at)] = with
	}
	return file, replaces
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
// workspace file has any name GOWORK gives it, ending in .work, and one -modfile names any ending in
// .mod; what an overlay leads to has any name at all, and is told by the listing's sums.
func isModuleFile(p string) bool {
	switch filepath.Ext(p) {
	case ".mod", ".sum", ".work":
		return true
	}
	return filepath.Base(p) == "modules.txt"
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
