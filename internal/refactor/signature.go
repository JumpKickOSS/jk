package refactor

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp/tools"
)

// A change of a function's parameters (the signature tool): the new list is given in order, each
// item keeping an old parameter (its name, or its position for a destructured one), declaring one
// anew under an old name (retyped, made optional; its calls pass what they passed), or declaring
// one with the argument every call passes ("decl <- arg", where an old parameter's name stands
// for what the call passed for it). Which declarations and calls are the function's comes from
// the exact facts: the function's family (overrides either way, as a rename's) and every
// reference the compiler bound. Where each list begins and ends comes from the syntax of the
// files edited, read now (syntactic.SignatureSyntax). A use that is no call of it (passed as a
// value, called through call or apply, a spread into its parameters, a use matched by name
// only) is not edited and is listed as not done. The edits are proven as a rename's: the check
// build passes and the compiler finds the function used at every site it was, in each file; else
// every file is restored.

// sigSpecSep separates a parameter's declaration from the argument every call passes for it.
const sigSpecSep = " <- "

// sigItem is one parameter of the new list.
type sigItem struct {
	spec     string
	from     int    // the old parameter it is (its index), -1 for a new one
	decl     string // its declaration, "" to keep the old one's
	arg      string // what every call passes, in terms of the old names; "" for what it passed
	hasArg   bool
	variadic bool                // the new declaration takes the rest of the arguments
	d        syntactic.ParamDecl // the declaration read, when decl is given
}

// sigSite is a use the change did not edit, and why.
type sigSite struct {
	path string
	line int
	why  string
	text string
}

// sigPlan is a change of parameters computed from exact facts, before anything is written.
type sigPlan struct {
	address string
	// read is the address the declaration was found by, when address is written with a
	// package's import name: the package's own.
	read        string
	root        string
	primaryFile string
	primary     graph.Node
	family      []graph.Node // primary first
	items       []sigItem
	edits       map[string][]Edit
	decls       int
	calls       int
	named       int
	notDone     []sigSite
	// lines is, by file, the lines of the declarations and calls edited.
	lines map[string][]int
	// olds is the primary declaration's old parameters' texts, for the answer.
	olds []string
	// uses is, by family id and file, how many exact uses (not its declarations) it had: the
	// proof expects the same after.
	uses map[string]map[string]int
	// names is, by old position, the name an argument refers to it by ("" for none).
	names []string
	// imports is what the change imported and dropped; generated, the generated files whose
	// declarations it edited (their implementations of the interface, found by their methods).
	imports   []sigImport
	generated []string
}

// signature is the signature tool: build, plan from exact facts, write with an undo record,
// build again, prove the compiler finds the function where it was, and run the edited members'
// tests when asked. Any failure after the write undoes every file.
func (e *Engine) signature(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	if len(r.Params) == 0 {
		return "", refuse("Nothing was edited: params lists the new parameters in order (an empty list is [\"\"]).")
	}
	v, sc, err := e.exactView(ctx, r, "")
	if err != nil {
		return "", err
	}
	p, err := planSignature(v.Graph, v.Root, r.Address, r.Params, builtMembers(v), func(id string) bool {
		rs := rulesFor(v.Refactor, id)
		return rs != nil && rs.Signatures
	})
	if err != nil {
		return "", err
	}
	out, err := e.attempt(ctx, trial{r: r, root: v.Root, members: v.Members, edits: p.edits,
		prove: func(ctx context.Context, edits map[string][]Edit, _ []Candidate) (proof, error) {
			touched := touchedPaths(edits, nil)
			scope := sc
			for _, m := range members(v.Members, touched) {
				if scope.members != nil && !slices.Contains(scope.members, m) {
					scope = buildScope{}
				}
			}
			// The pack's proof in place of the build, where it gives one.
			if m, pk, ok := proverOf(v, scope.members, p.primary.ID); ok {
				if pr, decided := e.packProof(ctx, r.Dir, m, pk, "the edits", edits, nil); decided {
					if !pr.ok {
						return pr, nil
					}
					proven, why, err := e.graphProof(ctx, r.Dir, v.Graph, v.Root, touched, p.prove)
					if err != nil {
						return proof{}, err
					}
					if !proven {
						return proof{fail: failure{why: fmt.Sprintf("the project type-checks, but the compiler's references are not the planned ones (%s)", why)}}, nil
					}
					pr.checked += fmt.Sprintf("; the compiler finds %s used at every site it was", p.address)
					return pr, nil
				}
			}
			run, err := e.build(ctx, r, scope.members)
			if err != nil {
				return proof{}, err
			}
			if !run.Success() {
				return proof{fail: e.buildFailure(ctx, run, "the edits")}, nil
			}
			proven, why, err := e.graphProof(ctx, r.Dir, v.Graph, v.Root, touched, p.prove)
			if err != nil {
				return proof{}, err
			}
			if !proven {
				return proof{fail: failure{why: fmt.Sprintf("the build passed, but the compiler's references are not the planned ones (%s)", why)}}, nil
			}
			return proof{ok: true, checked: fmt.Sprintf("build #%d%s passed; the compiler finds %s used at every site it was", run.BuildNumber, scope.describe(), p.address)}, nil
		}})
	if err != nil {
		if ref, ok := err.(*refusal); ok {
			msg := ref.msg
			if len(p.notDone) > 0 {
				msg += "\n" + strings.Join(p.notDoneLines("Not edited, and maybe why"), "\n")
				return "", refuse("%s\nNext: edit the uses listed by hand, or change params so they need no edit, then ask again.", msg)
			}
			return "", refuse("%s\nNext: change params so every declaration and call compiles (the errors say where), then ask again.", msg)
		}
		return "", err
	}
	return out.render(p.summaryLines(), nil, start, "", p.done()), nil
}

// planSignature computes the change of address's parameters to params from g's exact facts and
// the files under root. built reports whether the member holding a file has exact facts.
func planSignature(g *graph.Graph, root, address string, params []string, built func(p string) bool, readsLists func(id string) bool) (*sigPlan, error) {
	address = normAddress(address)
	sc := newSigScope(root)
	nodes, closest := query.Resolve(g, address)
	nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !n.Declared() || n.Type != graph.SymbolNode })
	readAs := ""
	if len(nodes) == 0 {
		nodes, readAs = aliasResolve(g, sc, address)
	}
	if len(nodes) == 0 {
		msg := "Nothing was edited: no declaration in this workspace is " + address + "."
		if len(closest) > 0 {
			msg += " Close: " + labels(closest) + "."
		}
		return nil, refuse("%s", msg)
	}
	if len(nodes) > 1 {
		return nil, refuse("Nothing was edited: %s names %d declarations: %s; give one.", address, len(nodes), labels(nodes))
	}
	primary := nodes[0]
	switch primary.Kind {
	case graph.KindMethod, graph.KindFunction:
	case graph.KindConstructor:
		return nil, refuse("Nothing was edited: changing a constructor's parameters is not in jkd yet; change %s by hand.", address)
	default:
		return nil, refuse("Nothing was edited: %s is a %s, not a function or method.", address, primary.Kind)
	}
	if readsLists != nil && !readsLists(primary.ID) {
		return nil, refuse("Nothing was edited: jkd does not change the parameters of %s's language yet; change it by hand.", address)
	}
	p := &sigPlan{address: address, read: readAs, root: root, primary: primary, edits: map[string][]Edit{}, uses: map[string]map[string]int{}, lines: map[string][]int{}}
	// The family: every override up and down, within the workspace, changes with it.
	seen := map[string]bool{primary.ID: true}
	p.family = []graph.Node{primary}
	for i := 0; i < len(p.family); i++ {
		id := p.family[i].ID
		for _, ed := range append(g.Outgoing(id, graph.RelOverrides), g.Incoming(id, graph.RelOverrides)...) {
			other := ed.To
			if other == id {
				other = ed.From
			}
			if seen[other] {
				continue
			}
			seen[other] = true
			n, ok := g.Node(other)
			if !ok || !n.Declared() {
				return nil, refuse("Nothing was edited: %s overrides or implements %s, which is outside the workspace; its parameters cannot change with it.", labelOf(g, id), other)
			}
			p.family = append(p.family, n)
		}
		if i == len(p.family)-1 {
			// Generated implementations no fact links (a mock in a package that does not import
			// the interface's), and then their own overrides.
			p.family = append(p.family, generatedImpls(g, root, p.family, seen)...)
		}
	}

	// Each file's declarations and uses, by name offset.
	type fileWork struct {
		decls []graph.Edge // the name of each declaration
		uses  []graph.Edge
	}
	work := map[string]*fileWork{}
	get := func(path string) *fileWork {
		if work[path] == nil {
			work[path] = &fileWork{}
		}
		return work[path]
	}
	var blind []string
	primaryDecl := graph.Edge{}
	for _, n := range p.family {
		ds := declSpans(g, n)
		if len(ds) == 0 {
			return nil, refuse("Nothing was edited: the facts give no position for %s's declaration.", n.Label())
		}
		if n.ID == primary.ID {
			primaryDecl = ds[0]
		}
		for _, d := range ds {
			if !exactFile(g, d.File) {
				blind = append(blind, d.File)
			}
			get(d.File).decls = append(get(d.File).decls, d)
		}
		p.uses[n.ID] = map[string]int{}
		for _, oc := range g.Occurrences(n.ID) {
			if oc.File == "" || !oc.Span.Start.Known() || oc.Rel == graph.RelOverrides || slices.ContainsFunc(ds, func(d graph.Edge) bool { return d.File == oc.File && d.Span == oc.Span }) {
				continue
			}
			if oc.Grade != graph.Bound {
				if !exactFile(g, oc.File) && built(oc.File) {
					blind = append(blind, oc.File)
					continue
				}
				p.notDone = append(p.notDone, sigSite{path: oc.File, line: oc.Span.Start.Line, why: "matched by name only"})
				continue
			}
			if !exactFile(g, oc.File) {
				blind = append(blind, oc.File)
				continue
			}
			p.uses[n.ID][oc.File]++
			get(oc.File).uses = append(get(oc.File).uses, oc)
		}
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		return nil, refuse("Nothing was edited: %d file%s that may use %s %s no exact facts for %s content (%s): it did not compile, or changed since the build. Fix or build it, then ask again.",
			len(blind), plural(len(blind)), address, map[bool]string{true: "has", false: "have"}[len(blind) == 1], map[bool]string{true: "its", false: "their"}[len(blind) == 1], strings.Join(firstN(blind, 5), ", "))
	}

	// The primary declaration's list says what each item of params is.
	paths := make([]string, 0, len(work))
	for path := range work {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	srcs := map[string][]byte{}
	for _, path := range paths {
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		if err != nil {
			return nil, err
		}
		srcs[path] = b
		if !syntactic.SignatureLanguage(path) {
			return nil, refuse("Nothing was edited: %s uses %s, and jkd does not read the parameter and argument lists of that file's language yet; change it by hand.", path, address)
		}
	}
	type read struct {
		lists []syntactic.ParamList
		calls []syntactic.Call
		decls []graph.Edge
		uses  []graph.Edge
	}
	reads := map[string]read{}
	for _, path := range paths {
		w := work[path]
		src := srcs[path]
		starts := lineStarts(src)
		var dOff, uOff []int
		for _, d := range w.decls {
			o, _ := offsetOf(src, starts, d.Span.Start)
			dOff = append(dOff, o)
		}
		for _, u := range w.uses {
			o, _ := offsetOf(src, starts, u.Span.Start)
			uOff = append(uOff, o)
		}
		lists, calls, err := syntactic.SignatureSyntax(path, src, dOff, uOff)
		if err != nil {
			return nil, refuse("Nothing was edited: %s was not read whole: %v.", path, err)
		}
		reads[path] = read{lists, calls, w.decls, w.uses}
	}
	var old syntactic.ParamList
	pr := reads[primaryDecl.File]
	for i, d := range pr.decls {
		if d.Span == primaryDecl.Span {
			old = pr.lists[i]
		}
	}
	if !old.Found {
		return nil, refuse("Nothing was edited: %s: %s.", address, old.Why)
	}
	oldText := func(path string, prm syntactic.Param) string {
		if prm.Decl != "" {
			return prm.Decl
		}
		return string(srcs[path][prm.Start:prm.End])
	}
	p.primaryFile = primaryDecl.File
	shown := address
	if readAs != "" {
		shown = readAs
	}
	o := &sigParams{address: shown, path: primaryDecl.File, items: old.Items}
	for i, prm := range old.Items {
		o.texts = append(o.texts, oldText(primaryDecl.File, prm))
		name, elsewhere := prm.Name, false
		if name == "_" {
			name = ""
		}
		if name == "" && prm.Pattern == (syntactic.Range{}) {
			// Written as its type alone: the name the other declarations give it, when they
			// agree on one.
			for _, path := range paths {
				for _, l := range reads[path].lists {
					if l.Found && len(l.Items) == len(old.Items) {
						if n := l.Items[i].Name; n != "" && n != "_" && name == "" {
							name, elsewhere = n, true
						}
					}
				}
			}
		}
		o.names = append(o.names, name)
		o.elsewhere = append(o.elsewhere, elsewhere)
		pat := ""
		if prm.Name == "" && prm.Pattern != (syntactic.Range{}) {
			pat = string(srcs[primaryDecl.File][prm.Pattern.Start:prm.Pattern.End])
		}
		o.pats = append(o.pats, fold(pat))
		o.types = append(o.types, string(srcs[primaryDecl.File][prm.Type.Start:prm.Type.End]))
		o.patTexts = append(o.patTexts, pat)
	}
	p.names = o.names
	items, err := parseSigItems(params, o)
	if err != nil {
		return nil, err
	}
	p.items = items
	p.olds = o.texts
	for _, path := range paths {
		sc.learn(path, srcs[path])
	}
	callFiles := map[string][]byte{}
	for _, path := range paths {
		for _, c := range reads[path].calls {
			if c.Kind == syntactic.UseCall {
				callFiles[path] = srcs[path]
			}
		}
	}
	if err := p.checkArgs(o, sc, callFiles); err != nil {
		return nil, err
	}

	// The edits, a file at a time: calls innermost first (an argument holding another call is
	// rewritten with that call's edits in it), then the declarations.
	for _, path := range paths {
		rd := reads[path]
		src := srcs[path]
		fe := &fileEdits{src: src}
		type call struct {
			c syntactic.Call
			u graph.Edge
		}
		var calls []call
		for i, c := range rd.calls {
			switch c.Kind {
			case syntactic.UseNamed:
				p.named++
			case syntactic.UseValue:
				p.notDone = append(p.notDone, sigSite{path: path, line: rd.uses[i].Span.Start.Line, why: c.Why})
			default:
				calls = append(calls, call{c, rd.uses[i]})
			}
		}
		slices.SortStableFunc(calls, func(a, b call) int { return (a.c.Close - a.c.Open) - (b.c.Close - b.c.Open) })
		for _, c := range calls {
			args, why := p.newArgs(old, c.c, fe.text)
			if why != "" {
				p.notDone = append(p.notDone, sigSite{path: path, line: c.u.Span.Start.Line, why: why})
				continue
			}
			var ranges []syntactic.Range
			for _, a := range c.c.Args {
				ranges = append(ranges, a.Range)
			}
			if fe.list(ranges, c.c.Open, c.c.Close, c.c.Open, args, false, false) {
				p.calls++
				p.lines[path] = append(p.lines[path], c.u.Span.Start.Line)
			}
		}
		for i, l := range rd.lists {
			d := rd.decls[i]
			if !l.Found {
				return nil, refuse("Nothing was edited: %s:%d: %s.", path, d.Span.Start.Line, l.Why)
			}
			texts, names, types, err := p.newDecl(old, l, func(prm syntactic.Param) string {
				if prm.Decl != "" {
					return prm.Decl
				}
				return fe.text(prm.Range)
			}, func(r syntactic.Range) string { return string(src[r.Start:r.End]) }, path, d.Span.Start.Line)
			if err != nil {
				return nil, err
			}
			if syntactic.Generated(src) {
				o, _ := offsetOf(src, lineStarts(src), d.Span.Start)
				p.forwards(path, src, o, l, fe, names, types)
				if !slices.Contains(p.generated, path) {
					p.generated = append(p.generated, path)
				}
			}
			var ranges []syntactic.Range
			for _, prm := range l.Items {
				ranges = append(ranges, prm.Range)
			}
			if fe.list(ranges, l.Open, l.Close, l.Insert, texts, l.Whole, l.Bare) {
				p.decls++
				p.lines[path] = append(p.lines[path], d.Span.Start.Line)
			}
		}
		if err := p.fixImports(path, src, fe, sc); err != nil {
			return nil, err
		}
		if es := fe.edits(path); len(es) > 0 {
			p.edits[path] = es
		}
	}
	slices.SortFunc(p.notDone, func(a, b sigSite) int {
		if c := strings.Compare(a.path, b.path); c != 0 {
			return c
		}
		return a.line - b.line
	})
	fs := newFiles(root)
	for i, s := range p.notDone {
		l, _ := fs.line(s.path, s.line)
		p.notDone[i].text = strings.TrimSpace(clip(strings.TrimSpace(l), 100))
	}
	if len(p.edits) == 0 {
		msg := fmt.Sprintf("Nothing was edited: %s already declares these parameters, and no call passes other arguments.", address)
		if len(p.notDone) > 0 {
			msg += "\n" + strings.Join(p.notDoneLines("Not edited"), "\n")
		}
		return nil, refuse("%s", msg)
	}
	return p, nil
}

// newDecl is the new list's items' texts at declaration l, whose own parameters' texts text
// gives (raw reads the file): a kept parameter keeps the text it has there; a declared one is
// written under the name this declaration gives the parameter it replaces, and as its type alone
// in a list of types alone. names and types are the new list's names and types there (nil when
// one has none), what a generated body forwarding the parameters passes on.
func (p *sigPlan) newDecl(old, l syntactic.ParamList, text func(syntactic.Param) string, raw func(syntactic.Range) string, path string, line int) (texts, names, types []string, err error) {
	if len(l.Items) != len(old.Items) {
		return nil, nil, nil, refuse("Nothing was edited: %s:%d declares %d parameters where %s declares %d; change them by hand.", path, line, len(l.Items), p.address, len(old.Items))
	}
	typesOnly := len(l.Items) > 0
	for _, it := range l.Items {
		typesOnly = typesOnly && it.Pattern == (syntactic.Range{})
	}
	for _, it := range p.items {
		var name, typ string
		switch {
		case it.from >= 0 && it.decl == "":
			k := l.Items[it.from]
			texts = append(texts, text(k))
			name, typ = k.Name, raw(k.Type)
		default:
			name, typ = it.d.Name, it.d.Type
			t := it.decl
			switch {
			case typesOnly:
				if typ == "" {
					return nil, nil, nil, refuse("Nothing was edited: %s:%d writes its parameters as types alone, and %q gives no type.", path, line, it.decl)
				}
				t, name = typ, ""
			case it.from >= 0 && it.d.Name != "" && l.Items[it.from].Name != "" && l.Items[it.from].Name != it.d.Name:
				// This declaration's own name for the parameter (an implementation's ctx, _).
				name = l.Items[it.from].Name
				t = renameFirst(it.decl, it.d.Name, name)
			}
			texts = append(texts, t)
		}
		names = append(names, name)
		types = append(types, typ)
	}
	for _, n := range names {
		if n == "" || n == "_" {
			names = nil
			break
		}
	}
	for _, t := range types {
		if t == "" {
			types = nil
			break
		}
	}
	return texts, names, types, nil
}

// renameFirst is decl with the first whole word that is from written as to.
func renameFirst(decl, from, to string) string {
	for i := 0; i+len(from) <= len(decl); i++ {
		if decl[i:i+len(from)] == from && (i == 0 || !isWordByte(decl[i-1])) && (i+len(from) == len(decl) || !isWordByte(decl[i+len(from)])) {
			return decl[:i] + to + decl[i+len(from):]
		}
	}
	return decl
}

// newArgs is a call's new arguments, or why the call is not edited. argText is an argument's
// text with the edits inside it already made.
func (p *sigPlan) newArgs(old syntactic.ParamList, c syntactic.Call, argText func(syntactic.Range) string) ([]string, string) {
	n := len(old.Items)
	variadic := n > 0 && old.Items[n-1].Variadic
	// What the call passed for each old parameter: nil when nothing.
	passed := make([][]syntactic.Arg, n)
	for i, a := range c.Args {
		k := i
		if k >= n {
			if !variadic {
				return nil, "passes more arguments than it declares"
			}
			k = n - 1
		}
		if a.Spread && !old.Items[k].Variadic {
			return nil, "spreads a list into its parameters"
		}
		passed[k] = append(passed[k], a)
	}
	name := func(i int) string {
		if p.names[i] != "" {
			return p.names[i]
		}
		return "parameter " + strconv.Itoa(i+1)
	}
	type slot struct {
		text   string
		absent bool
		why    string
	}
	var out []slot
	for _, it := range p.items {
		if !it.hasArg {
			as := passed[it.from]
			if old.Items[it.from].Variadic {
				for _, a := range as {
					out = append(out, slot{text: argText(a.Range)})
				}
				continue
			}
			if len(as) == 0 {
				out = append(out, slot{absent: true, why: name(it.from)})
				continue
			}
			out = append(out, slot{text: argText(as[0].Range)})
			continue
		}
		vals := map[string]sigVal{}
		for i, prm := range old.Items {
			if p.names[i] == "" {
				continue
			}
			v := sigVal{variadic: prm.Variadic}
			for _, a := range passed[i] {
				v.args = append(v.args, argText(a.Range))
				v.spread = v.spread || a.Spread
			}
			v.absent = len(passed[i]) == 0 && !prm.Variadic
			vals[p.names[i]] = v
		}
		text, why := substitute(it.arg, vals)
		if why != "" {
			return nil, why
		}
		out = append(out, slot{text: text})
	}
	for len(out) > 0 && out[len(out)-1].absent {
		out = out[:len(out)-1]
	}
	texts := make([]string, len(out))
	for i, s := range out {
		if s.absent {
			return nil, "passes no argument for " + s.why + " but passes one after it"
		}
		texts[i] = s.text
	}
	return texts, ""
}

// sigVal is what a call passed for an old parameter.
type sigVal struct {
	args     []string
	variadic bool // the parameter took the rest of the arguments: args are all of them
	spread   bool // one of them spreads a list
	absent   bool // the call passed nothing for it
}

// substitute is tmpl with each old parameter's name, as a whole word outside quotes and not a
// member's name after a dot, replaced by what the call passed for it: in parentheses unless that
// is a single term or the whole argument, and for a parameter that took the rest of the
// arguments all of them separated by commas (dots of a spread written with the name are
// dropped). It refuses a name the call passed nothing for, and one that took a spread list.
func substitute(tmpl string, vals map[string]sigVal) (string, string) {
	var b strings.Builder
	whole := strings.TrimSpace(tmpl)
	for i := 0; i < len(tmpl); {
		c := tmpl[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(tmpl) && tmpl[j] != c {
				if tmpl[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j+1, len(tmpl))
			b.WriteString(tmpl[i:j])
			i = j
		case isWordStart(c):
			j := i + 1
			for j < len(tmpl) && isWordByte(tmpl[j]) {
				j++
			}
			word := tmpl[i:j]
			v, ok := vals[word]
			before := strings.TrimRight(b.String(), " \t")
			if !ok || strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "...") {
				b.WriteString(word)
				i = j
				continue
			}
			switch {
			case v.absent:
				return "", "passes no argument for " + word + ", which its new argument uses"
			case v.spread:
				return "", "spreads a list into " + word
			case v.variadic:
				if strings.HasSuffix(before, "...") {
					s := b.String()
					b.Reset()
					b.WriteString(strings.TrimSuffix(strings.TrimRight(s, " \t"), "..."))
				}
				b.WriteString(strings.Join(v.args, ", "))
				if strings.HasPrefix(tmpl[j:], "...") {
					j += 3
				}
			case word == whole || simpleExpr(v.args[0]):
				b.WriteString(v.args[0])
			default:
				b.WriteString("(" + v.args[0] + ")")
			}
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), ""
}

func isWordStart(c byte) bool {
	return c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isWordByte(c byte) bool { return isWordStart(c) || c >= '0' && c <= '9' }

// simpleExpr reports whether s is one term: nothing outside brackets and quotes but names,
// digits and dots.
func simpleExpr(s string) bool {
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case depth == 0 && !isWordByte(c) && c != '.':
			return false
		}
	}
	return true
}

// fileEdits is the edits of one file as byte ranges, made innermost first.
type fileEdits struct {
	src []byte
	es  []oedit
}

type oedit struct {
	s, t int
	new  string
}

// text is r's text with the edits inside it made.
func (f *fileEdits) text(r syntactic.Range) string {
	var in []oedit
	for _, e := range f.es {
		if within(e, r.Start, r.End) {
			in = append(in, e)
		}
	}
	slices.SortStableFunc(in, func(a, b oedit) int { return b.s - a.s })
	out := string(f.src[r.Start:r.End])
	for _, e := range in {
		out = out[:e.s-r.Start] + e.new + out[e.t-r.Start:]
	}
	return out
}

// within reports whether e is inside [s, t): an insertion strictly inside, at neither end, which
// belongs to the list around.
func within(e oedit, s, t int) bool {
	if e.s == e.t {
		return s < e.s && e.s < t
	}
	return s <= e.s && e.t <= t
}

func (f *fileEdits) add(s, t int, text string) {
	if string(f.src[s:t]) == text && !slices.ContainsFunc(f.es, func(e oedit) bool { return within(e, s, t) }) {
		return
	}
	f.es = append(f.es, oedit{s, t, text})
}

// list rewrites a delimited list (items at their ranges, its text between open and close, a first
// item inserted at insert) to texts: item by item where the list keeps its layout, whole when it
// must (whole), with delimiters added to a bare one.
func (f *fileEdits) list(items []syntactic.Range, open, close, insert int, texts []string, whole, bare bool) bool {
	before := len(f.es)
	if whole {
		joined := strings.Join(texts, ", ")
		if bare {
			joined = "(" + joined + ")"
		}
		if joined != f.text(syntactic.Range{Start: open, End: close}) {
			f.add(open, close, joined)
		}
		return len(f.es) > before
	}
	n, m := len(items), len(texts)
	for j := 0; j < min(n, m); j++ {
		if texts[j] != f.text(items[j]) {
			f.add(items[j].Start, items[j].End, texts[j])
		}
	}
	switch {
	case n == 0 && m > 0:
		lead := ""
		if insert != open {
			lead = ", "
		}
		f.add(insert, insert, lead+strings.Join(texts, ", "))
	case m > n:
		sep := ", "
		if n >= 2 {
			sep = string(f.src[items[0].End:items[1].Start])
		}
		f.add(items[n-1].End, items[n-1].End, sep+strings.Join(texts[n:], sep))
	case m < n && m > 0:
		f.add(items[m-1].End, items[n-1].End, "")
	case m < n:
		end := items[n-1].End
		k := end
		for k < close && (f.src[k] == ' ' || f.src[k] == '\t' || f.src[k] == '\n' || f.src[k] == '\r') {
			k++
		}
		if k < close && f.src[k] == ',' {
			end = k + 1
		}
		f.add(items[0].Start, end, "")
	}
	return len(f.es) > before
}

// edits is the file's edits as the writer takes them, those inside another left out (its text
// holds them).
func (f *fileEdits) edits(path string) []Edit {
	starts := lineStarts(f.src)
	var out []Edit
	for _, e := range f.es {
		inside := slices.ContainsFunc(f.es, func(o oedit) bool {
			return o != e && o.t > o.s && within(e, o.s, o.t) && (o.s < e.s || e.t < o.t)
		})
		if inside {
			continue
		}
		out = append(out, Edit{Path: path, Span: graph.Span{Start: posOf(starts, e.s), End: posOf(starts, e.t)}, Old: string(f.src[e.s:e.t]), New: e.new})
	}
	sortEdits(out)
	return out
}

// prove checks the graph after the change's build: every member of the family is still declared
// and used, in each file, as many times as before.
func (p *sigPlan) prove(g *graph.Graph) (bool, string) {
	for _, n := range p.family {
		now, ok := g.Node(n.ID)
		if !ok || !now.Declared() {
			return false, label(n.ID) + " is no longer declared"
		}
		got := map[string]int{}
		ds := declSpans(g, now)
		for _, oc := range g.Occurrences(n.ID) {
			if oc.Grade != graph.Bound || oc.File == "" || !oc.Span.Start.Known() || oc.Rel == graph.RelOverrides || slices.ContainsFunc(ds, func(d graph.Edge) bool { return d.File == oc.File && d.Span == oc.Span }) {
				continue
			}
			got[oc.File]++
		}
		want := p.uses[n.ID]
		for f, c := range want {
			if got[f] != c {
				return false, fmt.Sprintf("%s: %d use%s in %s before, %d after", label(n.ID), c, plural(c), f, got[f])
			}
		}
		for f, c := range got {
			if want[f] == 0 && c > 0 {
				return false, fmt.Sprintf("%s: %d use%s in %s, none before", label(n.ID), c, plural(c), f)
			}
		}
	}
	return true, ""
}

func (p *sigPlan) summaryLines() []string {
	var texts []string
	for _, it := range p.items {
		t := it.decl
		if t == "" && it.from >= 0 && it.from < len(p.olds) {
			t = p.olds[it.from]
		}
		texts = append(texts, strings.Join(strings.Fields(t), " "))
	}
	addr := p.address
	if p.read != "" {
		addr += " (" + p.read + ")"
	}
	out := []string{fmt.Sprintf("Changed the parameters of %s to (%s): %d declaration%s and %d call%s in %d file%s.",
		addr, clip(strings.Join(texts, ", "), 160), p.decls, plural(p.decls), p.calls, plural(p.calls), len(p.edits), plural(len(p.edits)))}
	var also []string
	for _, n := range p.family[1:] {
		also = append(also, label(n.ID))
	}
	if len(also) > 0 {
		out = append(out, "With it (overrides): "+strings.Join(also, ", ")+".")
	}
	paths := make([]string, 0, len(p.edits))
	for path := range p.edits {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	for _, path := range paths {
		ls := slices.Clone(p.lines[path])
		slices.Sort(ls)
		var lines []string
		for _, l := range slices.Compact(ls) {
			lines = append(lines, strconv.Itoa(l))
		}
		out = append(out, "  "+path+":"+strings.Join(lines, ","))
	}
	out = append(out, p.importLines()...)
	if len(p.generated) > 0 {
		out = append(out, fmt.Sprintf("Generated file%s edited (declarations and what forwards their parameters; regenerate to match the rest): %s.", plural(len(p.generated)), strings.Join(firstN(p.generated, 4), ", ")))
	}
	if len(p.notDone) > 0 {
		out = append(out, p.notDoneLines("Not done: edit these by hand")...)
	}
	return out
}

// done is the closing line of a kept change: every proof of it reads the compiler's uses after it,
// the same in every file as before; what is left, if anything; and what was not searched.
func (p *sigPlan) done() string {
	const unsearched = " Not searched: calls by a name built at run time or through apply/bind, files jk does not read."
	switch {
	case len(p.notDone) > 0:
		return fmt.Sprintf("Left: the %d use%s under Not done above.", len(p.notDone), plural(len(p.notDone))) + unsearched
	case len(p.generated) > 0:
		return "Left: regenerating the generated files above." + unsearched
	}
	return "Nothing is left: the compiler finds every declaration and call it found before, each edited." + unsearched
}

// notDoneLines lists the uses the change did not edit, under head.
func (p *sigPlan) notDoneLines(head string) []string {
	if len(p.notDone) == 0 {
		return nil
	}
	out := []string{fmt.Sprintf("%s (%d):", head, len(p.notDone))}
	for _, s := range p.notDone {
		out = append(out, fmt.Sprintf("  %s:%d  %s: %s", s.path, s.line, s.why, s.text))
	}
	return out
}
