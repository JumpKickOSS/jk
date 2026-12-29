package refactor

import (
	"fmt"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/protocol"
)

// A rename at a pun (a name its grammar writes once for two: a shorthand property, a shorthand
// pattern; syntactic.Pun) writes the two names apart, so the one not renamed keeps its name: the
// value's rename gives { origin: source }, the property's { start: origin }, both { start }. The
// grammar says which names are puns and how its syntax writes them apart; the rename says which
// of the two it renames: a type's member (a field, a property, a method) is the property, anything
// else the value, but where it is set from another file (setsExport). A name whose parse cannot say whether it is a pun is never rewritten: a planned
// edit there refuses the rename, a use matched by name only is left and named.

// readPuns is one file's puns as read, or why they could not be.
type readPuns struct {
	puns  syntactic.Puns
	err   error
	lines []int // the byte offset each line starts at
}

// pun reports whether the name at s in workspace file p is a pun, and why that is unknown ("" when
// it is known).
func (f *files) pun(p string, s graph.Span) (u syntactic.Pun, isPun bool, unknown string) {
	if !syntactic.MayPun(p) {
		return syntactic.Pun{}, false, ""
	}
	if f.puns == nil {
		f.puns = map[string]*readPuns{}
	}
	r := f.puns[p]
	if r == nil {
		f.line(p, 1)
		ls := f.lines[p]
		src := strings.Join(ls, "\n")
		r = &readPuns{}
		at := 0
		for _, l := range ls {
			r.lines = append(r.lines, at)
			at += len(l) + 1
		}
		r.puns, r.err = syntactic.ReadPuns(p, []byte(src))
		f.puns[p] = r
	}
	if s.Start.Line < 1 || s.Start.Line > len(r.lines) {
		return syntactic.Pun{}, false, "no such line"
	}
	u, isPun, known := r.puns.At(r.lines[s.Start.Line-1] + s.Start.Col - 1)
	switch {
	case known:
		return u, isPun, ""
	case r.err != nil:
		return u, false, "its parse failed: " + r.err.Error()
	}
	return u, false, "the parser finds a syntax error around it"
}

// propertySide reports whether renaming a declaration of kind k renames a pun's property (a
// type's member), not its value.
func propertySide(k graph.DeclKind) bool {
	return k == graph.KindField || k == graph.KindProperty || k == graph.KindMethod
}

// setsExport reports whether e, a use of n that is no type's member, sets it from another file. An
// import is read only: what sets one at a pun is the key of an object that stands in for the module
// (a mock's), so the property is the one renamed.
func setsExport(n graph.Node, e graph.Edge) bool {
	return e.Rel == graph.RelWrite && e.File != n.File
}

// punEdit is a pun the plan edits: the renames that reach it write their names apart in one edit.
type punEdit struct {
	path        string
	span        graph.Span
	old         string
	text        string // how the pun spells it
	rules       *protocol.RefactorRules
	pun         syntactic.Pun
	prop, value string   // the new names, "" for the one that keeps old
	props, vals []string // the old ids of the renames of each
}

// add records the rename of old to to at the pun, as its property or its value.
func (e *punEdit) add(old string, prop bool, to string) {
	if prop {
		if e.prop == "" {
			e.prop = to
		}
		e.props = append(e.props, old)
		return
	}
	if e.value == "" {
		e.value = to
	}
	e.vals = append(e.vals, old)
}

// apart is the edit's text and where the value's name begins in it.
func (e *punEdit) apart() (string, int) {
	prop, value := e.prop, e.value
	if prop == "" {
		prop = e.old
	}
	prop, _ = spelled(e.rules, e.text, e.old, prop)
	if value == "" {
		value = e.old
	}
	if e.prop == e.value {
		return prop, 0 // still one name, in the pun's own form
	}
	return e.pun.Apart(prop, value)
}

// punApart is a use matched by name only at a pun, renamed from old (of kind k) to to: the text
// it is written as and where the renamed name begins in it.
func punApart(u syntactic.Pun, k graph.DeclKind, old, to string) (string, int) {
	if propertySide(k) {
		t, _ := u.Apart(to, old)
		return t, 0
	}
	return u.Apart(old, to)
}

// punRefusal is the refusal of a rename whose planned edit is at a name the parse cannot place.
func punRefusal(name, path string, line int, why string) error {
	return refuse("Nothing was edited: jk cannot tell whether %s at %s:%d is a shorthand, one name for a property and its value (%s), so renaming it there could rename both. Fix the syntax there, or write the property and the value apart, then ask again.",
		name, path, line, why)
}

// punLeft is a use matched by name only left as it is, the parse unable to place it.
func punLeft(name, path string, line int, why string) LeftLocal {
	return LeftLocal{Name: name, In: fmt.Sprintf("%s:%d", path, line), Why: "not taken: whether it is a shorthand for a property and its value is unknown, " + why, byName: true}
}

// punHazard is why a move cannot qualify the use e: it is a pun (a qualifier would name the
// property too) or a name the parse cannot place; "" when it is neither.
func punHazard(fs *files, e graph.Edge) string {
	_, isPun, unknown := fs.pun(e.File, e.Span)
	switch {
	case unknown != "":
		return fmt.Sprintf("a use where jk cannot tell whether the name is a shorthand for a property and its value (%s:%d: %s)", e.File, e.Span.Start.Line, unknown)
	case isPun:
		return fmt.Sprintf("a use as a shorthand, one name for a property and its value (%s:%d)", e.File, e.Span.Start.Line)
	}
	return ""
}
