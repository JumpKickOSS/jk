package refactor

import (
	"fmt"
	"io/fs"
	"jumpkick.build/jk/internal/callform"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// What a change of parameters needs beyond the lists: how the new list's items address the old
// parameters (by name, by position, a destructured one by its pattern, an unnamed one by the name
// the family's other declarations give it), what a refusal lists, whether an argument names what
// the calls can see, which imports the edited files then need or no longer use, which generated
// declarations implement the interface too, and an address written with an import's name.

// sigParams is the old list as the new list's items address it.
type sigParams struct {
	address string
	ask     string            // the address as asked, for the call a refusal offers
	form    callform.Form     // how a refusal says the call to make instead
	asked   sigAsked          // the call as asked: its propagate and uncalled=false go in every Try:
	path    string            // the primary declaration's file
	items   []syntactic.Param // the primary declaration's
	texts   []string          // each one's text
	// names is the name each is known by: its own, else the one the family's other declarations
	// give it ("" for none); elsewhere marks the latter.
	names     []string
	elsewhere []bool
	pats      []string // a destructured one's pattern, spaces folded; "" otherwise
	patTexts  []string // the same as written
	types     []string // each one's type as written, "" for none
}

// guess is the old parameter without a name whose type name is written as name ("driver" for
// "{ maxAliasLength }: Driver"), or -1: what a name it does not have most likely meant.
func (o *sigParams) guess(name string) int {
	if name == "" {
		return -1
	}
	for i, t := range o.types {
		if o.names[i] != "" || t == "" {
			continue
		}
		w := strings.TrimRight(t, "[]?*")
		if j := strings.LastIndexAny(w, ".*[ (<"); j >= 0 {
			w = w[j+1:]
		}
		if strings.EqualFold(w, name) {
			return i
		}
	}
	return -1
}

// guessLine is what the refusal of name says first when guess finds the parameter meant.
func (o *sigParams) guessLine(name string) string {
	i := o.guess(name)
	if i < 0 {
		return ""
	}
	return fmt.Sprintf(" Parameter %d `%s` has no name; to keep it, give %d.", i+1, strings.Join(strings.Fields(o.texts[i]), " "), i+1)
}

// fold is s with its runs of spaces made one, and none next to brackets and punctuation.
func fold(s string) string {
	var b strings.Builder
	f := strings.Fields(s)
	for i, w := range f {
		if i > 0 {
			prev := f[i-1][len(f[i-1])-1]
			if !strings.ContainsRune("{[(,:;", rune(prev)) && !strings.ContainsRune("}])},:;", rune(w[0])) {
				b.WriteByte(' ')
			}
		}
		b.WriteString(w)
	}
	return b.String()
}

// index is the old parameter spec addresses (its position from 1, its name, its pattern), or -1.
func (o *sigParams) index(spec string) int {
	if k, err := strconv.Atoi(spec); err == nil {
		if k >= 1 && k <= len(o.items) {
			return k - 1
		}
		return -1
	}
	if i := slices.Index(o.names, spec); i >= 0 && spec != "" {
		return i
	}
	if f := fold(spec); f != "" {
		if i := slices.Index(o.pats, f); i >= 0 {
			return i
		}
	}
	return -1
}

// declared is the old parameters in order, as a refusal lists them, with how to keep each.
func (o *sigParams) declared() string {
	if len(o.items) == 0 {
		return o.address + " declares no parameter."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s declares (keep one by its name or position):", o.address)
	for i := range o.items {
		fmt.Fprintf(&b, "\n  %d  %s", i+1, clip(strings.Join(strings.Fields(o.texts[i]), " "), 100))
		switch {
		case o.pats[i] != "":
			fmt.Fprintf(&b, "  (no name: give %d or %s)", i+1, strings.Join(strings.Fields(o.patTexts[i]), " "))
		case o.elsewhere[i]:
			fmt.Fprintf(&b, "  (no name here: give %d or %s, its name in the other declarations)", i+1, o.names[i])
		case o.names[i] == "":
			fmt.Fprintf(&b, "  (no name: give %d)", i+1)
		}
	}
	return b.String()
}

// try is the call that asks again with params' item at replaced by with (left out when with is
// empty), in the asking channel's form, with propagate and uncalled=false as the asker gave
// them: what a refusal of that item offers to copy.
func (o *sigParams) try(params []string, at int, with ...string) string {
	fixed := slices.Concat(params[:at:at], with, params[at+1:])
	if len(fixed) == 0 {
		fixed = []string{""}
	}
	address := o.ask
	if address == "" {
		address = o.address
	}
	return o.form.SignatureThreaded(address, fixed, o.asked.levels, o.asked.keepUncalled)
}

// rest is the old rest parameter (the one taking the rest of the arguments) when it has a name
// an argument can read it by, else -1.
func (o *sigParams) rest() int {
	for i, it := range o.items {
		if it.Variadic && o.names[i] != "" {
			return i
		}
	}
	return -1
}

// unusedRest is rest when no item of params passes on what calls passed for it ("..." or an item
// keeping it, or an argument reading it), else -1.
func (o *sigParams) unusedRest(params []string) int {
	r := o.rest()
	if r < 0 {
		return -1
	}
	for _, s := range params {
		decl, arg, has := strings.Cut(s, sigSpecSep)
		decl = strings.TrimSpace(decl)
		switch {
		case strings.TrimSpace(s) == sigRest:
			return -1
		case !has && (decl == strconv.Itoa(r+1) || decl == o.names[r] || o.index(decl) < 0 && strings.Contains(decl, o.names[r])):
			return -1
		case has && slices.ContainsFunc(freeNamesIn(o.path, arg, nil), func(f freeName) bool { return f.name == o.names[r] }):
			return -1
		}
	}
	return r
}

// asList is the declaration of the old rest parameter i as one that takes its arguments as one
// list ("alias: string[]" for "...alias: string[]"), "" when the language has none.
func (o *sigParams) asList(i int) string {
	return syntactic.ListParam(o.path, strings.Join(strings.Fields(o.texts[i]), " "))
}

// reshapes reports whether old parameter i may be redeclared as taking, or no longer taking, the
// rest of the arguments with no argument said: the language spells the list its calls passed
// (ListOf) or the spread of the one they passed (SpreadOf).
func (o *sigParams) reshapes(i int) bool {
	if o.items[i].Variadic {
		return syntactic.ListOf(o.path, o.types[i], nil) != ""
	}
	return syntactic.SpreadOf(o.path, "x") != ""
}

// restForm is the sentence a refusal adds where the old list has a rest parameter: how an
// argument reads it and how it becomes one list; "" without one.
func (o *sigParams) restForm() string {
	r := o.rest()
	if r < 0 {
		return ""
	}
	l := o.asList(r)
	if l == "" {
		return ""
	}
	return fmt.Sprintf(" The rest parameter %s's name stands for what a call passes there; %q keeps it as one list.", o.names[r], l)
}

// restHint is restForm where no item of params passes the rest parameter on.
func (o *sigParams) restHint(params []string) string {
	if o.unusedRest(params) < 0 {
		return ""
	}
	return o.restForm()
}

// meant is the item a refused one (decl, not a parameter nor a declaration) was most likely meant
// as: the old parameter its name guesses (a type's name for an unnamed one, a rest parameter
// written with its dots, a near spelling), with its argument; nil when none.
func (o *sigParams) meant(decl, arg string, has bool) []string {
	with := func(s string) []string {
		if has {
			return []string{s + sigSpecSep + strings.TrimSpace(arg)}
		}
		return []string{s}
	}
	if i := o.guess(decl); i >= 0 {
		return with(strconv.Itoa(i + 1))
	}
	bare := strings.TrimSuffix(strings.TrimPrefix(decl, "..."), "...")
	if i := o.index(bare); i >= 0 && bare != decl {
		return with(bare)
	}
	if name, ok := args.Closest(bare, slices.DeleteFunc(slices.Clone(o.names), func(n string) bool { return n == "" })); ok {
		return with(name)
	}
	return nil
}

// zero is the value of the new parameter d a Try: line offers every call to pass, so that the
// call it offers applies as written (syntactic.ZeroOf: "" for a string, 0, false, nil, an empty
// list); where no value is honest (a function type, a rest parameter, a boxed number) it is
// unknownArg, which a call asking with it is refused for, naming what to write there.
func (o *sigParams) zero(d syntactic.ParamDecl) string {
	if z := syntactic.ZeroOf(o.path, d); z != "" {
		return z
	}
	return unknownArg
}

// unknownArg stands in a Try: line for the argument only the asker can say.
const unknownArg = "<expression>"

// valueFor is zero for the parameter decl declares, read in this language or written in another's.
func (o *sigParams) valueFor(decl string) string {
	d, ok, _ := syntactic.ReadParam(o.path, decl)
	if !ok || d.Type == "" {
		for _, sp := range syntactic.ParamSpellings(o.path, decl) {
			if d2, ok2, _ := syntactic.ReadParam(o.path, sp); ok2 {
				d = d2
				break
			}
		}
	}
	return o.zero(d)
}

// declaredAs is the item a refused one (decl, neither an old parameter nor a declaration here)
// was most likely meant as: the old parameter meant guesses; else, for a bare name, the new
// parameter declared in this language with the type its argument reads as (a literal's, or the
// old parameter's it passes alone) and that argument (or the type's zero when none was given):
// the new parameter is never dropped from the call a refusal offers. nil when decl is neither.
func (o *sigParams) declaredAs(decl, arg string, has bool) []string {
	if m := o.meant(decl, arg, has); m != nil {
		return m
	}
	name := strings.TrimSpace(decl)
	if !isBareName(name) {
		return nil
	}
	arg = strings.TrimSpace(arg)
	typ := ""
	if has {
		for _, a := range splitAlts(arg) {
			if typ = syntactic.LiteralType(o.path, a); typ != "" {
				break
			}
			if i := o.index(a); i >= 0 && !o.items[i].Variadic {
				typ = o.types[i]
				break
			}
		}
	}
	if typ == "" {
		typ = "<type>"
	}
	d := syntactic.ParamOf(o.path, name, typ)
	if d == "" {
		return nil
	}
	if !has {
		arg = o.zero(syntactic.ParamDecl{Name: name, Type: typ})
	}
	return []string{d + sigSpecSep + arg}
}

// spreadPositions is the argument a with each spread of an old parameter written by its position
// ("...3", the dots before the digits; not inside quotes) written by its name, as substitute
// reads it; refused where the parameter has no name.
func (o *sigParams) spreadPositions(a string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(a); {
		if c := a[i]; c == '"' || c == '\'' || c == '`' {
			j := i + 1
			for j < len(a) && a[j] != c {
				if a[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j+1, len(a))
			b.WriteString(a[i:j])
			i = j
			continue
		}
		if !strings.HasPrefix(a[i:], "...") {
			b.WriteByte(a[i])
			i++
			continue
		}
		j := i + 3
		for j < len(a) && a[j] >= '0' && a[j] <= '9' {
			j++
		}
		k, err := strconv.Atoi(a[i+3 : j])
		if err != nil || j < len(a) && isWordByte(a[j]) || k < 1 || k > len(o.items) {
			b.WriteString(a[i : i+3])
			i += 3
			continue
		}
		if o.names[k-1] == "" {
			return "", refuse("Nothing was edited: %q spreads parameter %d, which has no name an argument can read it by; change those calls by hand.", a, k)
		}
		b.WriteString("..." + o.names[k-1])
		i = j
	}
	return b.String(), nil
}

// splitList is s cut at its commas outside brackets, type arguments and quotes: one element when it
// has none.
func splitList(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(s) && s[i] != c; i++ {
				if s[i] == '\\' {
					i++
				}
			}
		case c == '(' || c == '[' || c == '{', c == '<' && !strings.HasPrefix(s[i:], "<-"):
			depth++
		case c == ')' || c == ']' || c == '}', c == '>' && i > 0 && s[i-1] != '=' && s[i-1] != '-':
			depth--
		case c == ',' && depth <= 0:
			out = append(out, strings.TrimSpace(s[start:i]))
			start = i + 1
		}
	}
	return append(out, strings.TrimSpace(s[start:]))
}

// parseSigItems reads params against the old list: each item an old parameter kept (its name,
// its position from 1, or a destructured one's pattern), a declaration of one under an old
// parameter's name or pattern (its calls pass what they passed), a declaration with what calls
// pass after " <- " (alternatives separated by " else "), or "..." for every old parameter the
// list does not name otherwise, in order. A new parameter declared with no argument passes, at
// each call, its own name where the call sees it, else fallback (the pack's value for a caller
// without one), where fallback gives one for the type; else it is refused with the call to ask
// instead.
func parseSigItems(params []string, o *sigParams, fallback func(syntactic.ParamDecl) string) ([]sigItem, error) {
	if len(params) == 1 && strings.TrimSpace(params[0]) == "" {
		params = nil
	}
	used := map[int]string{}
	var items []sigItem
	rest := -1
	for at, s := range params {
		if strings.TrimSpace(s) == sigRest {
			if rest >= 0 {
				return nil, refuse("Nothing was edited: %q appears twice in params; it stands for every old parameter not named otherwise.\nTry: %s", sigRest, o.try(params, at))
			}
			rest = len(items)
			continue
		}
		it := sigItem{spec: s, from: -1}
		decl, arg, has := strings.Cut(s, sigSpecSep)
		decl = strings.TrimSpace(decl)
		if len(splitList(decl)) > 1 {
			// "now, run": two parameters in one item, which another spelling of a declaration
			// ("type name") would read as one named run of a type "now,".
			var each []string
			for _, one := range splitList(s) {
				if one != "" {
					each = append(each, one)
				}
			}
			return nil, refuse("Nothing was edited: %q is a list, and params takes one argument each, for one parameter.\nTry: %s", s, o.try(params, at, each...))
		}
		it.arg, it.hasArg = strings.TrimSpace(arg), has
		dots := has && it.arg == sigRest
		if dots {
			// "x <- ...": what the calls passed for x, which is x kept (a rest parameter made a
			// list, each call passing the list of what it passed); the agent bench wrote it for
			// typeorm's buildAlias and the dots were spliced into every call. For a new parameter
			// the calls passed nothing: refused below.
			has, it.arg, it.hasArg = false, "", false
		}
		if has && it.arg == "" {
			fix := decl + sigSpecSep + o.valueFor(decl)
			if o.index(decl) >= 0 {
				fix = decl
			}
			return nil, refuse("Nothing was edited: %q gives no argument after %q.\nTry: %s", s, strings.TrimSpace(sigSpecSep), o.try(params, at, fix))
		}
		if has {
			it.alts = splitAlts(it.arg)
			if slices.Contains(it.alts, "") {
				kept := slices.DeleteFunc(slices.Clone(it.alts), func(a string) bool { return a == "" })
				fix := decl
				if len(kept) > 0 {
					fix = decl + sigSpecSep + strings.Join(kept, sigElse)
				}
				return nil, refuse("Nothing was edited: %q has an empty alternative around %q.\nTry: %s", s, strings.TrimSpace(sigElse), o.try(params, at, fix))
			}
			for _, a := range it.alts {
				if strings.HasPrefix(a, "<") && strings.HasSuffix(a, ">") {
					// A placeholder of an answer (unknownArg) asked with as it was: only the asker
					// knows the value.
					return nil, refuse("Nothing was edited: %q still holds %s, which stands for what every call passes there: write that value (no zero value of the type is one jk can choose).", s, a)
				}
			}
			for k, a := range it.alts {
				named, err := o.spreadPositions(a)
				if err != nil {
					return nil, err
				}
				it.alts[k] = named
			}
			it.arg = strings.Join(it.alts, sigElse)
			// A stated value is written into every call as it is: it must be one argument of the
			// language. An elision ("[...]", "/* same */") means what the calls passed, which an old
			// parameter has (as "x <- ..." says); anything else unread is refused.
			for _, a := range it.alts {
				ok, err := syntactic.ArgExpr(o.path, a)
				if err != nil {
					return nil, refuse("Nothing was edited: %q was not read whole: %v.", a, err)
				}
				if ok {
					continue
				}
				if len(it.alts) == 1 && elision(a) {
					it.elided, dots = a, true
					has, it.arg, it.hasArg, it.alts = false, "", false, nil
					break
				}
				fix := decl
				if !o.isOld(decl) {
					// Never a value in the asker's place: only the asker knows what was meant.
					fix = decl + sigSpecSep + unknownArg
				}
				return nil, refuse("Nothing was edited: %q does not read as one expression in %s, and a stated argument is written into every call as it is: write one expression there.\nTry: %s",
					a, o.path, o.try(params, at, fix))
			}
		}
		if _, err := strconv.Atoi(decl); err == nil {
			if it.from = o.index(decl); it.from < 0 {
				return nil, refuse("Nothing was edited: %s has no parameter %s.\n%s\nTry (without it): %s", o.address, decl, o.declared(), o.try(params, at))
			}
			it.variadic = o.items[it.from].Variadic
		} else if i := o.index(decl); i >= 0 {
			it.from = i
			it.variadic = o.items[i].Variadic
		} else {
			d, ok, err := syntactic.ReadParam(o.path, decl)
			if err != nil {
				return nil, refuse("Nothing was edited: %q was not read whole: %v.", decl, err)
			}
			spelled, sd, readings, err := o.spelling(decl, d, ok)
			if err != nil {
				return nil, refuse("Nothing was edited: %q was not read whole: %v.", decl, err)
			}
			if len(readings) > 1 {
				with := func(r string) string {
					if has {
						return r + sigSpecSep + it.arg
					}
					return r
				}
				return nil, refuse("Nothing was edited: %q declares a parameter here as %s; say which.\nTry: %s",
					decl, quoteOr(readings), o.try(params, at, with(readings[0])))
			}
			if spelled != "" {
				it.respelled, decl, d, ok = decl, spelled, sd, true
			}
			if !ok {
				return nil, refuse("Nothing was edited: %q is no parameter of %s, nor one named parameter's declaration.\n%s\nA new parameter is \"declaration%sargument\"%s.\nTry: %s",
					decl, o.address, o.declared(), sigSpecSep, o.restHint(params), o.try(params, at, o.declaredAs(decl, arg, has)...))
			}
			it.decl, it.d, it.variadic = decl, d, d.Variadic
			key := d.Name
			if key == "" {
				key = d.Pattern
			}
			if i := o.index(key); i >= 0 {
				it.from = i
			} else if dots {
				// A new parameter's calls passed nothing for it: the dots stand for nothing. What
				// is offered: its declaration alone where the pack has a value for its type (each
				// call passes its name where it sees it, else that one), else its zero.
				fix := decl + sigSpecSep + unknownArg // what only the asker can say
				elided := sigRest
				if it.elided != "" {
					elided = it.elided
				}
				return nil, refuse("Nothing was edited: %s is a new parameter, so %q stands for nothing its calls passed; say what every call passes for it.\nTry: %s",
					strings.TrimSpace(s), elided, o.try(params, at, fix))
			} else if !has {
				name := d.Name
				if name == "" {
					name = d.Pattern
				}
				if fb := fallback(d); fb != "" && d.Name != "" {
					// Each call passes the parameter's name where it sees it, else the fallback.
					it.own, it.hasArg, it.arg, it.alts = true, true, d.Name, []string{d.Name}
				} else {
					// A declaration with its type is a new parameter, which stays in the call offered
					// (a near name of an old one is said, never put in its place); a bare name is most
					// likely an old one misspelt.
					fix, restLine := decl+sigSpecSep+o.zero(d), ""
					if m := o.meant(name, "", false); m != nil && d.Type == "" {
						fix = m[0]
					} else if r := o.unusedRest(params); r >= 0 && !d.Variadic && m == nil {
						fix, restLine = decl+sigSpecSep+o.names[r], o.restForm()
					}
					return nil, refuse("Nothing was edited: %s is a new parameter; say what every call passes for it: %q.%s If you meant one %s declares, keep it by its name or position.%s\n%s\nTry: %s",
						name, decl+sigSpecSep+"<expression>", o.guessLine(name), o.address, restLine, o.declared(), o.try(params, at, fix))
				}
			}
		}
		if it.from >= 0 {
			if prev, dup := used[it.from]; dup {
				return nil, refuse("Nothing was edited: %q and %q are both the old parameter %d `%s`.\nTry (without the second): %s", prev, s, it.from+1, o.texts[it.from], o.try(params, at))
			}
			used[it.from] = s
			if !has && it.variadic != o.items[it.from].Variadic {
				// A rest parameter redeclared as one that takes a list: each call passes the list of
				// what it passed; the reverse spreads the list a call passed.
				if !o.reshapes(it.from) {
					return nil, refuse("Nothing was edited: %q changes whether %s takes the rest of the arguments; say what every call passes for it after %q.\nTry: %s",
						s, o.texts[it.from], strings.TrimSpace(sigSpecSep), o.try(params, at, decl+sigSpecSep+"<expression>"))
				}
				it.reshape = true
			}
		}
		items = append(items, it)
	}
	if rest >= 0 {
		var fill []sigItem
		for i := range o.items {
			if _, ok := used[i]; !ok {
				fill = append(fill, sigItem{spec: strconv.Itoa(i + 1), from: i, variadic: o.items[i].Variadic})
			}
		}
		items = slices.Insert(items, rest, fill...)
	}
	for k := range items {
		if err := o.declaredAlready(&items[k], k, params); err != nil {
			return nil, err
		}
	}
	return items, nil
}

// declaredAlready marks the item at k declared when it states as new (a declaration with what
// calls pass) a parameter the function declares already under that name, with that type at that
// place: a hand edit made first, or this change asked again (the call an answer's Left: offers).
// The same name with another type or at another place is refused, saying which, unless the
// argument reads the old parameter's own name (it is then redeclared, as before).
func (o *sigParams) declaredAlready(it *sigItem, k int, params []string) error {
	if it.from < 0 || it.decl == "" || !it.hasArg || it.own || it.reshape || it.d.Name == "" || it.d.Name != o.names[it.from] ||
		it.d.Variadic || o.items[it.from].Variadic {
		return nil // a rest parameter redeclared is reshaped, its calls' list read
	}
	sameType := fold(it.d.Type) == fold(o.types[it.from])
	if sameType && k == it.from {
		it.declared = true
		return nil
	}
	for _, a := range it.alts {
		if slices.ContainsFunc(freeNamesIn(o.path, a, nil), func(f freeName) bool { return f.name == it.d.Name }) {
			return nil
		}
	}
	var which []string
	if !sameType {
		which = append(which, fmt.Sprintf("as `%s`, not `%s`", strings.Join(strings.Fields(o.texts[it.from]), " "), it.decl))
	}
	if k != it.from {
		which = append(which, fmt.Sprintf("as parameter %d, where the list puts it %d", it.from+1, k+1))
	}
	at := slices.IndexFunc(params, func(s string) bool { return strings.TrimSpace(s) == it.spec })
	if sameType || at < 0 {
		return refuse("Nothing was edited: %s declares %s already, %s. Say it as declared, or keep it by its name and add the parameter under another.\n%s",
			o.address, it.d.Name, strings.Join(which, " and "), o.declared())
	}
	// Another type (or optionality): what follows "<-" makes the item a new parameter, which the
	// old one's name refuses. Without it, the item keeps that parameter, its calls' arguments with
	// it, and retypes it: what an agent asking this wanted, and did by hand after the refusal.
	_, arg, _ := strings.Cut(it.spec, strings.TrimSpace(sigSpecSep))
	return refuse("Nothing was edited: %s declares %s already, %s; \"%s %s\" makes it a new parameter. To keep %s, with what calls pass for it, and declare it as `%s`, give the declaration alone.\nTry: %s\n%s",
		o.address, it.d.Name, strings.Join(which, " and "), strings.TrimSpace(sigSpecSep), strings.TrimSpace(arg),
		it.d.Name, it.decl, o.try(params, at, it.decl), o.declared())
}

// isOld reports whether decl names or redeclares one of the old parameters.
func (o *sigParams) isOld(decl string) bool {
	if o.index(decl) >= 0 {
		return true
	}
	if d, ok, _ := syntactic.ReadParam(o.path, decl); ok && (o.index(d.Name) >= 0 || o.index(d.Pattern) >= 0) {
		return true
	}
	for _, sp := range syntactic.ParamSpellings(o.path, decl) {
		if d, ok, _ := syntactic.ReadParam(o.path, sp); ok && o.index(d.Name) >= 0 {
			return true
		}
	}
	return false
}

// elision reports whether a is an elision meaning "as it is": dots, brackets, white space and
// comments, nothing else ("[...]", "{...}", "(...)", "/* same */").
func elision(a string) bool {
	var b strings.Builder
	for i := 0; i < len(a); {
		switch {
		case strings.HasPrefix(a[i:], "/*"):
			j := strings.Index(a[i+2:], "*/")
			if j < 0 {
				return false
			}
			i += j + 4
		case strings.HasPrefix(a[i:], "//"):
			j := strings.IndexByte(a[i:], '\n')
			if j < 0 {
				j = len(a) - i
			}
			i += j
		case strings.ContainsRune("()[]{} \t\r\n", rune(a[i])):
			i++
		default:
			b.WriteByte(a[i])
			i++
		}
	}
	rest := b.String()
	return rest == "" || rest == sigRest || rest == "…"
}

// spelling is decl, read as d (ok when it reads as a declaration in the file's language), written
// in another language's form: the file's language's spelling of it when exactly one reading names
// an old parameter, or none does and decl reads only one way there; "" to take decl as it reads.
// readings are the spellings when decl reads several ways and none is the one meant.
func (o *sigParams) spelling(decl string, d syntactic.ParamDecl, ok bool) (string, syntactic.ParamDecl, []string, error) {
	alts := syntactic.ParamSpellings(o.path, decl)
	if len(alts) == 0 || ok && (o.index(d.Name) >= 0 || o.index(d.Pattern) >= 0) {
		return "", d, nil, nil
	}
	// A reading naming the parameter after a type of the language's own is no reading.
	ok = ok && syntactic.PlausibleParam(o.path, d)
	var reads []syntactic.ParamDecl
	var old []int
	for i, a := range alts {
		ad, aok, err := syntactic.ReadParam(o.path, a)
		if err != nil {
			return "", d, nil, err
		}
		reads = append(reads, ad)
		if aok && o.index(ad.Name) >= 0 {
			old = append(old, i)
		}
	}
	switch {
	case len(old) == 1:
		return alts[old[0]], reads[old[0]], nil, nil
	case ok:
		return "", d, nil, nil // its own language's reading, which names no old parameter either
	case len(alts) == 1:
		return alts[0], reads[0], nil, nil
	}
	return "", d, alts, nil
}

// quoteOr is each of xs quoted, the last after "or".
func quoteOr(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = strconv.Quote(x)
	}
	if len(q) < 2 {
		return strings.Join(q, "")
	}
	return strings.Join(q[:len(q)-1], ", ") + " or " + q[len(q)-1]
}

// freeName is a name an argument reads that is no old parameter's.
type freeName struct {
	name string
	qual bool // a member is read through it (name.x)
}

// freeNames is the names tmpl reads that are not in olds: each word outside quotes, not a member
// after a dot, not a key before a colon, not part of a number.
func freeNames(tmpl string, olds map[string]bool) []freeName {
	return freeNamesOf(tmpl, codeMask(tmpl, false), olds)
}

// freeNamesIn is freeNames in the language of the file path, where a template string's
// substitutions (syntactic.Substitutes) are code whose names are read.
func freeNamesIn(path, tmpl string, olds map[string]bool) []freeName {
	return freeNamesOf(tmpl, codeMask(tmpl, syntactic.Substitutes(path)), olds)
}

func freeNamesOf(tmpl, code string, olds map[string]bool) []freeName {
	var out []freeName
	seen := map[string]bool{}
	for i := 0; i < len(code); {
		c := code[i]
		switch {
		case c >= '0' && c <= '9':
			for i < len(code) && (isWordByte(code[i]) || code[i] == '.') {
				i++
			}
		case isWordStart(c):
			j := i + 1
			for j < len(code) && isWordByte(code[j]) {
				j++
			}
			word := code[i:j]
			before := strings.TrimRight(code[:i], " \t")
			after := strings.TrimLeft(code[j:], " \t")
			member := strings.HasSuffix(before, ".") && !strings.HasSuffix(before, "...") || strings.HasSuffix(before, "?.")
			key := (strings.HasPrefix(after, ":") || strings.HasPrefix(after, "?:")) && !strings.HasPrefix(after, ":=") && !strings.HasSuffix(before, "?")
			if !member && !key && !olds[word] && !seen[word] {
				seen[word] = true
				out = append(out, freeName{word, strings.HasPrefix(code[j:], ".")})
			}
			i = j
		default:
			i++
		}
	}
	return out
}

// codeMask is s with every quoted string's text and quotes blanked (the same length, so a word's
// place is the same in both), and, where subs, a template string's substitutions (${...}) left as
// the code they are.
func codeMask(s string, subs bool) string {
	b := []byte(s)
	var scan func(i int, closer byte) int
	scan = func(i int, closer byte) int {
		depth := 0
		for i < len(s) {
			c := s[i]
			switch {
			case closer != 0 && c == closer && depth == 0:
				return i
			case c == '{':
				depth++
				i++
			case c == '}':
				depth--
				i++
			case c == '"' || c == '\'' || c == '`':
				b[i] = ' '
				i++
				for i < len(s) && s[i] != c {
					switch {
					case s[i] == '\\':
						b[i] = ' '
						i++
						if i < len(s) {
							b[i] = ' '
							i++
						}
					case c == '`' && subs && s[i] == '$' && i+1 < len(s) && s[i+1] == '{':
						b[i], b[i+1] = ' ', ' '
						i = scan(i+2, '}')
						if i < len(s) {
							b[i] = ' '
							i++
						}
					default:
						b[i] = ' '
						i++
					}
				}
				if i < len(s) {
					b[i] = ' '
					i++
				}
			default:
				i++
			}
		}
		return i
	}
	scan(0, 0)
	return string(b)
}

// sigScope answers what a file's code can name: its own names, its package's other files' (in a
// language whose files share a scope by directory), its language's globals, and the packages the
// workspace imports by name.
type sigScope struct {
	root  string
	names map[string]map[string]bool // by file
	dirs  map[string]map[string]bool // by directory, its files' names (a language that shares them)
	// imports is, by the name code uses it by, each package path imported under it: first the
	// primary declaration's file's, then the edited files', then the workspace's.
	imports map[string][]string
	scanned bool
	// lang is a file of the language edited, for its standard library.
	lang string
	// tops is, by file (or by directory where its files share a scope), the top-level names.
	tops map[string]map[string]bool
}

func newSigScope(root string) *sigScope {
	return &sigScope{root: root, names: map[string]map[string]bool{}, dirs: map[string]map[string]bool{}, imports: map[string][]string{}, tops: map[string]map[string]bool{}}
}

func (sc *sigScope) fileNames(p string, src []byte) map[string]bool {
	if ns, ok := sc.names[p]; ok {
		return ns
	}
	if src == nil {
		src, _ = os.ReadFile(filepath.Join(sc.root, filepath.FromSlash(p)))
	}
	ns, _ := syntactic.Names(p, src)
	sc.names[p] = ns
	return ns
}

// sees reports whether code placed in the file p (holding src) can name name.
func (sc *sigScope) sees(p string, src []byte, n freeName) bool {
	if syntactic.Global(p, n.name) || sc.fileNames(p, src)[n.name] {
		return true
	}
	if !syntactic.Qualified(p) {
		return false
	}
	dir := path.Dir(p)
	ns, ok := sc.dirs[dir]
	if !ok {
		ns = map[string]bool{}
		ents, _ := os.ReadDir(filepath.Join(sc.root, filepath.FromSlash(dir)))
		for _, e := range ents {
			q := path.Join(dir, e.Name())
			if e.IsDir() || path.Ext(q) != path.Ext(p) {
				continue
			}
			for k := range sc.fileNames(q, nil) {
				ns[k] = true
			}
		}
		sc.dirs[dir] = ns
	}
	if ns[n.name] {
		return true
	}
	return n.qual && len(sc.resolve(n.name)) == 1
}

// packageBinder is the file and line of a top-level declaration of name in another file of p's
// package, in a language whose files share their package's top-level names (syntactic.TopLevel):
// what a function in p sees bare though p does not declare it.
func (sc *sigScope) packageBinder(p string, src []byte, name string) (string, int, bool) {
	if !syntactic.Qualified(p) {
		return "", 0, false
	}
	_, pkg, _ := syntactic.TopLevel(p, src, name)
	dir := path.Dir(p)
	ents, _ := os.ReadDir(filepath.Join(sc.root, filepath.FromSlash(dir)))
	for _, e := range ents {
		q := path.Join(dir, e.Name())
		if e.IsDir() || q == p || path.Ext(q) != path.Ext(p) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(sc.root, filepath.FromSlash(q)))
		if err != nil {
			continue
		}
		if at, other, ok := syntactic.TopLevel(q, b, name); ok && other == pkg {
			return q, posOf(lineStarts(b), at).Line, true
		}
	}
	return "", 0, false
}

// learn records the imports of the file p holding src.
func (sc *sigScope) learn(p string, src []byte) {
	_, imps, ok := syntactic.Imports(p, src)
	if !ok {
		return
	}
	sc.lang = p
	for _, im := range imps {
		if im.Name == "_" || im.Name == "." {
			continue
		}
		if !slices.Contains(sc.imports[im.Name], im.Path) {
			sc.imports[im.Name] = append(sc.imports[im.Name], im.Path)
		}
	}
}

// resolve is the package paths name is imported as: those the files learnt give, else those the
// workspace's files give, else the standard library's of that name. Where several are, the
// standard library's one is it, as goimports takes it.
func (sc *sigScope) resolve(name string) []string {
	ps := sc.imports[name]
	if len(ps) == 0 {
		sc.scan()
		ps = sc.imports[name]
	}
	if len(ps) == 0 {
		return syntactic.StdPackages(sc.lang, name)
	}
	if len(ps) > 1 {
		std := syntactic.StdPackages(sc.lang, name)
		if in := slices.DeleteFunc(slices.Clone(ps), func(p string) bool { return !slices.Contains(std, p) }); len(in) == 1 {
			return in
		}
	}
	return ps
}

// scan learns every source file's imports in the workspace (once).
func (sc *sigScope) scan() {
	if sc.scanned {
		return
	}
	sc.scanned = true
	learnt := map[string][]string{}
	_ = filepath.WalkDir(sc.root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if full != sc.root && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(sc.root, full)
		p := filepath.ToSlash(rel)
		if !syntactic.Qualified(p) {
			return nil
		}
		src, err := os.ReadFile(full)
		if err != nil {
			return nil
		}
		_, imps, ok := syntactic.Imports(p, src)
		if !ok {
			return nil
		}
		for _, im := range imps {
			if im.Name != "_" && im.Name != "." && !slices.Contains(learnt[im.Name], im.Path) {
				learnt[im.Name] = append(learnt[im.Name], im.Path)
			}
		}
		return nil
	})
	for k, ps := range learnt {
		if len(sc.imports[k]) == 0 {
			sc.imports[k] = ps
		}
	}
}

// qualifiers is the qualifiers written in s (x of x.y, outside quotes, not itself after a dot).
func qualifiers(s string) []string {
	var out []string
	for _, n := range freeNames(s, nil) {
		if n.qual && !slices.Contains(out, n.name) {
			out = append(out, n.name)
		}
	}
	return out
}

// requalify is s with each qualifier in to written as its value ("" drops it with its dot).
func requalify(s string, to map[string]string) string {
	if len(to) == 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			j := i + 1
			for j < len(s) && s[j] != c {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j+1, len(s))
			b.WriteString(s[i:j])
			i = j
		case isWordStart(c) && (i == 0 || !isWordByte(s[i-1])):
			j := i + 1
			for j < len(s) && isWordByte(s[j]) {
				j++
			}
			word := s[i:j]
			before := strings.TrimRight(s[:i], " \t")
			if v, ok := to[word]; ok && strings.HasPrefix(s[j:], ".") && (!strings.HasSuffix(before, ".") || strings.HasSuffix(before, "...")) {
				if v == "" {
					j++
				} else {
					b.WriteString(v)
				}
			} else {
				b.WriteString(word)
			}
			i = j
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String()
}

// fixImports makes the edited file p (src before, its edits in fe) import what the new texts
// name through a qualifier the workspace imports, under the file's own name for the package (or
// none in the package itself), and drop the imports only the replaced texts used.
func (p *sigPlan) fixImports(path string, src []byte, fe *fileEdits, sc *sigScope) error {
	if !syntactic.Qualified(path) || len(fe.es) == 0 {
		return nil
	}
	pkg, imps, ok := syntactic.Imports(path, src)
	if !ok {
		return nil
	}
	own := syntactic.PackagePath(p.root, path)
	byName, byPath := map[string]string{}, map[string]string{}
	for _, im := range imps {
		byName[im.Name] = im.Path
		byPath[im.Path] = im.Name
	}
	// The qualifiers the edits bring in: one the file wrote before (an import, or a local whose
	// member a kept argument reads: pipeline.ID) means what it meant.
	had := syntactic.Qualifiers(path, src)
	var quals []string
	for _, e := range fe.es {
		for _, q := range qualifiers(e.new) {
			if !slices.Contains(quals, q) && had[q] == 0 {
				quals = append(quals, q)
			}
		}
	}
	slices.Sort(quals)
	to := map[string]string{}
	var add []syntactic.Import
	for _, q := range quals {
		if byName[q] != "" {
			continue
		}
		ps := sc.resolve(q)
		if len(ps) == 0 {
			continue // a local name (a parameter, a variable), or what the check will name
		}
		if len(ps) > 1 {
			return refuse("Nothing was edited: %s names more than one package in this workspace (%s); import the one you mean in %s first.", q, strings.Join(firstN(ps, 3), ", "), p.targets[0].primaryFile)
		}
		switch pp := ps[0]; {
		case pp == own && own != "":
			to[q] = ""
		case byPath[pp] != "":
			to[q] = byPath[pp]
		case q == pkg && own == "":
			// The file's own package, its path unknown: the qualifier is the package's name.
			to[q] = ""
		default:
			add = append(add, syntactic.Import{Name: q, Path: pp, Explicit: q != syntactic.AssumedName(pp)})
			byName[q], byPath[pp] = pp, q
		}
	}
	if len(to) > 0 {
		for i := range fe.es {
			fe.es[i].new = requalify(fe.es[i].new, to)
		}
	}
	final := []byte(fe.text(syntactic.Range{Start: 0, End: len(src)}))
	drop := unusedImports(path, src, final)
	for _, e := range syntactic.ImportEdits(path, src, add, drop) {
		fe.add(e.Start, e.End, e.New)
	}
	for _, im := range add {
		p.imports = append(p.imports, sigImport{path: path, pkg: im.Path, added: true})
	}
	for _, d := range drop {
		p.imports = append(p.imports, sigImport{path: path, pkg: d})
	}
	return nil
}

// unusedImports is the packages the file p imports, reading was, whose name was writes and is does
// not: those a change of the one to the other leaves unused, in a language that refuses one
// (syntactic.Qualified).
func unusedImports(p string, was, is []byte) []string {
	_, imps, ok := syntactic.Imports(p, was)
	if !ok {
		return nil
	}
	before, after := syntactic.Qualifiers(p, was), syntactic.Qualifiers(p, is)
	var out []string
	for _, im := range imps {
		if im.Name != "_" && im.Name != "." && im.Path != "C" && before[im.Name] > 0 && after[im.Name] == 0 {
			out = append(out, im.Path)
		}
	}
	return out
}

// sigImport is an import a change added to or dropped from a file.
type sigImport struct {
	path, pkg string
	added     bool
}

// importLines is what the answer says of the imports changed: each package with its files.
func (p *sigPlan) importLines() []string {
	type key struct {
		pkg   string
		added bool
	}
	files := map[key][]string{}
	var keys []key
	for _, im := range p.imports {
		k := key{im.pkg, im.added}
		if files[k] == nil {
			keys = append(keys, k)
		}
		files[k] = append(files[k], im.path)
	}
	var out []string
	for _, k := range keys {
		verb := "Dropped the import of"
		if k.added {
			verb = "Imported"
		}
		out = append(out, fmt.Sprintf("%s %q in %d file%s: %s.", verb, k.pkg, len(files[k]), plural(len(files[k])), strings.Join(firstN(files[k], 4), ", ")))
	}
	return out
}

// generatedImpls is the methods generated files declare that implement an interface method of
// the family though no fact says so (a generated mock in a package that does not import the
// interface's): a method of the same name whose type declares every method of the interface, its
// parameter types written as the interface method's are.
func generatedImpls(g *graph.Graph, root string, family []graph.Node, seen map[string]bool) []graph.Node {
	gen := map[string]bool{}
	isGen := func(p string) bool {
		v, ok := gen[p]
		if !ok {
			b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
			v = err == nil && syntactic.Generated(b)
			gen[p] = v
		}
		return v
	}
	var out []graph.Node
	for _, n := range family {
		iface, ok := g.Node(n.Parent)
		if !ok || iface.Kind != graph.KindInterface {
			continue
		}
		want := map[string]bool{}
		for _, m := range g.Members(iface.ID) {
			if m.Kind == graph.KindMethod {
				want[m.Name] = true
			}
		}
		types := paramTypes(g, root, n)
		if types == nil {
			continue
		}
		cands, _ := g.Find(n.Name, 0)
		for _, c := range cands {
			if seen[c.ID] || !c.Declared() || c.Kind != graph.KindMethod || c.Parent == "" || c.Parent == iface.ID || !isGen(c.File) {
				continue
			}
			owner, ok := g.Node(c.Parent)
			if !ok || owner.Kind == graph.KindInterface {
				continue
			}
			has := map[string]bool{}
			for _, m := range g.Members(owner.ID) {
				has[m.Name] = true
			}
			all := true
			for m := range want {
				all = all && has[m]
			}
			if !all || !slices.Equal(paramTypes(g, root, c), types) {
				continue
			}
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	return out
}

// paramTypes is the parameter types n's declaration writes, spaces folded; nil when unread.
func paramTypes(g *graph.Graph, root string, n graph.Node) []string {
	ds := declSpans(g, n)
	if len(ds) == 0 {
		return nil
	}
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(ds[0].File)))
	if err != nil {
		return nil
	}
	o, _ := offsetOf(src, lineStarts(src), ds[0].Span.Start)
	lists, _, err := syntactic.SignatureSyntax(ds[0].File, src, []int{o}, nil)
	if err != nil || len(lists) != 1 || !lists[0].Found {
		return nil
	}
	out := []string{}
	for _, it := range lists[0].Items {
		out = append(out, fold(string(src[it.Type.Start:it.Type.End])))
	}
	return out
}

// aliasResolve reads an address whose first name is a package's import name somewhere in the
// workspace (service_log.Service.LogAppend) as the package's own: the one declaration it then
// names, with that address.
func aliasResolve(g *graph.Graph, sc *sigScope, address string) ([]graph.Node, string) {
	q, rest, ok := strings.Cut(address, ".")
	if !ok || rest == "" {
		return nil, ""
	}
	ps := sc.resolve(q)
	if len(ps) != 1 {
		return nil, ""
	}
	parts := strings.Split(ps[0], "/")
	for k := range parts {
		want := strings.Join(parts[k:], "/") + "." + rest
		nodes, _ := query.Resolve(g, want)
		nodes = slices.DeleteFunc(nodes, func(n graph.Node) bool { return !n.Declared() || n.Type != graph.SymbolNode })
		if len(nodes) == 1 {
			return nodes, syntactic.AssumedName(ps[0]) + "." + rest
		}
	}
	return nil, ""
}

// forwards rewrites, inside a generated declaration's body, what passes its own parameters on:
// a call whose arguments are exactly its old parameters' names in order, and a function type
// whose parameter types are exactly its old ones.
func (p *sigPlan) forwards(path string, src []byte, declOff int, l syntactic.ParamList, fe *fileEdits, newNames, newTypes []string) {
	calls, types := syntactic.BodyLists(path, src, declOff)
	var oldNames, oldTypes []string
	for _, it := range l.Items {
		oldNames = append(oldNames, it.Name)
		oldTypes = append(oldTypes, fold(string(src[it.Type.Start:it.Type.End])))
	}
	if len(oldNames) == 0 {
		return
	}
	for _, c := range calls {
		if len(c.Args) != len(oldNames) || newNames == nil {
			continue
		}
		same := true
		var ranges []syntactic.Range
		for i, a := range c.Args {
			same = same && string(src[a.Start:a.End]) == oldNames[i]
			ranges = append(ranges, a.Range)
		}
		if same {
			fe.list(ranges, c.Open, c.Close, c.Open, newNames, false, false)
		}
	}
	for _, t := range types {
		if len(t.Items) != len(oldTypes) || newTypes == nil {
			continue
		}
		same := true
		var ranges []syntactic.Range
		for i, it := range t.Items {
			same = same && it.Name == "" && fold(string(src[it.Type.Start:it.Type.End])) == oldTypes[i]
			ranges = append(ranges, it.Range)
		}
		if same {
			fe.list(ranges, t.Open, t.Close, t.Open, newTypes, t.Whole, false)
		}
	}
}
