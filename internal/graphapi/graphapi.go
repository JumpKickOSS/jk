// Package graphapi answers the client contract's graph family (graph/usages, graph/find,
// graph/outline, graph/impact, graph/status) from a workspace's graph: it runs
// internal/graph/query and turns its structured results into the protocol's wire form, with the
// same text rendering the MCP tools give. It is the daemon's GraphReader.
package graphapi

import (
	"context"
	"errors"
	"jumpkick.build/jk/internal/callform"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// View is a workspace's graph as a query reads it.
type View struct {
	Graph *graph.Graph
	Root  string // the workspace root the graph's paths are relative to
	Note  string // said after the answer
	Lead  string // said before the answer (graphsvc.View.Lead)
	// Tier is which tier answers and the exact passes still running.
	Tier protocol.GraphAnswerTier
	// For, when set, is Note and Tier as one answer says them: the tier from the coverage of
	// the files that answer rests on (an answer about files no pack type-checks is syntactic
	// beside an exact workspace).
	For func(c graph.Coverage) (note string, tier protocol.GraphAnswerTier)
	// MovesFile, when set, reports whether a rename of the file at a path relative to Root moves
	// it and rewrites its importers (a pack says what moving it edits).
	MovesFile func(file string) bool
}

// lead is an answer's text with the view's lead line before it.
func (v View) lead(text string) string {
	if v.Lead == "" {
		return text
	}
	return v.Lead + "\n" + text
}

// answer is the note and tier of an answer over coverage c.
func (v View) answer(c graph.Coverage) (string, protocol.GraphAnswerTier) {
	if v.For == nil {
		return v.Note, v.Tier
	}
	return v.For(c)
}

// Reader is the daemon's GraphReader over a graph source.
type Reader struct {
	// Graph refreshes and returns the graph of the workspace holding dir; env is the asker's
	// environment (the params' Env; nil when it sent none), which its exact passes run in.
	Graph func(ctx context.Context, dir string, env map[string]string) (View, error)
	// Status describes the workspace's graph (refreshing it first when asked, in env).
	Status func(ctx context.Context, dir string, env map[string]string, refresh bool) (protocol.GraphStatusResult, error)
	// Stale, when set, is the text a file's usages lead with: the places its last edit left
	// under an old name (internal/anchors).
	Stale func(ctx context.Context, root, file string) string
}

func (r Reader) view(ctx context.Context, dir string, env map[string]string) (View, error) {
	if r.Graph == nil {
		return View{}, rpc.Errorf(rpc.CodeUnsupported, "this jkd keeps no code graph")
	}
	v, err := r.Graph(ctx, dir, env)
	if err != nil {
		var re *rpc.Error
		if errors.As(err, &re) {
			return View{}, err
		}
		return View{}, rpc.Errorf(rpc.CodeRequestFailed, "graph of %s: %v", dir, err)
	}
	if v.Graph == nil {
		return View{}, rpc.Errorf(rpc.CodeRequestFailed, "graph of %s: unavailable", dir)
	}
	return v, nil
}

// Sym is a node in wire form.
func Sym(n graph.Node) protocol.GraphSymbol {
	s := protocol.GraphSymbol{ID: n.ID, Label: n.Label(), File: n.File, Line: n.Span.Start.Line}
	switch n.Type {
	case graph.AnchorNode:
		s.Kind = "anchor"
		s.File, s.Line = "", 0
	case graph.FileNode:
		s.Kind, s.Line = "file", 0
	default:
		s.Kind = string(n.Kind)
	}
	return s
}

func syms(ns []graph.Node) []protocol.GraphSymbol {
	var out []protocol.GraphSymbol
	for _, n := range ns {
		out = append(out, Sym(n))
	}
	return out
}

func site(e graph.Edge) protocol.GraphSite {
	return protocol.GraphSite{File: e.File, Line: e.Span.Start.Line, Col: e.Span.Start.Col, Target: e.To, Holder: e.From,
		Rel: e.Rel, Grade: e.Grade.String(), How: query.Unwritten(e)}
}

func tally(t graph.Tally) protocol.GraphTally {
	return protocol.GraphTally{Bound: t[graph.Bound], Declared: t[graph.Declared], Inferred: t[graph.Inferred], Ambiguous: t[graph.Ambiguous]}
}

func coverage(c graph.Coverage) protocol.GraphCoverage {
	return protocol.GraphCoverage{Files: c.Files, Syntactic: c.Syntactic, Partial: c.Partial, Unread: c.Unread, Unsearched: c.Unsearched, NoBuild: c.NoBuild, Outline: c.Outline}
}

var lineSuffix = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`:\d+$`) })

// GraphUsages answers graph/usages: a symbol's or anchor's uses, or, for file:<path>, the files
// that import it and the anchors it names with the other places that name them (led by what its
// last edit left stale).
func (r Reader) GraphUsages(ctx context.Context, p protocol.GraphUsagesParams) (protocol.GraphUsagesResult, error) {
	a := graphask.Ask{Off: off(p.Fresh)}
	if f, ok := strings.CutPrefix(p.Query, "file:"); ok {
		a.Files = []string{lineSuffix().ReplaceAllString(f, "")}
	} else if n := graphask.Name(p.Query); n != "" {
		a.Names = []string{n}
	}
	v, err := r.view(graphask.With(ctx, a), p.Dir, p.Env)
	if err != nil {
		return protocol.GraphUsagesResult{}, err
	}
	g := v.Graph
	if f, ok := strings.CutPrefix(p.Query, "file:"); ok {
		f = rel(v.Root, lineSuffix().ReplaceAllString(f, ""))
		a := query.FileUsages(g, f)
		if v.MovesFile != nil && a.Code && v.MovesFile(f) {
			a.Move = callform.CLI.MoveFile(graph.FileID(f), "")
		}
		out := protocol.GraphUsagesResult{Query: p.Query, Tally: tally(a.Tally), Coverage: coverage(a.Coverage), Complete: a.Complete,
			Completeness: a.Completeness(), Elsewhere: places(a.Elsewhere), Text: v.lead(a.Text(p.Budget))}
		out.Note, out.GraphAnswerTier = v.answer(a.Coverage)
		if n, ok := g.Node(graph.FileID(f)); ok {
			out.Targets = []protocol.GraphSymbol{Sym(n)}
		}
		if a.Package.ID != "" {
			out.Targets = append(out.Targets, Sym(a.Package))
		}
		for _, e := range a.Sites() {
			out.Sites = append(out.Sites, site(e))
		}
		if r.Stale != nil {
			if s := r.Stale(ctx, v.Root, f); s != "" {
				out.Text = s + "\n" + out.Text
			}
		}
		return out, nil
	}
	if k, ok := query.Listing(g, p.Query); ok {
		// A kind's listing: every anchor of the kind the glob matches (or every route a request
		// of a route address that names none reaches), with its use sites. The text bounds them;
		// the sites carry every edge.
		out := protocol.GraphUsagesResult{Query: p.Query, Tally: tally(k.Tally), Text: v.lead(k.Text(p.Budget))}
		out.Note, out.GraphAnswerTier = v.Note, v.Tier // as MCP: no coverage of its own
		for _, a := range k.Anchors {
			out.Targets = append(out.Targets, Sym(a.Anchor))
		}
		for _, e := range k.Edges {
			out.Sites = append(out.Sites, site(e))
		}
		return out, nil
	}
	q := p.Query
	if id, ok := graph.ParseAnchor(q); ok && g.Has(id) {
		q = id
	}
	u := textuse.Usages(g, v.Root, q)
	u.Form = callform.CLI // graph/usages is jk code usages': a cut answer names its command line
	out := protocol.GraphUsagesResult{Query: p.Query, Targets: syms(u.Targets), Implements: syms(u.Through), Closest: syms(u.Closest), Tally: tally(u.Tally),
		Verified: u.Verified, Unverified: u.Unverified,
		Coverage: coverage(u.Coverage), Complete: u.Complete, Completeness: u.Completeness(), Elsewhere: places(u.Elsewhere), Text: v.lead(u.Text(p.Budget))}
	out.Note, out.GraphAnswerTier = v.answer(u.Coverage)
	for _, e := range u.Sites {
		out.Sites = append(out.Sites, site(e))
	}
	for _, s := range u.Strings {
		out.Strings = append(out.Strings, protocol.GraphStringUse{File: s.File, Line: s.Span.Start.Line, Col: s.Span.Start.Col, Target: s.Target})
	}
	return out, nil
}

func places(ps []graph.Place) []protocol.GraphPlace {
	var out []protocol.GraphPlace
	for _, p := range ps {
		out = append(out, protocol.GraphPlace{File: p.File, Line: p.Line})
	}
	return out
}

// GraphFind answers graph/find.
func (r Reader) GraphFind(ctx context.Context, p protocol.GraphFindParams) (protocol.GraphFindResult, error) {
	a := graphask.Ask{Off: off(p.Fresh)}
	if n := graphask.Name(p.Pattern); n != "" {
		a.Names = []string{n}
	}
	v, err := r.view(graphask.With(ctx, a), p.Dir, p.Env)
	if err != nil {
		return protocol.GraphFindResult{}, err
	}
	var kinds []graph.DeclKind
	for _, k := range p.Kinds {
		kinds = append(kinds, graph.DeclKind(strings.TrimSpace(k)))
	}
	f := query.Find(v.Graph, p.Pattern, kinds...)
	out := protocol.GraphFindResult{Pattern: p.Pattern, Decls: syms(f.Decls), Anchors: syms(f.Anchors), Coverage: coverage(f.Coverage),
		Complete: f.Complete, Completeness: f.Completeness(), Text: v.lead(f.Text(p.Budget))}
	out.Note, out.GraphAnswerTier = v.answer(f.Coverage)
	return out, nil
}

// GraphOutline answers graph/outline: the declarations, then the anchors, as one text.
func (r Reader) GraphOutline(ctx context.Context, p protocol.GraphOutlineParams) (protocol.GraphOutlineResult, error) {
	v, err := r.view(graphask.With(ctx, graphask.Ask{Off: off(p.Fresh), Files: []string{p.File}}), p.Dir, p.Env)
	if err != nil {
		return protocol.GraphOutlineResult{}, err
	}
	f := rel(v.Root, p.File)
	o := query.FileOutline(v.Graph, f)
	a := query.FileAnchors(v.Graph, f)
	out := protocol.GraphOutlineResult{File: f, Found: o.Found, Coverage: coverage(o.Coverage), Complete: o.Complete, Completeness: o.Completeness(), Text: v.lead(o.Text(p.Budget))}
	out.Note, out.GraphAnswerTier = v.answer(o.Coverage)
	for _, row := range o.Rows {
		out.Rows = append(out.Rows, protocol.GraphOutlineRow{Symbol: Sym(row.Node), Depth: row.Depth})
	}
	for _, row := range a.Rows {
		out.Anchors = append(out.Anchors, Sym(row.Anchor))
	}
	if len(a.Rows) > 0 {
		out.Text = strings.TrimRight(out.Text, "\n") + "\n\n" + a.Text(p.Budget)
	}
	return out, nil
}

// GraphImpact answers graph/impact.
func (r Reader) GraphImpact(ctx context.Context, p protocol.GraphImpactParams) (protocol.GraphImpactResult, error) {
	a := graphask.Ask{Off: off(p.Fresh)}
	for _, q := range p.Query {
		if f, ok := strings.CutPrefix(q, "file:"); ok {
			a.Files = append(a.Files, f)
		} else if n := graphask.Name(q); n != "" {
			a.Names = append(a.Names, n)
		}
	}
	if len(a.Files) > 0 && len(a.Names) > 0 {
		a.Files, a.Names = nil, nil // both kinds of seed: every changed file is in scope
	}
	v, err := r.view(graphask.With(ctx, a), p.Dir, p.Env)
	if err != nil {
		return protocol.GraphImpactResult{}, err
	}
	qs := make([]string, 0, len(p.Query))
	for _, q := range p.Query {
		if f, ok := strings.CutPrefix(q, "file:"); ok {
			q = "file:" + rel(v.Root, f)
		} else if id, ok := graph.ParseAnchor(q); ok && v.Graph.Has(id) {
			q = id
		}
		qs = append(qs, q)
	}
	im := query.Impact(v.Graph, p.MaxHops, qs...)
	out := protocol.GraphImpactResult{Seeds: syms(im.Seeds), Cut: im.Cut, Tally: tally(im.Tally), Coverage: coverage(im.Coverage),
		Complete: im.Complete, Completeness: im.Completeness(), Text: v.lead(im.Text(p.Budget))}
	out.Note, out.GraphAnswerTier = v.answer(im.Coverage)
	for _, d := range im.Dependents {
		out.Dependents = append(out.Dependents, protocol.GraphDependent{Symbol: Sym(d.Node), Hops: d.Hops, Grade: d.Grade.String(), Via: d.Via})
	}
	return out, nil
}

// GraphStatus answers graph/status.
func (r Reader) GraphStatus(ctx context.Context, p protocol.GraphStatusParams) (protocol.GraphStatusResult, error) {
	if r.Status == nil {
		return protocol.GraphStatusResult{}, rpc.Errorf(rpc.CodeUnsupported, "this jkd keeps no code graph")
	}
	return r.Status(ctx, p.Dir, p.Env, p.Refresh)
}

// off is a question's fresh parameter as graphask.Ask.Off: only an explicit false.
func off(fresh *bool) bool { return fresh != nil && !*fresh }

// rel is p relative to root with forward slashes when it is absolute and under root; otherwise p
// with forward slashes. The root is the workspace's real path: a p spelled another way (through
// a link, macOS's /var for /private/var, or Windows' 8.3 short names) is judged by its real path
// too (osfile.RealPath).
func rel(root, p string) string {
	if filepath.IsAbs(p) && root != "" {
		if r, ok := osfile.BelowReal(root, p); ok {
			return filepath.ToSlash(r)
		}
	}
	return filepath.ToSlash(strings.TrimPrefix(p, "./"))
}
