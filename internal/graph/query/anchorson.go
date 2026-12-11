package query

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// AnchorsOn is what a view of lines from..to of the file at p says about the anchors named on
// them: a heading, then one line per anchor, at the first of those lines that names it, with the
// other places (in other files) that name it. It is nil when none of the lines names an anchor,
// and then costs one pass over the file's edges, so a file without anchors pays nothing else.
func AnchorsOn(g *graph.Graph, p string, from, to int) []string {
	var rows []AnchorRow
	at := map[string]int{}
	for _, e := range g.FileAnchors(p) {
		if l := e.Span.Line(); l < from || l > to {
			continue
		}
		i, ok := at[e.To]
		if !ok {
			n, found := g.Node(e.To)
			if !found {
				continue
			}
			i = len(rows)
			at[e.To] = i
			rows = append(rows, AnchorRow{Anchor: n, Line: e.Span.Line()})
		}
		rows[i].Line = min(rows[i].Line, e.Span.Line())
		if e.Rel == graph.RelDefines {
			rows[i].Defined = true
		}
	}
	if len(rows) == 0 {
		return nil
	}
	for i := range rows {
		row := &rows[i]
		for _, e := range g.Incoming(row.Anchor.ID) {
			if e.File != p {
				row.Others = append(row.Others, e)
			}
		}
		slices.SortStableFunc(row.Others, func(a, b graph.Edge) int { return cmpBool(a.Grade.Marked(), b.Grade.Marked()) })
	}
	slices.SortStableFunc(rows, func(a, b AnchorRow) int { return a.Line - b.Line })
	out := make([]string, 0, len(rows)+1)
	out = append(out, "Anchors on these lines:")
	for _, row := range rows {
		out = append(out, "  "+row.text())
	}
	return out
}

// text is the row as one line: where the file names the anchor, the anchor, whether the file
// defines it, and the other places that name it (six at most, then a count).
func (row AnchorRow) text() string {
	id := graph.AnchorKindOf(row.Anchor.ID) + ":" + row.Anchor.Name
	if row.Anchor.Name == "" {
		id = row.Anchor.ID
	}
	s := fmt.Sprintf("L%d %s", row.Line, id)
	if row.Defined {
		s += " (defined here)"
	}
	var places []string
	seen := map[string]bool{}
	for _, e := range row.Others {
		pl := e.File + ":" + strconv.Itoa(e.Span.Line()) + mark(e.Grade)
		if !seen[pl] {
			seen[pl] = true
			places = append(places, pl)
		}
	}
	switch {
	case len(places) == 0:
		s += ": no other place names it"
	case len(places) > 6:
		s += ": " + strings.Join(places[:6], ", ") + fmt.Sprintf(", +%d more", len(places)-6)
	default:
		s += ": " + strings.Join(places, ", ")
	}
	return s
}
