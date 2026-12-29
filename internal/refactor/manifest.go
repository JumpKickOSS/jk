package refactor

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A manifest names types in its strings: the one a program starts with, those a compiler's options or
// a plugin's settings give. No compiler reads them, and a build passes with one that names nothing, so
// what renames, moves or deletes a type takes them for uses of it, where its pack's rules say they are
// (protocol.RefactorRules.Manifest): edited with the others, and written, undone and said as they are.

// manifests are the manifests of a workspace, its root's and its members', as they read now.
type manifests struct {
	members []graphsvc.Member
	files   []*manifestFile
}

type manifestFile struct {
	path, dir string // its workspace path, and its member's directory
	text      []byte
	starts    []int
	strs      []workspace.ManifestString
}

// readManifests reads the manifests under root when one of rules says what a manifest names.
func readManifests(root string, ms []graphsvc.Member, rules map[string]*protocol.RefactorRules) (*manifests, error) {
	out := &manifests{members: ms}
	if !slices.ContainsFunc(slices.Collect(maps.Values(rules)), func(r *protocol.RefactorRules) bool { return r != nil && r.Manifest != nil }) {
		return out, nil
	}
	dirs := []string{"."}
	for _, m := range ms {
		dirs = append(dirs, path.Clean(m.Dir))
	}
	slices.Sort(dirs)
	for _, d := range slices.Compact(dirs) {
		p := path.Join(d, workspace.ManifestName)
		b, err := cas.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // a member another tool's files describe
		}
		if err != nil {
			return nil, refuse("Nothing was edited: %s, which may name what changes, cannot be read (%s).", p, why(err))
		}
		strs, err := workspace.ManifestStrings(b)
		if err != nil {
			return nil, refuse("Nothing was edited: %s, which may name what changes, cannot be read (%s).", p, err)
		}
		out.files = append(out.files, &manifestFile{path: p, dir: d, text: b, starts: lineStarts(b), strs: strs})
	}
	return out, nil
}

// typeName is a type's qualified name in parts.
type typeName struct{ namespace, types []string }

// typeNameOf is the name of the type of id's first descriptors, a type's own or that of a declaration
// in it, with the part of id that every declaration in the type starts with; false where there is none.
func typeNameOf(id string) (typeName, string, bool) {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return typeName{}, "", false
	}
	var t typeName
	n := 0
	for ; n < len(s.Descriptors); n++ {
		if d := s.Descriptors[n]; d.Kind == graph.Type {
			t.types = append(t.types, d.Name)
		} else if d.Kind == graph.Namespace && len(t.types) == 0 {
			t.namespace = append(t.namespace, d.Name)
		} else {
			break
		}
	}
	s.Descriptors = s.Descriptors[:n]
	return t, s.String(), len(t.types) > 0
}

// spelled is t as f writes it.
func (t typeName) spelled(f protocol.RefactorTypeName) string {
	return strings.Join(append(slices.Clone(t.namespace), strings.Join(t.types, f.Nested)), f.Namespace)
}

// manifestUse is a place a manifest names a type: the bytes from at to end.
type manifestUse struct {
	file    *manifestFile
	key     []string
	at, end int
	form    *protocol.RefactorTypeName // how the qualified name is written; nil for the type's name alone
	entry   bool                       // it is all of a key's that is for the type's entry function
}

// label is how an answer names the use's key: "[java.application] main".
func (u manifestUse) label() string {
	last := len(u.key) - 1
	return "[" + strings.Join(u.key[:last], ".") + "] " + u.key[last]
}

func (u manifestUse) line() int { return posOf(u.file.starts, u.at).Line }

// edit has the use name to: only the parts that differ, from the first one on.
func (u manifestUse) edit(to typeName) Edit {
	old := string(u.file.text[u.at:u.end])
	now := strings.Join(to.types, "")
	if u.form != nil {
		now = to.spelled(*u.form)
	}
	n := 0
	for i := 0; i < len(old) && i < len(now) && old[i] == now[i]; i++ {
		if !textuse.NameByte(old[i]) && old[i] < utf8.RuneSelf {
			n = i + 1
		}
	}
	return Edit{Path: u.file.path, Span: graph.Span{Start: posOf(u.file.starts, u.at+n), End: posOf(u.file.starts, u.end)}, Old: old[n:], New: now[n:]}
}

// keyMatches reports whether the dotted pattern (a * is any one part) is key, or with below its start.
func keyMatches(pattern string, key []string, below bool) bool {
	ps := strings.Split(pattern, ".")
	if len(key) < len(ps) || !below && len(key) > len(ps) {
		return false
	}
	for i, p := range ps {
		if p != "*" && p != key[i] {
			return false
		}
	}
	return true
}

// naming are the places that write the name of type t as r says a manifest does, whoever declares it.
func (ms *manifests) naming(r *protocol.RefactorManifest, t typeName) []manifestUse {
	var out []manifestUse
	last := []byte(t.types[len(t.types)-1])
	for _, f := range ms.files {
		if !bytes.Contains(f.text, last) {
			continue
		}
		for _, s := range f.strs {
			has := func(patterns []string, below bool) bool {
				return slices.ContainsFunc(patterns, func(p string) bool { return keyMatches(p, s.Key, below) })
			}
			text := string(f.text[s.Start:s.End])
			u := manifestUse{file: f, key: s.Key}
			entry := has(r.Entry, false)
			if !entry && !has(r.Tables, true) {
				continue
			}
			var taken []int
			for i := range r.Names {
				name := t.spelled(r.Names[i])
				for off := 0; ; {
					j := strings.Index(text[off:], name)
					if j < 0 {
						break
					}
					at := off + j
					off = at + len(name)
					if !startsName(text[:at]) || !endsName(text[off:]) || slices.Contains(taken, at) || len(t.namespace) == 0 && !(entry && at == 0) {
						continue
					}
					taken = append(taken, at)
					u.at, u.end, u.form, u.entry = s.Start+at, s.Start+off, &r.Names[i], entry && off-at == len(text)
					out = append(out, u)
				}
			}
			if len(taken) == 0 && len(t.types) == 1 && has(r.Simple, false) {
				at := strings.LastIndexByte(text, ':') + 1
				if strings.HasPrefix(text[at:], string(last)) && endsName(text[at+len(last):]) {
					u.at, u.end, u.form = s.Start+at, s.Start+at+len(last), nil
					out = append(out, u)
				}
			}
		}
	}
	return out
}

// startsName and endsName report whether a name may start after the text before it, and end where the
// text after it begins: not within a longer name, nor as a pattern of several.
func startsName(before string) bool {
	r, _ := utf8.DecodeLastRuneInString(before)
	return before == "" || !nameRune(r) && !strings.ContainsRune("./$-*?", r)
}

func endsName(after string) bool {
	r, _ := utf8.DecodeRuneInString(after)
	return after == "" || !nameRune(r) && !strings.ContainsRune("/-*?", r)
}

func nameRune(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// uses are the places of naming that mean the type t whose declarations' ids start with id. moved is
// the file whose declaration of it changes, "" for every one. A manifest means its own member's
// type; one of a member that declares none of the name means another's, by its qualified name, where
// all that declare it change.
func (ms *manifests) uses(g *graph.Graph, r *protocol.RefactorRules, id string, t typeName, moved string) []manifestUse {
	if ms == nil || r == nil || r.Manifest == nil {
		return nil
	}
	found := ms.naming(r.Manifest, t)
	if len(found) == 0 {
		return nil
	}
	declares := map[string]bool{} // the members that declare it
	alike := map[string]bool{}    // those that declare another type of its last name
	name := t.types[len(t.types)-1]
	g.Nodes(func(n graph.Node) bool {
		if !n.Declared() || n.File == "" {
			return true
		}
		switch {
		case strings.HasPrefix(n.ID, id):
			declares[memberDir(ms.members, n.File)] = true
			for _, s := range declSpans(g, n) {
				declares[memberDir(ms.members, s.File)] = true
			}
		case n.Name == name && isTypeKind(n.Kind):
			alike[memberDir(ms.members, n.File)] = true
		}
		return true
	})
	changes := declares
	if moved != "" {
		changes = map[string]bool{memberDir(ms.members, moved): true}
	}
	kept := slices.ContainsFunc(slices.Collect(maps.Keys(declares)), func(d string) bool { return !changes[d] })
	return slices.DeleteFunc(found, func(u manifestUse) bool {
		d := u.file.dir
		if changes[d] {
			return u.form == nil && alike[d]
		}
		return declares[d] || kept || u.form == nil || len(t.namespace) == 0
	})
}

// typeChange is a type that gets another name: its declarations' ids start with id. With entry only
// its entry function goes to to.
type typeChange struct {
	id       string
	from, to typeName
	file     string // the file whose declaration of it changes, "" for every one
	entry    bool
}

// edits has the manifests name each type of cs by its new name, added to into. It reports how many.
func (ms *manifests) edits(g *graph.Graph, r *protocol.RefactorRules, cs []typeChange, into map[string][]Edit) int {
	n := 0
	for _, c := range cs {
		for _, u := range ms.uses(g, r, c.id, c.from, c.file) {
			if c.entry && !u.entry {
				continue
			}
			e := u.edit(c.to)
			if e.Old == e.New || slices.Contains(into[e.Path], e) {
				continue
			}
			into[e.Path] = append(into[e.Path], e)
			sortEdits(into[e.Path])
			n++
		}
	}
	return n
}

// renamedType is the change of the type n renamed to.
func renamedType(n graph.Node, to string) []typeChange {
	t, id, ok := typeNameOf(n.ID)
	if !ok {
		return nil
	}
	now := typeName{namespace: t.namespace, types: slices.Clone(t.types)}
	now.types[len(now.types)-1] = to
	return []typeChange{{id: id, from: t, to: now}}
}

// fileTypes are the changes of the types that hold what the moved files declare outside any type
// (RefactorManifest.FileTypes), where the language names them after the file.
func fileTypes(g *graph.Graph, r *protocol.RefactorRules, moves []Move) []typeChange {
	if r == nil || r.Manifest == nil {
		return nil
	}
	var out []typeChange
	for _, m := range moves {
		for _, ft := range r.Manifest.FileTypes {
			from, ok1 := strings.CutSuffix(path.Base(m.From), ft.Suffix)
			to, ok2 := strings.CutSuffix(path.Base(m.To), ft.Suffix)
			old, now := fileType(ft.Name, from), fileType(ft.Name, to)
			if !ok1 || !ok2 || old == now {
				continue
			}
			for _, n := range g.FileDecls(m.From) {
				t, id, ok := typeNameOf(n.ID)
				if ok && !isTypeKind(n.Kind) && len(t.types) == 1 && t.types[0] == old {
					out = append(out, typeChange{id: id, from: t, to: typeName{namespace: t.namespace, types: []string{now}}, file: m.From})
					break
				}
			}
		}
	}
	return out
}

func fileType(pattern, stem string) string {
	name := []rune(stem)
	for i, r := range name {
		if !nameRune(r) && r != '$' {
			name[i] = '_'
		}
	}
	if len(name) > 0 {
		name[0] = unicode.ToUpper(name[0])
	}
	return strings.ReplaceAll(pattern, "{Name}", string(name))
}

// respelledTypes are the changes of the outermost types that file declares by the spellings its pack
// gives for them (protocol.ExtractResult.Spellings).
func respelledTypes(g *graph.Graph, r *protocol.RefactorRules, file string, sp []protocol.Spelling) []typeChange {
	if r == nil || r.Manifest == nil {
		return nil
	}
	form := r.Manifest.Names[0]
	var out []typeChange
	for _, n := range g.FileDecls(file) {
		t, id, ok := typeNameOf(n.ID)
		if !ok || !isTypeKind(n.Kind) || len(t.types) != 1 {
			continue
		}
		if i := slices.IndexFunc(sp, func(s protocol.Spelling) bool { return s.Old == t.spelled(form) }); i >= 0 {
			parts := strings.Split(sp[i].New, form.Namespace)
			k := len(parts) - 1
			out = append(out, typeChange{id: id, from: t, to: typeName{namespace: parts[:k], types: parts[k:]}, file: file})
		}
	}
	return out
}

// runs are the places that have a program start with the entry function n of its type.
func (ms *manifests) runs(g *graph.Graph, r *protocol.RefactorRules, n graph.Node) []manifestUse {
	if !entry(r, n) {
		return nil
	}
	t, id, ok := typeNameOf(n.ID)
	if !ok {
		return nil
	}
	return slices.DeleteFunc(ms.uses(g, r, id, t, n.File), func(u manifestUse) bool { return !u.entry })
}

// place is a use as a refusal lists it: its place, its key and its line.
func (u manifestUse) place() string {
	l := u.file.text[u.file.starts[u.line()-1]:]
	if i := bytes.IndexByte(l, '\n'); i >= 0 {
		l = l[:i]
	}
	return fmt.Sprintf("%s:%d %s  %s", u.file.path, u.line(), u.label(), clip(strings.TrimSpace(string(l)), 100))
}
