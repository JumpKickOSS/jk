// Package anchors finds what a hand edit left under an old name, and says so after the next
// passing build: "Your edit changed these names; these places still use the old one:".
//
// An anchor is a name code and files share but no compiler checks: an environment variable, a
// configuration key, a route, a table or column, a port, a JSON property (internal/graph,
// anchor.go). Each graph refresh compares the anchors of the files whose content changed with the
// graph it replaces. An anchor a changed file no longer names — renamed (the file now names another
// of its kind) or removed while nothing else defines it — is left stale wherever another file still
// carries the old name. Rules, as the Java engine had them (AnchorsLeft, EditedAnchors):
//
//   - push only what the edit made stale: an edit that changes no name finds nothing; a file that
//     merely shares an anchor with the edited one is not listed;
//   - a use a compiler or type checker bound (grade bound) is the build's to check and is never
//     listed, nor is a file under the build's output tree;
//   - prose (markdown, text) that still names the old name is a judgment call: kept in the record,
//     never listed;
//   - the record survives refreshes: a place is dropped once its file no longer carries the old
//     name, or the edit is undone (the old name is defined again);
//   - the lines name at most five files, then "+N more:" and the call that lists the rest; nothing
//     is said when no place is left, after a run that failed, or in a workspace with no graph;
//   - never claim completeness the graph lacks: the lines list places, they do not say "all".
//
// Nothing here names an anchor kind: whatever kinds the graph's extractors emit work, so a new
// anchor extractor drops in with no change here.
package anchors

import (
	"encoding/json"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"path"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/graph"
)

// Heading is the first line of the lines a passing verdict ends with, and of the results file's
// section.
const Heading = "Your edit changed these names; these places still use the old one:"

// Cap is how many files the lines name before the rest are counted.
const Cap = 5

// Place is one place still carrying an old name.
type Place struct {
	Must   bool   `json:"must"`             // false: prose, a judgment call (never listed)
	Kind   string `json:"kind"`             // the anchor's kind
	Old    string `json:"old"`              // the anchor's key under the old name
	Now    string `json:"now,omitempty"`    // the key the edited file names instead; "" removed
	File   string `json:"file"`             // workspace-relative, slash-separated
	Line   int    `json:"line,omitempty"`   // 1-based; 0 when the fact has no line
	Edited string `json:"edited"`           // the edited file that dropped the name
	Anchor string `json:"anchor,omitempty"` // the anchor's id (kind:key)
	// Ended: the edited file is a later migration that renamed or dropped the anchor, which an
	// earlier one still defines; the place is undone once the anchor stands again.
	Ended bool `json:"ended,omitempty"`
}

// Changes computes the places an edit left stale: before and after are the graphs a refresh
// replaced and wrote; changed are the workspace-relative paths whose content changed (added and
// deleted files included).
func Changes(before, after *graph.Graph, changed []string) []Place {
	if before == nil || after == nil {
		return nil
	}
	isChanged := map[string]bool{}
	for _, f := range changed {
		isChanged[f] = true
	}
	var out []Place
	for _, f := range changed {
		was := definedBy(before, f)
		now := definedBy(after, f)
		for id := range was {
			if now[id] {
				continue
			}
			kind := graph.AnchorKindOf(id)
			// Renamed: the file now defines another anchor of the kind, one it did not before.
			var instead []string
			for n := range now {
				if !was[n] && graph.AnchorKindOf(n) == kind {
					instead = append(instead, n)
				}
			}
			sort.Strings(instead)
			renamed := len(instead) > 0
			if !renamed && definedElsewhere(after, id, f) {
				continue // removed here, still defined there: nothing is left under the old name
			}
			nowKey := ""
			if len(instead) == 1 {
				nowKey = key(instead[0])
			}
			for _, e := range carriersAcross(before, after, id, f, isChanged) {
				out = append(out, Place{Must: !isProse(e.File), Kind: kind, Old: key(id), Now: nowKey,
					File: e.File, Line: e.Span.Start.Line, Edited: f, Anchor: id})
			}
		}
		out = append(out, ended(before, after, f, isChanged)...)
	}
	return dedupe(out)
}

// ended are the places left by the anchors the changed file f ended: in a series of files that
// apply in turn (migrations), f now drops an anchor, or the anchor holding it, that stood before
// and no longer stands, though an earlier file of the series still defines it. The places are
// the uses outside the series' history; the new name is the one f put in its place.
func ended(before, after *graph.Graph, f string, changed map[string]bool) []Place {
	var out []Place
	seen := map[string]bool{}
	for _, d := range after.FileAnchors(f) {
		if d.Rel != graph.RelDrops {
			continue
		}
		for _, id := range append([]string{d.To}, after.Held(d.To)...) {
			if seen[id] {
				continue
			}
			seen[id] = true
			ha := after.AnchorHistory(id)
			if ha.Current() || !before.AnchorHistory(id).Current() {
				continue
			}
			nowKey := ""
			for _, end := range ha.Ends {
				if end.File == f {
					if s := after.Successor(id, end); s != "" {
						nowKey = key(s)
					}
				}
			}
			for _, e := range carriersAcross(before, after, id, f, changed) {
				out = append(out, Place{Must: !isProse(e.File), Kind: graph.AnchorKindOf(id), Old: key(id), Now: nowKey,
					File: e.File, Line: e.Span.Start.Line, Edited: f, Anchor: id, Ended: true})
			}
		}
	}
	return out
}

// definedBy is the anchors the file at p defines.
func definedBy(g *graph.Graph, p string) map[string]bool {
	out := map[string]bool{}
	for _, e := range g.FileAnchors(p) {
		if e.Rel == graph.RelDefines {
			out[e.To] = true
		}
	}
	return out
}

func definedElsewhere(g *graph.Graph, id, except string) bool {
	for _, e := range g.Incoming(id, graph.RelDefines) {
		if e.File != "" && e.File != except && !generated(e.File) {
			return true
		}
	}
	return false
}

// carriers are the edges in other files that still name the anchor: its uses and its other
// definitions, none a compiler bound, none in a generated file, none history (in a series of
// migrations, before the later one that dropped the anchor).
func carriers(g *graph.Graph, id, except string) []graph.Edge {
	var out []graph.Edge
	var h *graph.History
	for _, e := range g.Incoming(id, graph.RelUses, graph.RelDefines) {
		if e.File == "" || e.File == except || e.Grade == graph.Bound || generated(e.File) {
			continue
		}
		if h == nil {
			hh := g.AnchorHistory(id)
			h = &hh
		}
		if h.Undone(e) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// carriersAcross are the places still naming the anchor after an edit. A use written as a
// mention links only to an anchor something defines, so once the last definition is gone the
// after graph no longer shows it: an unchanged file still carries what the graph before saw in it.
func carriersAcross(before, after *graph.Graph, id, except string, changed map[string]bool) []graph.Edge {
	out := carriers(after, id, except)
	h := after.AnchorHistory(id)
	for _, e := range carriers(before, id, except) {
		if !changed[e.File] && !h.Undone(e) {
			out = append(out, e)
		}
	}
	return out
}

// generated is a file under a build's output tree.
func generated(p string) bool {
	return strings.HasPrefix(p, "target/") || strings.Contains(p, "/target/")
}

var proseExt = map[string]bool{".md": true, ".markdown": true, ".txt": true, ".adoc": true, ".asciidoc": true, ".rst": true}

func isProse(p string) bool { return proseExt[strings.ToLower(path.Ext(p))] }

func key(id string) string {
	_, k, _ := strings.Cut(id, ":")
	return k
}

func dedupe(ps []Place) []Place {
	seen := map[string]bool{}
	var out []Place
	for _, p := range ps {
		k := fmt.Sprintf("%s\x00%s\x00%d", p.Anchor, p.File, p.Line)
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return out
}

// Record is the stale places of one workspace, kept across refreshes.
type Record struct {
	Places []Place `json:"places,omitempty"`
}

// Update folds one refresh into the record: the places this refresh's edit left, and every
// earlier place whose file still carries the old name and whose old name is not defined again by
// the file whose edit dropped it. A place in a file this refresh did not change still holds; the
// places in a changed file are the lines the graph shows the use on now, or, when nothing defines
// the old name any more (so a mention of it links nowhere), the lines source says carry the name,
// the nearest to where each was: an edit above one moves it. source may be nil.
func (r *Record) Update(before, after *graph.Graph, changed []string, source func(path string) ([]byte, error)) {
	isChanged := map[string]bool{}
	for _, f := range changed {
		isChanged[f] = true
	}
	var keep []Place
	left := map[string][]int{} // by anchor and file, the lines carrying the name no place has taken
	for _, p := range r.Places {
		if after == nil {
			break
		}
		if definedBy(after, p.Edited)[p.Anchor] || p.Ended && after.AnchorHistory(p.Anchor).Current() {
			continue // undone
		}
		if isChanged[p.File] {
			k := p.Anchor + "\x00" + p.Edited + "\x00" + p.File
			lines, ok := left[k]
			if !ok {
				lines = carrying(after, p, source)
			}
			if len(lines) == 0 {
				continue
			}
			i := nearest(lines, p.Line)
			p.Line = lines[i]
			left[k] = slices.Delete(lines, i, i+1)
		}
		keep = append(keep, p)
	}
	r.Places = dedupe(append(keep, Changes(before, after, changed)...))
}

// carrying are the lines of p's file that carry its old name now, in order.
func carrying(g *graph.Graph, p Place, source func(path string) ([]byte, error)) []int {
	var out []int
	for _, e := range carriers(g, p.Anchor, p.Edited) {
		if e.File == p.File {
			out = append(out, e.Span.Start.Line)
		}
	}
	if len(out) == 0 && source != nil && len(g.Incoming(p.Anchor, graph.RelDefines)) == 0 {
		if b, err := source(p.File); err == nil {
			for i, l := range strings.Split(string(b), "\n") {
				if hasWord(l, p.Old) {
					out = append(out, i+1)
				}
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// nearest is the index of the line of lines, in order, nearest to line.
func nearest(lines []int, line int) int {
	best := 0
	for i, l := range lines {
		if max(l-line, line-l) < max(lines[best]-line, line-lines[best]) {
			best = i
		}
	}
	return best
}

// hasWord reports whether s holds word with no letter, digit or underscore against it.
func hasWord(s, word string) bool {
	inName := func(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }
	for off := 0; word != ""; {
		i := strings.Index(s[off:], word)
		if i < 0 {
			return false
		}
		i += off
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+len(word):])
		if !inName(before) && !inName(after) {
			return true
		}
		off = i + 1
	}
	return false
}

// Marshal and Unmarshal persist the record.
func (r *Record) Marshal() ([]byte, error) { return json.Marshal(r) }

// Unmarshal reads a record Marshal wrote.
func (r *Record) Unmarshal(b []byte) error { return json.Unmarshal(b, r) }

// Tail is the lines for the places that must change, by anchor, one entry per file, at most Cap
// files, then "+N more:" and the call that lists them, in form. Empty when none must change.
func Tail(places []Place, form callform.Form) string {
	var must []Place
	for _, p := range places {
		if p.Must {
			must = append(must, p)
		}
	}
	if len(must) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(Heading + "\n")
	type group struct {
		anchor string
		places []Place
	}
	var groups []*group
	byAnchor := map[string]*group{}
	for _, p := range must {
		id := p.Kind + ":" + p.Old
		g := byAnchor[id]
		if g == nil {
			g = &group{anchor: id}
			byAnchor[id] = g
			groups = append(groups, g)
		}
		g.places = append(g.places, p)
	}
	shown := 0
	var rest []Place
	for _, g := range groups {
		var files []string
		byFile := map[string][]Place{}
		for _, p := range g.places {
			if _, ok := byFile[p.File]; !ok {
				files = append(files, p.File)
			}
			byFile[p.File] = append(byFile[p.File], p)
		}
		var at []string
		for _, f := range files {
			in := byFile[f]
			if shown == Cap {
				rest = append(rest, in...)
				continue
			}
			slices.SortFunc(in, func(a, b Place) int { return a.Line - b.Line })
			s := where(in[0])
			switch others := len(in) - 1; {
			case others == 1:
				s += " and 1 more line"
			case others > 1:
				s += fmt.Sprintf(" and %d more lines", others)
			}
			at = append(at, s)
			shown++
		}
		if len(at) == 0 {
			continue
		}
		state := ", no longer defined"
		if now := g.places[0].Now; now != "" {
			state = ", now " + now
		}
		sb.WriteString("  " + g.anchor + state + ": " + strings.Join(at, ", ") + "\n")
	}
	if len(rest) > 0 {
		fmt.Fprintf(&sb, "  +%d more: %s\n", len(rest), more(rest, form))
	}
	return sb.String()
}

func where(p Place) string {
	if p.Line > 0 {
		return fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	return p.File
}

// more is the call that lists rest: usages on the one anchor they share, else on each file whose
// edit left them.
func more(rest []Place, form callform.Form) string {
	var anchors, edited []string
	for _, p := range rest {
		id := p.Kind + ":" + p.Old
		if !slices.Contains(anchors, id) {
			anchors = append(anchors, id)
		}
		if !slices.Contains(edited, p.Edited) {
			edited = append(edited, p.Edited)
		}
	}
	if len(anchors) == 1 {
		return form.Usages(anchors[0])
	}
	var calls []string
	for _, f := range edited {
		calls = append(calls, form.Usages("file:"+f))
	}
	return strings.Join(calls, ", ")
}
