package refactor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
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
	// passOn: the change threads (propagate), so a function given new parameters passes them on
	// (sigPlan.passOn).
	passOn bool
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

// passOn makes the function of the target ti declared at d in the file path pass each new
// parameter on where its body passed what was stated for it to a parameter of the same name and
// type of a function it calls that the change does not edit (the change's own calls are the
// plan's): the threading of a caller that propagate does, done for any function given the
// parameter, an asked one too. So a function propagate kept, asked by its address afterwards,
// passes the parameter where it passed the stated value. Only a constant stated value is passed
// on (a name it reads means what its scope says), and not in a function literal.
func (p *sigPlan) passOn(path string, src []byte, ti int, d graph.Edge, fe *fileEdits) {
	type newParam struct {
		name, typ string
		consts    []string
	}
	var news []newParam
	for _, it := range p.targets[ti].items {
		if !it.isNew() || it.d.Name == "" {
			continue
		}
		var cs []string
		for _, a := range it.alts {
			if constantArg(path, a) {
				cs = append(cs, a)
			}
		}
		if len(cs) > 0 {
			news = append(news, newParam{it.d.Name, strings.Join(strings.Fields(it.d.Type), " "), cs})
		}
	}
	if len(news) == 0 {
		return
	}
	starts := lineStarts(src)
	off, ok := offsetOf(src, starts, d.Span.Start)
	if !ok {
		return
	}
	n, ok := declAt(p.g, path, src, off)
	if !ok {
		return
	}
	body, lits, ok := syntactic.FuncBody(path, src, off)
	if !ok {
		return
	}
	edited := map[string]bool{}
	for _, t := range p.targets {
		for _, m := range t.family {
			edited[m.ID] = true
		}
	}
	for _, e := range p.g.Outgoing(n.ID, graph.RelCall) {
		if e.File != path || edited[e.To] || e.Grade != graph.Bound {
			continue
		}
		at, ok := offsetOf(src, starts, e.Span.Start)
		if !ok || at < body.Start || at >= body.End || slices.ContainsFunc(lits, func(r syntactic.Range) bool { return r.Start <= at && at < r.End }) {
			continue
		}
		callee, ok := p.g.Node(e.To)
		if !ok {
			continue
		}
		ds := declSpans(p.g, callee)
		if len(ds) == 0 {
			continue
		}
		csrc, err := p.pc.src(ds[0].File)
		if err != nil {
			continue
		}
		coff, ok := offsetOf(csrc, lineStarts(csrc), ds[0].Span.Start)
		if !ok {
			continue
		}
		lists, _, err := p.pc.signatureSyntax(ds[0].File, csrc, []int{coff}, nil)
		if err != nil || len(lists) != 1 || !lists[0].Found {
			continue
		}
		_, calls, err := p.pc.signatureSyntax(path, src, nil, []int{at})
		if err != nil || len(calls) != 1 || calls[0].Kind != syntactic.UseCall {
			continue
		}
		args := calls[0].Args
		for i, prm := range lists[0].Items {
			if prm.Variadic || i >= len(args) || slices.ContainsFunc(args[:i+1], func(a syntactic.Arg) bool { return a.Spread }) {
				break
			}
			typ := strings.Join(strings.Fields(string(csrc[prm.Type.Start:prm.Type.End])), " ")
			text := strings.TrimSpace(string(src[args[i].Start:args[i].End]))
			for _, np := range news {
				if prm.Name != np.name || typ != "" && np.typ != "" && typ != np.typ || !slices.Contains(np.consts, text) {
					continue
				}
				fe.add(args[i].Start, args[i].End, np.name)
				p.passedOn = append(p.passedOn, sigChoice{t: ti, path: path, line: posOf(starts, args[i].Start).Line, text: text})
			}
		}
	}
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
