package refactor

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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
	bodies  map[string]funcText // by path and name offset
}

// sigSyntax is a file's parameter lists and calls at the offsets asked (syntactic.SignatureSyntax).
type sigSyntax struct {
	lists []syntactic.ParamList
	calls []syntactic.Call
	err   error
}

// funcText is a function's text from its name to the end of its body, and whether it was read.
type funcText struct {
	text string
	ok   bool
}

func newPlanCache(root string) *planCache {
	return &planCache{root: root, sc: newSigScope(root), srcs: map[string][]byte{}, syntax: map[string]sigSyntax{},
		imports: map[string]map[string]string{}, bodies: map[string]funcText{}}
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

// clash is why the function whose name is at off in the file path cannot be given parameters
// named names: its parameter list or its body names one already (a parameter, a local, or a
// package's, module's or class's name it reads), which the new parameter would shadow or take
// the place of; "" when none does. A body that was not read is a clash too: nothing says the
// name is free there.
func (pc *planCache) clash(path string, off int, names []string) string {
	key := path + "\x00" + strconv.Itoa(off)
	ft, ok := pc.bodies[key]
	if !ok {
		src, err := pc.src(path)
		if err == nil {
			if body, _, found := syntactic.FuncBody(path, src, off); found && off < body.End {
				ft = funcText{text: string(src[off:body.End]), ok: true}
			}
		}
		pc.bodies[key] = ft
	}
	if !ft.ok {
		return "its body was not read, so nothing says the new parameter's name is free there"
	}
	for _, n := range names {
		if mentions(ft.text, n) {
			return fmt.Sprintf("it already declares or reads a name %s, which the new parameter would shadow", n)
		}
	}
	return ""
}

// mentions reports whether code (a function from its name on) names name as a word, past its
// first word (the function's own name), outside quoted strings and comments, and not as a member
// after a dot. A backquoted string is read as code: a template literal's ${…} reads names (a raw
// Go string's words then count too, which only keeps a function out).
func mentions(code, name string) bool {
	first := true
	for i := 0; i < len(code); {
		c := code[i]
		switch {
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(code) && code[j] != c {
				if code[j] == '\\' {
					j++
				}
				j++
			}
			i = min(j+1, len(code))
		case strings.HasPrefix(code[i:], "//"):
			j := strings.IndexByte(code[i:], '\n')
			if j < 0 {
				return false
			}
			i += j
		case strings.HasPrefix(code[i:], "/*"):
			j := strings.Index(code[i+2:], "*/")
			if j < 0 {
				return false
			}
			i += j + 4
		case isWordStart(c):
			j := i + 1
			for j < len(code) && isWordByte(code[j]) {
				j++
			}
			before := strings.TrimRight(code[:i], " \t\r\n")
			member := strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "...")
			if !first && !member && code[i:j] == name {
				return true
			}
			first = false
			i = j
		case c >= '0' && c <= '9':
			for i < len(code) && isWordByte(code[i]) {
				i++
			}
		default:
			i++
		}
	}
	return false
}
