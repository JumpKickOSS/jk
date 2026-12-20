package refactor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// planCache is what the plans of one change of parameters share: propagate plans the change once
// per level, each with the functions the level adds, and a file's text, its lists and calls at a
// set of offsets, its imports and its names are read once whatever the levels.
type planCache struct {
	root    string
	sc      *sigScope
	srcs    map[string][]byte
	syntax  map[string]sigSyntax // by path and the offsets asked
	imports map[string]map[string]string
	names   map[string]map[string]bool // a function's names (syntactic.FuncNames), by path and name offset
	// threads: the change threads (propagate), so a round that edits nothing is not refused
	// before the rounds after it (planThreaded).
	threads bool
	// asked is the call as the asker made it, which every Try: line carries.
	asked sigAsked
}

// sigAsked is a change of parameters as asked: its address, its propagate (0 for not given), and
// keepUncalled, uncalled=false.
type sigAsked struct {
	address      string
	params       []string
	levels       int
	keepUncalled bool
}

// sigSyntax is a file's parameter lists and calls at the offsets asked (syntactic.SignatureSyntax).
type sigSyntax struct {
	lists []syntactic.ParamList
	calls []syntactic.Call
	err   error
}

func newPlanCache(root string) *planCache {
	return &planCache{root: root, sc: newSigScope(root), srcs: map[string][]byte{}, syntax: map[string]sigSyntax{},
		imports: map[string]map[string]string{}, names: map[string]map[string]bool{}}
}

// src is the file path's text under the root.
func (pc *planCache) src(path string) ([]byte, error) {
	if b, ok := pc.srcs[path]; ok {
		return b, nil
	}
	b, err := os.ReadFile(filepath.Join(pc.root, filepath.FromSlash(path)))
	if err != nil {
		return nil, err
	}
	pc.srcs[path] = b
	return b, nil
}

// signatureSyntax is syntactic.SignatureSyntax of the file path at the declarations' and uses'
// offsets, read once for each set of offsets.
func (pc *planCache) signatureSyntax(path string, src []byte, decls, uses []int) ([]syntactic.ParamList, []syntactic.Call, error) {
	key := path + "\x00" + fmt.Sprint(decls) + "\x00" + fmt.Sprint(uses)
	if r, ok := pc.syntax[key]; ok {
		return r.lists, r.calls, r.err
	}
	lists, calls, err := syntactic.SignatureSyntax(path, src, decls, uses)
	pc.syntax[key] = sigSyntax{lists, calls, err}
	return lists, calls, err
}

// fileImports is the file's imports, by the name the file gives each.
func (pc *planCache) fileImports(path string, src []byte) map[string]string {
	if m, ok := pc.imports[path]; ok {
		return m
	}
	m := map[string]string{}
	if _, imps, ok := syntactic.Imports(path, src); ok {
		for _, im := range imps {
			m[im.Name] = im.Path
		}
	}
	pc.imports[path] = m
	return m
}

// funcNames is syntactic.FuncNames of the function whose name is at off in the file path, read
// once; nil when it was not read.
func (pc *planCache) funcNames(path string, off int) map[string]bool {
	key := path + "\x00" + strconv.Itoa(off)
	fn, ok := pc.names[key]
	if !ok {
		if src, err := pc.src(path); err == nil {
			fn, _ = syntactic.FuncNames(path, src, off)
		}
		pc.names[key] = fn
	}
	return fn
}

// clash is why the function whose name is at off in the file path cannot be given parameters
// named names: its receiver, parameter list or body writes one already where a name means a value
// (a parameter, a local, a package's, module's or class's name it reads; syntactic.FuncNames),
// which the new parameter would shadow or take the place of; "" when none does. A function that
// was not read is a clash too: nothing says the name is free there.
func (pc *planCache) clash(path string, off int, names []string) string {
	fn := pc.funcNames(path, off)
	if fn == nil {
		return "it was not read, so nothing says the new parameter's name is free there"
	}
	for _, n := range names {
		if fn[n] {
			return fmt.Sprintf("it already declares or reads a name %s, which the new parameter would shadow", n)
		}
	}
	return ""
}

// variadic reports whether the function whose name is at off in the file path takes a variable
// number of arguments (its last parameter a rest one); true when its list was not read.
func (pc *planCache) variadic(path string, off int) bool {
	src, err := pc.src(path)
	if err != nil {
		return true
	}
	lists, _, err := pc.signatureSyntax(path, src, []int{off}, nil)
	if err != nil || len(lists) != 1 || !lists[0].Found {
		return true
	}
	items := lists[0].Items
	return len(items) > 0 && items[len(items)-1].Variadic
}

// declaresParam reports whether the function whose name is at off in the file path declares a
// parameter as d does: its name, and its type where both are written.
func (pc *planCache) declaresParam(path string, off int, d syntactic.ParamDecl) bool {
	src, err := pc.src(path)
	if err != nil {
		return false
	}
	lists, _, err := pc.signatureSyntax(path, src, []int{off}, nil)
	if err != nil || len(lists) != 1 || !lists[0].Found {
		return false
	}
	for _, prm := range lists[0].Items {
		if prm.Name != d.Name {
			continue
		}
		typ := fold(string(src[prm.Type.Start:prm.Type.End]))
		return typ == "" || d.Type == "" || typ == fold(d.Type)
	}
	return false
}
