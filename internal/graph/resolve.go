package graph

import (
	"slices"
	"strings"
)

// MaxAmbiguous is the most candidates a mention links to as ambiguous; with
// more it links to none.
const MaxAmbiguous = 8

// resolve re-resolves what the changes since the last call reach: type-level
// mentions first, then (once every supertype is known) member mentions. A
// file whose resolved edges change, or that names as a source a symbol whose
// declared state moved, is marked changed for the overlay.
func (l *Linker) resolve() {
	if len(l.dirty) == 0 && len(l.changed) == 0 {
		return
	}
	quals := map[uint32]string{} // symbol -> qualified name, for narrow
	phase1 := map[uint32]struct{}{}
	for p := range l.dirty {
		phase1[p] = struct{}{}
	}
	for k := range l.changed {
		if k>>56 == depMember {
			continue
		}
		l.dependents.each(k, func(p uint32) {
			phase1[p] = struct{}{}
			if k>>56 == depDeclared {
				l.changedAt[p] = l.epoch
			}
		})
	}
	for _, p := range l.sortedPaths(phase1) {
		fs := l.files[p]
		if fs == nil {
			continue
		}
		ff := l.rd.factsOf(fs)
		old := l.rd.resOf(fs.types)
		l.dropSupers(old.supers)
		var edges []cedge
		deps := make([]uint64, 0, len(ff.mentions))
		var supers [][2]uint32
		near := nearSet{path: p, quals: quals}
		for i := range ff.mentions {
			m := &ff.mentions[i]
			if m.kind == mMember {
				continue
			}
			e, k := l.resolveMention(ff, m, &near)
			edges = append(edges, e...)
			deps = append(deps, k...)
			for _, x := range e {
				if (x.rel == l.relInherits || x.rel == l.relImplements) && x.from != 0 {
					if l.supers.bump(uint64(x.from), x.to, +1) {
						l.flip(dep(depMember, 0), x.from, x.to, +1)
					}
					supers = append(supers, [2]uint32{x.from, x.to})
				}
			}
		}
		slices.Sort(deps)
		deps = slices.Compact(deps)
		l.setDeps(p, old.deps, deps)
		if !slices.Equal(old.edges, edges) {
			l.edgeRefs(old.edges, -1)
			l.edgeRefs(edges, +1)
			l.changedAt[p] = l.epoch
		}
		if !slices.Equal(old.edges, edges) || !slices.Equal(old.deps, deps) || !slices.Equal(old.supers, supers) {
			nfs := *fs
			l.ebuf = encodeRes(&fileRes{edges: edges, deps: deps, supers: supers}, l.ebuf)
			nfs.types, nfs.nTypes = l.blobs.put(l.ebuf), int32(len(edges))
			l.files[p] = &nfs
			l.rd.prime(&nfs, ff)
		}
		l.settle()
	}
	phase2 := phase1
	if _, ok := l.changed[dep(depMember, 0)]; ok {
		l.dependents.each(dep(depMember, 0), func(p uint32) { phase2[p] = struct{}{} })
	}
	for _, p := range l.sortedPaths(phase2) {
		fs := l.files[p]
		if fs == nil {
			continue
		}
		ff := l.rd.factsOf(fs)
		old := l.rd.resOf(fs.members)
		var edges []cedge
		var deps []uint64
		near := nearSet{path: p, quals: quals}
		for i := range ff.mentions {
			m := &ff.mentions[i]
			if m.kind != mMember {
				continue
			}
			e, k := l.resolveMention(ff, m, &near)
			edges = append(edges, e...)
			deps = append(deps, k...)
		}
		slices.Sort(deps)
		deps = slices.Compact(deps)
		l.setDeps(p, old.deps, deps)
		if !slices.Equal(old.edges, edges) {
			l.edgeRefs(old.edges, -1)
			l.edgeRefs(edges, +1)
			l.changedAt[p] = l.epoch
		}
		if !slices.Equal(old.edges, edges) || !slices.Equal(old.deps, deps) {
			nfs := *fs
			l.ebuf = encodeRes(&fileRes{edges: edges, deps: deps}, l.ebuf)
			nfs.members, nfs.nMembers = l.blobs.put(l.ebuf), int32(len(edges))
			l.files[p] = &nfs
			l.rd.prime(&nfs, ff)
		}
	}
	l.dirty = resetMap(l.dirty)
	l.changed = resetMap(l.changed)
	l.pending = resetMap(l.pending)
	l.kindCheck = resetMap(l.kindCheck)
	l.collectBlobs()
}

// resetMap empties m; a map that grew large is replaced, since a cleared map
// keeps its peak size (the first full link puts every key in these).
func resetMap[K comparable, V any](m map[K]V) map[K]V {
	if len(m) > 1024 {
		return map[K]V{}
	}
	clear(m)
	return m
}

func (l *Linker) sortedPaths(set map[uint32]struct{}) []uint32 {
	out := make([]uint32, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sortByString(out, l.strs)
	return out
}

// resolveMention is a mention's edges and the lookup keys its answer depends on. near caches the
// file's own and imported namespaces ([Linker.narrow]).
func (l *Linker) resolveMention(fs *fileFacts, m *cmention, near *nearSet) ([]cedge, []uint64) {
	from := uint32(0)
	if l.declared(m.from) {
		from = m.from
	}
	t := l.strs
	grade := m.tier.DefaultGrade()
	var targets []uint32
	var deps []uint64
	unlisted := false // a name mention nothing checked, some of whose candidates get no edge
	switch m.kind.kind() {
	case MentionName:
		deps = []uint64{dep(depName, m.key)}
		targets = l.filter(l.named(fs, m, near), m, from)
		if t.str(m.rel) == RelCall {
			targets = l.callable(targets)
		}
		all := len(targets)
		grade = Inferred
		if len(targets) > 1 {
			var plausible bool
			targets, plausible = l.narrow(fs, m, targets, near)
			if len(targets) > 1 {
				if m.unique && (!plausible || len(targets) > MaxUniqueAmbiguous) {
					targets = nil
				}
				grade = Ambiguous
			}
		}
		if grade == Inferred && slices.ContainsFunc(targets, func(s uint32) bool { return l.foreign(fs, s, near) }) {
			grade = Ambiguous
		}
		if len(targets) > MaxAmbiguous {
			targets = nil
		}
		unlisted = m.unique && m.hidden && len(targets) < all
	case MentionQualified:
		deps = []uint64{dep(depQual, m.key)}
		targets = l.filter(l.qualified(m.key, t.str(m.text)), m, from)
		if len(targets) > 1 {
			grade = Ambiguous
		}
	case MentionMember:
		deps = []uint64{dep(depQual, m.key), dep(depMember, 0)}
		if owner, _, ok := strings.Cut(t.str(m.text), "#"); ok {
			targets = l.member(m, owner)
		}
		if len(targets) > 1 {
			grade = Ambiguous
		}
	case MentionFile:
		if m.leaf != 0 {
			deps = []uint64{dep(depFile, uint64(m.leaf))}
			if l.files[m.leaf] != nil {
				targets = []uint32{t.id(FileID(t.str(m.leaf)))}
			}
		}
	case MentionModule:
		for _, suffix := range append([]string{""}, l.lists[m.suffixes]...) {
			p := t.id(t.str(m.text) + suffix)
			deps = append(deps, dep(depFile, uint64(p)))
			if l.files[p] != nil {
				targets = []uint32{t.id(FileID(t.str(p)))}
				break
			}
		}
	case MentionAnchor:
		return l.resolveAnchor(m, from)
	}
	if len(targets) > MaxAmbiguous {
		targets = nil
	}
	out := make([]cedge, 0, len(targets))
	for _, x := range targets {
		if x == from {
			continue
		}
		out = append(out, cedge{from: from, to: x, rel: m.rel, ctx: m.ctx, span: m.span, grade: grade})
	}
	if unlisted {
		x := t.id(UnlistedID(t.str(m.scheme), t.str(m.text)))
		out = append(out, cedge{from: from, to: x, rel: m.rel, ctx: m.ctx, span: m.span, grade: Ambiguous})
	}
	return out, deps
}

// MaxUniqueAmbiguous is the most candidates a Unique name mention links to (as ambiguous) once
// [Linker.narrow] kept only candidates of the file's own or imported namespaces; with more, or
// when no candidate is in one, it links to none.
const MaxUniqueAmbiguous = 4

// UnlistedID is the symbol, declared nowhere, that a use by name goes to when nothing checked it
// (a Unique, Hidden name mention) and it links to only some of its candidates, or to none, too many
// being alike: a use of any declaration of the name may be among its occurrences, so an answer
// about one is not complete.
func UnlistedID(scheme, name string) string {
	return Symbol{Scheme: scheme, Descriptors: []Descriptor{{Name: "*", Kind: Namespace}, {Name: name, Kind: Term}}}.String()
}

// Unlisted is the uses by name that may be of the declaration n without an edge to it: calls for what
// can be called, reads and writes for the rest. A use on a value of any type goes to [UnlistedID]; one
// whose name is made at run time names no declaration but the start of its name, "get*": on a value of
// any type under [UnlistedID], on one of a type or a type below it as that type's member of that
// name, which a pack writes for a member of n's type or of one above it. A use in a file whose
// members and n's run in no program together ([Graph.WithApart]) is none. A use bound to a
// declaration of n's name that a build wrote ([UseBuilt]) and no file here declares is one.
func (g *Graph) Unlisted(n Node) []Edge {
	s, err := ParseSymbol(n.ID)
	if n.Type != SymbolNode || !n.Declared() || err != nil || s.Local != "" {
		return nil
	}
	calls := n.Kind == KindMethod || n.Kind == KindFunction || n.Kind == KindConstructor
	var out []Edge
	add := func(id string) {
		for _, e := range g.Occurrences(id) {
			if (e.Rel == RelCall) == calls && (g.apart == nil || !g.apart(e.File, n.File)) {
				out = append(out, e)
			}
		}
	}
	add(UnlistedID(s.Scheme, n.Name))
	for _, id := range g.builtNames()[n.Name] {
		if x, err := ParseSymbol(id); err != nil || x.Scheme != s.Scheme {
			continue
		}
		for _, e := range g.Occurrences(id) {
			if e.Context == UseBuilt {
				out = append(out, e)
			}
		}
	}
	last := len(s.Descriptors) - 1
	if last < 1 || s.Descriptors[last-1].Kind != Type || n.Kind == KindConstructor ||
		s.Descriptors[last].Kind != Term && s.Descriptors[last].Kind != Method {
		return out // no member of a type
	}
	name := strings.ReplaceAll(n.Name, "`", "``")
	owner := s
	owner.Descriptors = s.Descriptors[:last]
	anyType := strings.TrimSuffix(UnlistedID(s.Scheme, "*"), "`*`.")
	for _, of := range append(g.typeAndAbove(owner.String()), anyType) {
		for i := range len(name) + 1 {
			add(of + "`" + name[:i] + "*`.") // as Symbol.String writes it: impact asks this of each dependent
		}
	}
	return out
}

// builtNames are the symbols, by name, that a use reads through a declaration a build wrote
// ([UseBuilt]) and no file here declares.
func (g *Graph) builtNames() map[string][]string {
	return g.Memo("built", func() any {
		out := map[string][]string{}
		seen := map[string]bool{}
		scan := func(x *Graph) {
			ctx, ok := x.strIndex(UseBuilt)
			if !ok {
				return // most graphs: no edge is read
			}
			for i := range x.edges {
				if x.edges[i].Ctx != ctx {
					continue
				}
				id := x.str(x.nodes[x.edges[i].To].ID)
				if seen[id] {
					continue
				}
				id = strings.Clone(id)
				seen[id] = true
				if n, ok := g.Node(id); ok && !n.Declared() {
					out[strings.Clone(n.Name)] = append(out[n.Name], id)
				}
			}
		}
		scan(g)
		if g.ov != nil {
			scan(g.ov.seg)
		}
		return out
	}).(map[string][]string)
}

// StartsOnly reports whether the edge, one of [Graph.Unlisted]'s, is of a use whose name is made at run time.
func (e Edge) StartsOnly() bool {
	s, err := ParseSymbol(e.To)
	return err == nil && len(s.Descriptors) > 0 && strings.HasSuffix(s.Descriptors[len(s.Descriptors)-1].Name, "*")
}

// typeAndAbove is the type id and every type it inherits or implements, transitively.
func (g *Graph) typeAndAbove(id string) []string {
	out := []string{id}
	for i := 0; i < len(out); i++ {
		for _, e := range g.Outgoing(out[i], RelImplements, RelInherits) {
			if !slices.Contains(out, e.To) {
				out = append(out, e.To)
			}
		}
	}
	return out
}

// nearSet is a file's namespaces, each with a trailing ".": the qualified names of the module
// declarations it holds (a package clause) and of what it imports. Computed once per file and
// resolve pass.
type nearSet struct {
	path  uint32 // the file
	done  bool
	list  []string
	quals map[uint32]string // shared by a resolve pass: candidates' qualified names
	// home is the symbol of the file's first declaration (zero when it has none), which stands
	// for the namespace and package the file is in.
	homed bool
	home  Symbol
}

// homeOf fills near.home for fs.
func (l *Linker) homeOf(fs *fileFacts, near *nearSet) Symbol {
	if !near.homed {
		near.homed = true
		for i := range fs.decls {
			if d := &fs.decls[i]; !d.local {
				if s, err := ParseSymbol(l.strs.str(d.sym)); err == nil {
					near.home = s
				}
				break
			}
		}
	}
	return near.home
}

// named is the declarations of m's name that fs may write, or all of them for a Hidden mention.
func (l *Linker) named(fs *fileFacts, m *cmention, near *nearSet) []uint32 {
	name := uint32(m.key)
	out := l.byName.ids(nameKey(name, reachAny), nil)
	for _, s := range l.byName.ids(nameKey(name, reachNamespace), nil) {
		if m.hidden || sameNamespace(l.homeOf(fs, near), l.strs.str(s)) {
			out = append(out, s)
		}
	}
	for _, s := range l.byName.ids(nameKey(name, reachFile), nil) {
		if m.hidden || slices.Contains(l.declaring(s), near.path) {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out) // declared with two visibilities in two files
}

// sameNamespace reports whether symbol s is in home's namespace: the same scheme and the same
// leading namespace descriptors.
func sameNamespace(home Symbol, s string) bool {
	sym, err := ParseSymbol(s)
	return err == nil && !home.IsZero() && sym.Scheme == home.Scheme && slices.Equal(namespaces(sym), namespaces(home))
}

func namespaces(s Symbol) []string {
	var out []string
	for _, d := range s.Descriptors {
		if d.Kind != Namespace {
			break
		}
		out = append(out, d.Name)
	}
	return out
}

// foreign reports whether declaration s is in another package (module) than fs, one fs imports
// nothing of: nothing shows the file's module can reach it, so a match by name is a guess
// among modules. Symbols that name no package say nothing.
func (l *Linker) foreign(fs *fileFacts, s uint32, near *nearSet) bool {
	home := l.homeOf(fs, near)
	sym, err := ParseSymbol(l.strs.str(s))
	if err != nil || sym.Package == "" || home.Package == "" || sym.Package == home.Package && sym.Manager == home.Manager {
		return false
	}
	t := l.strs
	for i := range fs.mentions {
		m := &fs.mentions[i]
		if t.str(m.rel) == RelImport {
			if x := t.str(m.text); x == sym.Package || strings.HasPrefix(x, sym.Package+"/") || strings.HasPrefix(x, sym.Package+".") {
				return false
			}
		}
	}
	for i := range fs.refs {
		if r := &fs.refs[i]; t.str(r.rel) == RelImport {
			if to, err := ParseSymbol(t.str(r.to)); err == nil && to.Package == sym.Package {
				return false
			}
		}
	}
	return true
}

// qualOf is symbol s's qualified name, memoized in near.quals.
func (l *Linker) qualOf(s uint32, near *nearSet) string {
	if q, ok := near.quals[s]; ok {
		return q
	}
	q := ""
	if sym, err := ParseSymbol(l.strs.str(s)); err == nil {
		q = sym.Qualified()
	}
	if near.quals != nil {
		near.quals[s] = q
	}
	return q
}

// nearOf fills near for fs.
func (l *Linker) nearOf(fs *fileFacts, near *nearSet) []string {
	if near.done {
		return near.list
	}
	near.done = true
	t := l.strs
	add := func(q string) {
		if q != "" && !slices.Contains(near.list, q+".") {
			near.list = append(near.list, q+".")
		}
	}
	for i := range fs.decls {
		d := &fs.decls[i]
		if DeclKind(t.str(d.kind)) == KindModule {
			if s, err := ParseSymbol(t.str(d.sym)); err == nil {
				add(s.Qualified())
			}
		}
	}
	for i := range fs.mentions {
		m := &fs.mentions[i]
		if m.kind == mQualified && t.str(m.rel) == RelImport {
			add(t.str(m.text))
		}
	}
	return near.list
}

// callable is the candidates of a call by name that can be called (methods, functions,
// constructors), or all of them when none can.
func (l *Linker) callable(cands []uint32) []uint32 {
	var out []uint32
	for _, s := range cands {
		switch DeclKind(l.strs.str(l.declKind.at(s))) {
		case KindMethod, KindFunction, KindConstructor:
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return cands
	}
	return out
}

// narrow is the best of a name mention's several candidates: those declared in the file's own
// namespace or one it imports, when any is (plausible). A value's type is mostly declared in a
// package its file names, though not always (a method on a value a call returned), so this ranks
// and never claims: the edges stay inferred or ambiguous.
func (l *Linker) narrow(fs *fileFacts, m *cmention, cands []uint32, near *nearSet) (_ []uint32, plausible bool) {
	ns := l.nearOf(fs, near)
	if len(ns) == 0 {
		return cands, false
	}
	var in []uint32
	for _, s := range cands {
		q := l.qualOf(s, near)
		if q == "" {
			continue
		}
		for _, n := range ns {
			if strings.HasPrefix(q, n) {
				in = append(in, s)
				break
			}
		}
	}
	if len(in) == 0 {
		return cands, false
	}
	return in, true
}

// qualified is the declared symbols whose qualified name is q.
func (l *Linker) qualified(h uint64, q string) []uint32 {
	cands := l.byQual.ids(h, nil)
	if len(cands) == 0 {
		return nil
	}
	out := cands[:0]
	for _, s := range cands {
		if sym, err := ParseSymbol(l.strs.str(s)); err == nil && sym.Qualified() == q {
			out = append(out, s)
		}
	}
	return out
}

// filter is the candidate symbols m may link to, sorted.
func (l *Linker) filter(cands []uint32, m *cmention, from uint32) []uint32 {
	scheme := ""
	var kinds []string
	if m != nil {
		scheme = l.strs.str(m.scheme)
		kinds = l.lists[m.kinds]
	}
	out := cands[:0]
	for _, s := range cands {
		if scheme != "" && !strings.HasPrefix(l.strs.str(s), scheme+" ") {
			continue
		}
		if len(kinds) > 0 && !slices.Contains(kinds, l.strs.str(l.declKind.at(s))) {
			continue
		}
		if s == from {
			continue
		}
		out = append(out, s)
	}
	sortByString(out, l.strs)
	return out
}

// member finds the member on the type owner names, else on the nearest
// supertype declaring it. With a disambiguator only that overload counts; when
// no type declares it a call falls back to the name, an override does not.
func (l *Linker) member(m *cmention, owner string) []uint32 {
	types := l.filter(l.qualified(m.key, owner), &cmention{scheme: m.scheme}, 0)
	if len(types) != 1 {
		return nil
	}
	walk := func(dis string) []uint32 {
		frontier := types
		seen := map[uint32]bool{types[0]: true}
		for hop := 0; hop < 6 && len(frontier) > 0; hop++ {
			var next []uint32
			for _, ty := range frontier {
				var hits []uint32
				l.children.each(pair(ty, m.leaf), func(s uint32) {
					if dis == "" || disambiguatorOf(l.strs.str(s)) == dis {
						hits = append(hits, s)
					}
				})
				if len(hits) > 0 {
					sortByString(hits, l.strs)
					return hits
				}
				ups := l.supers.ids(uint64(ty), nil)
				sortByString(ups, l.strs)
				for _, up := range ups {
					if !seen[up] {
						seen[up] = true
						next = append(next, up)
					}
				}
			}
			frontier = next
		}
		return nil
	}
	dis := l.strs.str(m.dis)
	hits := walk(dis)
	if hits == nil && dis != "" && l.strs.str(m.rel) != RelOverrides {
		hits = walk("")
	}
	return hits
}

func disambiguatorOf(sym string) string {
	s, err := ParseSymbol(sym)
	if err != nil || len(s.Descriptors) == 0 {
		return ""
	}
	return s.Descriptors[len(s.Descriptors)-1].Disambiguator
}

// anchorsOfKind is the anchor ids some file names, of one kind, sorted.
func (l *Linker) anchorsOfKind(kind string) []uint32 {
	k, ok := l.strs.lookup(kind)
	if !ok {
		return nil
	}
	ids := l.byKind.ids(uint64(k), nil)
	sortByString(ids, l.strs)
	return ids
}

// resolveAnchor links an anchor mention to the anchors some file names.
func (l *Linker) resolveAnchor(m *cmention, from uint32) ([]cedge, []uint64) {
	t := l.strs
	kind, text := t.str(m.anchor), t.str(m.text)
	var targets []uint32
	var deps []uint64
	grade := Inferred
	ctx := t.str(m.ctx)
	switch kind {
	case AnchorConfig:
		if strings.HasSuffix(text, ".*") {
			deps = []uint64{dep(depAnchorKind, uint64(t.id(kind)))}
			prefix := MustAnchorID(kind, strings.TrimSuffix(text, "*"))
			for _, id := range l.anchorsOfKind(kind) {
				if strings.HasPrefix(t.str(id), prefix) {
					targets = append(targets, id)
				}
			}
			if len(targets) > 25 {
				targets = targets[:25]
			}
			if ctx == "" {
				ctx = text
			}
		} else {
			id := t.id(MustAnchorID(kind, text))
			deps = []uint64{dep(depAnchor, uint64(id))}
			if l.anchorCount.at(id) > 0 {
				targets = []uint32{id}
			}
			if ctx == "" && strings.TrimSpace(text) != AnchorDisplay(kind, text) {
				ctx = text
			}
		}
	case AnchorRoute:
		return l.resolveRoute(m, from)
	case AnchorColumn:
		col, tables, ok := strings.Cut(text, "@")
		var cands []string
		if !ok {
			cands = []string{MustAnchorID(kind, text)}
		} else {
			for _, tb := range strings.Split(tables, ",") {
				if tb != "" {
					cands = append(cands, MustAnchorID(kind, tb+"."+col))
				}
			}
		}
		slices.Sort(cands)
		for _, c := range slices.Compact(cands) {
			id := t.id(c)
			deps = append(deps, dep(depAnchor, uint64(id)))
			if l.anchorCount.at(id) > 0 {
				targets = append(targets, id)
			}
		}
		if len(targets) > 1 {
			grade = Ambiguous
		}
	default:
		s, err := AnchorID(kind, text)
		if err != nil {
			return nil, nil
		}
		id := t.id(s)
		deps = []uint64{dep(depAnchor, uint64(id))}
		if l.anchorCount.at(id) > 0 {
			targets = []uint32{id}
		}
	}
	out := make([]cedge, 0, len(targets))
	c := t.id(ctx)
	for _, x := range targets {
		out = append(out, cedge{from: from, to: x, rel: m.rel, ctx: c, span: m.span, grade: grade})
	}
	return out, deps
}

// resolveRoute links a request to the route anchors it fits, those with the
// most literal segments only, and only routes with a literal segment ("/{}"
// fits every one-segment path, which says nothing). Declared for a Literal
// request naming a route's own method and template; inferred otherwise.
func (l *Linker) resolveRoute(m *cmention, from uint32) ([]cedge, []uint64) {
	t := l.strs
	text := t.str(m.text)
	key := AnchorKey(AnchorRoute, text)
	method, p, _ := strings.Cut(key, " ")
	segs := routeSegments(p)
	best := 0
	var hits []route
	for _, id := range l.anchorsOfKind(AnchorRoute) {
		r := parseRoute(t.str(id))
		if r.literals == 0 || !r.fits(method, segs) {
			continue
		}
		if r.literals > best {
			best, hits = r.literals, hits[:0]
		}
		if r.literals == best {
			hits = append(hits, r)
		}
	}
	written := strings.TrimSpace(text)
	if _, after, ok := strings.Cut(written, " "); ok {
		written = strings.TrimSpace(after)
	}
	var out []cedge
	for _, r := range hits {
		grade := Inferred
		if m.literal && strings.HasSuffix(r.id, " "+p) && (r.method == method || r.method == "*") {
			grade = Declared
		}
		ctx := t.str(m.ctx)
		if ctx == "" && written != strings.SplitN(r.id, " ", 2)[1] {
			ctx = written
		}
		out = append(out, cedge{from: from, to: t.id(r.id), rel: m.rel, ctx: t.id(ctx), span: m.span, grade: grade})
	}
	return out, []uint64{dep(depAnchorKind, uint64(t.id(AnchorRoute)))}
}
