package refactor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/callform"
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
// change gives that function, the package's or module's names, an importable package); else the
// value the language's pack gives for a type whose caller has none (Go's context.TODO() for context.Context: what the call did before, the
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
	// none: each call passes the parameter's name where it sees it, else that one.
	own bool
	// declared: an old parameter the list states as new (its declaration, with what calls pass)
	// that the function declares already, by that name and type at that place (a hand edit): its
	// declaration is kept as it is, a call passing nothing there is given what was stated (and its
	// function threaded as for a new one), and a call passing anything is left as it is.
	declared bool
	// elided is the argument as asked where it was an elision ("[...]", "/* same */"), read as
	// what the calls passed for the old parameter.
	elided string
}

// isNew reports whether the item is a new parameter: declared anew, or stated as new where the
// function declares it already.
func (it sigItem) isNew() bool { return it.from < 0 || it.declared }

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
	// params is the new list asked of it; threaded, that propagate gives it the new parameters
	// (not asked by name): a call in it passes them on.
	params   []string
	threaded bool
	// changed: its declarations' lists were edited (not when it declares every parameter as asked
	// already, and only its calls change).
	changed bool
}

// newParams is the parameters the target's new list declares anew under a name, as a call inside
// one of its declarations sees them.
func (t *sigTarget) newParams() []syntactic.Local {
	var out []syntactic.Local
	for _, it := range t.items {
		if it.isNew() && it.d.Name != "" {
			out = append(out, syntactic.Local{Name: it.d.Name, Type: it.d.Type})
		}
	}
	return out
}

// sigChoice is what one call got for a new parameter's argument.
type sigChoice struct {
	t, item int    // the target and its item
	text    string // the argument chosen, before the old names were replaced
	how     int    // the stated alternative's index, or howFallback or howThreaded
	path    string
	line    int
	encl    string // the function the call is in, by its address; "" for none
	entry   bool   // that function is one a runtime or tool calls by name: it keeps its parameters
	inPlan  bool   // that function is changed by this call too
	fixed   string // why that function keeps its parameters ("" when it can take the new one)
	// literal: the argument is a literal by the syntax tree (syntactic.Literal), so a caller of
	// the function around the call passing it means what the call passed (propagate).
	literal bool
	enclOff int // the name offset of the function the call is in, in path; -1 for none
}

const (
	howFallback = -2 // the pack's value for a caller without one
	// howThreaded: the new parameter itself, in a function this change threaded it through.
	howThreaded = -3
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
	// threaded is the functions given the new parameters beyond the ones asked (propagate); kept,
	// those whose calls passed what was stated and that keep their parameters, with why; beyond,
	// those the levels asked did not reach that could take it; unplaced, the places where a
	// function given the parameter now passes it in place of the pack's placeholder.
	threaded []string
	kept     []sigKept
	beyond   []string
	levels   int // how many levels of callers propagate asked for (0: none)
	// keepUncalled: functions nothing in the workspace calls keep their parameters (uncalled=false);
	// exposed, those threaded, whose callers outside the workspace must now pass the new parameters.
	keepUncalled bool
	exposed      []sigExposed
	// stillPassing is, by a dropped parameter's name, the functions whose calls passed their own
	// parameter of that name: they still declare it, and their callers still pass it.
	stillPassing map[string][]string
	// evals is the arguments that may do something when evaluated and that the calls now evaluate
	// another number of times than the once they did: their parameter is gone, or its name stands
	// more than once in a new argument.
	evals    []sigEval
	unplaced []sigChoice
	// namesakes is, by id, the uses in each file the change edits of every declaration named as a
	// new parameter: the proof holds them, so a new parameter that took the place of a name a
	// function read (a module's variable) fails it.
	namesakes map[string]map[string]int
	g         *graph.Graph
	// rec is where a kept change's answer puts the names it cuts (nil: it cuts none).
	rec   *record
	sc    *sigScope
	pc    *planCache
	rules func(id string) *protocol.RefactorRules
}

// signature is the signature tool: build, plan from exact facts, write with an undo record,
// build again, prove the compiler finds the function where it was, and run the edited members'
// tests when asked. Any failure after the write undoes every file.
func (e *call) signature(ctx context.Context, r tools.RefactorRequest) (string, error) {
	start := time.Now()
	if len(r.Params) == 0 {
		return "", refuse("Nothing was edited: params lists the new parameters in order (an empty list is [\"\"]).")
	}
	v, sc, err := e.exactView(ctx, r, "")
	if err != nil {
		var ref *refusal
		if errors.As(err, &ref) && strings.HasPrefix(ref.msg, notBuildingWhy) {
			// A parameter added by hand first (declared, or read in the body before it is) leaves
			// the workspace uncompiled, which gives no exact facts to plan from.
			return "", refuse("%s\nIf a parameter added by hand broke it (declared, or read in the body first), undo that edit and ask this call, then use the parameter: a workspace that does not compile gives no exact facts to change it by.\nTry: %s",
				ref.msg, callform.Of(ctx).SignatureThreaded(r.Address, r.Params, r.Propagate, r.KeepUncalled))
		}
		return "", err
	}
	p, err := planThreaded(ctx, v.Graph, v.Root, r.Address, r.Params, builtMembers(v), func(id string) *protocol.RefactorRules {
		return rulesFor(v.Refactor, id)
	}, r.Propagate, r.KeepUncalled, callform.Of(ctx))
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
			return proof{ok: true, checked: fmt.Sprintf("build #%d%s compiled every package it reaches, tests included%s; the compiler finds %s used at every site it was", run.BuildNumber, scope.describe(), e.checks(ctx, r, run), p.provenNames())}, nil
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
	p.rec = e.rec
	return out.render(p.summaryLines(out.edited), nil, start, "", p.done()), nil
}

// refusalWhy is a refusal's first line, without its "Nothing was edited: ".
func refusalWhy(err error) string {
	msg := err.Error()
	if ref, ok := err.(*refusal); ok {
		msg = ref.msg
	}
	line, _, _ := strings.Cut(msg, "\n")
	return strings.TrimSuffix(strings.TrimPrefix(line, "Nothing was edited: "), ".")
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

// sigAsk is one function to change and its new list; threaded, one propagate gives the new
// parameters (not asked by name).
type sigAsk struct {
	address  string
	params   []string
	threaded bool
}

// planSignature computes the change of address's parameters (each function it names) to params
// from g's exact facts and the files under root. built reports whether the member holding a file
// has exact facts; rules gives the rules of a declaration's language (nil: none known).
func planSignature(g *graph.Graph, root, address string, params []string, built func(p string) bool, rules func(id string) *protocol.RefactorRules, form callform.Form) (*sigPlan, error) {
	return planThreaded(context.Background(), g, root, address, params, built, rules, 0, false, form)
}

// maxThreaded is the most functions one call threads new parameters through. Each level plans
// the change again with the functions it adds (a file's syntax is read once, planCache), so a
// call's cost is the functions threaded times the levels they take: a thousand callers one level
// up plan in a tenth of a second, a chain of five hundred levels in some 4 s and of a thousand in
// some 15 s (measured 2026-12-19), each round honouring a cancel. A thousand covers a wide change
// in one call; past it nothing is edited, and the answer gives the counts and the levels that fit.
const maxThreaded = 1000

// sigExposed is a function threaded that nothing in the workspace calls, and its file.
type sigExposed struct{ address, path string }

// sigKept is a function propagate did not give the new parameters, and why.
type sigKept struct {
	address, why string
	// own: its calls pass their own values (an argument passed as written, the parameter itself
	// where it was threaded), not what was stated.
	own bool
}

// threadRefusal is the refusal of a change that is a function threaded through's alone: that
// function keeps its parameters, and threading goes on without it.
type threadRefusal struct{ address, why string }

func (r *threadRefusal) Error() string { return r.address + ": " + r.why }

// planThreaded is planSignature that, with levels above 0 (propagate), threads each new parameter
// up the callers: a function around a call that passed nothing for it and got a literal as
// stated (the first alternative; syntactic.Literal) or the pack's placeholder is given it too, and its calls of the function pass the parameter itself; its own callers then pass what
// was stated, levels deep (1: the direct callers). Each function is given it once, so threading
// ends. A function is not given it, and is named with why, where that would change what a call
// means or what code outside sees: the argument reads the caller's names (it is passed as
// written, as without propagate); the function cannot take a parameter without breaking a caller
// the change does not see (an entry point, a framework's, used as a value, generated, an override
// of a declaration outside the workspace, a method that may implement an interface the facts do
// not hold); it already declares or reads a name of a new parameter; or its own change is refused.
// The functions nothing in the workspace calls are threaded like any other (exposed: their callers
// outside the workspace must pass it), unless keepUncalled (uncalled=false) keeps them.
func planThreaded(ctx context.Context, g *graph.Graph, root, address string, params []string, built func(p string) bool, rules func(id string) *protocol.RefactorRules, levels int, keepUncalled bool, form callform.Form) (*sigPlan, error) {
	pc := newPlanCache(root)
	pc.asked = sigAsked{address: address, params: params, levels: levels, keepUncalled: keepUncalled}
	pc.threads = levels > 0
	var asks []sigAsk
	for _, a := range sigAddresses(address) {
		asks = append(asks, sigAsk{address: a, params: params})
	}
	tp := threadParams(params)
	var threaded []string
	var exposed []sigExposed
	var kept []sigKept
	skip := map[string]bool{}
	for level := 0; ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := planAsks(pc, g, root, asks, built, rules, form)
		if err != nil {
			var tr *threadRefusal
			if !errors.As(err, &tr) {
				return nil, err
			}
			asks = slices.DeleteFunc(asks, func(a sigAsk) bool { return a.address == tr.address })
			threaded = slices.DeleteFunc(threaded, func(a string) bool { return a == tr.address })
			kept = append(kept, sigKept{tr.address, tr.why, false})
			skip[tr.address] = true
			continue
		}
		p.levels, p.keepUncalled = levels, keepUncalled
		if levels <= 0 {
			p.countNamesakes()
			return p, nil
		}
		if level == 0 && len(p.newNames()) == 0 {
			return nil, refuse("Nothing was edited: %s gives the callers a new parameter, and this list states none (a declaration with what calls pass). Asked without it, each call passes what is stated for them.\nTry: %s",
				form.Propagate(levels), form.Signature(address, params))
		}
		next, more, open := p.frontier(pc, skip)
		if level == levels {
			// Past the levels asked: what the callers there would do is not this call's to keep
			// or thread; those that could take it are named.
			more = nil
		}
		for _, k := range more {
			skip[k.address] = true
		}
		kept = append(kept, more...)
		p.threaded, p.kept = slices.Clone(threaded), slices.Clone(kept)
		p.exposed = slices.DeleteFunc(slices.Clone(exposed), func(e sigExposed) bool { return !slices.Contains(threaded, e.address) })
		switch {
		case len(next) == 0:
			return edited(p)
		case level == levels:
			p.beyond = next
			return edited(p)
		case len(threaded)+len(next) > maxThreaded:
			return nil, p.boundRefusal(len(tp)-1, len(threaded), level, len(next))
		}
		for _, a := range next {
			asks = append(asks, sigAsk{address: a, params: tp, threaded: true})
		}
		threaded = append(threaded, next...)
		exposed = append(exposed, open...)
		level++
	}
}

// boundRefusal refuses a change that threads more functions than one call does (maxThreaded):
// threaded so far through level levels, more at the next. It words itself from what the asker set
// and offers a call that differs from the one refused: fewer levels, as asked otherwise; at the
// first level, the change without threading (each call passing what was stated), the callers then
// threaded in parts by address lists.
func (p *sigPlan) boundRefusal(extra, threaded, level, more int) error {
	a := p.pc.asked
	set := p.form.Propagate(a.levels)
	params := a.params
	if level == 0 {
		return refuse("Nothing was edited: %s threads the new parameter%s through more than the %d functions one call does: %d at level 1. Ask without threading (each call then passes what was stated), then thread the callers in parts, by address lists.\nTry: %s%s",
			set, plural(extra), maxThreaded, more, p.form.Signature(a.address, params), p.refusedKept())
	}
	return refuse("Nothing was edited: %s threads the new parameter%s through more than the %d functions one call does: %d through %d level%s, %d more at level %d. Ask %d level%s, then thread the rest in parts, by address lists.\nTry: %s%s",
		set, plural(extra), maxThreaded, threaded, level, plural(level), more, level+1, level, plural(level),
		p.form.SignatureThreaded(a.address, params, level, a.keepUncalled), p.refusedKept())
}

// refusedKept is the kept line of a refusal, on its own line; "" for none.
func (p *sigPlan) refusedKept() string {
	if line := p.keptLine(true); line != "" {
		return "\n" + line
	}
	return ""
}

// statedTexts is what the calls in the functions fs pass, where they pass what was stated.
func (p *sigPlan) statedTexts(fs []string) []string {
	var out []string
	for _, c := range p.choices {
		if slices.Contains(fs, c.encl) && p.targets[c.t].items[c.item].isNew() && (c.how == howFallback || c.how == 0 && c.literal) && !slices.Contains(out, c.text) {
			out = append(out, c.text)
		}
	}
	return out
}

// frontier is the functions this plan's calls make the next level of threading (in the order of
// the calls), and those that keep their parameters with why; skip holds the ones decided before.
// A function is given the new parameters only when every call in it that passed nothing for one
// got a literal as stated (the first alternative: syntactic.Literal) or the pack's placeholder.
// Anything else is passed as written and the function keeps its parameters: an argument that is
// no literal (a name, this, a call, a new, a composite, a template with a substitution) means
// something else in a caller, or a fresh value, and a later alternative was chosen for what the
// call sees. A call that passed an argument already (a parameter declared already) made no choice
// and is no reason to thread. A function is kept too where its own list or body cannot take the
// parameter as written (threadable). open is those of next that nothing in the workspace calls,
// with their files; with keepUncalled they are kept instead.
func (p *sigPlan) frontier(pc *planCache, skip map[string]bool) (next []string, kept []sigKept, open []sigExposed) {
	var order []string
	byEncl := map[string][]sigChoice{}
	for _, c := range p.choices {
		if c.inPlan || c.encl == "" || skip[c.encl] {
			continue
		}
		if c.fixed == literalWhy {
			continue // keeps the placeholder whatever the function does
		}
		if !p.targets[c.t].items[c.item].isNew() {
			continue // an old parameter's argument: what its calls pass, nothing to thread
		}
		if _, ok := byEncl[c.encl]; !ok {
			order = append(order, c.encl)
		}
		byEncl[c.encl] = append(byEncl[c.encl], c)
	}
	for _, encl := range order {
		cs := byEncl[encl]
		c := cs[0]
		var wanted, notLiteral, later []string
		for _, x := range cs {
			switch {
			case x.how == howFallback || x.how == 0 && x.literal:
				wanted = append(wanted, x.text)
			case x.how == 0:
				notLiteral = append(notLiteral, x.text)
			case x.how > 0:
				later = append(later, x.text)
			}
		}
		switch {
		case len(wanted) == 0 && len(notLiteral) == 0 && len(later) == 0:
			// Every call in it passes the parameter it was threaded: nothing to thread.
		case len(notLiteral) > 0:
			kept = append(kept, sigKept{encl, fmt.Sprintf("its argument (%s) is not a literal, so it is passed as written", notLiteral[0]), true})
		case len(later) > 0:
			kept = append(kept, sigKept{encl, fmt.Sprintf("its argument (%s) is a later alternative, passed as written", later[0]), true})
		case len(wanted) < len(cs):
			kept = append(kept, sigKept{encl, ownWhy, true})
		case c.fixed != "" && c.fixed != uncalledWhy:
			kept = append(kept, sigKept{encl, c.fixed, false})
		default:
			// The reason a function could not take it at all comes before uncalled=false: one
			// kept for it is named with it, never as uncalled=false asked (it would be kept
			// either way).
			why := p.threadable(pc, c.path, c.enclOff)
			if why == "" {
				why = p.shadows(pc, c.path, c.enclOff, wanted)
			}
			if why != "" {
				kept = append(kept, sigKept{encl, why, false})
				continue
			}
			if c.fixed == uncalledWhy && p.keepUncalled {
				kept = append(kept, sigKept{encl, c.fixed, false})
				continue
			}
			next = append(next, encl)
			if c.fixed == uncalledWhy {
				open = append(open, sigExposed{encl, c.path})
			}
		}
	}
	return next, kept, open
}

// ownWhy is why a function keeps its parameters where a call in it passes the new parameter it
// was threaded and another passes the stated value.
const ownWhy = "a call in it passes its own value"

// threadable is why the function whose name is at off in the file path cannot take the new
// parameters as threading writes them, "" when it can: it declares or reads a name of one
// (pc.clash); it takes a variable number of arguments (a parameter after those cannot be
// passed); its body reads every argument whole (the language's arguments), which counts them; a
// type of one is not seen in its file as written; its file is one whose calls no type checker
// binds (RefactorRules.LooseCalls), so the facts may not hold every call of it.
func (p *sigPlan) threadable(pc *planCache, path string, off int) string {
	if why := pc.clash(path, off, p.newNames()); why != "" {
		return why
	}
	if pc.variadic(path, off) {
		return "it takes a variable number of arguments"
	}
	if a := syntactic.ArgumentsName(path); a != "" && pc.funcNames(path, off)[a] {
		return "its body reads " + a + ", which counts what each call passes"
	}
	if r := p.rules(p.primary.ID); r != nil && slices.ContainsFunc(r.LooseCalls, func(s string) bool { return strings.HasSuffix(path, s) }) {
		return "no type checker binds the calls of its file, so the facts may not hold every call of it"
	}
	src, err := pc.src(path)
	if err != nil {
		return "it was not read"
	}
	for _, t := range p.targets {
		for _, it := range t.items {
			if !it.isNew() || it.declared || it.d.Type == "" || path == t.primaryFile {
				continue
			}
			for _, n := range freeNames(it.d.Type, nil) {
				if syntactic.Global(path, n.name) || syntactic.Predeclared(path, n.name) || p.sc.sees(path, src, n) {
					continue
				}
				return fmt.Sprintf("its file does not see the type %s as written (%s)", n.name, strings.Join(strings.Fields(it.d.Type), " "))
			}
		}
	}
	return ""
}

// shadows is why the function whose name is at off in the file path keeps its parameters where a
// literal its calls got (texts) is written as a name a scope may declare (syntactic.Shadowable)
// and a file its callers' calls of it are in, or a file of the same directory and language (one
// scope of names there), declares that name: spliced there, the literal would mean the caller's
// own; "" when no such file does.
func (p *sigPlan) shadows(pc *planCache, path string, off int, texts []string) string {
	var names []string
	for _, t := range texts {
		if n := syntactic.Shadowable(path, t); n != "" && !slices.Contains(names, n) {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return ""
	}
	src, err := pc.src(path)
	if err != nil {
		return "it was not read"
	}
	n, ok := declAt(p.g, path, src, off)
	if !ok {
		return "no declaration in the facts is at its name, so its callers are not known"
	}
	var files []string
	for _, id := range p.familyIDs(n.ID) {
		for _, e := range p.g.Callers(id) {
			if e.File == "" || slices.Contains(files, e.File) {
				continue
			}
			files = append(files, e.File)
			dir, ext := pathpkg.Dir(e.File), pathpkg.Ext(e.File)
			ents, _ := os.ReadDir(filepath.Join(pc.root, filepath.FromSlash(dir)))
			for _, d := range ents {
				if f := pathpkg.Join(dir, d.Name()); !d.IsDir() && pathpkg.Ext(f) == ext && !slices.Contains(files, f) {
					files = append(files, f)
				}
			}
		}
	}
	for _, f := range files {
		fsrc, err := pc.src(f)
		if err != nil {
			continue
		}
		for _, name := range names {
			if syntactic.DeclaresName(f, fsrc, name) {
				return fmt.Sprintf("%s, where it is called, declares a name %s", f, name)
			}
		}
	}
	return ""
}

// newNames is the names of the new parameters the asked list declares.
func (p *sigPlan) newNames() []string {
	var out []string
	for _, t := range p.targets {
		for _, it := range t.items {
			if it.isNew() && it.d.Name != "" && !slices.Contains(out, it.d.Name) {
				out = append(out, it.d.Name)
			}
		}
	}
	return out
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

// planAsks computes the change of each asked function's parameters to its list. A refusal that
// is a threaded function's alone (its declaration, its family, a call of it the change cannot
// edit) is a *threadRefusal naming it.
func planAsks(pc *planCache, g *graph.Graph, root string, asks []sigAsk, built func(p string) bool, rules func(id string) *protocol.RefactorRules, form callform.Form) (*sigPlan, error) {
	sc := pc.sc
	var addrs []string
	for _, a := range asks {
		addrs = append(addrs, a.address)
	}
	p := &sigPlan{address: strings.Join(addrs, ", "), root: root, edits: map[string][]Edit{}, uses: map[string]map[string]int{},
		siblings: map[string]map[string]int{}, g: g, sc: sc, pc: pc, rules: rules, form: form}
	if p.rules == nil {
		p.rules = func(string) *protocol.RefactorRules { return nil }
	}
	// blame is err as the target ti's alone when it is a threaded one's; blamePath, err about the
	// file path as the first threaded target's that reaches it, where no asked one does.
	blame := func(ti int, err error) error {
		if ti >= 0 && ti < len(p.targets) && p.targets[ti].threaded {
			return &threadRefusal{p.targets[ti].address, refusalWhy(err)}
		}
		return err
	}
	pathTargets := map[string][]int{}
	blamePath := func(path string, err error) error {
		first := -1
		for _, ti := range pathTargets[path] {
			if !p.targets[ti].threaded {
				return err
			}
			if first < 0 {
				first = ti
			}
		}
		return blame(first, err)
	}
	seen := map[string]bool{}
	for _, a := range asks {
		t, err := resolveTarget(g, sc, root, a.address, seen, rules != nil, p.rules, form)
		if err != nil {
			if a.threaded {
				return nil, &threadRefusal{a.address, refusalWhy(err)}
			}
			return nil, err
		}
		if t == nil {
			if a.threaded {
				// Another target's family holds it: changed with that one.
				continue
			}
			p.with = append(p.with, a.address)
			continue
		}
		t.params, t.threaded = a.params, a.threaded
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
	get := func(path string, ti int) *fileWork {
		if work[path] == nil {
			work[path] = &fileWork{}
		}
		if !slices.Contains(pathTargets[path], ti) {
			pathTargets[path] = append(pathTargets[path], ti)
		}
		return work[path]
	}
	var blind []string
	blindBy := map[int]bool{}
	primaryDecl := make([]graph.Edge, len(p.targets))
	for ti, t := range p.targets {
		for _, n := range t.family {
			ds := declSpans(g, n)
			if len(ds) == 0 {
				return nil, blame(ti, refuse("Nothing was edited: the facts give no position for %s's declaration.", n.Label()))
			}
			if n.ID == t.primary.ID {
				primaryDecl[ti] = ds[0]
			}
			for _, d := range ds {
				if !exactFile(g, d.File) {
					blind, blindBy[ti] = append(blind, d.File), true
				}
				get(d.File, ti).decls = append(get(d.File, ti).decls, tagged{ti, d})
			}
			p.uses[n.ID] = map[string]int{}
			for _, oc := range g.Occurrences(n.ID) {
				if oc.File == "" || !oc.Span.Start.Known() || oc.Rel == graph.RelOverrides || slices.ContainsFunc(ds, func(d graph.Edge) bool { return d.File == oc.File && d.Span == oc.Span }) {
					continue
				}
				if oc.Grade != graph.Bound {
					if !exactFile(g, oc.File) && built(oc.File) {
						blind, blindBy[ti] = append(blind, oc.File), true
						continue
					}
					if t.threaded {
						return nil, blame(ti, refuse("Nothing was edited: %s:%d uses it by name only, which the change would not edit.", oc.File, oc.Span.Start.Line))
					}
					p.notDone = append(p.notDone, sigSite{path: oc.File, line: oc.Span.Start.Line, why: "matched by name only"})
					continue
				}
				if !exactFile(g, oc.File) {
					blind, blindBy[ti] = append(blind, oc.File), true
					continue
				}
				p.uses[n.ID][oc.File]++
				get(oc.File, ti).uses = append(get(oc.File, ti).uses, tagged{ti, oc})
			}
		}
	}
	if len(blind) > 0 {
		slices.Sort(blind)
		blind = slices.Compact(blind)
		blamed := -1
		for ti := range p.targets {
			if blindBy[ti] && !p.targets[ti].threaded {
				blamed = -1
				break
			}
			if blindBy[ti] && blamed < 0 {
				blamed = ti
			}
		}
		if blamed >= 0 {
			return nil, blame(blamed, refuse("Nothing was edited: a file that uses it has no exact facts (%s).", strings.Join(firstN(blind, 5), ", ")))
		}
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
		b, err := pc.src(path)
		if err != nil {
			return nil, err
		}
		srcs[path] = b
		if !syntactic.SignatureLanguage(path) {
			return nil, blamePath(path, refuse("Nothing was edited: %s uses %s, and jkd does not read the parameter and argument lists of that file's language yet; change it by hand.", path, p.address))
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
		lists, calls, err := pc.signatureSyntax(path, src, dOff, uOff)
		if err != nil {
			return nil, blamePath(path, refuse("Nothing was edited: %s was not read whole: %v.", path, err))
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
			return nil, blame(ti, refuse("Nothing was edited: %s: %s.", t.address, t.old.Why))
		}
		path := primaryDecl[ti].File
		t.primaryFile = path
		shown := t.address
		if t.read != "" {
			shown = t.read
		}
		o := &sigParams{address: shown, ask: p.address, path: path, items: t.old.Items, form: p.form, asked: pc.asked}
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
	for ti, t := range p.targets {
		items, err := parseSigItems(t.params, t.o, p.placeholder(t, sc))
		if err != nil {
			if t.threaded {
				return nil, blame(ti, err)
			}
			if len(p.targets) > 1 {
				if ref, ok := err.(*refusal); ok {
					return nil, refuse("%s\n(The list is each function's: %s.)", ref.msg, p.address)
				}
			}
			return nil, err
		}
		t.items = items
	}
	if err := p.takesNames(srcs); err != nil {
		return nil, err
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
				if p.targets[rd.uses[i].t].threaded {
					return nil, blame(rd.uses[i].t, refuse("Nothing was edited: %s:%d: %s.", path, site.line, c.Why))
				}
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
			var tcs []targetCall
			for i, c := range rd.calls {
				if c.Kind == syntactic.UseCall {
					tcs = append(tcs, targetCall{c, rd.uses[i].t})
				}
			}
			for _, d := range rd.decls {
				p.unplaceholder(path, src, d.t, d.e, fe, tcs)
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
				if t.threaded {
					return nil, blame(c.u.t, refuse("Nothing was edited: a call of it at %s:%d %s.", path, c.u.e.Span.Start.Line, why))
				}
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
				return nil, blame(d.t, refuse("Nothing was edited: %s:%d: %s.", path, d.e.Span.Start.Line, l.Why))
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
				return nil, blame(d.t, err)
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
				t.changed = true
			}
		}
		if len(unseen) > 0 {
			continue // refused below: no edit is needed for that
		}
		if err := p.fixImports(path, src, fe, sc); err != nil {
			return nil, blamePath(path, err)
		}
		if es := fe.edits(path); len(es) > 0 {
			p.edits[path] = es
		}
	}
	if len(p.fixed) > 0 {
		return nil, p.fixedRefusal()
	}
	if len(unseen) > 0 {
		return nil, blame(unseen[0].t, p.unseenRefusal(p.targets[unseen[0].t].params, unseen))
	}
	slices.SortFunc(p.notDone, func(a, b sigSite) int {
		return cmp.Or(strings.Compare(a.path, b.path), a.line-b.line, strings.Compare(a.why, b.why))
	})
	p.notDone = slices.Compact(p.notDone) // two uses on a line for one reason are one edit by hand
	fs := newFiles(root)
	for i, s := range p.notDone {
		l, _ := fs.line(s.path, s.line)
		p.notDone[i].text = strings.TrimSpace(clip(strings.TrimSpace(l), 100))
	}
	if len(p.edits) == 0 && !pc.threads {
		return nil, p.noEdits()
	}
	return p, nil
}

// takesNames refuses, before any edit, a change whose new parameter's name a declaration it
// changes already reads where no declaration of its own is in scope (syntactic.UndeclaredUse):
// the new parameter would take the place of what that use reads. The refusal names what binds it
// where jk knows (bindingOf), and says jk cannot tell where it does not. It never goes ahead on
// the ground that the use named nothing: that is a claim jk would have to prove, and no pack's
// facts say "this use resolves to nothing" (an unresolved name leaves no fact, the same as a name
// a pass did not reach; the compiler's error that says so is counted per member, not kept by
// place), so a body that reads the name first is always refused, and the remedy is to take that
// use out until the parameter is there. A threaded function's is its own refusal (it keeps its
// parameters). The count of each namesake's uses (prove) is the second guard.
func (p *sigPlan) takesNames(srcs map[string][]byte) error {
	for _, t := range p.targets {
		for _, it := range t.items {
			if !it.isNew() || it.declared || it.d.Name == "" {
				continue
			}
			paths := make([]string, 0, len(t.decls))
			for path := range t.decls {
				paths = append(paths, path)
			}
			slices.Sort(paths)
			for _, path := range paths {
				for _, off := range t.decls[path] {
					use, found, _ := syntactic.UndeclaredUse(path, srcs[path], off, it.d.Name)
					if !found {
						continue
					}
					line := posOf(lineStarts(srcs[path]), use.At).Line
					what := p.bindingOf(path, srcs[path], off, use, it.d.Name)
					if t.threaded {
						if what == "" {
							return &threadRefusal{t.address, fmt.Sprintf("jk cannot tell what %s at %s:%d names, which the new parameter would take the place of", it.d.Name, path, line)}
						}
						return &threadRefusal{t.address, fmt.Sprintf("it reads %s, which names %s; the new parameter would take its place", it.d.Name, what)}
					}
					if what == "" {
						return refuse("Nothing was edited: jk cannot tell what %s at %s:%d names (%s does not declare it there, and no fact binds it), and the new parameter would take its place there. Take that use out and put it back after this call, or name the new parameter otherwise.",
							it.d.Name, path, line, t.address)
					}
					return refuse("Nothing was edited: %s reads %s at %s:%d, which names %s: the new parameter would take its place there. Name the new parameter otherwise.",
						t.address, it.d.Name, path, line, what)
				}
			}
		}
	}
	return nil
}

// bindingOf is what the name a function declared at off in path reads at use, without declaring
// it there, names (after "names "), "" when jk cannot tell. In order: the compiler's binding of
// that very use; a declaration the file shows in a scope around the function
// (syntactic.NameBinder); another file of a package whose files share their names; a name the
// language declares everywhere. The compiler's binding is a value read at the use's place, of
// any grade (a pack may grade one a lead where it does not check the file); failing one, a bound write there (an assignment to it), except at a shorthand, where a write
// is to the property the object literal sets, not what the name reads. A reference there of any
// other kind leaves jk unable to say, as does a use none of these places.
func (p *sigPlan) bindingOf(path string, src []byte, off int, use syntactic.Use, name string) string {
	starts := lineStarts(src)
	at := posOf(starts, use.At)
	if p.g != nil {
		var read, bound, write string
		other := false
		for _, e := range p.g.FileEdges(path) {
			if e.Rel == graph.RelContains || e.Span.Start != at {
				continue
			}
			switch {
			case e.Rel == graph.RelRead || e.Rel == graph.RelCall:
				if read == "" || e.Grade == graph.Bound && bound == "" {
					read = e.To
				}
				if e.Grade == graph.Bound && bound == "" {
					bound = e.To
				}
			case e.Rel == graph.RelWrite && e.Grade == graph.Bound && !use.Shorthand:
				if write == "" {
					write = e.To
				}
			default:
				other = true
			}
		}
		switch {
		case bound != "":
			return p.namesWhat(bound, name)
		case read != "":
			return p.namesWhat(read, name)
		case write != "":
			return p.namesWhat(write, name)
		case other:
			return ""
		}
	}
	if b, ok := syntactic.NameBinder(path, src, off, name); ok {
		return fmt.Sprintf("the %s at %s:%d", b.What, path, posOf(starts, b.At).Line)
	}
	if q, at, ok := p.sc.packageBinder(path, src, name); ok {
		return fmt.Sprintf("the top-level declaration at %s:%d", q, at)
	}
	if syntactic.Global(path, name) {
		return fmt.Sprintf("%s, which the language declares everywhere", name)
	}
	return ""
}

// namesWhat is the declaration a reference names, as bindingOf says it: its kind, name and place
// when the workspace declares it, else its name and that it is declared outside.
func (p *sigPlan) namesWhat(id, name string) string {
	if n, ok := p.g.Node(id); ok && n.Declared() {
		kind := string(n.Kind)
		if kind == "" {
			kind = "declaration"
		}
		label := n.Label()
		if _, _, local := graph.ParseLocalNodeID(n.ID); local {
			label = n.Name
		}
		if label == "" {
			label = name
		}
		return fmt.Sprintf("the %s %s at %s:%d", kind, label, n.File, n.Span.Start.Line)
	}
	label := name
	if s, err := graph.ParseSymbol(id); err == nil {
		label = s.Display()
	}
	return label + ", declared outside the workspace"
}

// askedAddress is the functions asked, as the address named them: those threaded through left out.
func (p *sigPlan) askedAddress() string {
	var out []string
	for _, t := range p.targets {
		if !t.threaded {
			out = append(out, t.address)
		}
	}
	return strings.Join(append(out, p.with...), ", ")
}

// noEdits is the refusal of a plan that edits nothing, with the functions threading kept and what
// lies past the levels asked.
func (p *sigPlan) noEdits() error {
	msg := fmt.Sprintf("Nothing was edited: %s already declares these parameters, and no call passes other arguments.", p.askedAddress())
	if line := p.keptLine(true); line != "" {
		msg += "\n" + line
	}
	if line := p.beyondLine(); line != "" {
		msg += "\n" + line
	}
	if len(p.notDone) > 0 {
		msg += "\n" + strings.Join(p.notDoneLines("Not edited"), "\n")
	}
	return refuse("%s", msg)
}

// beyondLine names the functions past the levels asked whose calls pass what was stated and that
// could take the parameter, and that a higher propagate reaches them; "" for none. No call is
// offered: threading them goes past what was asked.
func (p *sigPlan) beyondLine() string {
	if len(p.beyond) == 0 {
		return ""
	}
	return fmt.Sprintf("Threaded %d level%s up (%s), as asked: the calls in %d more function%s that could take it pass what was stated: %s; a higher propagate reaches %s.",
		p.levels, plural(p.levels), p.form.Propagate(p.levels), len(p.beyond), plural(len(p.beyond)), p.rec.names("A higher propagate reaches", p.beyond, threadedShown),
		map[bool]string{true: "it", false: "them"}[len(p.beyond) == 1])
}

// edited is p, or the refusal of a plan that edits nothing (threading, a round may edit nothing
// where a later one does: the target declares the parameter already, a function threaded through
// does not).
func edited(p *sigPlan) (*sigPlan, error) {
	if len(p.edits) == 0 {
		return nil, p.noEdits()
	}
	p.countNamesakes()
	return p, nil
}

// countNamesakes records the uses, in the files the change edits, of every declaration named as a
// new parameter (sigPlan.namesakes).
func (p *sigPlan) countNamesakes() {
	family := map[string]bool{}
	for _, n := range p.family {
		family[n.ID] = true
	}
	p.namesakes = map[string]map[string]int{}
	for _, name := range p.newNames() {
		ns, _ := p.g.Find(name, 0)
		for _, n := range ns {
			if n.Name != name || !n.Declared() || family[n.ID] {
				continue
			}
			uses := map[string]int{}
			for f, c := range boundUses(p.g, n) {
				if _, edited := p.edits[f]; edited {
					uses[f] = c
				}
			}
			if len(uses) > 0 {
				p.namesakes[n.ID] = uses
			}
		}
	}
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
	// member is the first of the family related to declarations outside the workspace, outside
	// those declarations.
	var member string
	var outside []string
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
				if member == "" {
					member = id
				}
				outside = append(outside, other)
				continue
			}
			t.family = append(t.family, n)
		}
		if i == len(t.family)-1 {
			// Generated implementations no fact links (a mock in a package that does not import
			// the interface's), and then their own overrides.
			t.family = append(t.family, generatedImpls(g, root, t.family, seen)...)
		}
	}
	if len(outside) > 0 {
		// A library may call it through its interface after a check made only at run time
		// (where the pack says interfaces are implicit): the change would compile, and the
		// library would stop calling it.
		return nil, refuse("Nothing was edited: %s overrides or implements %s, which %s outside the workspace; its parameters cannot change with it. Code there that calls it through that type would stop calling it, and where that is checked only at run time (an interface a type implements without naming it), nothing fails to build. If that is meant, change it by hand at each use:\nTry: %s",
			labelOf(g, member), outsideLabels(outside), isAre(len(outside)), form.Usages(address))
	}
	return t, nil
}

// outsideLabels names the declarations outside the workspace that ids are, shortest name first
// (the more general), at most three and a count of the rest.
func outsideLabels(ids []string) string {
	names := make([]string, len(ids))
	for i, id := range ids {
		names[i] = outsideLabel(id)
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) })
	names = slices.Compact(names)
	if len(names) > 3 {
		return strings.Join(names[:3], ", ") + fmt.Sprintf(" and %d more", len(names)-3)
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// isAre is the verb for n declarations.
func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

// outsideLabel is a symbol outside the workspace by its namespace and its display
// ("encoding/json.Marshaler.MarshalJSON()"), else id as it is.
func outsideLabel(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil || s.Local != "" {
		return id
	}
	var ns []string
	i := 0
	for i < len(s.Descriptors) && s.Descriptors[i].Kind == graph.Namespace {
		ns = append(ns, s.Descriptors[i].Name)
		i++
	}
	if i == len(s.Descriptors) {
		return strings.Join(ns, ".")
	}
	rest := graph.Symbol{Scheme: s.Scheme, Descriptors: s.Descriptors[i:]}.Display()
	if len(ns) == 0 {
		return rest
	}
	return strings.Join(ns, ".") + "." + rest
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
		case it.from >= 0 && (it.decl == "" || it.declared):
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

// sigEval is an argument a call passed, evaluated times times now.
type sigEval struct {
	path  string
	line  int
	text  string
	times int
}

// mayAct reports whether evaluating the expression s of file path may do something besides giving
// a value: outside its strings it holds a call, a block, an assignment, an increment, a receive.
// A literal, a name, a field path or arithmetic over them does not.
func mayAct(path, s string) bool {
	code := codeMask(s, syntactic.Substitutes(path))
	if strings.ContainsAny(code, "({") || strings.Contains(code, "++") || strings.Contains(code, "--") || strings.Contains(code, "<-") {
		return true
	}
	for i := 0; i < len(code); i++ {
		if code[i] == '=' {
			before, after := byte(' '), byte(' ')
			if i > 0 {
				before = code[i-1]
			}
			if i+1 < len(code) {
				after = code[i+1]
			}
			if after == '=' || after == '>' {
				for i+1 < len(code) && code[i+1] == '=' {
					i++
				}
				continue
			}
			if before != '!' && before != '<' && before != '>' {
				return true
			}
		}
	}
	return slices.ContainsFunc(strings.FieldsFunc(code, func(r rune) bool { return r >= 0x80 || !isWordByte(byte(r)) }), func(w string) bool {
		return w == "new" || w == "await" || w == "yield"
	})
}

// evalLines name the arguments evaluated another number of times than before, as the answer lists
// them.
func (p *sigPlan) evalLines() []string {
	var gone, more []string
	for _, e := range p.evals {
		at := fmt.Sprintf("%s:%d %s", e.path, e.line, clip(strings.Join(strings.Fields(e.text), " "), 60))
		if e.times == 0 {
			gone = append(gone, at)
		} else {
			more = append(more, fmt.Sprintf("%s (%d times)", at, e.times))
		}
	}
	var out []string
	if len(gone) > 0 {
		out = append(out, "No longer evaluated, as the parameter it was passed for is gone: "+p.rec.names("Arguments no longer evaluated", gone, threadedShown)+".")
	}
	if len(more) > 0 {
		out = append(out, "Evaluated more than once now, as a new argument names its parameter again: "+p.rec.names("Arguments evaluated more than once", more, threadedShown)+".")
	}
	return out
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
	evals := make([]int, n) // how often the new arguments evaluate what was passed for each
	for k, it := range t.items {
		if !it.hasArg {
			as := passed[it.from]
			evals[it.from]++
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
		if it.declared && len(passed[it.from]) > 0 {
			// Declared already, and this call passes it: left as it is, whatever it passes.
			out = append(out, slot{text: argText(passed[it.from][0].Range)})
			evals[it.from]++
			continue
		}
		arg, how, ok := p.choose(t, it, site)
		if !ok {
			return nil, "", &sigUnseen{t: ti, item: it, path: site.path, line: site.line, encl: site.enclLabel}
		}
		chosen = append(chosen, sigChoice{t: ti, item: k, text: arg, how: how, path: site.path, line: site.line,
			encl: site.enclLabel, entry: site.entry, inPlan: site.inPlan >= 0, fixed: site.fixed, literal: syntactic.Literal(site.path, arg), enclOff: site.enclOff})
		if r := restAlone(arg, t.names, old); r >= 0 && !it.variadic {
			// The rest parameter's arguments, alone where one value goes: them as one list.
			evals[r]++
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
			if t.names[i] == "" || it.declared && i == it.from {
				continue // a declared one's name is the caller's, as a new one's is
			}
			v := sigVal{variadic: prm.Variadic}
			for _, a := range passed[i] {
				v.args = append(v.args, argText(a.Range))
				v.spread = v.spread || a.Spread
			}
			v.absent = len(passed[i]) == 0 && !prm.Variadic
			vals[t.names[i]] = v
		}
		text, named, why := substitute(site.path, arg, vals)
		if why != "" {
			return nil, why, nil
		}
		for i, name := range t.names {
			if _, ok := vals[name]; ok {
				evals[i] += named[name]
			}
		}
		out = append(out, slot{text: text})
	}
	for len(out) > 0 && out[len(out)-1].absent {
		out = out[:len(out)-1]
	}
	texts := make([]string, len(out))
	for i, s := range out {
		if s.absent {
			// The call passes nothing there (an optional or defaulted parameter left out), and
			// the new list has an argument after it, which cannot be passed past the gap.
			return nil, "passes nothing for " + s.why + ", which the new list puts before an argument it passes", nil
		}
		texts[i] = s.text
	}
	p.choices = append(p.choices, chosen...)
	for i, as := range passed {
		for _, a := range as {
			if text := argText(a.Range); evals[i] != 1 && mayAct(site.path, text) {
				p.evals = append(p.evals, sigEval{path: site.path, line: site.line, text: text, times: evals[i]})
			}
		}
	}
	p.noteStillPassing(t, passed, argText, site)
	return texts, "", nil
}

// noteStillPassing records, for each old parameter the new list drops, the function around this
// call when the call passed it that function's own parameter of the name: the function still
// declares it and its callers still pass it, which the answer says (the change does not undo a
// threading done before).
func (p *sigPlan) noteStillPassing(t *sigTarget, passed [][]syntactic.Arg, argText func(syntactic.Range) string, site sigCallSite) {
	if site.enclOff < 0 || site.inPlan >= 0 || site.enclLabel == "" {
		return
	}
	for i, as := range passed {
		name := t.names[i]
		if name == "" || len(as) != 1 || strings.TrimSpace(argText(as[0].Range)) != name {
			continue
		}
		dropped := true
		for _, it := range t.items {
			if it.from == i || slices.ContainsFunc(it.alts, func(a string) bool {
				return slices.ContainsFunc(freeNamesIn(site.path, a, nil), func(f freeName) bool { return f.name == name })
			}) {
				dropped = false
			}
		}
		if !dropped || !p.pc.declaresParam(site.path, site.enclOff, syntactic.ParamDecl{Name: name}) {
			continue
		}
		if p.stillPassing == nil {
			p.stillPassing = map[string][]string{}
		}
		if !slices.Contains(p.stillPassing[name], site.enclLabel) {
			p.stillPassing[name] = append(p.stillPassing[name], site.enclLabel)
		}
	}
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
// dropped). named is how often each name was replaced. It refuses a name the call passed nothing
// for, and one that took a spread list.
func substitute(path, tmpl string, vals map[string]sigVal) (text string, named map[string]int, why string) {
	var b strings.Builder
	named = map[string]int{}
	whole := strings.TrimSpace(tmpl)
	code := codeMask(tmpl, syntactic.Substitutes(path))
	for i := 0; i < len(tmpl); {
		c := code[i]
		switch {
		case c != tmpl[i]:
			b.WriteByte(tmpl[i]) // quoted text, as it is
			i++
		case c >= '0' && c <= '9':
			j := i
			for j < len(tmpl) && code[j] == tmpl[j] && (isWordByte(code[j]) || code[j] == '.') {
				j++
			}
			b.WriteString(tmpl[i:j])
			i = j
		case isWordStart(c):
			j := i + 1
			for j < len(tmpl) && code[j] == tmpl[j] && isWordByte(code[j]) {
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
			named[word]++
			switch {
			case v.absent:
				return "", nil, "passes no argument for " + word + ", which its new argument uses"
			case v.spread:
				return "", nil, "spreads a list into " + word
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
	return b.String(), named, ""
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
	for id, want := range p.namesakes {
		n, ok := g.Node(id)
		if !ok || !n.Declared() {
			continue // its id named what the change edited (a parameter of a changed function)
		}
		got := boundUses(g, n)
		for f, c := range want {
			if got[f] != c {
				return false, fmt.Sprintf("%s: %d use%s in %s before, %d after: a new parameter took the place of the name", label(id), c, plural(c), f, got[f])
			}
		}
	}
	return true, ""
}

func (p *sigPlan) summaryLines(edited []string) []string {
	var heads []string
	for _, t := range p.targets {
		if !t.changed {
			continue // declares them as asked already: named below
		}
		if slices.Contains(p.threaded, t.address) && len(p.threaded) > threadedShown {
			continue // counted in the threading line below
		}
		var texts []string
		for _, it := range t.items {
			x := it.decl
			if x == "" && it.from >= 0 && it.from < len(t.olds) {
				x = t.olds[it.from]
			} else if m := t.old.Modifiers; m != "" && !slices.Contains(strings.Fields(x), m) {
				// As the declaration now reads (newDecl): every parameter there writes it.
				x = m + " " + x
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
	head := "Changed the parameters of " + strings.Join(heads, "; ")
	switch {
	case len(heads) > 0:
	case slices.ContainsFunc(p.targets, func(t *sigTarget) bool { return t.changed }):
		head = "Changed the parameters of the functions threaded through below, and the calls of " + p.askedAddress()
	default:
		head = "Changed the calls of " + p.askedAddress()
	}
	out := []string{fmt.Sprintf("%s: %d declaration%s%s and %d call%s in %d file%s.",
		head, p.decls, plural(p.decls), docs, p.calls, plural(p.calls), len(p.edits), plural(len(p.edits)))}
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
	// The functions nothing in the workspace calls that took the parameter come right after the
	// functions changed, before the files: code outside the workspace must change for them.
	if line := p.exposedLine(); line != "" {
		out = append(out, line)
	}
	for _, t := range p.targets {
		for _, it := range t.items {
			if line := fmt.Sprintf("Read %q as %q, this language's declaration.", it.respelled, it.decl); it.respelled != "" && !slices.Contains(out, line) {
				out = append(out, line)
			}
			if it.elided != "" && it.from >= 0 {
				if line := fmt.Sprintf("Read %q as what the calls passed for %s, kept.", it.elided, t.o.texts[it.from]); !slices.Contains(out, line) {
					out = append(out, line)
				}
			}
			if line := fmt.Sprintf("%s declares %s already: kept as declared; the calls passing nothing there now pass what was stated, the others pass what they passed.", t.address, it.d.Name); it.declared && !t.threaded && !slices.Contains(out, line) {
				out = append(out, line)
			}
		}
	}
	out = append(out, edited...)
	if len(p.threaded) > 0 {
		// The ones nothing in the workspace calls are named once, above (exposedLine): they are
		// the risk list. The others are named here, past a few in the record.
		called := slices.DeleteFunc(slices.Clone(p.threaded), func(a string) bool {
			return slices.ContainsFunc(p.exposed, func(e sigExposed) bool { return e.address == a })
		})
		names := p.rec.names("Threaded through, called in the workspace", called, threadedShown)
		switch {
		case len(p.exposed) == 0 && len(called) <= threadedShown:
			out = append(out, fmt.Sprintf("Threaded through %s: given the new parameters too, as calls in them had none to pass.", names))
		case len(p.exposed) == 0:
			out = append(out, fmt.Sprintf("Threaded through %d functions (%s): given the new parameters too, as calls in them had none to pass.", len(called), names))
		case len(called) == 0:
			out = append(out, fmt.Sprintf("Threaded through %d function%s, those named above: given the new parameters too, as calls in them had none to pass.", len(p.exposed), plural(len(p.exposed))))
		default:
			out = append(out, fmt.Sprintf("Threaded through %d functions, %d called in the workspace (%s) and the %d named above: given the new parameters too, as calls in them had none to pass.",
				len(p.threaded), len(called), names, len(p.exposed)))
		}
	}
	if line := p.uncalledLine(); line != "" {
		out = append(out, line)
	}
	if line := p.keptLine(false); line != "" {
		out = append(out, line)
	}
	for _, t := range p.targets {
		for _, name := range t.names {
			if fs := p.stillPassing[name]; len(fs) > 0 {
				line := fmt.Sprintf("%d function%s still %s %s and %s callers still pass it, though the calls of %s no longer take it: %s.",
					len(fs), plural(len(fs)), map[bool]string{true: "declares", false: "declare"}[len(fs) == 1], name,
					map[bool]string{true: "its", false: "their"}[len(fs) == 1], p.address, listed(fs))
				if !slices.Contains(out, line) {
					out = append(out, line)
				}
			}
		}
	}
	if len(p.unplaced) > 0 {
		out = append(out, fmt.Sprintf("Passing the new parameter in place of %s in the functions given it: %s.", p.unplaced[0].text, siteList(p.unplaced, 6)))
	}
	out = append(out, p.choiceLines()...)
	if line := p.beyondLine(); line != "" {
		out = append(out, line)
	}
	out = append(out, p.importLines()...)
	if n := len(p.generated); n > 0 {
		// Each is a file to regenerate: every one is named, past a few in the record, as the
		// functions threaded through are.
		names := p.rec.names("Generated files edited, to regenerate", p.generated, threadedShown)
		if n > threadedShown {
			names = fmt.Sprintf("%d files (%s)", n, names)
		}
		out = append(out, fmt.Sprintf("Generated file%s edited (declarations and what forwards their parameters; regenerate to match the rest): %s.", plural(n), names))
	}
	out = append(out, p.evalLines()...)
	if len(p.notDone) > 0 {
		out = append(out, p.notDoneLines("Not done: edit these by hand")...)
	}
	return out
}

// done is the closing line of a kept change: what is left, if anything, and what was not searched.
// What was not run is said with the proof (testsNotRun).
func (p *sigPlan) done() string {
	unsearched := " Not searched: calls by a name built at run time or through a value holding the function, files jk does not read."
	nothing := "Nothing is left: the compiler finds every declaration and call it found before, each edited."
	if len(p.threaded) > 0 {
		// A function threaded through may have callers the workspace does not hold (an exported
		// one's): they must pass the new parameters too.
		unsearched = " Not searched: callers outside the workspace (of the functions threaded through as well), calls by a name built at run time or through a value holding the function, files jk does not read."
		nothing = "Nothing is left in the workspace: the compiler finds every declaration and call it found before, each edited."
	}
	var left []string
	if len(p.notDone) > 0 {
		left = append(left, fmt.Sprintf("the %d use%s under Not done above", len(p.notDone), plural(len(p.notDone))))
	}
	if n := len(p.evals); n > 0 {
		left = append(left, fmt.Sprintf("whether anything relied on the %d argument%s named above being evaluated once, as the compiler does not say", n, plural(n)))
	}
	if n := p.fallbacks(); n > 0 {
		left = append(left, fmt.Sprintf("the %d fallback call%s above in functions that could take the parameter (the call above gives it them)", n, plural(n)))
	}
	if len(p.generated) > 0 {
		left = append(left, "regenerating the generated files above")
	}
	for _, t := range p.targets {
		for _, name := range t.names {
			if fs := p.stillPassing[name]; len(fs) > 0 {
				left = append(left, fmt.Sprintf("the %d function%s above that still %s %s", len(fs), plural(len(fs)), map[bool]string{true: "declares", false: "declare"}[len(fs) == 1], name))
			}
		}
	}
	left = append(left, p.leftThreading()...)
	fs := p.uncalledKept()
	if len(fs) == 0 {
		if len(left) == 0 {
			return nothing + unsearched
		}
		return "Left: " + strings.Join(left, "; ") + "." + unsearched
	}
	// Kept as uncalled=false asked: not a failure, but never "Nothing is left" while functions
	// that call the change keep their old parameters (on the agent bench, tk-measure, all four
	// failed signature runs passed false and read the answer as done). No second call is offered:
	// asked again with true on the tree this one left is not the first call with the other answer.
	kept := fmt.Sprintf("the %d functions above that call %s keep their old parameters, as %s asked", len(fs), p.uncalledCallee(fs), p.form.KeepUncalled())
	if len(fs) == 1 {
		kept = fmt.Sprintf("the function above that calls %s keeps its old parameters, as %s asked", p.uncalledCallee(fs), p.form.KeepUncalled())
	}
	return "Left: " + strings.Join(append([]string{kept}, left...), "; ") + "." + unsearched
}

// exposedLine names the functions threaded that nothing in the workspace calls, every one (past a
// few, counted by directory, each named in the record), and says what that means: code outside
// the workspace that calls them must now pass the new parameters, and nothing in the workspace
// checks it; uncalled=false keeps them instead. "" for none.
func (p *sigPlan) exposedLine() string {
	n := len(p.exposed)
	if n == 0 {
		return ""
	}
	one := n == 1
	pick := func(single, many string) string {
		if one {
			return single
		}
		return many
	}
	names := make([]string, n)
	for i, e := range p.exposed {
		names[i] = e.address
	}
	list := strings.Join(names, ", ")
	if p.rec != nil && n > threadedShown {
		p.rec.add("Threaded, nothing in the workspace calls them", names)
		files := make([]countedFile, n)
		for i, e := range p.exposed {
			files[i] = countedFile{path: e.path}
		}
		var dirs []string
		for _, d := range countedDirs(files) {
			dirs = append(dirs, fmt.Sprintf("%s %d", d.dir, d.files))
		}
		list = "by directory, " + strings.Join(dirs, ", ") + "; each named in the record below"
	}
	news := strings.Join(p.newNames(), ", ")
	return fmt.Sprintf("Outside callers must change: %d function%s nothing in the workspace calls now %s %s: %s. Code outside the workspace, or a framework that calls %s by reflection or by name, must pass %s; nothing in the workspace checks those calls. To keep %s parameters instead, ask with %s.",
		n, plural(n), pick("takes", "take"), news, list, pick("it", "them"), map[bool]string{true: "it", false: "them"}[len(p.newNames()) == 1],
		pick("its", "their"), p.form.KeepUncalled())
}

// uncalledKept is the functions kept as uncalled=false asked: they call a function changed, and
// nothing in the workspace calls them.
func (p *sigPlan) uncalledKept() []string {
	var fs []string
	for _, k := range p.kept {
		if k.why == uncalledWhy {
			fs = append(fs, k.address)
		}
	}
	return fs
}

// uncalledCallee is what the functions fs call that changed: the one function, or "the functions
// changed".
func (p *sigPlan) uncalledCallee(fs []string) string {
	var callees []string
	for _, c := range p.choices {
		if !slices.Contains(fs, c.encl) || !p.targets[c.t].items[c.item].isNew() {
			continue
		}
		if a := p.targets[c.t].address; !slices.Contains(callees, a) {
			callees = append(callees, a)
		}
	}
	if len(callees) == 1 {
		return callees[0]
	}
	return "the functions changed"
}

// uncalledLine names, every one, the functions kept as uncalled=false asked, saying plainly what
// that did: they call the change directly, still take their old parameters, and pass what was
// stated. "" for none.
func (p *sigPlan) uncalledLine() string {
	fs := p.uncalledKept()
	if len(fs) == 0 {
		return ""
	}
	one := len(fs) == 1
	stated := "what was stated"
	if texts := p.statedTexts(fs); len(texts) > 0 {
		stated = strings.Join(firstN(texts, 3), " or ")
	}
	pick := func(single, many string) string {
		if one {
			return single
		}
		return many
	}
	return fmt.Sprintf("Kept as %s asked: %d function%s that %s %s directly still %s %s old parameters and %s %s, as nothing in the workspace calls %s: %s.",
		p.form.KeepUncalled(), len(fs), plural(len(fs)), pick("calls", "call"), p.uncalledCallee(fs), pick("takes", "take"), pick("its", "their"),
		pick("passes", "pass"), stated, pick("it", "them"), strings.Join(fs, ", "))
}

// leftThreading is what propagate did not reach within the levels asked: the functions it kept,
// one entry per kind, each saying plainly what they still pass and what would change it, if
// anything can. Those nothing in the workspace calls are not left, kept as uncalled=false asked,
// nor those past the levels asked: their calls pass what was stated, as asked.
func (p *sigPlan) leftThreading() []string {
	if len(p.kept) == 0 {
		return nil
	}
	const (
		kUncalled = iota // not left: kept as asked
		kNotLiteral
		kLater
		kOwn
		kClash
		kRunner
		kOutside
		kOther
	)
	type group struct {
		n              int
		callees, texts []string
		written        []string // the arguments passed as written
		name           string
	}
	var groups [kOther + 1]group
	for _, k := range p.kept {
		kind := kOther
		switch {
		case k.why == uncalledWhy:
			kind = kUncalled
		case strings.Contains(k.why, "is not a literal"):
			kind = kNotLiteral
		case strings.Contains(k.why, "is a later alternative"):
			kind = kLater
		case k.why == ownWhy:
			kind = kOwn
		case strings.HasPrefix(k.why, "it already declares or reads"):
			kind = kClash
			if name, _, ok := strings.Cut(strings.TrimPrefix(k.why, "it already declares or reads a name "), ","); ok && groups[kind].name == "" {
				groups[kind].name = name
			}
		case k.why == "called by name" || strings.HasPrefix(k.why, "annotated @"):
			kind = kRunner
		case strings.Contains(k.why, "overrides or implements"):
			kind = kOutside
		}
		g := &groups[kind]
		g.n++
		for _, c := range p.choices {
			if c.encl != k.address || !p.targets[c.t].items[c.item].isNew() {
				continue
			}
			if a := p.targets[c.t].address; !slices.Contains(g.callees, a) {
				g.callees = append(g.callees, a)
			}
			if (c.how == howFallback || c.how == 0 && c.literal) && !slices.Contains(g.texts, c.text) {
				g.texts = append(g.texts, c.text)
			}
			if c.how >= 0 && !slices.Contains(g.written, c.text) {
				g.written = append(g.written, c.text)
			}
		}
	}
	params := "parameter"
	if len(p.newNames()) > 1 {
		params = "parameters"
	}
	var out []string
	for _, kind := range []int{kNotLiteral, kLater, kOwn, kClash, kRunner, kOutside, kOther} {
		g := groups[kind]
		if g.n == 0 {
			continue
		}
		one := g.n == 1
		pick := func(single, many string) string {
			if one {
				return single
			}
			return many
		}
		callee := "the functions changed"
		if len(g.callees) == 1 {
			callee = g.callees[0]
		}
		who := fmt.Sprintf("%d function%s that %s %s", g.n, plural(g.n), pick("calls", "call"), callee)
		stated := "what was stated"
		if len(g.texts) > 0 {
			stated = strings.Join(firstN(g.texts, 3), " or ")
		}
		written := "the argument stated"
		if len(g.written) > 0 {
			written = strings.Join(firstN(g.written, 3), " or ")
		}
		still := fmt.Sprintf("%s still %s %s", who, pick("passes", "pass"), stated)
		byHand := fmt.Sprintf("only an edit by hand gives %s the new %s", pick("it", "them"), params)
		switch kind {
		case kNotLiteral:
			out = append(out, fmt.Sprintf("%s %s %s as written, which is no literal, and %s parameters: %s",
				who, pick("passes", "pass"), written, pick("keeps its", "keep their"), byHand))
		case kLater:
			out = append(out, fmt.Sprintf("%s %s %s, a later alternative, as written, and %s parameters: %s",
				who, pick("passes", "pass"), written, pick("keeps its", "keep their"), byHand))
		case kOwn:
			out = append(out, fmt.Sprintf("%s %s a value of %s own there, and %s parameters: %s",
				who, pick("passes", "pass"), pick("its", "their"), pick("keeps its", "keep their"), byHand))
		case kClash:
			name := "of the new parameter"
			if g.name != "" {
				name = g.name
			}
			out = append(out, fmt.Sprintf("%s: %s already %s the name %s, and renaming that lets this call give %s the %s",
				still, pick("it", "they"), pick("uses", "use"), name, pick("it", "them"), params))
		case kRunner:
			out = append(out, fmt.Sprintf("%s: a runner or framework calls %s, so %s parameters stay as they are", still, pick("it", "them"), pick("its", "their")))
		case kOutside:
			out = append(out, fmt.Sprintf("%s: %s or %s code outside the workspace, so %s parameters cannot change",
				still, pick("it overrides", "they override"), pick("implements", "implement"), pick("its", "their")))
		default:
			out = append(out, fmt.Sprintf("%s: %s %s parameters, for the reasons above", still, pick("it keeps", "they keep"), pick("its", "their")))
		}
	}
	return out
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

// listed names functions, every one: past a few, after their count.
func listed(fs []string) string {
	if len(fs) <= threadedShown {
		return strings.Join(fs, ", ")
	}
	return fmt.Sprintf("%d functions (%s)", len(fs), strings.Join(fs, ", "))
}

// keptLine names every function propagate left its parameters, with why: those whose calls pass
// what was stated, then those whose calls pass their own (an argument written as it is, the
// parameter it was threaded). A refusal says what would be kept: nothing was. "" for none.
func (p *sigPlan) keptLine(refused bool) string {
	return keptLines(p.kept, refused)
}

func keptLines(kept []sigKept, refused bool) string {
	verb := "Kept"
	if refused {
		verb = "Would keep"
	}
	var lines []string
	for _, own := range []bool{false, true} {
		var whys []string
		by := map[string][]string{}
		for _, k := range kept {
			if k.own != own || !refused && k.why == uncalledWhy {
				continue // a kept change names these on their own line (uncalledLine)
			}
			if _, ok := by[k.why]; !ok {
				whys = append(whys, k.why)
			}
			by[k.why] = append(by[k.why], k.address)
		}
		if len(whys) == 0 {
			continue
		}
		var parts []string
		for _, w := range whys {
			shown := w
			if w == uncalledWhy && len(by[w]) > 1 {
				shown = "nothing in the workspace calls them"
			}
			parts = append(parts, strings.Join(by[w], ", ")+" ("+shown+")")
		}
		passing := "their calls passing what was stated"
		if own {
			passing = "their calls passing their own"
		}
		lines = append(lines, fmt.Sprintf("%s their parameters, %s: %s.", verb, passing, strings.Join(parts, "; ")))
	}
	return strings.Join(lines, "\n")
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
