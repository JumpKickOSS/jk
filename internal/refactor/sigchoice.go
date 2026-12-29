package refactor

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// What each call passes for a new parameter: the first of the argument's alternatives whose names
// the call sees, else the pack's value for a caller without one. A value is never chosen by its
// type alone: another value of the type the call sees may mean something else, and would compile.
// A call that gets nothing is listed in the refusal with the call to ask instead.

// sigCallSite is what one call of the change sees.
type sigCallSite struct {
	path string
	src  []byte
	line int
	// scoped: the call's scope was read (scope, and the new parameters a declaration of this change
	// around it gets); else what its file names stands for it (sigScope.sees).
	scoped bool
	scope  []syntactic.Local // outermost first: a later one shadows an earlier one
	// inPlan is the target whose declaration the call is in (it gets the new parameters too), -1.
	inPlan int
	// enclLabel is the function the call is in, by an address the tool takes ("" for none);
	// entry, that a runtime or tool calls it by name, so it keeps its parameters.
	enclLabel string
	entry     bool
	// fixed is why the function the call is in keeps its parameters (it cannot be given the new
	// one so that its callers pass theirs); "" when it can.
	fixed   string
	enclOff int               // the name offset of that function, -1 for none
	imports map[string]string // the file's imports: qualifier to package path
}

// uncalledWhy is why a function nothing in the workspace calls keeps its parameters where
// uncalled=false asks it: its callers are outside it (an exported function, a server's method a
// runtime calls by name, a handler).
// literalWhy is why a call in a function literal keeps the placeholder: the literal may run after
// the function around it returns, so it is not given the function's new parameter.
// implicitWhy is why a method keeps its parameters in a language whose types implement
// interfaces without naming them, called in the workspace or not: it may implement one checked
// only at run time, which the facts cannot rule out (RefactorRules.ImplicitInterfaces).
const (
	uncalledWhy = "nothing in the workspace calls it"
	literalWhy  = "in a function literal"
	implicitWhy = "a method, which may satisfy an interface checked only at run time; the facts cannot show it satisfies none"
)

// familyIDs is id and every declaration it overrides or implements, or that overrides or
// implements it, transitively.
func (p *sigPlan) familyIDs(id string) []string {
	out := []string{id}
	for i := 0; i < len(out); i++ {
		for _, ed := range append(p.g.Outgoing(out[i], graph.RelOverrides), p.g.Incoming(out[i], graph.RelOverrides)...) {
			other := ed.To
			if other == out[i] {
				other = ed.From
			}
			if !slices.Contains(out, other) {
				out = append(out, other)
			}
		}
	}
	return out
}

// sigUnseen is a call that sees nothing to pass for a new parameter.
type sigUnseen struct {
	t          int
	item       sigItem
	path, encl string
	line       int
}

// siteOf is what the call c in the file path (holding src) sees.
func (p *sigPlan) siteOf(path string, src []byte, c syntactic.Call, line int) sigCallSite {
	s := sigCallSite{path: path, src: src, line: line, scoped: c.Scoped, scope: c.Scope, inPlan: -1, enclOff: -1, imports: p.pc.fileImports(path, src)}
	if !c.Scoped || c.Encl < 0 {
		return s
	}
	s.enclOff = c.Encl
	for ti, t := range p.targets {
		if slices.Contains(t.decls[path], c.Encl) {
			s.inPlan = ti
			if !c.InLiteral {
				// A function literal may run after the function returns (a goroutine, a
				// callback): it does not get the function's new parameter.
				s.scope = append(slices.Clone(s.scope), t.newParams()...)
			}
		}
	}
	n, ok := declAt(p.g, path, src, c.Encl)
	if !ok {
		return s
	}
	addr, resolved := shortAddress(p.g, n)
	s.enclLabel = addr
	r := p.rules(n.ID)
	if r != nil {
		s.entry = slices.ContainsFunc(r.Entry, func(pat string) bool { return globMatch(pat, n.Name) })
	}
	by := query.CalledBy(p.g, n)
	switch annotated := frameworkAnnotations(p.g, n, r); {
	case by != "":
		s.entry = true
		s.fixed = by + " calls it"
	case s.entry:
		s.fixed = "called by name"
	case len(annotated) > 0:
		s.entry = true
		s.fixed = "annotated @" + annotated[0] + ", which may make a framework call it"
	case syntactic.Generated(src):
		s.fixed = "generated"
	case !resolved:
		s.fixed = "no address names it alone"
	case c.InLiteral:
		s.fixed = literalWhy
	default:
		// Calls of it and of what it overrides or implements (a call through an interface reaches
		// it), all in the workspace: a family one of whose members is outside it is refused whole
		// (resolveTarget).
		calls, values := 0, 0
		family := p.familyIDs(n.ID)
		var outside []string
		for _, id := range family {
			if m, ok := p.g.Node(id); !ok || !m.Declared() {
				outside = append(outside, id)
			}
		}
		for _, id := range family {
			for _, oc := range p.g.Occurrences(id) {
				if oc.Grade != graph.Bound {
					continue
				}
				switch oc.Rel {
				case graph.RelCall:
					calls++
				case graph.RelReference, graph.RelRead, graph.RelWrite:
					values++
				}
			}
		}
		switch {
		case len(outside) > 0:
			// Its family is not all in the workspace: what is outside cannot change with it.
			s.fixed = "it overrides or implements " + query.OutsideLabels(outside) + ", which " + isAre(len(outside)) + " outside the workspace"
		case values > 0:
			s.fixed = "passed as a value: what it is passed to fixes its parameters"
		case n.Kind == graph.KindMethod && r != nil && r.ImplicitInterfaces:
			s.fixed = implicitWhy
		case calls == 0:
			s.fixed = uncalledWhy
		}
	}
	return s
}

// declAt is the declaration whose name is at the offset off of the file path holding src.
func declAt(g *graph.Graph, path string, src []byte, off int) (graph.Node, bool) {
	pos := posOf(lineStarts(src), off)
	for _, n := range g.FileDecls(path) {
		if n.Span.Start == pos {
			return n, true
		}
	}
	return graph.Node{}, false
}

// shortAddress is the shortest address of n the tools resolve to n alone: its display without the
// parentheses, from its last package name on, else whole; resolved is false when none resolves to
// it alone (the address is then the shortest, for the answer only).
func shortAddress(g *graph.Graph, n graph.Node) (string, bool) {
	d := strings.TrimSuffix(n.Label(), "()")
	var cands []string
	if i := strings.LastIndex(d, "/"); i >= 0 {
		cands = append(cands, d[i+1:])
	} else if n.File != "" {
		cands = append(cands, path.Base(path.Dir(n.File))+"."+d)
	}
	cands = append(cands, d)
	for _, c := range cands {
		if ns, _ := query.Resolve(g, c); len(ns) == 1 && ns[0].ID == n.ID {
			return c, true
		}
	}
	return cands[0], false
}

// choose is what the call at site passes for the target t's item it: the text (old names not yet
// replaced) and how it was chosen (the alternative's index or howFallback); ok is false
// when the call sees nothing to pass.
func (p *sigPlan) choose(t *sigTarget, it sigItem, site sigCallSite) (string, int, bool) {
	olds := map[string]bool{}
	for i, n := range t.names {
		if n != "" && !(it.declared && i == it.from) {
			olds[n] = true
		}
	}
	if site.inPlan >= 0 && p.targets[site.inPlan].threaded && it.isNew() && it.d.Name != "" {
		// In a function this change threads the parameter through, the call passes it: the name
		// is the new parameter there (the function declared and read no other, pc.clash).
		if _, ok := lastByName(site.scope)[it.d.Name]; ok {
			return it.d.Name, howThreaded, true
		}
	}
	for k, a := range it.alts {
		if p.seesAll(site, a, olds) {
			return a, k, true
		}
	}
	if fb := p.fallback(t, it); fb != "" && p.seesAll(site, fb, olds) {
		return fb, howFallback, true
	}
	return "", 0, false
}

// seesAll reports whether the call at site sees every name the argument a reads (olds are the old
// parameters' names, which a call passes). It reads names, not types: a value of another type
// than the parameter's fails the compile that proves the change.
func (p *sigPlan) seesAll(site sigCallSite, a string, olds map[string]bool) bool {
	for _, n := range freeNamesIn(site.path, a, olds) {
		if !p.visible(site, n) {
			return false
		}
	}
	return true
}

// visible reports whether the call at site sees n.
func (p *sigPlan) visible(site sigCallSite, n freeName) bool {
	if syntactic.Global(site.path, n.name) {
		return true
	}
	if !site.scoped {
		return p.sc.sees(site.path, site.src, n)
	}
	if _, ok := lastByName(site.scope)[n.name]; ok {
		return true
	}
	if p.sc.top(site.path, site.src)[n.name] {
		return true
	}
	if !syntactic.Qualified(site.path) && p.sc.fileNames(site.path, site.src)[n.name] {
		// A module's names it does not declare are ambient (declared elsewhere, for every file):
		// a name the file writes is one it can see.
		return true
	}
	if _, ok := site.imports[n.name]; ok {
		return true
	}
	return n.qual && len(p.sc.resolve(n.name)) == 1
}

// lastByName is scope by name, the innermost declaration of each.
func lastByName(scope []syntactic.Local) map[string]string {
	out := map[string]string{}
	for _, l := range scope {
		out[l.Name] = l.Type
	}
	return out
}

var bareNameRE = regexp.MustCompile(`^[\p{L}_$][\p{L}\p{Nd}_$]*$`)

func isBareName(s string) bool { return bareNameRE.MatchString(strings.TrimSpace(s)) }

var qualTypeRE = regexp.MustCompile(`^([\p{L}_][\p{L}\p{Nd}_]*)\.([\p{L}_][\p{L}\p{Nd}_]*)$`)

// typeKey is a type as written, its qualifier (when qual knows it) read as its package's path:
// how two files' spellings of one type compare.
func typeKey(text string, qual func(string) string) string {
	t := fold(text)
	star := ""
	for strings.HasPrefix(t, "*") {
		star += "*"
		t = t[1:]
	}
	if m := qualTypeRE.FindStringSubmatch(t); m != nil {
		if p := qual(m[1]); p != "" {
			return star + p + "." + m[2]
		}
	}
	return star + t
}

// newTypeKey is the type key of the new parameter it declares, "" when it gives none.
func (p *sigPlan) newTypeKey(it sigItem) string {
	if it.d.Type == "" {
		return ""
	}
	return typeKey(it.d.Type, func(q string) string {
		if ps := p.sc.resolve(q); len(ps) == 1 {
			return ps[0]
		}
		return ""
	})
}

// fallback is what the pack's rules say a call passes for the item's type when its caller has no
// value of it, "" for none.
func (p *sigPlan) fallback(t *sigTarget, it sigItem) string {
	r := p.rules(t.primary.ID)
	if r == nil {
		return ""
	}
	key := p.newTypeKey(it)
	for _, ph := range r.Placeholders {
		if ph.Type == key {
			return ph.Value
		}
	}
	return ""
}

// fallbacks is how many calls got the pack's value in a function that could take the parameter
// itself: those its callers could pass their own to. A call whose function's parameters are fixed
// (an entry point, a value, a literal, nothing calls it) keeps the value, and is not left to do.
func (p *sigPlan) fallbacks() int {
	if p.levels > 0 {
		return 0 // past the levels asked, or kept and named in what is left
	}
	n := 0
	for _, c := range p.choices {
		if c.how == howFallback && c.fixed == "" {
			n++
		}
	}
	return n
}

// choiceLines say, for each new parameter whose calls did not all pass the argument as given,
// which calls passed what: the fallback's calls with the function each is in, and the call that
// gives those functions the parameter too, so their own callers pass theirs.
func (p *sigPlan) choiceLines() []string {
	type group struct {
		spec, name string
		it         sigItem
		cs         []sigChoice
	}
	var gs []*group
	byKey := map[string]*group{}
	for _, c := range p.choices {
		it := p.targets[c.t].items[c.item]
		g := byKey[it.spec]
		if g == nil {
			name := it.d.Name
			if name == "" {
				name = strings.TrimSpace(it.decl)
			}
			g = &group{spec: it.spec, name: name, it: it}
			byKey[it.spec] = g
			gs = append(gs, g)
		}
		g.cs = append(g.cs, c)
	}
	var out []string
	for _, g := range gs {
		if !slices.ContainsFunc(g.cs, func(c sigChoice) bool { return c.how != 0 }) {
			if line := p.statedLine(g.name, g.cs); line != "" {
				out = append(out, line)
			}
			continue
		}
		type bucket struct {
			text, how string
			sites     []sigChoice
		}
		var bs []*bucket
		find := func(text, how string) *bucket {
			for _, b := range bs {
				if b.text == text && b.how == how {
					return b
				}
			}
			b := &bucket{text: text, how: how}
			bs = append(bs, b)
			return b
		}
		threads := slices.ContainsFunc(g.cs, func(c sigChoice) bool { return c.how == howThreaded })
		for _, c := range g.cs {
			how := ""
			switch {
			case c.how == howFallback:
				how = "fallback"
			case c.how > 0, c.how == 0 && threads:
				how = "stated"
			}
			b := find(c.text, how)
			b.sites = append(b.sites, c)
		}
		var parts []string
		var fb *bucket
		for _, b := range bs {
			n := fmt.Sprintf("%s at %d call%s", b.text, len(b.sites), plural(len(b.sites)))
			switch b.how {
			case "fallback":
				fb = b
				n = fmt.Sprintf("%s at %d call%s, where %s (below)", b.text, len(b.sites), plural(len(b.sites)), unseenAlts(g.it.alts))
			case "":
			default:
				n = fmt.Sprintf("%s (%s) at %s", b.text, b.how, callsWhere(b.sites, 4))
			}
			parts = append(parts, n)
		}
		out = append(out, fmt.Sprintf("Passed for %s: %s.", g.name, strings.Join(parts, "; ")))
		if fb == nil {
			continue
		}
		// The fallback's calls by the function they are in (and why it keeps its parameters), in
		// the order of the files.
		sites := slices.Clone(fb.sites)
		slices.SortStableFunc(sites, func(a, b sigChoice) int {
			if c := strings.Compare(a.path, b.path); c != 0 {
				return c
			}
			return a.line - b.line
		})
		var encls []string
		byEncl := map[string][]sigChoice{}
		for _, c := range sites {
			k := c.encl + "\x00" + c.fixed
			if _, ok := byEncl[k]; !ok {
				encls = append(encls, k)
			}
			byEncl[k] = append(byEncl[k], c)
		}
		var thread []string
		for i, k := range encls {
			if i == 8 {
				out = append(out, fmt.Sprintf("  … and %d more function%s.", len(encls)-i, plural(len(encls)-i)))
				break
			}
			cs := byEncl[k]
			encl := cs[0].encl
			where := "outside any named function"
			switch {
			case encl != "" && cs[0].fixed != "":
				where = "in " + encl + " (" + cs[0].fixed + ")"
			case encl != "":
				where = "in " + encl
			}
			out = append(out, "  "+siteList(cs, 6)+" "+where)
		}
		for _, k := range encls {
			cs := byEncl[k]
			if cs[0].encl != "" && cs[0].fixed == "" && !cs[0].inPlan && !slices.Contains(thread, cs[0].encl) {
				thread = append(thread, cs[0].encl)
			}
		}
		if len(thread) > 0 && p.levels <= 0 {
			// The placeholder is the parameter not yet passed: the call that gives those functions
			// it finishes what was asked. With propagate, those it did not reach are past the
			// levels asked (beyondLine) or kept, named with why: no call goes past what was asked.
			out = append(out, fmt.Sprintf("To have the callers of %s pass their own: %s", firstNJoined(thread, 3), p.form.Signature(strings.Join(thread, ", "), []string{g.spec, sigRest})))
		}
	}
	return out
}

// statedLine says, for a new parameter every call of which passes the first value stated (no
// threading asked), what the calls now pass and where it came from, and that propagate threads
// the parameter through the functions around them instead, where any could take it: an answer
// that said only how many calls it changed left agents threading the callers by hand (4 turns on
// one agent bench task, r81). "" for a parameter no call was given a value for.
func (p *sigPlan) statedLine(name string, cs []sigChoice) string {
	if p.levels > 0 || len(cs) == 0 {
		return ""
	}
	var fns []string
	for _, c := range cs {
		if c.encl != "" && c.fixed == "" && !c.inPlan && !slices.Contains(fns, c.encl) {
			fns = append(fns, c.encl)
		}
	}
	split := slices.ContainsFunc(cs, func(c sigChoice) bool { return query.TestPath(c.path) }) &&
		slices.ContainsFunc(cs, func(c sigChoice) bool { return !query.TestPath(c.path) })
	switch {
	case len(fns) == 0:
		return fmt.Sprintf("Passed %s (stated) at %s.", cs[0].text, callsWhere(cs, 2))
	case split:
		return fmt.Sprintf("Passed %s (stated) at %s; %s threads %s through the %s around them instead.", cs[0].text, callsWhere(cs, 2), p.form.Propagate(1), name, count(len(fns), "function"))
	}
	return fmt.Sprintf("Passed %s (stated) at %d call%s in %s; %s threads %s through %s instead.", cs[0].text, len(cs), plural(len(cs)), count(len(fns), "function"), p.form.Propagate(1), name,
		map[bool]string{true: "it", false: "them"}[len(fns) == 1])
}

// callsWhere is how many calls cs are and where, at most max files named: "47 calls: a.ts:3,
// b.ts:9, 27 more files", or, where some are in tests and some not, each part apart, the tests
// last (agents grepped the tests for the calls given a value, to pass them another): "20 calls in
// main sources (a.ts:3, 16 more files) and 27 in tests (test/a.test.ts:21,23, 10 more files)".
// Tests are told from main sources by path, as usages tells its holders (query.TestPath).
func callsWhere(cs []sigChoice, max int) string {
	var mains, tests []sigChoice
	for _, c := range cs {
		if query.TestPath(c.path) {
			tests = append(tests, c)
		} else {
			mains = append(mains, c)
		}
	}
	if len(mains) == 0 || len(tests) == 0 {
		return fmt.Sprintf("%d call%s: %s", len(cs), plural(len(cs)), siteList(cs, max))
	}
	half := (max + 1) / 2
	return fmt.Sprintf("%d call%s in main sources (%s) and %d in tests (%s)", len(mains), plural(len(mains)), siteList(mains, half), len(tests), siteList(tests, half))
}

// unseenAlts says that a call sees none of an argument's alternatives: "ctx is not in scope",
// "none of ctx, c is in scope".
func unseenAlts(alts []string) string {
	if len(alts) == 1 {
		return alts[0] + " is not in scope"
	}
	return "none of " + strings.Join(alts, ", ") + " is in scope"
}

// firstNJoined is the first n of xs joined, with how many more.
func firstNJoined(xs []string, n int) string {
	if len(xs) <= n {
		return strings.Join(xs, ", ")
	}
	return strings.Join(xs[:n], ", ") + fmt.Sprintf(" and %d more", len(xs)-n)
}

// siteList is the calls' places, a file's lines together: "a.go:3,9, b.go:4".
func siteList(cs []sigChoice, max int) string {
	var files []string
	lines := map[string][]int{}
	for _, c := range cs {
		if _, ok := lines[c.path]; !ok {
			files = append(files, c.path)
		}
		lines[c.path] = append(lines[c.path], c.line)
	}
	var parts []string
	for i, f := range files {
		if i == max {
			parts = append(parts, fmt.Sprintf("%d more file%s", len(files)-i, plural(len(files)-i)))
			break
		}
		ls := lines[f]
		slices.Sort(ls)
		var ss []string
		for _, l := range slices.Compact(ls) {
			ss = append(ss, strconv.Itoa(l))
		}
		parts = append(parts, f+":"+strings.Join(ss, ","))
	}
	return strings.Join(parts, ", ")
}

// unseenRefusal refuses a change some calls see nothing to pass for, with the call to ask
// instead: the argument with a last alternative those calls see.
func (p *sigPlan) unseenRefusal(params []string, unseen []sigUnseen) error {
	u := unseen[0]
	var cs []sigChoice
	for _, x := range unseen {
		if x.item.spec == u.item.spec {
			cs = append(cs, sigChoice{path: x.path, line: x.line, encl: x.encl})
		}
	}
	name := u.item.d.Name
	if name == "" {
		name = strings.TrimSpace(u.item.decl)
	}
	var names []string
	for _, n := range freeNamesIn(u.path, strings.Join(u.item.alts, " "), nil) {
		if !slices.Contains(names, n.name) && !syntactic.Global(u.path, n.name) {
			names = append(names, n.name)
		}
	}
	fixed := slices.Clone(params)
	arg := u.item.arg
	if u.item.own {
		arg = name
	}
	// What those calls pass: the type's zero, so that the call offered applies as written; else
	// what only the asker can say, which a call asking with it is refused for (unknownArg).
	last := syntactic.ZeroOf(u.path, u.item.d)
	if last == "" {
		last = unknownArg
	}
	for i, s := range fixed {
		if s == u.item.spec {
			fixed[i] = strings.TrimSpace(u.item.decl) + sigSpecSep + arg + sigElse + last
			break
		}
	}
	var encls []string
	for _, c := range cs {
		if c.encl != "" && !slices.Contains(encls, c.encl) {
			encls = append(encls, c.encl)
		}
	}
	in := ""
	if len(encls) > 0 {
		in = " (in " + firstNJoined(encls, 4) + ")"
	}
	what := "the argument " + strconv.Quote(u.item.arg)
	guess := ""
	o := p.targets[u.t].o
	if len(names) > 0 {
		guess = o.guessLine(names[0])
	}
	next := fmt.Sprintf("Say what they pass after %q, as the last alternative", strings.TrimSpace(sigElse))
	if r := o.unusedRest(params); r >= 0 && len(names) > 0 && guess == "" && !u.item.own && !u.item.d.Variadic {
		// A name no call sees, where the old list has a rest parameter nothing else reads: most
		// likely its arguments, which its own name stands for.
		guess = o.restForm()
		next = "If you meant what calls pass for " + o.names[r]
		for i, s := range fixed {
			if s == strings.TrimSpace(u.item.decl)+sigSpecSep+arg+sigElse+last {
				fixed[i] = strings.TrimSpace(u.item.decl) + sigSpecSep + renameFirst(arg, names[0], o.names[r])
			}
		}
	}
	a := p.pc.asked
	head := fmt.Sprintf("Nothing was edited: %d call%s see%s nothing to pass for %s: %s reads %s, which %s not see: %s%s.%s",
		len(cs), plural(len(cs)), map[bool]string{true: "s", false: ""}[len(cs) == 1], name, what, strings.Join(names, ", "),
		map[bool]string{true: "it does", false: "they do"}[len(cs) == 1], siteList(cs, 6), in, guess)
	if a.levels > 0 {
		// Threading asked: the Try: keeps the asker's value first, so a call that sees it passes
		// it; a call that does not passes the last alternative as written. Neither is a literal
		// first, so neither threads: to thread, the asker states a literal first.
		threads := fmt.Sprintf(" Threading asked: a caller is given the parameter only where its calls get a literal as the first alternative. With %s first, a call that sees it passes it and one that does not passes the last alternative as written, each keeping its parameters; to thread instead, state a literal first.", arg)
		if last == unknownArg {
			return refuse("%s%s Say what the calls that do not see it pass, as the last alternative:\nTry: %s", head, threads,
				p.form.SignatureThreaded(a.address, fixed, a.levels, a.keepUncalled))
		}
		return refuse("%s%s\nTry: %s", head, threads, p.form.SignatureThreaded(a.address, fixed, a.levels, a.keepUncalled))
	}
	return refuse("%s\n%s: %s", head, next, p.form.SignatureThreaded(a.address, fixed, a.levels, a.keepUncalled))
}

// splitAlts is an argument's alternatives, separated by " else " outside quotes and brackets.
func splitAlts(arg string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(arg); i++ {
		c := arg[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(arg) && arg[i] != c; i++ {
				if arg[i] == '\\' {
					i++
				}
			}
		case c == '(' || c == '[' || c == '{':
			depth++
		case c == ')' || c == ']' || c == '}':
			depth--
		case depth == 0 && strings.HasPrefix(arg[i:], sigElse):
			out = append(out, strings.TrimSpace(arg[start:i]))
			start = i + len(sigElse)
			i = start - 1
		}
	}
	return append(out, strings.TrimSpace(arg[start:]))
}

// top is what code in the file p (holding src) sees at its package's or module's top level: the
// top-level names of its directory's files of its language where those share a scope, else its
// own.
func (sc *sigScope) top(p string, src []byte) map[string]bool {
	key := p
	if syntactic.Qualified(p) {
		key = path.Dir(p) + "/*" + path.Ext(p)
	}
	if ns, ok := sc.tops[key]; ok {
		return ns
	}
	ns := map[string]bool{}
	if !syntactic.Qualified(p) {
		ns = syntactic.TopNames(p, src)
	} else {
		dir := path.Dir(p)
		ents, _ := os.ReadDir(filepath.Join(sc.root, filepath.FromSlash(dir)))
		for _, e := range ents {
			q := path.Join(dir, e.Name())
			if e.IsDir() || path.Ext(q) != path.Ext(p) {
				continue
			}
			b := src
			if q != p {
				b, _ = os.ReadFile(filepath.Join(sc.root, filepath.FromSlash(q)))
			}
			for k := range syntactic.TopNames(q, b) {
				ns[k] = true
			}
		}
	}
	sc.tops[key] = ns
	return ns
}

// placeholder is fallback for the target t's new parameters, by their declaration.
func (p *sigPlan) placeholder(t *sigTarget, _ *sigScope) func(syntactic.ParamDecl) string {
	return func(d syntactic.ParamDecl) string { return p.fallback(t, sigItem{d: d}) }
}

// targetCall is a call of one of the change's targets (its index), as the file's syntax reads it.
type targetCall struct {
	c syntactic.Call
	t int
}

// unplaceholder makes the body of the target ti's declaration (named at the edge d) in the file
// path pass each new parameter where a call in it of a function this change changes passed the
// pack's placeholder for the parameter's type as that function's argument: the placeholder stood
// for a value the function did not have yet. Only such an argument, found by its syntax node and
// whole, is replaced; a string's text, another function's argument and a function literal's
// calls (which may run after the function returns) are left as they are.
func (p *sigPlan) unplaceholder(path string, src []byte, ti int, d graph.Edge, fe *fileEdits, calls []targetCall) {
	t := p.targets[ti]
	starts := lineStarts(src)
	off, ok := offsetOf(src, starts, d.Span.Start)
	if !ok {
		return
	}
	body, lits, ok := syntactic.FuncBody(path, src, off)
	if !ok {
		return
	}
	for _, it := range t.items {
		if !it.isNew() || it.d.Name == "" {
			continue
		}
		fb := p.fallback(t, it)
		if fb == "" {
			continue
		}
		for _, tc := range calls {
			if tc.c.Open < body.Start || tc.c.Close > body.End ||
				slices.ContainsFunc(lits, func(r syntactic.Range) bool { return r.Start <= tc.c.Open && tc.c.Open < r.End }) {
				continue
			}
			callee := p.targets[tc.t]
			for _, cit := range callee.items {
				if !cit.isNew() || cit.from < 0 || cit.from >= len(tc.c.Args) || p.fallback(callee, cit) != fb {
					continue
				}
				a := tc.c.Args[cit.from].Range
				if strings.TrimSpace(string(src[a.Start:a.End])) != fb {
					continue
				}
				fe.add(a.Start, a.End, it.d.Name)
				p.unplaced = append(p.unplaced, sigChoice{t: ti, path: path, line: posOf(starts, a.Start).Line, text: fb})
			}
		}
	}
}
