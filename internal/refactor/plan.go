package refactor

import (
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// Edit replaces the name at Span (one line, byte columns) in the workspace file Path.
type Edit struct {
	Path string
	Span graph.Span
	Old  string
	New  string
}

// Move renames a workspace file (a type's file named after it).
type Move struct{ From, To string }

// Candidate is a use the plan did not edit: a name match the type checker did not confirm (a
// file no build compiles), listed for the caller to apply with also.
type Candidate struct {
	ID     string      `json:"id"`
	Path   string      `json:"path"`
	Span   graph.Span  `json:"span"`
	Grade  graph.Grade `json:"grade"`
	Symbol string      `json:"symbol"`
	Line   string      `json:"line"` // the line as it read, to apply it only while it still does
	Old    string      `json:"old"`
	New    string      `json:"new"`
	// Text marks a spelling of the name that no extractor read (an anchor rename's text scan: a
	// comment, a file of a kind no extractor reads).
	Text bool `json:"text,omitempty"`
	// Where is "template" for a use a template's expression reads, "comment" for the name in a
	// comment or a document, "string" for the name in a string literal (neither taken unasked: a
	// test says nothing of prose, and a string's text is its program's choice), "" for a use in code.
	Where string `json:"where,omitempty"`
	// Bare marks a type's name written in a string as a word alone, neither qualified nor called:
	// listed after the spellings written as a use.
	Bare bool `json:"bare,omitempty"`
	// at is where the renamed name begins in New: past the start when the use is a pun written
	// apart (puns.go).
	at int
}

// Where values.
const (
	inTemplate = "template"
	inComment  = "comment"
	inString   = "string"
)

// listedApart reports whether c is a mention listed apart from the uses (in comments, in
// strings): applied only when asked, never by the trial.
func listedApart(c Candidate) bool { return c.Where == inComment || c.Where == inString }

// site is an occurrence the proof expects at the new name: a renamed span, or one that does not
// spell the name (this(…), super(…)) and stays where it is.
type site struct {
	path string
	pos  graph.Pos
}

// Plan is a rename computed from exact facts, before anything is written.
type Plan struct {
	Address, To string
	// What it renames: Primary first (the declaration the address named), then the rest of its
	// family and companions, each old id with its new one.
	Primary string
	Renames []Rename
	Edits   map[string][]Edit // by workspace path
	Moves   []Move
	// Candidates are name matches no type checker confirmed, numbered c1….
	Candidates []Candidate
	// expect is, by old symbol id, the sites the proof expects for its new id, where they are
	// before the edits (expected gives them after); count, by old id of a member of a renamed
	// type, how many exact occurrences it had.
	expect map[string][]site
	// nameAt is, by old symbol id, the sites where the new name begins past its edit's start (a pun
	// written apart, puns.go) and by how many bytes.
	nameAt map[string]map[site]int
	count  map[string]int
	// through are the files that use one of those members by a declaration a build wrote: they read
	// its new id only once that build has run again, whether or not they spell the type.
	through []string
	decls   int
	// docs counts the edits of a declaration's own doc comment that opens with its name.
	docs  int
	rules *protocol.RefactorRules
	// asked are the candidates the person chose (also), edited with the planned uses.
	asked []Candidate
	// Left are the parameters and locals named for a renamed field that did not go with it, each
	// with why (companions with Assigned).
	Left []LeftLocal
	// prose and strs say comments and strings were read for the old name (mentions); unread are
	// the files that write it where a string may be but whose strings no reader reads, and
	// moreProse and moreStrs that more of either were found than listed.
	prose, strs         bool
	unread              []string
	moreProse, moreStrs bool
	// alike are the declarations of the old names on types whose values may be passed as a renamed
	// member's (query.Alike, query.Unjudged), which the rename leaves and no check judges.
	alike map[string]bool
	// fits are those of alike with their places, and unseen the ways the renamed declarations may
	// be used that no use shows (query.Unseen): what the closing line leaves to a person.
	fits, unseen []string
	// form is the channel's call form, for the calls the answer names.
	form callform.Form
}

// LeftLocal is a parameter or local a rename left as it is: Name in In, for Why.
type LeftLocal struct {
	Name, In, Why string
	byName        bool // a use that may be of what is renamed, which no compiler says
}

// same reports whether c and x are one place.
func (c Candidate) same(x Candidate) bool { return c.Path == x.Path && c.Span == x.Span }

// Rename is one symbol a plan renames.
type Rename struct {
	Old, New string // symbol ids
	Name, To string
	Kind     graph.DeclKind
	Why      string // "" for the address's own; "overload", "override", "accessor", "constructor", "embedded field", or how a local goes with a field
	In       string // a local's: the declaration it is in
}

// refusal is a plan's refusal: nothing is written and the answer says why.
type refusal struct {
	msg   string
	blind []string // the files without exact facts it is for (blindRefusal)
}

func (r *refusal) Error() string { return r.msg }

func refuse(format string, a ...any) error { return &refusal{msg: fmt.Sprintf(format, a...)} }

// notCompiled is why a file a build compiles has no exact facts, unless its pack's own pass failed
// (passFailed).
const notCompiled = "it did not compile, or changed since the build. Fix or build it, then ask again."

// blindRefusal refuses a plan for the files, a build's, that may use address and have no exact
// facts: head opens it ("Nothing was edited").
func blindRefusal(head, address string, files []string) error {
	slices.Sort(files)
	files = slices.Compact(files)
	one := len(files) == 1
	return &refusal{blind: files, msg: fmt.Sprintf("%s: %d file%s that may use %s %s no exact facts for %s content (%s): %s",
		head, len(files), plural(len(files)), address, map[bool]string{true: "has", false: "have"}[one], map[bool]string{true: "its", false: "their"}[one],
		strings.Join(firstN(files, 5), ", "), notCompiled)}
}

// passFailed is err, but for a blindRefusal over a file of a member whose exact pass failed: the
// project may well compile, so the refusal says what failed, in the pass's own words.
func passFailed(v graphsvc.View, err error) error {
	var r *refusal
	if !errors.As(err, &r) {
		return err
	}
	for _, p := range r.blind {
		if d := memberDir(v.Members, p); v.Failed[d] != "" {
			return &refusal{blind: r.blind, msg: strings.Replace(r.msg, notCompiled,
				fmt.Sprintf("jk's own reading of %s with its type checker failed, which says nothing of whether the project compiles: %s.", memberLabel(d), strings.TrimRight(v.Failed[d], ".\n ")), 1)}
		}
	}
	return err
}

// memberLabel is how an answer names member d.
func memberLabel(d string) string {
	if d == "." {
		return "the workspace's root member"
	}
	return "member " + d
}

// files reads workspace files, once each.
type files struct {
	root  string
	read  map[string][]byte // each file read, as read: what a plan's write compares with
	lines map[string][]string
	puns  map[string]*readPuns
}

func newFiles(root string) *files {
	return &files{root: root, read: map[string][]byte{}, lines: map[string][]string{}}
}

func (f *files) line(p string, n int) (string, bool) {
	ls, ok := f.lines[p]
	if !ok {
		if b, err := f.bytes(p); err == nil {
			ls = strings.Split(string(b), "\n")
		}
		f.lines[p] = ls
	}
	if n < 1 || n > len(ls) {
		return "", false
	}
	return ls[n-1], true
}

// bytes is file p's content, the one every line of it a plan looks at comes from.
func (f *files) bytes(p string) ([]byte, error) {
	if b, ok := f.read[p]; ok {
		return b, nil
	}
	b, err := cas.ReadFile(filepath.Join(f.root, filepath.FromSlash(p)))
	if err == nil {
		f.read[p] = b
	}
	return b, err
}

// text is what span s covers in file p, when it is on one line with byte columns.
func (f *files) text(p string, s graph.Span) (string, bool) {
	if s.Start.Line == 0 || s.Start.Line != s.End.Line || s.Start.Col < 1 || s.End.Col < s.Start.Col {
		return "", false
	}
	l, ok := f.line(p, s.Start.Line)
	if !ok || s.End.Col-1 > len(l) {
		return "", false
	}
	return l[s.Start.Col-1 : s.End.Col-1], true
}

// rulesFor is the rules of id's scheme; nil when no pack gave any.
func rulesFor(rules map[string]*protocol.RefactorRules, id string) *protocol.RefactorRules {
	scheme, _, _ := strings.Cut(id, " ")
	for _, r := range rules {
		if r != nil && slices.Contains(r.Schemes, scheme) {
			return r
		}
	}
	return nil
}

// checkName refuses a new name the language does not allow.
func checkName(r *protocol.RefactorRules, to string) error {
	if to == "" || strings.ContainsAny(to, " \t\n") {
		return refuse("%q is not a name.", to)
	}
	if r == nil {
		return nil
	}
	if r.Identifier != "" {
		re, err := regexp.Compile(`^(?:` + r.Identifier + `)$`)
		if err == nil && !re.MatchString(to) {
			return refuse("%q is not a name in this language.", to)
		}
	}
	if slices.Contains(r.Reserved, to) {
		return refuse("%q is a reserved word.", to)
	}
	return nil
}

// isTypeKind reports whether k declares a type.
func isTypeKind(k graph.DeclKind) bool {
	return k == graph.KindType || k == graph.KindInterface || k == graph.KindEnum
}

// renameID is id with its descriptor at index i (of the symbol whose descriptors id starts with)
// named to: the renamed symbol itself, or a member of a renamed type.
func renameID(id string, prefix []graph.Descriptor, to string) (string, bool) {
	s, err := graph.ParseSymbol(id)
	if err != nil || len(prefix) == 0 || len(s.Descriptors) < len(prefix) {
		return "", false
	}
	for i, d := range prefix {
		if s.Descriptors[i] != d {
			return "", false
		}
	}
	s.Descriptors[len(prefix)-1].Name = to
	return s.String(), true
}

func descriptors(id string) []graph.Descriptor {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return nil
	}
	return s.Descriptors
}

// companionName is a companion template applied to name.
func companionName(tmpl, name string) string {
	upper := name
	if r, n := utf8.DecodeRuneInString(name); n > 0 {
		upper = string(unicode.ToUpper(r)) + name[n:]
	}
	return strings.NewReplacer("{name}", name, "{Name}", upper).Replace(tmpl)
}

// planRename computes the rename of address to to from g's exact facts and the files under root.
// built reports whether the member holding a file has exact facts (a build compiles it), so a
// file there without them is one the rename cannot see into.
// ms are the workspace's manifests, which may name what it renames (nil: none is read).
func planRename(g *graph.Graph, root string, rules map[string]*protocol.RefactorRules, ms *manifests, address, to string, built func(p string) bool, form callform.Form) (*Plan, error) {
	address = normAddress(address)
	to = strings.TrimSpace(to)
	nodes, err := chooser{g: g, nobody: "Nothing was edited"}.one(address, "declaration")
	if err != nil {
		return nil, err
	}
	kind := nodes[0].Kind
	name := nodes[0].Name
	switch kind {
	case graph.KindModule:
		return nil, refuse("Nothing was edited: renaming a package is not in jkd yet (its directories, package lines and imports move together); move its files one by one: %s", form.Rename("file:"+nodes[0].File, "<new path or package>"))
	case graph.KindConstructor:
		return nil, refuse("Nothing was edited: a constructor is named after its type; rename the type.")
	}
	if nodes[0].Subkind == embedded {
		return nil, refuse("Nothing was edited: %s is an embedded field, named after its type; rename the type, or give the field a name by hand and change what reaches a member through it.", address)
	}
	if strings.Contains(to, ".") {
		if isTypeKind(kind) {
			if r := rulesFor(rules, nodes[0].ID); r != nil && r.TypeMoves {
				return nil, &typeMoveAsked{node: nodes[0]}
			}
			return nil, refuse("Nothing was edited: moving %s to another package is not in jkd yet; give a simple name to rename it in place.", address)
		}
		// rename keeps a member in its type; the move tool, off the default list, moves a static
		// one to another type: the call that reaches it, as pasted.
		return nil, refuse("Nothing was edited: rename keeps a member in its type; to move it to another type: %s.", form.Move(address, to[:strings.LastIndexByte(to, '.')]))
	}
	r := rulesFor(rules, nodes[0].ID)
	if err := checkName(r, to); err != nil {
		return nil, refuse("Nothing was edited: %s", err.Error())
	}
	if to == name {
		return nil, refuse("Nothing was edited: %s is already named %s.", address, to)
	}
	if len(nodes) == 1 {
		if sets := query.Sets(g, nodes[0]); len(sets) > 0 {
			then := "which the workspace does not declare"
			if i := slices.IndexFunc(sets, func(id string) bool { n, ok := g.Node(id); return ok && n.Declared() }); i >= 0 {
				n, _ := g.Node(sets[i])
				then = "so it has no name of its own; rename that: " + form.Rename(n.Label(), to)
				if _, _, local := graph.ParseLocalNodeID(n.ID); local {
					then = fmt.Sprintf("a member of a type with no name (%s:%d); rename both by hand", n.File, n.Span.Start.Line)
				}
			}
			return nil, refuse("Nothing was edited: %s (%s:%d) sets %s by its name, %s.",
				address, nodes[0].File, nodes[0].Span.Start.Line, query.DeclaredLabels(g, sets), then)
		}
	}

	for _, n := range nodes {
		if by := query.ByName(g, n); by != "" {
			return nil, refuse("Nothing was edited: %s uses %s by its name, from where its file is (%s:%d), and would not find it under another; if that is meant, rename it by hand.", by, n.Label(), n.File, n.Span.Start.Line)
		}
	}

	p := &Plan{Address: address, To: to, Primary: nodes[0].ID, Edits: map[string][]Edit{}, expect: map[string][]site{}, nameAt: map[string]map[site]int{}, count: map[string]int{}, rules: r, form: form}
	seen := map[string]bool{}
	add := func(n graph.Node, newName, why string) {
		if seen[n.ID] {
			return
		}
		seen[n.ID] = true
		desc := descriptors(n.ID)
		if why == "constructor" {
			desc = descriptors(nodes[0].ID) // the type's name is in its constructors' ids
		}
		newID, ok := renameID(n.ID, desc, newName)
		if !ok {
			newID = n.ID // a local (an anonymous class's member): its id is its number, not its name
		}
		p.Renames = append(p.Renames, Rename{Old: n.ID, New: newID, Name: n.Name, To: newName, Kind: n.Kind, Why: why})
	}
	for i, n := range nodes {
		why := ""
		if i > 0 {
			why = "overload"
		}
		add(n, to, why)
	}
	fs := newFiles(root)
	// Companions: a field's accessors, each renamed with its own family, and the parameters and
	// locals whose value is assigned to it.
	if r != nil && len(nodes) == 1 {
		parent, _ := g.Node(nodes[0].Parent)
		for _, c := range r.Companions {
			if c.Of != string(kind) || c.Assigned != "" || c.ParentSubkind != "" && c.ParentSubkind != parent.Subkind {
				continue
			}
			want, now := companionName(c.Name, name), companionName(c.Name, to)
			for _, m := range g.Members(nodes[0].Parent) {
				if string(m.Kind) == c.Kind && m.Name == want && !seen[m.ID] && m.ID != nodes[0].ID {
					add(m, now, "accessor")
				}
			}
		}
		p.assigned(g, fs, nodes[0], parent, r, to, func(n graph.Node, now, in, how string) {
			add(n, now, how)
			p.Renames[len(p.Renames)-1].In = in
		})
	}
	// Families: every override up and down, within the workspace.
	for i := 0; i < len(p.Renames); i++ {
		rn := p.Renames[i]
		var outside []string
		for _, e := range append(g.Outgoing(rn.Old, graph.RelOverrides), g.Incoming(rn.Old, graph.RelOverrides)...) {
			other := e.To
			if other == rn.Old {
				other = e.From
			}
			n, ok := g.Node(other)
			if !ok || !n.Declared() {
				outside = append(outside, other)
				continue
			}
			add(n, rn.To, "override")
		}
		if len(outside) > 0 {
			return nil, refuse("Nothing was edited: %s overrides %s, which %s outside the workspace; renaming it would stop it overriding. Code there that calls it through that type would stop calling it, and where that is checked only at run time (an interface a type implements without naming it), nothing fails to build. If that is meant, rename it by hand at each use:\nTry: %s",
				labelOf(g, rn.Old), query.OutsideLabels(outside), isAre(len(outside)), form.Usages(address))
		}
	}
	// A type's constructors take its name, and so do the fields that embed it.
	if isTypeKind(kind) {
		for _, m := range embeddedAs(g, nodes[0]) {
			add(m, to, "embedded field")
		}
		for _, m := range g.Members(nodes[0].ID) {
			if m.Kind == graph.KindConstructor {
				add(m, to, "constructor")
			}
		}
	}
	if err := p.clashes(g); err != nil {
		return nil, err
	}
	for _, rn := range p.Renames {
		n, _ := g.Node(rn.Old)
		if us := ms.runs(g, r, n); len(us) > 0 {
			return nil, refuse("Nothing was edited: a program starts with %s by its name, and could not with another:\n  %s\nTry: name another type there first.", n.Label(), us[0].place())
		}
	}

	if err := p.sites(g, fs, nodes[0], built); err != nil {
		return nil, err
	}
	if r != nil && len(nodes) == 1 {
		if parent, ok := g.Node(nodes[0].Parent); ok {
			p.namesakesElsewhere(g, nodes[0], parent, r)
		}
	}
	if err := p.importClash(g); err != nil {
		return nil, err
	}
	// A type whose file is named after it takes the file with it.
	if isTypeKind(kind) && r != nil && slices.Contains(r.FileNamedAfter, string(graph.KindType)) {
		n := nodes[0]
		parent, ok := g.Node(n.Parent)
		outermost := !ok || !isTypeKind(parent.Kind)
		base := path.Base(n.File)
		if ext := path.Ext(base); outermost && strings.TrimSuffix(base, ext) == name {
			dst := path.Join(path.Dir(n.File), to+ext)
			if taken(root, n.File, dst) {
				return nil, refuse("Nothing was edited: %s already exists.", dst)
			}
			p.Moves = append(p.Moves, Move{From: n.File, To: dst})
		}
	}
	// The manifests that name the type, or the one that holds what a moved file declares outside any.
	types := fileTypes(g, r, p.Moves)
	if isTypeKind(kind) {
		types = append(types, renamedType(nodes[0], to)...)
	}
	ms.edits(g, r, types, p.Edits)
	// After the moves: a path naming a file the rename moves is a mention (mentions).
	p.mentions(g, fs, root, rules)
	return p, nil
}

// embedded is the subkind of a field that has no name of its own but its type's.
const embedded = "embedded"

// embeddedAs are the fields that embed typ under its name: one of another name (an alias) keeps it.
func embeddedAs(g *graph.Graph, typ graph.Node) []graph.Node {
	at := map[string]map[graph.Span]bool{}
	for _, e := range g.Occurrences(typ.ID) {
		if e.Grade == graph.Bound && e.File != "" {
			if at[e.File] == nil {
				at[e.File] = map[graph.Span]bool{}
			}
			at[e.File][e.Span] = true
		}
	}
	var out []graph.Node
	for _, f := range slices.Sorted(maps.Keys(at)) {
		for _, n := range g.FileDecls(f) {
			if n.Subkind == embedded && n.Name == typ.Name && at[f][n.Span] {
				out = append(out, n)
			}
		}
	}
	return out
}

func labels(ns []graph.Node) string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Label())
	}
	return strings.Join(out, ", ")
}

func labelOf(g *graph.Graph, id string) string {
	if n, ok := g.Node(id); ok {
		return n.Label()
	}
	return id
}

// clashes refuses a new name a sibling or a related type already declares.
func (p *Plan) clashes(g *graph.Graph) error {
	for _, rn := range p.Renames {
		if rn.Why == "constructor" || rn.In != "" {
			continue // a local's new name was checked free in its scope (assigned)
		}
		n, _ := g.Node(rn.Old)
		owners := []string{n.Parent}
		if rn.Kind == graph.KindMethod || rn.Kind == graph.KindProperty {
			// Related types: what the owner extends or implements, and what extends it.
			for _, e := range g.Supertypes(n.Parent) {
				owners = append(owners, e.To)
			}
			for _, e := range g.Implementations(n.Parent) {
				owners = append(owners, e.From)
			}
		}
		dis := disambiguator(rn.Old)
		for _, o := range owners {
			for _, m := range g.Members(o) {
				if m.Name != rn.To || m.ID == rn.Old || slices.ContainsFunc(p.Renames, func(x Rename) bool { return x.Old == m.ID }) {
					continue
				}
				if sameNamespace(rn.Kind, m.Kind) && (rn.Kind != graph.KindMethod || disambiguator(m.ID) == dis) {
					return refuse("Nothing was edited: %s already declares %s (%s).", labelOf(g, o), rn.To, m.Label())
				}
			}
		}
	}
	return nil
}

// sameNamespace reports whether declarations of kinds a and b would clash under one name.
func sameNamespace(a, b graph.DeclKind) bool {
	class := func(k graph.DeclKind) string {
		switch {
		case k == graph.KindMethod || k == graph.KindFunction:
			return "method"
		case isTypeKind(k):
			return "type"
		case k == graph.KindField || k == graph.KindConstant || k == graph.KindProperty || k == graph.KindVariable:
			return "field"
		}
		return string(k)
	}
	return class(a) == class(b)
}

func disambiguator(id string) string {
	d := descriptors(id)
	if len(d) == 0 {
		return ""
	}
	return d[len(d)-1].Disambiguator
}

// fit records n, a declaration of an old name on a type whose values and the renamed one's may be
// passed as each other.
func (p *Plan) fit(n graph.Node) {
	if p.alike == nil {
		p.alike = map[string]bool{}
	}
	if !p.alike[n.ID] {
		p.alike[n.ID] = true
		p.fits = append(p.fits, fmt.Sprintf("%s (%s:%d)", n.Label(), n.File, n.Span.Start.Line))
	}
}

// sites lays out the edits: every declaration's name and every exact occurrence that spells the
// old name; exact occurrences that do not (this(…), super(…)) stay and are expected by the proof;
// name matches no type checker confirmed are candidates, or refuse the rename when the file is one
// a build compiles and should have exact facts.
func (p *Plan) sites(g *graph.Graph, fs *files, primary graph.Node, built func(p string) bool) error {
	type key struct {
		path string
		span graph.Span
	}
	done := map[key]bool{}
	puns := map[key]*punEdit{}
	var punOrder []*punEdit
	var blind []string
	for _, rn := range p.Renames {
		n, _ := g.Node(rn.Old)
		oldText := rn.Name
		if rn.Kind == graph.KindConstructor {
			oldText = primary.Name
		}
		mine := map[key]bool{}
		edit := func(path string, s graph.Span, decl, prop bool) error {
			k := key{path, s}
			if !mine[k] {
				mine[k] = true
				p.expect[rn.Old] = append(p.expect[rn.Old], site{path, s.Start})
			}
			if pe := puns[k]; pe != nil {
				pe.add(rn.Old, prop, rn.To) // the pun's other name renamed too: one edit writes both
				return nil
			}
			if done[k] {
				return nil // one edit per site: a constructor call is also a use of its type there
			}
			done[k] = true
			text, ok := fs.text(path, s)
			if !ok {
				return nil
			}
			newText, ok := spelled(p.rules, text, oldText, rn.To)
			if !ok {
				return nil
			}
			if !exactFile(g, path) {
				blind = append(blind, path)
				return nil
			}
			u, isPun, unknown := fs.pun(path, s)
			if unknown != "" {
				return punRefusal(oldText, path, s.Start.Line, unknown)
			}
			if decl {
				p.decls++
			}
			if isPun {
				pe := &punEdit{path: path, span: s, old: oldText, text: text, pun: u, rules: p.rules}
				pe.add(rn.Old, prop, rn.To)
				puns[k] = pe
				punOrder = append(punOrder, pe)
				return nil
			}
			p.Edits[path] = append(p.Edits[path], Edit{Path: path, Span: s, Old: text, New: newText})
			return nil
		}
		for _, d := range declSpans(g, n) {
			if err := edit(d.File, d.Span, true, propertySide(rn.Kind)); err != nil {
				return err
			}
		}
		// A literal's member no type names may be one all the same: matched by name, as a use is.
		uses := g.Occurrences(rn.Old)
		for _, a := range query.Alike(g, n) {
			if !query.IsLiteralMember(a) {
				if !slices.Contains(setBy(g, a), rn.Old) { // an object's written for the type: edited as a use
					p.fit(a)
				}
				continue
			}
			s := a.Span
			if text, ok := fs.text(a.File, s); ok && len(text) == len(oldText)+2 && strings.ContainsRune("'\"`", rune(text[0])) {
				s.Start.Col, s.End.Col = s.Start.Col+1, s.End.Col-1
			}
			uses = append(uses, graph.Edge{To: rn.Old, Rel: graph.RelWrite, File: a.File, Span: s, Grade: graph.Inferred})
		}
		for _, s := range query.Unjudged(g, n) {
			p.fit(s)
		}
		if at := query.InAssembly(g, n); at != "" {
			return refuse("Nothing was edited: an assembly file of its package names %s (%s), which jk does not edit and no build of a library checks; rename it by hand there and here.", n.Label(), at)
		}
		for _, u := range query.UnseenByName(g, n) {
			if !slices.Contains(p.unseen, u) {
				p.unseen = append(p.unseen, u)
			}
		}
		for _, e := range uses {
			if e.File == "" || !e.Span.Start.Known() || e.Rel == graph.RelOverrides || atUser(g, e) {
				continue
			}
			if e.Grade == graph.Bound {
				if err := edit(e.File, e.Span, false, propertySide(rn.Kind) || setsExport(n, e)); err != nil {
					return err
				}
				continue
			}
			k := key{e.File, e.Span}
			if done[k] {
				continue
			}
			done[k] = true
			// A use the compiler did not bind is matched by name wherever it is: in a file with
			// exact facts (a string key, a dynamic call) a candidate, never an edit, and the
			// proof does not count it.
			if !exactFile(g, e.File) && built(e.File) && codeFile(g, e.File) {
				blind = append(blind, e.File)
				continue
			}
			text, _ := fs.text(e.File, e.Span)
			line, _ := fs.line(e.File, e.Span.Start.Line)
			c := Candidate{Path: e.File, Span: e.Span, Grade: e.Grade, Symbol: rn.Old, Line: line, Old: oldText, New: rn.To}
			if templateUse(e.Context) {
				// A template reads a property by its name, its accessors by theirs (owner for getOwner).
				if text != oldText {
					var ok bool
					if c.Old, c.New, ok = propertyForm(p.rules, text, oldText, rn.To); !ok {
						continue
					}
				}
				c.Where = inTemplate
				p.Candidates = append(p.Candidates, c)
				continue
			}
			if text != oldText {
				// A use by name may spell an accessor's property, as a template does.
				if from, to, ok := propertyForm(p.rules, text, oldText, rn.To); ok {
					c.Old, c.New = from, to
					p.Candidates = append(p.Candidates, c)
				}
				continue
			}
			u, isPun, unknown := fs.pun(e.File, e.Span)
			if unknown != "" {
				p.Left = append(p.Left, punLeft(oldText, e.File, e.Span.Start.Line, unknown))
				continue
			}
			if isPun {
				c.New, c.at = punApart(u, rn.Kind, oldText, rn.To)
			}
			p.Candidates = append(p.Candidates, c)
		}
	}
	for _, pe := range punOrder {
		text, valueAt := pe.apart()
		p.Edits[pe.path] = append(p.Edits[pe.path], Edit{Path: pe.path, Span: pe.span, Old: pe.text, New: text})
		for _, old := range pe.vals {
			if p.nameAt[old] == nil {
				p.nameAt[old] = map[site]int{}
			}
			p.nameAt[old][site{pe.path, pe.span.Start}] = valueAt
		}
	}
	// A renamed type's members get new ids; their uses do not change, and the proof counts them.
	if isTypeKind(primary.Kind) {
		var walk func(id string)
		walk = func(id string) {
			for _, m := range g.Members(id) {
				if m.Kind == graph.KindConstructor {
					continue
				}
				p.count[m.ID] = len(exactSites(g, m.ID)) // as prove counts them
				for _, e := range g.Occurrences(m.ID) {
					if e.Context == graph.UseBuilt && !slices.Contains(p.through, e.File) {
						p.through = append(p.through, e.File)
					}
				}
				walk(m.ID)
			}
		}
		walk(primary.ID)
	}
	if len(blind) > 0 {
		return blindRefusal("Nothing was edited", p.Address, blind)
	}
	numberCandidates(p.Candidates)
	p.unlisted(g)
	for path := range p.Edits {
		sortEdits(p.Edits[path])
	}
	return nil
}

// importClash refuses a type rename to a simple name an edited file already imports for another
// type: the file would then name two types alike.
func (p *Plan) importClash(g *graph.Graph) error {
	if len(p.Renames) == 0 || !isTypeKind(p.Renames[0].Kind) {
		return nil
	}
	for path := range p.Edits {
		for _, e := range g.FileEdges(path) {
			if e.Rel != graph.RelImport || e.To == p.Renames[0].Old {
				continue
			}
			if n, ok := g.Node(e.To); ok && n.Name == p.To && isTypeKind(n.Kind) {
				return refuse("Nothing was edited: %s imports another %s (%s); renaming would make it name two types alike.", path, p.To, n.Label())
			}
		}
	}
	return nil
}

// exactFile reports whether workspace file p has exact facts for its current content.
func exactFile(g *graph.Graph, p string) bool {
	n, ok := g.Node(graph.FileID(p))
	return ok && n.Tier == graph.Exact
}

// expected is the sites the proof expects for the new id of old: each where the edits (sorted,
// those of the plan and any candidates taken with them) leave it on its line, a moved file's under
// its new path.
func (p *Plan) expected(old string, edits map[string][]Edit) []site {
	out := p.moved(p.expect[old], edits)
	for i, s := range p.expect[old] {
		out[i].pos.Col += p.nameAt[old][s]
	}
	return out
}

// moved is sites after edits: each column moved by the edits before it on its line, a moved
// file's path its new one.
func (p *Plan) moved(sites []site, edits map[string][]Edit) []site {
	out := make([]site, len(sites))
	for i, s := range sites {
		out[i] = site{path: s.path, pos: shift(edits[s.path], s.pos)}
		for _, m := range p.Moves {
			if m.From == s.path {
				out[i].path = m.To
			}
		}
	}
	return out
}

// shift is pos after the edits es (sorted) on its line.
func shift(es []Edit, pos graph.Pos) graph.Pos {
	out := pos
	for _, e := range es {
		if e.Span.Start.Line == pos.Line && e.Span.Start.Col < pos.Col {
			out.Col += len(e.New) - len(e.Old)
		}
	}
	return out
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return append(slices.Clone(s[:n]), "…")
	}
	return s
}

// numberCandidates sorts cs as the answer lists them and numbers them c1…: the uses, then the
// strings (those written as a use before a type's name alone), then the comments, each by place.
func numberCandidates(cs []Candidate) {
	group := func(c Candidate) int {
		switch {
		case c.Where == inString && !c.Bare:
			return 1
		case c.Where == inString:
			return 2
		case c.Where == inComment:
			return 3
		}
		return 0
	}
	slices.SortFunc(cs, func(a, b Candidate) int {
		if c := group(a) - group(b); c != 0 {
			return c
		}
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.Span.Start.Less(b.Span.Start) {
			return -1
		}
		if b.Span.Start.Less(a.Span.Start) {
			return 1
		}
		return 0
	})
	for i := range cs {
		cs[i].ID = fmt.Sprintf("c%d", i+1)
	}
}
