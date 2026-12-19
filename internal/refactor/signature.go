package refactor

import (
	"context"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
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
	"jumpkick.build/jk/protocol"
)

// A change of a function's parameters (the signature tool): the new list is given in order, each
// item keeping an old parameter (its name, or its position for a destructured one), declaring one
// anew under an old name (retyped, made optional; its calls pass what they passed), declaring one
// with what each call passes for it ("decl <- arg", where an old parameter's name stands for what
// the call passed for it), or "..." for every old parameter the list does not name otherwise, in
// order. Several functions change in one call when the address lists them ("A.f, A.g"): each gets
// the same new list, "..." standing for its own old parameters.
//
// What a call passes for a new parameter is chosen at each call, as an IDE's change of signature
// does: the first of the argument's alternatives ("ctx else c else context.Background()") whose
// names the call sees (a parameter or variable of the function around it, a new parameter the same
// change gives that function, the package's or module's names, an importable package); else, when
// the argument is one name, the one value of the new parameter's type the call sees (an "Update(c
// context.Context, …)" passes c for ctx); else the value the language's pack gives for a type
// whose caller has none (Go's context.TODO() for context.Context: what the call did before, the
// parameter not yet threaded). The answer lists which calls got which, and names the functions
// around the calls that got the fallback, with the call that threads the parameter through them
// too. A call that gets nothing refuses the change, with the call that says what to pass there.
//
// Which declarations and calls are the function's comes from the exact facts: the function's
// family (overrides either way, as a rename's) and every reference the compiler bound. Where each
// list begins and ends, and what each call sees, comes from the syntax of the files edited, read
// now (syntactic.SignatureSyntax). A use that is no call of it (passed as a value, called through
// call or apply, a spread into its parameters, a use matched by name only) is not edited and is
// listed as not done. The edits are proven by the compiler: the check build compiles every package
// the change can reach, tests included (or the pack's proof checks every file it can reach), and
// the compiler finds the function used at every site it was, in each file; else every file is
// restored. That proof is whole for a change of parameters whose every call was edited: tests run
// only when asked (check), and then within a deadline.

// sigSpecSep separates a parameter's declaration from the argument every call passes for it;
// sigElse separates the argument's alternatives; sigRest stands for the old parameters the list
// does not name otherwise.
const (
	sigSpecSep = " <- "
	sigElse    = " else "
	sigRest    = "..."
)

// sigItem is one parameter of the new list.
type sigItem struct {
	spec     string
	from     int    // the old parameter it is (its index), -1 for a new one
	decl     string // its declaration, "" to keep the old one's
	arg      string // what calls pass, in terms of the old names; "" for what they passed
	alts     []string
	hasArg   bool
	variadic bool // the new declaration takes the rest of the arguments
	// reshape: an old parameter redeclared as taking the rest of the arguments or no longer, with
	// no argument said: its calls pass the list of what they passed, or spread the one they passed.
	reshape bool
	d       syntactic.ParamDecl // the declaration read, when decl is given
	// respelled is the declaration as asked when it was written in another language's form, which
	// decl writes in the file's.
	respelled string
	// own: the argument was not given and the pack has a value for the type where a caller has
	// none: each call passes its own value of the type, else that one.
	own bool
}

// sigSite is a use the change did not edit, and why.
type sigSite struct {
	path string
	line int
	why  string
	text string
}

// sigTarget is one function the change is asked of, with its family.
type sigTarget struct {
	address string
	// read is the address the declaration was found by, when address is written with a
	// package's import name: the package's own.
	read        string
	primaryFile string
	primary     graph.Node
	family      []graph.Node // primary first
	old         syntactic.ParamList
	o           *sigParams
	items       []sigItem
	// olds is the primary declaration's old parameters' texts, for the answer.
	olds []string
	// names is, by old position, the name an argument refers to it by ("" for none).
	names []string
	// decls is, by file, the name offsets of its family's declarations there.
	decls map[string][]int
	// params is the new list asked of it.
	params []string
}

// newParams is the parameters the target's new list declares anew under a name, as a call inside
// one of its declarations sees them.
func (t *sigTarget) newParams() []syntactic.Local {
	var out []syntactic.Local
	for _, it := range t.items {
		if it.from < 0 && it.d.Name != "" {
			out = append(out, syntactic.Local{Name: it.d.Name, Type: it.d.Type})
		}
	}
	return out
}

// sigChoice is what one call got for a new parameter's argument.
type sigChoice struct {
	t, item int    // the target and its item
	text    string // the argument chosen, before the old names were replaced
	how     int    // the stated alternative's index, or howOwn or howFallback
	path    string
	line    int
	encl    string // the function the call is in, by its address; "" for none
	entry   bool   // that function is one a runtime or tool calls by name: it keeps its parameters
	inPlan  bool   // that function is changed by this call too
	fixed   string // why that function keeps its parameters ("" when it can take the new one)
	local   bool   // the argument reads a name of the call's own scope: the caller had a value
	// uncalled: that function keeps its parameters only as nothing in the workspace calls it.
	uncalled bool
}

const (
	howOwn      = -1 // the one value of the parameter's type the call sees
	howFallback = -2 // the pack's value for a caller without one
)

// sigPlan is a change of parameters computed from exact facts, before anything is written.
type sigPlan struct {
	address string        // as asked
	form    callform.Form // how its answer says a follow-up call
	root    string
	targets []*sigTarget
	primary graph.Node   // the first target's
	family  []graph.Node // every target's
	edits   map[string][]Edit
	decls   int
	calls   int
	named   int
	docs    int // documentation links whose parameter types were rewritten
	notDone []sigSite
	// fixed is the uses whose context fixes the parameters (a method reference), where the change
	// moves them: refused before anything is written.
	fixed []sigSite
	// unnamed is the declarations a use may implement without naming them (a lambda), which a
	// failed proof names as what may have failed it.
	unnamed []sigSite
	// uses is, by family id and file, how many exact uses (not its declarations) it had: the
	// proof expects the same after. siblings is the same of the other declarations of a family
	// member's name in its type (its overloads), which the change must leave theirs.
	uses     map[string]map[string]int
	siblings map[string]map[string]int
	// imports is what the change imported and dropped; generated, the generated files whose
	// declarations it edited (their implementations of the interface, found by their methods).
	imports   []sigImport
	generated []string
	// with is the addresses asked that another one's family holds (changed with it).
	with    []string
	choices []sigChoice
	// threaded is the functions given the new parameters beyond the ones asked (propagate), and
	// threadStop why threading stopped short, "" when it did not; unplaced, the places where a
	// function given the parameter now passes it in place of the pack's placeholder.
	threaded   []string
	threadStop string
	levels     int // how many levels of callers propagate asked for (0: none)
	// uncalled is the functions threaded through that nothing in the workspace calls.
	uncalled []string
	unplaced []sigChoice
	g        *graph.Graph
	sc       *sigScope
	rules    func(id string) *protocol.RefactorRules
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
	p, err := planThreaded(v.Graph, v.Root, r.Address, r.Params, builtMembers(v), func(id string) *protocol.RefactorRules {
		return rulesFor(v.Refactor, id)
	}, r.Propagate, callform.Of(ctx))
	if err != nil {
		return "", err
	}
	var seeds []string
	for _, n := range p.family {
		seeds = append(seeds, n.ID)
	}
	out, err := e.attempt(ctx, trial{r: r, root: v.Root, members: v.Members, edits: p.edits, graph: v.Graph, seeds: seeds,
		prove: func(ctx context.Context, edits map[string][]Edit, _ []Candidate) (proof, error) {
			touched := touchedPaths(edits, nil)
			scope := sc
			if len(p.unnamed) > 0 {
				// What implements a declaration changed without naming it (a lambda) is in no
				// member the names choose: every member compiles.
				scope = buildScope{}
			}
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
					pr.checked += fmt.Sprintf("; the compiler finds %s used at every site it was", p.provenNames())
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
			// Every package the change reaches compiled, tests included, and every call was edited:
			// that is the proof. Tests run only when asked (trial.tests).
			return proof{ok: true, checked: fmt.Sprintf("build #%d%s compiled every package it reaches, tests included; the compiler finds %s used at every site it was", run.BuildNumber, scope.describe(), p.provenNames())}, nil
		}})
	if err != nil {
		if ref, ok := err.(*refusal); ok {
			msg := ref.msg + p.unnamedLines()
			if len(p.notDone) > 0 {
				msg += "\n" + strings.Join(p.notDoneLines("Not edited, and maybe why"), "\n")
				return "", refuse("%s\nNext: edit the uses listed by hand, or change params so they need no edit, then ask again.", msg)
			}
			return "", refuse("%s\nNext: change params so every declaration and call compiles (the errors say where), then ask again.", msg)
		}
		return "", err
	}
	return out.render(p.summaryLines(out.edited), nil, start, "", p.done()), nil
}

// sigAddresses is the functions an address names: one, or several separated by commas (outside
// the parentheses of an overload's parameter types: "A.f(int,String), A.g").
func sigAddresses(address string) []string {
	var parts []string
	depth, start := 0, 0
	for i, c := range address {
		switch {
		case c == '(':
			depth++
		case c == ')':
			depth--
		case c == ',' && depth == 0:
			parts = append(parts, address[start:i])
			start = i + 1
		}
	}
	parts = append(parts, address[start:])
	var out []string
	for _, a := range parts {
		if a = normAddress(strings.TrimSpace(a)); a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

// sigAsk is one function to change and its new list.
type sigAsk struct {
	address string
	params  []string
}

// planSignature computes the change of address's parameters (each function it names) to params
// from g's exact facts and the files under root. built reports whether the member holding a file
// has exact facts; rules gives the rules of a declaration's language (nil: none known).
func planSignature(g *graph.Graph, root, address string, params []string, built func(p string) bool, rules func(id string) *protocol.RefactorRules, form callform.Form) (*sigPlan, error) {
	return planThreaded(g, root, address, params, built, rules, 0, form)
}

// planThreaded is planSignature that, with levels above 0 (propagate), threads each new parameter
// up the callers: a call inside a function given it passes the parameter itself (its name, as a
// first alternative), and each function around a call that did not get it (the call got a later
// alternative, as stated, or the pack's fallback) and can take it (named, called by the workspace
// and only called, not passed as a value, not one a runtime calls by name, not generated) is
// given it too, levels deep: 1 gives it the direct callers, whose own callers pass what was
// stated. Each function is given it once, so threading ends. Where a round is refused, the plan
// before it stands and the answer says why; where the levels end with callers left that could
// take it, the answer names them and the call that threads one level more.
func planThreaded(g *graph.Graph, root, address string, params []string, built func(p string) bool, rules func(id string) *protocol.RefactorRules, levels int, form callform.Form) (*sigPlan, error) {
	var asks []sigAsk
	for _, a := range sigAddresses(address) {
		asks = append(asks, sigAsk{a, params})
	}
	var prev *sigPlan
	var threaded, uncalled []string
	for round := 0; ; round++ {
		p, err := planAsks(g, root, asks, built, rules, levels > 0, form)
		if err != nil {
			if prev == nil {
				return nil, err
			}
			msg := err.Error()
			if ref, ok := err.(*refusal); ok {
				msg = ref.msg
			}
			prev.threadStop = fmt.Sprintf("Not threaded further through %s: %s", firstNJoined(threaded[len(prev.threaded):], 4), strings.TrimPrefix(strings.SplitN(msg, "\n", 2)[0], "Nothing was edited: "))
			return prev, nil
		}
		p.threaded, p.uncalled = slices.Clone(threaded), slices.Clone(uncalled)
		p.levels = levels
		if levels <= 0 {
			return p, nil
		}
		var next []string
		for _, c := range p.choices {
			if p.threadable(c) && !slices.ContainsFunc(asks, func(a sigAsk) bool { return a.address == c.encl }) && !slices.Contains(next, c.encl) {
				next = append(next, c.encl)
				if c.uncalled {
					uncalled = append(uncalled, c.encl)
				}
			}
		}
		if len(next) == 0 {
			return p, nil
		}
		if round == levels {
			p.threadStop = fmt.Sprintf("Threaded %d level%s up (propagate: %d): the calls in %d more function%s that could take it pass what was stated (%s); %s gives them it too.",
				levels, plural(levels), levels, len(next), plural(len(next)), firstNJoined(next, 4), p.form.Propagate(levels+1))
			return p, nil
		}
		tp := threadParams(params)
		for _, a := range next {
			asks = append(asks, sigAsk{a, tp})
		}
		threaded = append(threaded, next...)
		prev = p
	}
}

// threadable reports whether propagate gives the function around the call c the new parameter:
// the call did not get the parameter itself or a value of its own of the type (it got a stated
// alternative after the first, or the pack's fallback), and the function can take it. A function
// nothing in the workspace calls takes a stated one: the asker said what callers with none pass,
// and the levels say which callers are meant; where the pack's placeholder was passed it keeps
// it, as a runtime may call it by name.
func (p *sigPlan) threadable(c sigChoice) bool {
	stated := c.how > 0 && !c.local
	return (stated || c.how == howFallback) && (c.fixed == "" || c.uncalled && stated) && !c.inPlan && c.encl != ""
}

// readsLocal reports whether the argument a, chosen at the call at site, reads a name the call's
// own scope declares (a parameter or variable of the function around it), other than the old
// parameters' names, which stand for what the call passed: then the caller had a value of its own.
func readsLocal(a string, site sigCallSite, olds []string) bool {
	if !site.scoped {
		return false
	}
	locals := lastByName(site.scope)
	for _, n := range freeNames(a, nil) {
		if _, ok := locals[n.name]; ok && !slices.Contains(olds, n.name) {
			return true
		}
	}
	return false
}

// threadParams is the list a function threaded through gets: the new parameters the asked list
// declares (with what calls pass), around its own old ones ("..."): those before the first old
// one first, the rest after.
func threadParams(params []string) []string {
	var before, after []string
	seenOld := false
	for _, s := range params {
		decl, _, has := strings.Cut(s, sigSpecSep)
		decl = strings.TrimSpace(decl)
		isNew := has || strings.ContainsAny(decl, " :")
		switch {
		case strings.TrimSpace(s) == sigRest:
			seenOld = true
		case !isNew:
			seenOld = true
		case seenOld:
			after = append(after, s)
		default:
			before = append(before, s)
		}
	}
	return append(append(before, sigRest), after...)
}

// planAsks computes the change of each asked function's parameters to its list.
//
// With propagate, each new parameter's own name is its first alternative: a call inside a
// function the change gives it passes it on.
func planAsks(g *graph.Graph, root string, asks []sigAsk, built func(p string) bool, rules func(id string) *protocol.RefactorRules, propagate bool, form callform.Form) (*sigPlan, error) {
	sc := newSigScope(root)
	var addrs []string
	for _, a := range asks {
		addrs = append(addrs, a.address)
	}
	p := &sigPlan{address: strings.Join(addrs, ", "), root: root, edits: map[string][]Edit{}, uses: map[string]map[string]int{},
		siblings: map[string]map[string]int{}, g: g, sc: sc, rules: rules, form: form}
	if p.rules == nil {
		p.rules = func(string) *protocol.RefactorRules { return nil }
	}
	seen := map[string]bool{}
	for _, a := range asks {
		t, err := resolveTarget(g, sc, root, a.address, seen, rules != nil, p.rules, form)
		if err != nil {
			return nil, err
		}
		if t == nil {
			p.with = append(p.with, a.address)
			continue
		}
		t.params = a.params
		p.targets = append(p.targets, t)
		p.family = append(p.family, t.family...)
	}
	if len(p.targets) == 0 {
		return nil, refuse("Nothing was edited: address names no function.")
	}
	p.primary = p.targets[0].primary
	for _, n := range p.family {
		for _, m := range overloads(g, n) {
			if !slices.ContainsFunc(p.family, func(f graph.Node) bool { return f.ID == m.ID }) {
				p.siblings[m.ID] = boundUses(g, m)
			}
		}
	}

	// Each file's declarations and uses, by name offset, with the target they are of.
	type tagged struct {
		t int
		e graph.Edge
	}
	type fileWork struct {
		decls []tagged // the name of each declaration
		uses  []tagged
	}
	work := map[string]*fileWork{}
	get := func(path string) *fileWork {
		if work[path] == nil {
			work[path] = &fileWork{}
		}
		return work[path]
	}
	var blind []string
	primaryDecl := make([]graph.Edge, len(p.targets))
	for ti, t := range p.targets {
		for _, n := range t.family {
			ds := declSpans(g, n)
			if len(ds) == 0 {
				return nil, refuse("Nothing was edited: the facts give no position for %s's declaration.", n.Label())
			}
			if n.ID == t.primary.ID {
				primaryDecl[ti] = ds[0]
			}
			for _, d := range ds {
				if !exactFile(g, d.File) {
					blind = append(blind, d.File)
				}
				get(d.File).decls = append(get(d.File).decls, tagged{ti, d})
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
				get(oc.File).uses = append(get(oc.File).uses, tagged{ti, oc})
			}
		}
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		return nil, refuse("Nothing was edited: %d file%s that may use %s %s no exact facts for %s content (%s): it did not compile, or changed since the build. Fix or build it, then ask again.",
			len(blind), plural(len(blind)), p.address, map[bool]string{true: "has", false: "have"}[len(blind) == 1], map[bool]string{true: "its", false: "their"}[len(blind) == 1], strings.Join(firstN(blind, 5), ", "))
	}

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
			return nil, refuse("Nothing was edited: %s uses %s, and jkd does not read the parameter and argument lists of that file's language yet; change it by hand.", path, p.address)
		}
	}
	type read struct {
		lists []syntactic.ParamList
		calls []syntactic.Call
		decls []tagged
		uses  []tagged
	}
	reads := map[string]read{}
	for _, path := range paths {
		w := work[path]
		src := srcs[path]
		starts := lineStarts(src)
		var dOff, uOff []int
		for _, d := range w.decls {
			o, _ := offsetOf(src, starts, d.e.Span.Start)
			dOff = append(dOff, o)
			t := p.targets[d.t]
			if t.decls == nil {
				t.decls = map[string][]int{}
			}
			t.decls[path] = append(t.decls[path], o)
		}
		for _, u := range w.uses {
			o, _ := offsetOf(src, starts, u.e.Span.Start)
			uOff = append(uOff, o)
		}
		lists, calls, err := syntactic.SignatureSyntax(path, src, dOff, uOff)
		if err != nil {
			return nil, refuse("Nothing was edited: %s was not read whole: %v.", path, err)
		}
		reads[path] = read{lists, calls, w.decls, w.uses}
	}

	// Each target's primary declaration's list says what each item of params is.
	for ti, t := range p.targets {
		pr := reads[primaryDecl[ti].File]
		for i, d := range pr.decls {
			if d.t == ti && d.e.Span == primaryDecl[ti].Span {
				t.old = pr.lists[i]
			}
		}
		if !t.old.Found {
			return nil, refuse("Nothing was edited: %s: %s.", t.address, t.old.Why)
		}
		path := primaryDecl[ti].File
		t.primaryFile = path
		shown := t.address
		if t.read != "" {
			shown = t.read
		}
		o := &sigParams{address: shown, ask: p.address, path: path, items: t.old.Items, form: p.form}
		for i, prm := range t.old.Items {
			text := prm.Decl
			if text == "" {
				text = string(srcs[path][prm.Start:prm.End])
			}
			o.texts = append(o.texts, text)
			name, elsewhere := prm.Name, false
			if name == "_" {
				name = ""
			}
			if name == "" && prm.Pattern == (syntactic.Range{}) {
				// Written as its type alone: the name the other declarations give it, when they
				// agree on one.
				for _, q := range paths {
					for j, l := range reads[q].lists {
						if reads[q].decls[j].t == ti && l.Found && len(l.Items) == len(t.old.Items) {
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
				pat = string(srcs[path][prm.Pattern.Start:prm.Pattern.End])
			}
			o.pats = append(o.pats, fold(pat))
			o.types = append(o.types, string(srcs[path][prm.Type.Start:prm.Type.End]))
			o.patTexts = append(o.patTexts, pat)
		}
		t.o = o
		t.names = o.names
		t.olds = o.texts
	}
	for _, path := range paths {
		sc.learn(path, srcs[path])
	}
	for _, t := range p.targets {
		items, err := parseSigItems(t.params, t.o, p.placeholder(t, sc))
		if err != nil {
			if len(p.targets) > 1 {
				if ref, ok := err.(*refusal); ok {
					return nil, refuse("%s\n(The list is each function's: %s.)", ref.msg, p.address)
				}
			}
			return nil, err
		}
		if propagate {
			for i, it := range items {
				if it.from < 0 && it.d.Name != "" && it.hasArg && !it.own && it.alts[0] != it.d.Name {
					items[i].alts = append([]string{it.d.Name}, it.alts...)
				}
			}
		}
		t.items = items
	}

	// The edits, a file at a time: calls innermost first (an argument holding another call is
	// rewritten with that call's edits in it), then the declarations.
	var unseen []sigUnseen
	for _, path := range paths {
		rd := reads[path]
		src := srcs[path]
		fe := &fileEdits{src: src}
		type call struct {
			c syntactic.Call
			u tagged
		}
		var calls, docs []call
		for i, c := range rd.calls {
			switch c.Kind {
			case syntactic.UseNamed:
				p.named++
			case syntactic.UseDoc:
				docs = append(docs, call{c, rd.uses[i]})
			case syntactic.UseValue:
				site := sigSite{path: path, line: rd.uses[i].e.Span.Start.Line, why: c.Why}
				if c.Fixed && !p.targets[rd.uses[i].t].keepsPlaces() {
					p.fixed = append(p.fixed, site)
					continue
				}
				p.notDone = append(p.notDone, site)
			default:
				calls = append(calls, call{c, rd.uses[i]})
			}
		}
		slices.SortStableFunc(calls, func(a, b call) int { return (a.c.Close - a.c.Open) - (b.c.Close - b.c.Open) })
		if !syntactic.Generated(src) {
			for _, d := range rd.decls {
				p.unplaceholder(path, src, d.t, d.e, fe)
			}
		}
		for _, c := range calls {
			t := p.targets[c.u.t]
			site := p.siteOf(path, src, c.c, c.u.e.Span.Start.Line)
			args, why, miss := p.newArgs(c.u.t, t.old, c.c, fe.text, site)
			if miss != nil {
				unseen = append(unseen, *miss)
				continue
			}
			if why != "" {
				p.notDone = append(p.notDone, sigSite{path: path, line: c.u.e.Span.Start.Line, why: why})
				continue
			}
			var ranges []syntactic.Range
			for _, a := range c.c.Args {
				ranges = append(ranges, a.Range)
			}
			if fe.list(ranges, c.c.Open, c.c.Close, c.c.Open, args, false, false) {
				p.calls++
			}
		}
		for _, d := range docs {
			texts := p.docTypes(p.targets[d.u.t], d.c, fe.text, path)
			if texts == nil {
				p.notDone = append(p.notDone, sigSite{path: path, line: d.u.e.Span.Start.Line, why: "a documentation link naming parameter types the new list does not write"})
				continue
			}
			var ranges []syntactic.Range
			for _, a := range d.c.Args {
				ranges = append(ranges, a.Range)
			}
			if fe.list(ranges, d.c.Open, d.c.Close, d.c.Open, texts, false, false) {
				p.docs++
			}
		}
		for i, l := range rd.lists {
			d := rd.decls[i]
			t := p.targets[d.t]
			if !l.Found {
				return nil, refuse("Nothing was edited: %s:%d: %s.", path, d.e.Span.Start.Line, l.Why)
			}
			if l.Unnamed != "" {
				p.unnamed = append(p.unnamed, sigSite{path: path, line: d.e.Span.Start.Line, why: l.Unnamed})
			}
			texts, names, types, err := p.newDecl(t, l, func(prm syntactic.Param) string {
				if prm.Decl != "" {
					return prm.Decl
				}
				return fe.text(prm.Range)
			}, func(r syntactic.Range) string { return string(src[r.Start:r.End]) }, path, d.e.Span.Start.Line)
			if err != nil {
				return nil, err
			}
			if syntactic.Generated(src) {
				o, _ := offsetOf(src, lineStarts(src), d.e.Span.Start)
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
			}
		}
		if len(unseen) > 0 {
			continue // refused below: no edit is needed for that
		}
		if err := p.fixImports(path, src, fe, sc); err != nil {
			return nil, err
		}
		if es := fe.edits(path); len(es) > 0 {
			p.edits[path] = es
		}
	}
	if len(p.fixed) > 0 {
		return nil, p.fixedRefusal()
	}
	if len(unseen) > 0 {
		return nil, p.unseenRefusal(p.targets[unseen[0].t].params, unseen)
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
		msg := fmt.Sprintf("Nothing was edited: %s already declares these parameters, and no call passes other arguments.", p.address)
		if len(p.notDone) > 0 {
			msg += "\n" + strings.Join(p.notDoneLines("Not edited"), "\n")
		}
		return nil, refuse("%s", msg)
	}
	return p, nil
}

// resolveTarget finds the function address names and its family (every override up and down,
// within the workspace, and generated implementations no fact links); nil when seen holds it
// already (another address's family). check says rules must allow the language.
func resolveTarget(g *graph.Graph, sc *sigScope, root, address string, seen map[string]bool, check bool, rules func(string) *protocol.RefactorRules, form callform.Form) (*sigTarget, error) {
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
		what := "a constructor"
		if owner, ok := g.Node(primary.Parent); ok && owner.Subkind != "" {
			what = "the constructor of a " + owner.Subkind
		}
		return nil, refuse("Nothing was edited: %s is %s, and jkd changes the parameters of functions and methods only: a constructor is also called where its name is not written (a subclass's constructor, an enum constant, a record's header). Change it by hand at each use:\nTry: %s", address, what, form.Usages(address))
	default:
		return nil, refuse("Nothing was edited: %s is a %s, not a function or method.", address, primary.Kind)
	}
	if check {
		if r := rules(primary.ID); r == nil || !r.Signatures {
			return nil, refuse("Nothing was edited: jkd does not change the parameters of %s's language yet; change it by hand.", address)
		}
	}
	if seen[primary.ID] {
		return nil, nil
	}
	t := &sigTarget{address: address, read: readAs, primary: primary}
	seen[primary.ID] = true
	t.family = []graph.Node{primary}
	for i := 0; i < len(t.family); i++ {
		id := t.family[i].ID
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
			t.family = append(t.family, n)
		}
		if i == len(t.family)-1 {
			// Generated implementations no fact links (a mock in a package that does not import
			// the interface's), and then their own overrides.
			t.family = append(t.family, generatedImpls(g, root, t.family, seen)...)
		}
	}
	return t, nil
}

// newDecl is the new list's items' texts at declaration l, whose own parameters' texts text
// gives (raw reads the file): a kept parameter keeps the text it has there; a declared one is
// written under the name this declaration gives the parameter it replaces, and as its type alone
// in a list of types alone. names and types are the new list's names and types there (nil when
// one has none), what a generated body forwarding the parameters passes on.
func (p *sigPlan) newDecl(t *sigTarget, l syntactic.ParamList, text func(syntactic.Param) string, raw func(syntactic.Range) string, path string, line int) (texts, names, types []string, err error) {
	old := t.old
	if len(l.Items) != len(old.Items) {
		return nil, nil, nil, refuse("Nothing was edited: %s:%d declares %d parameters where %s declares %d; change them by hand.", path, line, len(l.Items), t.address, len(old.Items))
	}
	typesOnly := len(l.Items) > 0
	for _, it := range l.Items {
		typesOnly = typesOnly && it.Pattern == (syntactic.Range{})
	}
	for _, it := range t.items {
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
			if l.Modifiers != "" && !typesOnly && !slices.Contains(strings.Fields(t), l.Modifiers) {
				// Every parameter here writes it (final): the new one too.
				t = l.Modifiers + " " + t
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

// newArgs is a call's new arguments, or why the call is not edited, or the argument it sees
// nothing to pass for (miss). argText is an argument's text with the edits inside it already
// made; site is what the call sees.
func (p *sigPlan) newArgs(ti int, old syntactic.ParamList, c syntactic.Call, argText func(syntactic.Range) string, site sigCallSite) ([]string, string, *sigUnseen) {
	t := p.targets[ti]
	n := len(old.Items)
	variadic := n > 0 && old.Items[n-1].Variadic
	// What the call passed for each old parameter: nil when nothing.
	passed := make([][]syntactic.Arg, n)
	for i, a := range c.Args {
		k := i
		if k >= n {
			if !variadic {
				return nil, "passes more arguments than it declares", nil
			}
			k = n - 1
		}
		if a.Spread && !old.Items[k].Variadic {
			return nil, "spreads a list into its parameters", nil
		}
		passed[k] = append(passed[k], a)
	}
	name := func(i int) string {
		if t.names[i] != "" {
			return t.names[i]
		}
		return "parameter " + strconv.Itoa(i+1)
	}
	type slot struct {
		text   string
		absent bool
		why    string
	}
	var out []slot
	var chosen []sigChoice
	for k, it := range t.items {
		if !it.hasArg {
			as := passed[it.from]
			if it.reshape {
				var texts []string
				for _, a := range as {
					texts = append(texts, argText(a.Range))
				}
				switch {
				case old.Items[it.from].Variadic:
					l := syntactic.ListOf(site.path, t.o.types[it.from], texts)
					if l == "" {
						return nil, listWhy(as, name(it.from)), nil
					}
					out = append(out, slot{text: l})
				case len(as) == 0:
					out = append(out, slot{absent: true, why: name(it.from)})
				default:
					out = append(out, slot{text: syntactic.SpreadOf(site.path, texts[0])})
				}
				continue
			}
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
		arg, how, ok := p.choose(t, it, site)
		if !ok {
			return nil, "", &sigUnseen{t: ti, item: it, path: site.path, line: site.line, encl: site.enclLabel}
		}
		chosen = append(chosen, sigChoice{t: ti, item: k, text: arg, how: how, path: site.path, line: site.line,
			encl: site.enclLabel, entry: site.entry, inPlan: site.inPlan >= 0, fixed: site.fixed, uncalled: site.uncalled, local: readsLocal(arg, site, t.names)})
		if r := restAlone(arg, t.names, old); r >= 0 && !it.variadic {
			// The rest parameter's arguments, alone where one value goes: them as one list.
			var texts []string
			for _, a := range passed[r] {
				texts = append(texts, argText(a.Range))
			}
			l := syntactic.ListOf(site.path, t.o.types[r], texts)
			if l == "" {
				return nil, listWhy(passed[r], t.names[r]), nil
			}
			out = append(out, slot{text: l})
			continue
		}
		vals := map[string]sigVal{}
		for i, prm := range old.Items {
			if t.names[i] == "" {
				continue
			}
			v := sigVal{variadic: prm.Variadic}
			for _, a := range passed[i] {
				v.args = append(v.args, argText(a.Range))
				v.spread = v.spread || a.Spread
			}
			v.absent = len(passed[i]) == 0 && !prm.Variadic
			vals[t.names[i]] = v
		}
		text, why := substitute(arg, vals)
		if why != "" {
			return nil, why, nil
		}
		out = append(out, slot{text: text})
	}
	for len(out) > 0 && out[len(out)-1].absent {
		out = out[:len(out)-1]
	}
	texts := make([]string, len(out))
	for i, s := range out {
		if s.absent {
			return nil, "passes no argument for " + s.why + " but passes one after it", nil
		}
		texts[i] = s.text
	}
	p.choices = append(p.choices, chosen...)
	return texts, "", nil
}

// listWhy is why a call passing as for the rest parameter named name is not edited where its
// list is asked for: it spreads one; its one argument may be the list itself (an array passed
// where the rest of the arguments go) as well as one value of it; or no list of its type is
// written (an array of a type variable).
func listWhy(as []syntactic.Arg, name string) string {
	switch {
	case slices.ContainsFunc(as, func(a syntactic.Arg) bool { return a.Spread }):
		return "spreads a list into " + name
	case len(as) == 1:
		return "passes one argument for " + name + ", which may be its list or one value of it"
	}
	return "passes arguments for " + name + ", whose list of its type cannot be written"
}

// restAlone is the old rest parameter the argument a is, alone ("xs", "...xs" or "xs..."), or
// -1: where a parameter that takes one value is passed it, a call passes the list of what it
// passed there, its one meaning.
func restAlone(a string, names []string, old syntactic.ParamList) int {
	a = strings.TrimSpace(a)
	bare := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(a, "..."), "..."))
	for i, prm := range old.Items {
		if prm.Variadic && names[i] != "" && names[i] == bare {
			return i
		}
	}
	return -1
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
// (under the id its new parameters give it, where its language's ids name them) and used, in each
// file, as many times as before; its overloads keep their uses.
func (p *sigPlan) prove(g *graph.Graph) (bool, string) {
	for id, want := range p.siblings {
		n, ok := g.Node(id)
		if !ok || !n.Declared() {
			return false, label(id) + ", an overload the change leaves, is no longer declared"
		}
		if got := boundUses(g, n); !maps.Equal(got, want) {
			return false, label(id) + ", an overload the change leaves, has other uses after it"
		}
	}
	for _, n := range p.family {
		now, ok := p.after(g, n)
		if !ok {
			return false, label(n.ID) + " is no longer declared"
		}
		got := boundUses(g, now)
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

func (p *sigPlan) summaryLines(edited []string) []string {
	var heads []string
	for _, t := range p.targets {
		if slices.Contains(p.threaded, t.address) && len(p.threaded) > threadedShown {
			continue // counted in the threading line below
		}
		var texts []string
		for _, it := range t.items {
			x := it.decl
			if x == "" && it.from >= 0 && it.from < len(t.olds) {
				x = t.olds[it.from]
			}
			texts = append(texts, strings.Join(strings.Fields(x), " "))
		}
		addr := t.address
		if t.read != "" {
			addr += " (" + t.read + ")"
		}
		heads = append(heads, fmt.Sprintf("%s to (%s)", addr, clip(strings.Join(texts, ", "), 160)))
	}
	docs := ""
	if p.docs > 0 {
		docs = fmt.Sprintf(", %d documentation link%s", p.docs, plural(p.docs))
	}
	out := []string{fmt.Sprintf("Changed the parameters of %s: %d declaration%s%s and %d call%s in %d file%s.",
		strings.Join(heads, "; "), p.decls, plural(p.decls), docs, p.calls, plural(p.calls), len(p.edits), plural(len(p.edits)))}
	var also []string
	for _, t := range p.targets {
		for _, n := range t.family[1:] {
			also = append(also, label(n.ID))
		}
	}
	if len(also) > 0 {
		out = append(out, "With "+map[bool]string{true: "it", false: "them"}[len(p.targets) == 1]+" (overrides): "+strings.Join(also, ", ")+".")
	}
	if len(p.with) > 0 {
		out = append(out, fmt.Sprintf("Changed as overrides of the above: %s.", strings.Join(p.with, ", ")))
	}
	for _, t := range p.targets {
		for _, it := range t.items {
			if line := fmt.Sprintf("Read %q as %q, this language's declaration.", it.respelled, it.decl); it.respelled != "" && !slices.Contains(out, line) {
				out = append(out, line)
			}
		}
	}
	out = append(out, edited...)
	if len(p.threaded) > 0 {
		out = append(out, fmt.Sprintf("Threaded through %s: given the new parameters too, as calls in them had none to pass.", p.threadedList()))
		if len(p.uncalled) > 0 {
			out = append(out, fmt.Sprintf("Nothing in the workspace calls %s of them (%s): a caller outside it passes the new parameter now.",
				map[bool]string{true: "one", false: strconv.Itoa(len(p.uncalled))}[len(p.uncalled) == 1], firstNJoined(p.uncalled, 4)))
		}
	}
	if len(p.unplaced) > 0 {
		out = append(out, fmt.Sprintf("Passing the new parameter in place of %s in the functions given it: %s.", p.unplaced[0].text, siteList(p.unplaced, 6)))
	}
	out = append(out, p.choiceLines()...)
	if p.threadStop != "" {
		out = append(out, p.threadStop)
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

// done is the closing line of a kept change: what is left, if anything, and what was not searched.
// What was not run is said with the proof (testsNotRun).
func (p *sigPlan) done() string {
	const unsearched = " Not searched: calls by a name built at run time or through apply/bind, files jk does not read."
	var left []string
	if len(p.notDone) > 0 {
		left = append(left, fmt.Sprintf("the %d use%s under Not done above", len(p.notDone), plural(len(p.notDone))))
	}
	if n := p.fallbacks(); n > 0 {
		left = append(left, fmt.Sprintf("the %d fallback call%s above in functions that could take the parameter (%s gives it them)", n, plural(n), p.form.Propagate(p.levels+1)))
	}
	if len(p.generated) > 0 {
		left = append(left, "regenerating the generated files above")
	}
	if len(left) == 0 {
		return "Nothing is left: the compiler finds every declaration and call it found before, each edited." + unsearched
	}
	return "Left: " + strings.Join(left, "; ") + "." + unsearched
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

// threadedList names the functions threaded through: every one when they are few, else the count
// and the first few (the edited files and a usages question name the rest).
func (p *sigPlan) threadedList() string {
	if len(p.threaded) <= threadedShown {
		return strings.Join(p.threaded, ", ")
	}
	return fmt.Sprintf("%d functions, %d level%s of callers (%s)", len(p.threaded), p.levels, plural(p.levels), firstNJoined(p.threaded, threadedShown))
}

// threadedShown is how many threaded functions an answer names before it counts the rest.
const threadedShown = 8

// provenNames is the functions the proof finds where they were used: each, or past a few
// threaded through, the asked ones and the count of the others.
func (p *sigPlan) provenNames() string {
	if len(p.threaded) <= threadedShown {
		return p.address
	}
	var asked []string
	for _, t := range p.targets {
		if !slices.Contains(p.threaded, t.address) {
			asked = append(asked, t.address)
		}
	}
	return fmt.Sprintf("%s and the %d functions threaded through", strings.Join(asked, ", "), len(p.threaded))
}
