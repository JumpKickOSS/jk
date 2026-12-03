package manifest

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Rewrite returns src in the new format. A file already in it comes back unchanged. The result is
// checked against Map applied to the parsed document; a rewrite that would change the file's
// meaning (a layout the line editor cannot express, such as a table both opened by a header and
// extended through dotted keys elsewhere) is an error and nothing is returned.
func Rewrite(src []byte) ([]byte, error) { return rewriteAs(src, Map, false) }

// RewriteFrontEnd rewrites the manifest of a front-end module (a package.json and no JVM sources):
// as Rewrite, but its node settings go to the node pack's table ([node] version, [node] out), and
// pack = "node" makes the node pack build it, whatever JVM keys (group) it still carries.
func RewriteFrontEnd(src []byte) ([]byte, error) { return rewriteAs(src, MapFrontEnd, true) }

func rewriteAs(src []byte, m func([]string) []string, frontEnd bool) ([]byte, error) {
	d, err := parse(string(src))
	if err != nil {
		return nil, err
	}
	d.mapper, d.frontEnd = m, frontEnd
	out := d.rewrite()
	if frontEnd {
		out = withPackKey(out, d.eol)
	}
	if err := verifyWith(src, out, m, frontEnd); err != nil {
		return nil, err
	}
	return out, nil
}

// withPackKey puts pack = "node" above the first statement or table of a manifest that names no
// pack (after its leading comments).
func withPackKey(out []byte, eol string) []byte {
	var probe map[string]any
	if toml.Unmarshal(out, &probe) == nil {
		if _, ok := probe["pack"]; ok {
			return out
		}
	}
	lines := strings.SplitAfter(string(out), "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		line := "pack = \"" + FrontEndPack + "\"" + eol
		return []byte(strings.Join(lines[:i], "") + line + strings.Join(lines[i:], ""))
	}
	return append(out, []byte("pack = \""+FrontEndPack+"\""+eol)...)
}

// placed is a statement in the output: where it sits, and the key it is written with there.
type placed struct {
	st  *stmt
	key []string // relative to its section
}

// outSection is a section of the output.
type outSection struct {
	src    *section // nil for a section the rewrite opens
	path   []string // the header's path in the new format
	drop   bool     // a split table every statement left: no header
	stmts  []placed
	opened []*outSection // sections the rewrite opens right after this one
}

func (d *document) rewrite() []byte {
	emptied := map[*section]bool{}
	for _, sec := range d.sections {
		sec.stmts = explode(sec.path, sec.stmts)
		if sec.array {
			continue
		}
		n := len(sec.stmts)
		sec.stmts = slices.DeleteFunc(sec.stmts, func(st *stmt) bool {
			return Dropped(append(slices.Clone(sec.path), names(st.keys)...)) != ""
		})
		emptied[sec] = n > 0 && len(sec.stmts) == 0
	}
	type move struct {
		from int
		dest []string
		p    placed
	}
	outs := make([]*outSection, len(d.sections))
	var moves []move
	for i, sec := range d.sections {
		o := &outSection{src: sec, path: sec.path, drop: emptied[sec]}
		outs[i] = o
		if sec.array || (len(sec.path) > 0 && uniform(sec.path)) {
			o.path = d.mapTable(sec.path)
			for _, st := range sec.stmts {
				o.stmts = append(o.stmts, placed{st, names(st.keys)})
			}
			continue
		}
		for _, st := range sec.stmts {
			k := names(st.keys)
			nf := d.mapper(append(slices.Clone(sec.path), k...))
			if len(sec.path) > 0 && hasPrefix(nf, sec.path) {
				o.stmts = append(o.stmts, placed{st, nf[len(sec.path):]})
				continue
			}
			dest := nf[:len(nf)-len(k)]
			if slices.Equal(dest, sec.path) {
				o.stmts = append(o.stmts, placed{st, nf[len(dest):]})
				continue
			}
			moves = append(moves, move{i, dest, placed{st, nf[len(dest):]}})
		}
	}
	key := func(p []string) string { return strings.Join(p, "\x00") }
	target := map[string]*outSection{}
	for _, o := range outs {
		if o.src.header != "" && !o.src.array {
			target[key(o.path)] = o
		}
	}
	// A split table whose statements all go to one new table becomes that table in place.
	for i, o := range outs {
		if o.src.header == "" || o.src.array || len(o.stmts) > 0 || len(o.src.stmts) == 0 {
			continue
		}
		var dest []string
		single := true
		for _, m := range moves {
			if m.from != i {
				continue
			}
			if dest == nil {
				dest = m.dest
			} else if !slices.Equal(dest, m.dest) {
				single = false
			}
		}
		if dest == nil {
			continue
		}
		if _, taken := target[key(dest)]; single && !taken {
			delete(target, key(o.path))
			o.path = dest
			target[key(dest)] = o
			kept := moves[:0]
			for _, m := range moves {
				if m.from == i {
					o.stmts = append(o.stmts, m.p)
				} else {
					kept = append(kept, m)
				}
			}
			moves = kept
			continue
		}
		o.drop = true
		delete(target, key(o.path))
	}
	for _, m := range moves {
		t := target[key(m.dest)]
		if t == nil {
			t = &outSection{path: m.dest}
			target[key(m.dest)] = t
			outs[m.from].opened = append(outs[m.from].opened, t)
		}
		t.stmts = append(t.stmts, m.p)
	}

	var b strings.Builder
	eol := d.eol
	writeStmt := func(p placed, first bool) {
		trivia := p.st.trivia
		if first {
			trivia = strings.TrimLeft(trivia, " \t\r\n")
		}
		b.WriteString(trivia)
		b.WriteString(p.st.indent)
		rest := p.st.rest
		if slices.Equal(p.key, names(p.st.keys)) {
			b.WriteString(p.st.keyText)
		} else {
			k := renderKey(p.key, p.st.keys)
			b.WriteString(k)
			rest = realign(rest, len(k)-len(p.st.keyText))
		}
		b.WriteString(rest)
		b.WriteString(eol)
	}
	gap := false // a section the rewrite opened was just written
	for _, o := range outs {
		sec := o.src
		if gap && sec.header != "" && !strings.HasPrefix(strings.TrimLeft(sec.trivia, " \t"), eol) && !strings.HasPrefix(sec.trivia, "\n") {
			b.WriteString(eol)
		}
		gap = len(o.opened) > 0
		b.WriteString(sec.trivia)
		if sec.header != "" && !o.drop {
			if slices.Equal(o.path, sec.path) {
				b.WriteString(sec.header)
			} else {
				b.WriteString(sec.open + renderKey(o.path, sec.keys) + sec.close)
			}
			b.WriteString(eol)
		}
		for _, p := range o.stmts {
			writeStmt(p, false)
		}
		for _, n := range o.opened {
			if s := b.String(); s != "" && !strings.HasSuffix(s, eol+eol) {
				b.WriteString(eol)
			}
			b.WriteString("[" + renderKey(n.path, nil) + "]" + eol)
			for j, p := range n.stmts {
				writeStmt(p, j == 0)
			}
		}
	}
	b.WriteString(d.tail)
	return []byte(b.String())
}

// explode splits a statement whose inline table holds keys bound for different places (test =
// { jvm-args = …, env = … }) into one statement per key, recursively. Its comment lines go with the
// first key, a comment after it with the last.
func explode(prefix []string, stmts []*stmt) []*stmt {
	var out []*stmt
	for _, st := range stmts {
		full := append(slices.Clone(prefix), names(st.keys)...)
		es, ok := inlineEntries(st.value)
		if uniform(full) || !ok || len(es) == 0 {
			out = append(out, st)
			continue
		}
		after := st.rest[strings.Index(st.rest, st.value)+len(st.value):]
		var kids []*stmt
		for i, e := range es {
			keys := append(slices.Clone(st.keys), e.keys...)
			k := &stmt{indent: st.indent, keys: keys, keyText: renderKey(names(keys), keys), rest: " = " + e.value, value: e.value}
			if i == 0 {
				k.trivia = st.trivia
			}
			if i == len(es)-1 {
				k.rest += after
			}
			kids = append(kids, k)
		}
		out = append(out, explode(prefix, kids)...)
	}
	return out
}

func hasPrefix(p, prefix []string) bool {
	return len(p) >= len(prefix) && slices.Equal(p[:len(prefix)], prefix)
}

// verify checks that out parses and holds exactly what Map makes of src.
func verify(src, out []byte) error { return verifyWith(src, out, Map, false) }

// verifyWith checks that out parses and holds exactly what m makes of src (and pack = "node" for
// a front end).
func verifyWith(src, out []byte, m func([]string) []string, frontEnd bool) error {
	var before, after map[string]any
	if err := toml.Unmarshal(src, &before); err != nil {
		return fmt.Errorf("not valid TOML: %w", err)
	}
	if err := toml.Unmarshal(out, &after); err != nil {
		return fmt.Errorf("the rewrite is not valid TOML (%v); rewrite this file by hand", err)
	}
	want := transformWith(before, m)
	if frontEnd {
		if _, ok := before["pack"]; !ok {
			want["pack"] = FrontEndPack
		}
	}
	if !reflect.DeepEqual(want, after) {
		return fmt.Errorf("the line-preserving rewrite would change the file's meaning at %s; rewrite this file by hand", firstDiff(want, after, ""))
	}
	return nil
}

// Transform is Map applied to a parsed document: every value moved to its new path. Arrays (an
// array of tables included) move whole.
func Transform(doc map[string]any) map[string]any { return transformWith(doc, Map) }

func transformWith(doc map[string]any, m func([]string) []string) map[string]any {
	out := map[string]any{}
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, c := range m {
				walk(append(slices.Clone(path), k), c)
			}
			return
		}
		if Dropped(path) != "" {
			return
		}
		set(out, m(path), v)
	}
	for k, v := range doc {
		walk([]string{k}, v)
	}
	return out
}

func set(m map[string]any, path []string, v any) {
	for _, p := range path[:len(path)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	last := path[len(path)-1]
	if em, ok := v.(map[string]any); ok && len(em) == 0 {
		if _, exists := m[last]; exists {
			return
		}
	}
	m[last] = v
}

func firstDiff(a, b any, at string) string {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !aok || !bok {
		if at == "" {
			return "the top level"
		}
		return at
	}
	keys := map[string]bool{}
	for k := range am {
		keys[k] = true
	}
	for k := range bm {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	slices.Sort(sorted)
	for _, k := range sorted {
		if !reflect.DeepEqual(am[k], bm[k]) {
			p := k
			if at != "" {
				p = at + "." + k
			}
			return firstDiff(am[k], bm[k], p)
		}
	}
	return at
}

// realign is a renamed key's rest with the = where it was: the spaces before it shrink (to one at
// least) or grow by what the key lost, so a block of aligned keys stays aligned
// (`java     = 25` becomes `version  = 25`).
func realign(rest string, grew int) string {
	pad := len(rest) - len(strings.TrimLeft(rest, " "))
	if pad == 0 || !strings.HasPrefix(rest[pad:], "=") {
		return rest
	}
	return strings.Repeat(" ", max(1, pad-grew)) + rest[pad:]
}
