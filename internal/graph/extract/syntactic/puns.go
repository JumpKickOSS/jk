package syntactic

import (
	"sync"

	ts "github.com/odvcencio/gotreesitter"
)

// A pun is a name its grammar writes once for two: a shorthand property ({ origin }: the object's
// property origin, set to the value origin) or a shorthand pattern (const { origin } = o: the
// property origin, read into the local origin it declares). Renaming one of the two at such a
// name must write the two apart, or the other is renamed with it: the object's property silently,
// wherever nothing types the object.

// punKind is a grammar's node kind of a pun and how the grammar writes its two names apart: the
// property, sep, then the value.
type punKind struct {
	sep     string
	end     string // what ends the value
	pattern bool   // the value is what the pattern declares or assigns, not a value it reads
}

// punKinds are the grammars' node kinds of a pun; a grammar with none of them has no puns.
var punKinds = map[string]punKind{
	"shorthand_property_identifier":         {sep: ": "},
	"shorthand_property_identifier_pattern": {sep: ": ", pattern: true},
}

// A Pun is one name a grammar writes for a property and a value (see the package's puns).
type Pun struct {
	kind punKind
}

// Pattern reports whether the pun declares or assigns its value (a destructuring pattern's) rather
// than reading it.
func (u Pun) Pattern() bool { return u.kind.pattern }

// Apart is the text that writes the pun's two names apart, the property prop and the value value,
// and the byte offset in it where value begins. When the two are one name the pun stays one.
func (u Pun) Apart(prop, value string) (text string, valueAt int) {
	if prop == value {
		return prop, 0
	}
	return prop + u.kind.sep + value + u.kind.end, len(prop) + len(u.kind.sep)
}

// Puns are the puns of one file, by the byte offset their name starts at.
type Puns struct {
	at map[int]Pun
	// broken are the spans where the parse found a syntax error: whether a name there is a pun the
	// tree does not say.
	broken []Range
}

// At reports whether the name at byte offset off is a pun, and known whether that is known: not
// where a syntax error surrounds the name, or the file's parse failed.
func (ps Puns) At(off int) (u Pun, pun, known bool) {
	if inAny(ps.broken, off) {
		return Pun{}, false, false
	}
	u, pun = ps.at[off]
	return u, pun, true
}

// MayPun reports whether the file p is of a grammar with puns, which ReadPuns reads.
func MayPun(p string) bool { return punLangs()[langOf(p)] }

// punLangs are the languages whose grammar's table holds a pun's node kind (punKinds); a
// component's, when one of its scripts' languages does. A language parsed without a tree-sitter
// table has none to hold.
var punLangs = sync.OnceValue(func() map[language]bool {
	has := func(l language) bool {
		if l == langGo || l == langVue {
			return false
		}
		g := grammar(l)
		for k := range punKinds {
			if _, ok := g.SymbolByName(k); ok {
				return true
			}
		}
		return false
	}
	out := map[language]bool{}
	for _, e := range fileLangs {
		out[e.lang] = has(e.lang)
	}
	for _, l := range sfcScriptLangs {
		out[langVue] = out[langVue] || has(l)
	}
	return out
})

// ReadPuns reads the puns of the file p holding src. A file of a language this package does not
// read, or whose grammar has no puns, has none; a file whose parse fails has every name unknown,
// and the error says why.
func ReadPuns(p string, src []byte) (Puns, error) {
	l := langOf(p)
	if !punLangs()[l] {
		return Puns{}, nil
	}
	if l == langVue {
		return readSFCPuns(src)
	}
	return readPuns(l, src)
}

// readPuns is ReadPuns of code in language l.
func readPuns(l language, src []byte) (Puns, error) {
	whole := Puns{broken: []Range{{0, len(src) + 1}}}
	tree, lang, release, err := parseFor(l, src)
	if err != nil {
		return whole, err
	}
	defer release()
	r := &tsSig{src: src, lang: lang}
	ps := Puns{at: map[int]Pun{}}
	stack := []*ts.Node{tree.RootNode()}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if k, ok := punKinds[r.typ(x)]; ok {
			ps.at[int(x.StartByte())] = Pun{kind: k}
		}
		switch {
		case x.IsError():
			ps.broken = append(ps.broken, Range{int(x.StartByte()), int(x.EndByte())})
		case x.IsMissing() && x.Parent() != nil:
			ps.broken = append(ps.broken, Range{int(x.Parent().StartByte()), int(x.Parent().EndByte())})
		}
		for i := 0; i < x.ChildCount(); i++ {
			c := x.Child(i)
			stack = append(stack, c)
			// A name beside an error: the parse recovered around it, and what it is there is a
			// guess.
			if x.HasError() && c.ChildCount() == 0 {
				ps.broken = append(ps.broken, Range{int(c.StartByte()), int(c.EndByte())})
			}
		}
	}
	return ps, nil
}
