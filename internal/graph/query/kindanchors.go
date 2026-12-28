package query

import (
	"cmp"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"path"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// A kind's listing names each anchor's use sites, not only their counts: an agent that asks
// route:* is shown where every route is requested, so it does not grep for the clients. The
// sites are bounded: an anchor's first few, and a cap over the whole listing, each with an
// honest count of what it leaves out.
const (
	// KindSitesPerAnchor is the most use rows one anchor of a kind's listing shows.
	KindSitesPerAnchor = 5
	// KindSitesInAll is the most use rows a kind's listing shows over all its anchors.
	KindSitesInAll = 40
)

// KindGlob reads a kind's listing from an address: "<kind>:<glob>" with a kind in
// [graph.AnchorKinds] and a glob holding '*' or '?' ("route:*", "env:SHOP_*").
func KindGlob(address string) (kind, glob string, ok bool) {
	kind, glob, ok = strings.Cut(strings.TrimSpace(address), ":")
	glob = strings.TrimSpace(glob)
	if !ok || !graph.AnchorKinds[kind] || !strings.ContainsAny(glob, "*?") {
		return "", "", false
	}
	return kind, glob, true
}

// KindAnchor is one anchor of a kind's listing: its counts, its first definition and its uses.
type KindAnchor struct {
	Anchor     graph.Node
	Defs, Uses int
	FirstDef   string  // "file:line" of its first definition; "" when no file defines it
	Sites      []Usage // its uses by holder and file: grounded first, then by file and line
	// Where ranks its best definition's file as [siteRank] does: 0 a source (or no definition),
	// 1 a test, 2 a file that is no code. A listing shows the anchors the sources define first.
	Where int
	// defDir is the directory of its first definition.
	defDir string
}

// KindAnchorsResult is the anchors of a kind whose key or name match a glob, or the routes a
// request fits (Request).
type KindAnchorsResult struct {
	Kind, Glob string
	// Request is the route address the listing answers when it named no route itself: the routes
	// a request of it reaches (FittingRoutes).
	Request string
	// Read is what the graph read, said for an anchor nothing uses: its files, and of them code.
	Read    searched
	Anchors []KindAnchor // by id
	// Edges is every edge to a listed anchor (definitions and uses), for machine output: what
	// the text cuts, they keep.
	Edges []graph.Edge
	Tally graph.Tally
	// Form is how the text says the usages call that lists what it leaves out.
	Form callform.Form
}

// AnchorsOfKind lists the anchors of kind whose key or display name match glob (case
// ignored), each with its definitions and uses.
func AnchorsOfKind(g *graph.Graph, kind, glob string) KindAnchorsResult {
	r := KindAnchorsResult{Kind: kind, Glob: glob}
	lg := strings.ToLower(glob)
	g.IDPrefix(kind+":", func(n graph.Node) bool {
		if kindMatch(n, kind, lg) {
			r.add(g, n)
		}
		return true
	})
	r.finish(g)
	return r
}

// Listing is the listing an address asks for, false when it asks for none: a kind's glob
// (KindGlob), or a route address that names no route of the graph but fits some, as a request of
// it would (route:/api/orders for every method, route:GET /api/orders/7 for /api/orders/{id}).
func Listing(g *graph.Graph, address string) (KindAnchorsResult, bool) {
	if kind, glob, ok := KindGlob(address); ok {
		return AnchorsOfKind(g, kind, glob), true
	}
	return FittingRoutes(g, address)
}

// FittingRoutes lists the routes a request of a route address reaches when the address names no
// route itself, as the linker links a request: those with the most literal segments.
func FittingRoutes(g *graph.Graph, address string) (KindAnchorsResult, bool) {
	text, ok := strings.CutPrefix(strings.TrimSpace(address), graph.AnchorRoute+":")
	if !ok || strings.TrimSpace(text) == "" {
		return KindAnchorsResult{}, false
	}
	if id, ok := graph.ParseAnchor(address); ok && g.Has(id) {
		return KindAnchorsResult{}, false
	}
	best := 0
	var fits []graph.Node
	g.IDPrefix(graph.AnchorRoute+":", func(n graph.Node) bool {
		l, ok := graph.RouteFit(n.ID, text)
		switch {
		case !ok || l < best:
		case l > best:
			best, fits = l, []graph.Node{n}
		default:
			fits = append(fits, n)
		}
		return true
	})
	if len(fits) == 0 {
		return KindAnchorsResult{}, false
	}
	r := KindAnchorsResult{Kind: graph.AnchorRoute, Request: strings.TrimSpace(text)}
	for _, n := range fits {
		r.add(g, n)
	}
	r.finish(g)
	return r, true
}

// searched is what the graph read: its files, and how many of them are code.
type searched struct{ files, code int }

// add lists anchor n with its definitions and uses.
func (r *KindAnchorsResult) add(g *graph.Graph, n graph.Node) {
	a := KindAnchor{Anchor: n, Where: -1}
	at := map[[2]string]int{}
	for _, e := range g.Incoming(n.ID) {
		if e.Rel == graph.RelContains {
			continue
		}
		r.Edges = append(r.Edges, e)
		r.Tally.Add(e.Grade)
		switch e.Rel {
		case graph.RelDefines:
			if a.Defs == 0 && e.File != "" {
				a.FirstDef = e.File + ":" + strconv.Itoa(e.Span.Line())
				a.defDir = path.Dir(e.File)
			}
			if w := siteRank(g, e.File); a.Where < 0 || w < a.Where {
				a.Where = w
			}
			a.Defs++
			continue
		case graph.RelDrops:
			continue
		}
		a.Uses++
		k := [2]string{e.From, e.File}
		i, ok := at[k]
		if !ok {
			holder, _ := g.Node(e.From)
			i = len(a.Sites)
			at[k] = i
			a.Sites = append(a.Sites, Usage{Holder: holder, Target: n, File: e.File, Rel: e.Rel, Grade: e.Grade})
		}
		u := &a.Sites[i]
		if l := e.Span.Line(); l > 0 && !slices.Contains(u.Lines, l) {
			u.Lines = append(u.Lines, l)
		}
		u.Grade = weaker(u.Grade, e.Grade)
	}
	a.Where = max(a.Where, 0)
	for i := range a.Sites {
		slices.Sort(a.Sites[i].Lines)
	}
	rank := map[string]int{}
	for _, u := range a.Sites {
		rank[u.File] = siteRank(g, u.File)
	}
	slices.SortFunc(a.Sites, func(x, y Usage) int {
		return cmp.Or(cmpBool(x.Grade.Marked(), y.Grade.Marked()), cmp.Compare(rank[x.File], rank[y.File]),
			strings.Compare(x.File, y.File), cmp.Compare(firstLine(x), firstLine(y)))
	})
	r.Anchors = append(r.Anchors, a)
}

// finish sorts the anchors (those a source defines first, so a cut keeps them; then by id) and,
// when one has no use, counts what the graph read.
func (r *KindAnchorsResult) finish(g *graph.Graph) {
	slices.SortFunc(r.Anchors, func(x, y KindAnchor) int {
		return cmp.Or(cmp.Compare(x.Where, y.Where), strings.Compare(x.Anchor.ID, y.Anchor.ID))
	})
	if slices.ContainsFunc(r.Anchors, func(a KindAnchor) bool { return a.Uses == 0 }) {
		r.Read = searchedFiles(g)
	}
}

// siteRank orders the places of uses: a source first, then a test, then a file that is not code
// (a document, a script), so an answer cut by its budget keeps the sources.
func siteRank(g *graph.Graph, file string) int {
	switch {
	case TestPath(file):
		return 1
	case !isCode(g, file):
		return 2
	}
	return 0
}

// isCode reports whether the graph read the file at p as code.
func isCode(g *graph.Graph, p string) bool {
	n, ok := g.Node(graph.FileID(p))
	return !ok || n.Kind == FileKindCode
}

// searchedFiles counts the files the graph read, and the code among them.
func searchedFiles(g *graph.Graph) searched {
	var s searched
	g.IDPrefix("file:", func(n graph.Node) bool {
		s.files++
		if n.Kind == FileKindCode {
			s.code++
		}
		return true
	})
	return s
}

// noUseLine says that nothing uses an anchor and what was searched for a use.
func (s searched) noUseLine() string {
	return fmt.Sprintf("no use found in the %s the graph read (%d code)", count(s.files, "file"), s.code)
}

// kindMatch reports whether anchor n of kind has a key or display name the lower-cased glob lg
// matches.
func kindMatch(n graph.Node, kind, lg string) bool {
	key := strings.TrimPrefix(n.ID, kind+":")
	if globMatch(lg, strings.ToLower(key)) || globMatch(lg, strings.ToLower(n.Name)) {
		return true
	}
	// A route's glob that starts at its path is every method's: route:/api/forges* lists GET
	// /api/forges and DELETE /api/forges/{} alike.
	if kind == graph.AnchorRoute && strings.HasPrefix(lg, "/") {
		_, p, ok := strings.Cut(key, " ")
		return ok && globMatch(lg, strings.ToLower(p))
	}
	return false
}

func firstLine(u Usage) int {
	if len(u.Lines) == 0 {
		return 0
	}
	return u.Lines[0]
}

// Text renders the listing under a budget of tokens: per anchor its counts and first
// definition, then its use sites (file:line with the enclosing declaration), at most
// [KindSitesPerAnchor] an anchor and [KindSitesInAll] in all, each cut said with its count. A
// listing past the budget is grouped instead ([KindAnchorsResult.groups]): each group with its
// counts and the narrower question that lists it whole, so no anchor is dropped unsaid.
func (r KindAnchorsResult) Text(budget int) string {
	head := fmt.Sprintf("%s matching %s", count(len(r.Anchors), r.Kind+" anchor"), r.Glob)
	if r.Request != "" {
		head = fmt.Sprintf("No route is named %s; a request of it reaches %s", r.Request, count(len(r.Anchors), "route"))
	}
	if len(r.Anchors) == 0 {
		return head + "."
	}
	lines := []string{head + ", each with where it is used:"}
	if !r.Tally.Grounded() {
		lines = append(lines, "A use marked (inferred) was matched by text and nothing checked it.")
	}
	shown, cutUses, cutAnchors, unused := 0, 0, 0, 0
	for _, a := range r.Anchors {
		row := "  " + a.Anchor.ID + "  " + count(a.Defs, "definition") + ", " + count(a.Uses, "use")
		if a.FirstDef != "" {
			row += "  " + a.FirstDef
		}
		lines = append(lines, row)
		if a.Uses == 0 {
			unused++
		}
		n := min(len(a.Sites), KindSitesPerAnchor, KindSitesInAll-shown)
		for _, u := range a.Sites[:n] {
			lines = append(lines, "    "+siteText(u))
		}
		shown += n
		if rest := len(a.Sites) - n; rest > 0 {
			if n == 0 {
				cutUses += rest
				cutAnchors++
				continue
			}
			lines = append(lines, fmt.Sprintf("    %d more: %s", rest, r.Form.Usages(a.Anchor.ID)))
		}
	}
	if cutUses > 0 {
		lines = append(lines, fmt.Sprintf("%s in %s not shown (at most %d in a listing): %s names them.",
			count(cutUses, "place"), count(cutAnchors, "anchor"), KindSitesInAll, r.Form.Usages("<anchor>")))
	}
	if unused > 0 {
		lines = append(lines, "0 uses: "+r.Read.noUseLine()+".")
		if l := unreadQueries(r.Kind); l != "" {
			lines = append(lines, l)
		}
	}
	b := budgetOr(budget)
	if r.Request != "" || len(r.Anchors) < 2 || len(strings.Join(lines, "\n")) <= graph.BudgetBytes(b) {
		return graph.CutLines(lines, b, "Narrow the glob.")
	}
	return r.groupedText(head, lines, b)
}

// kindGroups is the most groups a listing past a budget of tokens shows: about a line of 100
// bytes each, and at least 10.
func kindGroups(budget int) int { return max(10, graph.BudgetBytes(budget)/100-4) }

// kindGroup is anchors of a listing that share a key prefix (a route's path), or the anchors
// only tests or files that are no code define.
type kindGroup struct {
	prefix  []string // the key's leading segments the group shares
	anchors []KindAnchor
	// whole is set when every anchor's key is the prefix: a route's methods of one path.
	whole bool
}

// groupedText is the listing past its budget: the anchors the sources define grouped by their
// keys' leading segments, each group with its counts and the glob that lists it whole; then the
// anchors defined only in tests or files that are no code, by directory.
func (r KindAnchorsResult) groupedText(head string, full []string, budget int) string {
	var main, rest []KindAnchor
	for _, a := range r.Anchors {
		if a.Where == 0 {
			main = append(main, a)
		} else {
			rest = append(rest, a)
		}
	}
	whole := (len(strings.Join(full, "\n")) + 2) / graph.CharsPerToken
	lines := []string{fmt.Sprintf("%s: with their uses they take ~%d tokens, past this answer's %d, so they are grouped by %s; each group's question lists it whole:",
		head, whole, budget, r.groupedBy())}
	for _, gr := range groupAnchors(main, r.Kind, kindGroups(budget)) {
		uses, unused := 0, 0
		for _, a := range gr.anchors {
			uses += a.Uses
			if a.Uses == 0 {
				unused++
			}
		}
		if len(gr.anchors) == 1 {
			a := gr.anchors[0]
			lines = append(lines, fmt.Sprintf("  %s  %s", a.Anchor.ID, count(a.Uses, "use")))
			continue
		}
		row := fmt.Sprintf("  %s  %s, %s", r.groupLabel(gr.prefix), count(len(gr.anchors), r.Kind), count(uses, "use"))
		if unused > 0 {
			row += fmt.Sprintf(" (%d with none)", unused)
		}
		lines = append(lines, row+": "+r.Form.Usages(r.groupGlob(gr)))
	}
	if len(rest) > 0 {
		dirs := map[string]int{}
		for _, a := range rest {
			dirs[a.defDir]++
		}
		ds := make([]string, 0, len(dirs))
		for d := range dirs {
			ds = append(ds, d)
		}
		slices.SortFunc(ds, func(x, y string) int { return cmp.Or(cmp.Compare(dirs[y], dirs[x]), strings.Compare(x, y)) })
		parts := make([]string, 0, min(len(ds), sample))
		for _, d := range ds[:min(len(ds), sample)] {
			parts = append(parts, fmt.Sprintf("%s %d", d, dirs[d]))
		}
		if len(ds) > sample {
			parts = append(parts, "…")
		}
		lines = append(lines, fmt.Sprintf("Defined only in tests or files that are no code: %s, by directory: %s.",
			count(len(rest), r.Kind), strings.Join(parts, ", ")))
	}
	lines = append(lines, fmt.Sprintf("Every one of the %s: raise the token budget to %d.", count(len(r.Anchors), r.Kind+" anchor"), whole))
	return graph.CutLines(lines, budget, "Ask for one group.")
}

// groupedBy names what a kind's groups share.
func (r KindAnchorsResult) groupedBy() string {
	if r.Kind == graph.AnchorRoute {
		return "path"
	}
	return "key prefix"
}

// groupKey is the part of an anchor's key a group shares a prefix of, split into segments: a
// route's path by '/', any other key at '_', '.', '-' and '/' (each segment keeps its separator).
func groupKey(kind string, n graph.Node) []string {
	key := strings.TrimPrefix(n.ID, kind+":")
	if kind == graph.AnchorRoute {
		if _, p, ok := strings.Cut(key, " "); ok {
			key = p
		}
	}
	var segs []string
	start := 0
	for i := 1; i < len(key); i++ {
		if strings.IndexByte("/_.-", key[i]) >= 0 && (kind != graph.AnchorRoute || key[i] == '/') {
			segs = append(segs, key[start:i])
			start = i
		}
	}
	return append(segs, key[start:])
}

// groupLabel is a group's prefix as a person reads it.
func (r KindAnchorsResult) groupLabel(prefix []string) string {
	if len(prefix) == 0 {
		return "(other)"
	}
	return strings.Join(prefix, "")
}

// groupGlob is the address that lists a group whole: its prefix's glob, or a route path's
// every method.
func (r KindAnchorsResult) groupGlob(gr kindGroup) string {
	if gr.whole {
		return r.Kind + ":" + strings.Join(gr.prefix, "")
	}
	return r.Kind + ":" + strings.Join(gr.prefix, "") + "*"
}

// groupAnchors splits anchors into at most limit groups by their keys' leading segments:
// the largest group is split by its next segment while the groups stay within the limit, and a
// group whose anchors share their next segment too takes it into its prefix.
func groupAnchors(as []KindAnchor, kind string, limit int) []kindGroup {
	if len(as) == 0 {
		return nil
	}
	keys := make([][]string, len(as))
	idx := map[string]int{}
	for i, a := range as {
		keys[i] = groupKey(kind, a.Anchor)
		idx[a.Anchor.ID] = i
	}
	groups := []kindGroup{{anchors: as}}
	// extend takes into a group's prefix every segment all its anchors share.
	extend := func(gr *kindGroup) {
		defer func() {
			gr.whole = !slices.ContainsFunc(gr.anchors, func(a KindAnchor) bool { return len(keys[idx[a.Anchor.ID]]) != len(gr.prefix) })
		}()
		for {
			d := len(gr.prefix)
			var next string
			for i, a := range gr.anchors {
				k := keys[idx[a.Anchor.ID]]
				if len(k) <= d {
					return
				}
				if i == 0 {
					next = k[d]
				} else if k[d] != next {
					return
				}
			}
			gr.prefix = append(slices.Clone(gr.prefix), next)
		}
	}
	extend(&groups[0])
	for {
		// The largest group that splits into more than one part within the limit.
		best, parts := -1, []kindGroup(nil)
		for gi, gr := range groups {
			if len(gr.anchors) < 2 || best >= 0 && len(gr.anchors) <= len(groups[best].anchors) {
				continue
			}
			d := len(gr.prefix)
			var split []kindGroup
			at := map[string]int{}
			for _, a := range gr.anchors {
				k := keys[idx[a.Anchor.ID]]
				seg := ""
				if len(k) > d {
					seg = k[d]
				}
				i, ok := at[seg]
				if !ok {
					i = len(split)
					at[seg] = i
					p := slices.Clone(gr.prefix)
					if seg != "" {
						p = append(p, seg)
					}
					split = append(split, kindGroup{prefix: p})
				}
				split[i].anchors = append(split[i].anchors, a)
			}
			if len(split) > 1 && len(groups)-1+len(split) <= limit {
				best, parts = gi, split
			}
		}
		if best < 0 {
			break
		}
		for i := range parts {
			extend(&parts[i])
		}
		groups = slices.Concat(groups[:best], parts, groups[best+1:])
	}
	slices.SortFunc(groups, func(x, y kindGroup) int {
		return strings.Compare(strings.Join(x.prefix, ""), strings.Join(y.prefix, ""))
	})
	return groups
}

// siteText is a use row: the declaration holding it (none for a file), its file and lines.
func siteText(u Usage) string {
	at := u.File + ":" + joinLines(u.Lines) + mark(u.Grade)
	if u.Holder.ID == "" || u.Holder.Type == graph.FileNode {
		return at
	}
	return u.Holder.Label() + "  " + at
}
