package query

import (
	"cmp"
	"fmt"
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
}

// KindAnchorsResult is the anchors of a kind whose key or name match a glob.
type KindAnchorsResult struct {
	Kind, Glob string
	Anchors    []KindAnchor // by id
	// Edges is every edge to a listed anchor (definitions and uses), for machine output: what
	// the text cuts, they keep.
	Edges []graph.Edge
	Tally graph.Tally
}

// AnchorsOfKind lists the anchors of kind whose key or display name match glob (case
// ignored), each with its definitions and uses.
func AnchorsOfKind(g *graph.Graph, kind, glob string) KindAnchorsResult {
	r := KindAnchorsResult{Kind: kind, Glob: glob}
	lg := strings.ToLower(glob)
	g.IDPrefix(kind+":", func(n graph.Node) bool {
		if !kindMatch(n, kind, lg) {
			return true
		}
		a := KindAnchor{Anchor: n}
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
		for i := range a.Sites {
			slices.Sort(a.Sites[i].Lines)
		}
		slices.SortFunc(a.Sites, func(x, y Usage) int {
			return cmp.Or(cmpBool(x.Grade.Marked(), y.Grade.Marked()), strings.Compare(x.File, y.File), cmp.Compare(firstLine(x), firstLine(y)))
		})
		r.Anchors = append(r.Anchors, a)
		return true
	})
	slices.SortFunc(r.Anchors, func(x, y KindAnchor) int { return strings.Compare(x.Anchor.ID, y.Anchor.ID) })
	return r
}

// kindMatch reports whether anchor n of kind has a key or display name the lower-cased glob lg
// matches.
func kindMatch(n graph.Node, kind, lg string) bool {
	key := strings.TrimPrefix(n.ID, kind+":")
	return globMatch(lg, strings.ToLower(key)) || globMatch(lg, strings.ToLower(n.Name))
}

func firstLine(u Usage) int {
	if len(u.Lines) == 0 {
		return 0
	}
	return u.Lines[0]
}

// Text renders the listing under a budget of tokens: per anchor its counts and first
// definition, then its use sites (file:line with the enclosing declaration), at most
// [KindSitesPerAnchor] an anchor and [KindSitesInAll] in all, each cut said with its count.
func (r KindAnchorsResult) Text(budget int) string {
	head := fmt.Sprintf("%s matching %s", count(len(r.Anchors), r.Kind+" anchor"), r.Glob)
	if len(r.Anchors) == 0 {
		return head + "."
	}
	lines := []string{head + ", each with where it is used:"}
	if !r.Tally.Grounded() {
		lines = append(lines, "A use marked (inferred) was matched by text and nothing checked it.")
	}
	shown, cutUses, cutAnchors := 0, 0, 0
	for _, a := range r.Anchors {
		row := "  " + a.Anchor.ID + "  " + count(a.Defs, "definition") + ", " + count(a.Uses, "use")
		if a.FirstDef != "" {
			row += "  " + a.FirstDef
		}
		lines = append(lines, row)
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
			lines = append(lines, fmt.Sprintf("    %d more: usages(address=%s)", rest, a.Anchor.ID))
		}
	}
	if cutUses > 0 {
		lines = append(lines, fmt.Sprintf("%s in %s not shown (at most %d in a listing): usages(address=<anchor>) names them.",
			count(cutUses, "place"), count(cutAnchors, "anchor"), KindSitesInAll))
	}
	return graph.CutLines(lines, budgetOr(budget), "Narrow the glob.")
}

// siteText is a use row: the declaration holding it (none for a file), its file and lines.
func siteText(u Usage) string {
	at := u.File + ":" + joinLines(u.Lines) + mark(u.Grade)
	if u.Holder.ID == "" || u.Holder.Type == graph.FileNode {
		return at
	}
	return u.Holder.Label() + "  " + at
}
