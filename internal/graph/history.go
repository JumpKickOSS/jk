package graph

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// Files that apply in turn (a directory of migrations) carry their place in the series
// ([File.Order]). A definition such a file makes stands only until a later file of its series
// drops the anchor (or the anchor holding it: a column's table), so an anchor a migration
// renamed or dropped is no longer current though the earlier migration still defines it. The
// graph keeps every fact; the history is read from them when asked ([Graph.AnchorHistory]).

// FileOrder is the series the file at p applies in and its place there ([File.Order]); ok is
// false for a file in no series.
func (g *Graph) FileOrder(p string) (series, place string, ok bool) {
	n, found := g.Node(FileID(p))
	if !found || n.Signature == "" {
		return "", "", false
	}
	series, place, ok = strings.Cut(n.Signature, "\x00")
	return series, place, ok
}

// FileGaps are the parts of the file at p its extractor could not follow ([File.Gaps]).
func (g *Graph) FileGaps(p string) []Gap {
	n, ok := g.Node(FileID(p))
	if !ok {
		return nil
	}
	return decodeGaps(n.Doc)
}

// encodeGaps writes gaps as one string, a line "<line>\t<text>\t<why>" each.
func encodeGaps(gaps []Gap) string {
	if len(gaps) == 0 {
		return ""
	}
	flat := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	var b strings.Builder
	for _, g := range gaps {
		b.WriteString(strconv.Itoa(g.Line))
		b.WriteByte('\t')
		b.WriteString(flat.Replace(g.Text))
		b.WriteByte('\t')
		b.WriteString(flat.Replace(g.Why))
		b.WriteByte('\n')
	}
	return b.String()
}

func decodeGaps(s string) []Gap {
	if s == "" {
		return nil
	}
	var out []Gap
	for _, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		parts := strings.SplitN(l, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		n, _ := strconv.Atoi(parts[0])
		out = append(out, Gap{Line: n, Text: parts[1], Why: parts[2]})
	}
	return out
}

// HolderOf is the anchor whose removal removes id with it ("" none): a column's table.
func HolderOf(id string) string {
	if AnchorKindOf(id) != AnchorColumn {
		return ""
	}
	key := strings.TrimPrefix(id, AnchorColumn+":")
	i := strings.LastIndexByte(key, '.')
	if i <= 0 {
		return ""
	}
	return AnchorTable + ":" + key[:i]
}

// Held are the anchors whose holder is id ([HolderOf]): a table's columns.
func (g *Graph) Held(id string) []string {
	if AnchorKindOf(id) != AnchorTable {
		return nil
	}
	var out []string
	g.IDPrefix(AnchorColumn+":"+strings.TrimPrefix(id, AnchorTable+":")+".", func(n Node) bool {
		if HolderOf(n.ID) == id {
			out = append(out, n.ID)
		}
		return true
	})
	return out
}

// Rehome is id under another holder: a column of table from as the same column of table to.
func Rehome(id, from, to string) string {
	fk, tk := strings.TrimPrefix(from, AnchorTable+":"), strings.TrimPrefix(to, AnchorTable+":")
	key := strings.TrimPrefix(id, AnchorColumn+":")
	if HolderOf(id) != from || from == to {
		return ""
	}
	return AnchorColumn + ":" + tk + key[len(fk):]
}

// History is what an anchor's definitions and drops leave once the files of each series are
// applied in order.
type History struct {
	// Standing are the definitions that stand at the end: made in a file of no series, or not
	// followed by a drop of the anchor (or of its holder) later in their series.
	Standing []Edge
	// Past are the definitions a later drop in their series undid.
	Past []Edge
	// Ends are, per series whose last word on the anchor is a drop, that drop: of the anchor
	// itself, or of its holder (then To is the holder).
	Ends []Edge
	// ends is, per series that ended, where (the end's place and position).
	ends map[string]histPos
	g    *Graph
}

type histPos struct {
	place string
	pos   Pos
}

func (a histPos) compare(b histPos) int {
	return cmp.Or(strings.Compare(a.place, b.place), cmp.Compare(a.pos.Line, b.pos.Line), cmp.Compare(a.pos.Col, b.pos.Col))
}

// Current reports whether some definition of the anchor stands.
func (h History) Current() bool { return len(h.Standing) > 0 }

// Gone reports whether the anchor was defined and no definition stands: a later file of each
// series that defined it renamed or dropped it.
func (h History) Gone() bool { return len(h.Standing) == 0 && len(h.Past) > 0 }

// Undone reports whether the edge e (a definition or a use) lies in a series that ended the
// anchor, before the end: it is history, not a place that still names a current anchor.
func (h History) Undone(e Edge) bool {
	if len(h.ends) == 0 || e.File == "" {
		return false
	}
	series, place, ok := h.g.FileOrder(e.File)
	if !ok {
		return false
	}
	end, ok := h.ends[series]
	return ok && (histPos{place, e.Span.Start}).compare(end) <= 0
}

// AnchorHistory is the anchor id's definitions sorted into those that stand and those a later
// file of their series undid. An anchor no ordered file drops has every definition standing.
func (g *Graph) AnchorHistory(id string) History {
	h := History{g: g}
	type event struct {
		e      Edge
		at     histPos
		define bool
		holder bool
	}
	bySeries := map[string][]event{}
	add := func(e Edge, holder bool) {
		define := e.Rel == RelDefines
		series, place, ok := g.FileOrder(e.File)
		if !ok {
			if define && !holder {
				h.Standing = append(h.Standing, e)
			}
			return
		}
		if holder && define {
			return // a holder created anew does not bring back the columns it had
		}
		bySeries[series] = append(bySeries[series], event{e, histPos{place, e.Span.Start}, define, holder})
	}
	for _, e := range g.Incoming(id, RelDefines, RelDrops) {
		add(e, false)
	}
	if hid := HolderOf(id); hid != "" && len(bySeries) > 0 {
		for _, e := range g.Incoming(hid, RelDrops) {
			add(e, true)
		}
	}
	for _, series := range slices.Sorted(func(yield func(string) bool) {
		for s := range bySeries {
			if !yield(s) {
				return
			}
		}
	}) {
		evs := bySeries[series]
		slices.SortStableFunc(evs, func(a, b event) int { return a.at.compare(b.at) })
		var defs []Edge
		var end *event
		for i := range evs {
			ev := &evs[i]
			if ev.define {
				if end != nil {
					h.Past = append(h.Past, defs...)
					defs, end = nil, nil
				}
				defs = append(defs, ev.e)
				continue
			}
			if end == nil && (len(defs) > 0 || !ev.holder) {
				end = ev // the first drop after the last definition ends it
			}
		}
		if end == nil {
			h.Standing = append(h.Standing, defs...)
			continue
		}
		h.Past = append(h.Past, defs...)
		h.Ends = append(h.Ends, end.e)
		if h.ends == nil {
			h.ends = map[string]histPos{}
		}
		h.ends[series] = end.at
	}
	return h
}

// Successor is the anchor that end, a drop that ended id (from [History.Ends]), put in its place:
// the one anchor of id's kind its file defines on the drop's line (a rename), or, when end
// drops id's holder, id under the holder the line defines instead (a renamed table's column).
// "" when the line defines none or several.
func (g *Graph) Successor(id string, end Edge) string {
	kind := AnchorKindOf(end.To)
	var got []string
	for _, e := range g.FileAnchors(end.File) {
		if e.Rel == RelDefines && e.Span.Line() == end.Span.Line() && e.To != end.To && AnchorKindOf(e.To) == kind && !slices.Contains(got, e.To) {
			got = append(got, e.To)
		}
	}
	if len(got) != 1 {
		return ""
	}
	if end.To == id {
		return got[0]
	}
	return Rehome(id, end.To, got[0])
}

// SeriesFiles are the files of a series ([File.Order]), by place.
func (g *Graph) SeriesFiles(series string) []string {
	type at struct{ path, place string }
	var got []at
	prefix := series + "\x00"
	g.IDPrefix("file:", func(n Node) bool {
		if strings.HasPrefix(n.Signature, prefix) {
			got = append(got, at{n.File, n.Signature[len(prefix):]})
		}
		return true
	})
	slices.SortFunc(got, func(a, b at) int { return cmp.Or(strings.Compare(a.place, b.place), strings.Compare(a.path, b.path)) })
	out := make([]string, len(got))
	for i, a := range got {
		out[i] = a.path
	}
	return out
}
