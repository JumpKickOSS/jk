package tools

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graph/textuse"
	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/mcp"
)

// Graph answer budgets, in tokens.
const (
	defaultTokenBudget = query.DefaultBudget
	minTokenBudget     = 100
	// maxTokenBudget is the most an agent may ask for: one answer past it
	// would fill much of its context. A larger ask is clamped, and the answer
	// is cut there and says how to narrow.
	maxTokenBudget = query.MaxBudget
	defaultMaxHops = 8
	// transitiveTokenBudget is a transitive usages answer's default: the main sources' callers
	// come first in it, and on commons-lang (MemberUtils.isPackage) those 44 alone take ~3,000
	// tokens (JK-WD1MD).
	transitiveTokenBudget = 4000
)

func tokenBudget(c *mcp.Call) int {
	return c.Count("token_budget", defaultTokenBudget, minTokenBudget, maxTokenBudget)
}

// usagesBudget is usages' token budget: a transitive answer's default is transitiveTokenBudget.
func usagesBudget(c *mcp.Call) int {
	if c.Flag("transitive") {
		return c.Count("token_budget", transitiveTokenBudget, minTokenBudget, maxTokenBudget)
	}
	return tokenBudget(c)
}

func required(c *mcp.Call, key string) (string, error) {
	v := strings.TrimSpace(c.Str(key))
	if v == "" {
		return "", mcp.InvalidParams("requires arguments.%s", key)
	}
	return v, nil
}

// view is the checkout's graph, or the answer that says why there is none.
func (s *Set) view(ctx context.Context, c *mcp.Call) (GraphView, *mcp.Result, error) {
	dir, err := c.RequiredDir()
	if err != nil {
		return GraphView{}, nil, err
	}
	if s.b.Graphs == nil {
		r := mcp.ErrorText(unavailable("the code graph") + "\n")
		return GraphView{}, &r, nil
	}
	v, err := s.b.Graphs.Graph(graphask.With(ctx, askOf(c)), dir)
	if err != nil {
		var inv *InvalidError
		if errors.As(err, &inv) {
			return GraphView{}, nil, mcp.InvalidParams("%s", inv.Msg)
		}
		r := mcp.ErrorText("graph unavailable: " + err.Error() + "\n")
		return GraphView{}, &r, nil
	}
	if v.Graph == nil {
		r := mcp.ErrorText("graph unavailable\n")
		return GraphView{}, &r, nil
	}
	return v, nil, nil
}

// freshDescription is the graph tools' fresh argument.
const freshDescription = "false: skip compiling stale edits."

// askOf is what a graph tool's call asks of its facts (graphask): fresh=false answers from them
// as they are; the address, name or path it names is its scope.
func askOf(c *mcp.Call) graphask.Ask {
	a := graphask.Ask{Off: !c.FlagOr("fresh", true)}
	addr := strings.TrimSpace(c.Str("address"))
	if addr == "" {
		addr = strings.TrimSpace(c.Str("name"))
	}
	if p, ok := strings.CutPrefix(addr, "file:"); ok {
		a.Files = []string{lineSuffix().ReplaceAllString(p, "")}
	} else if p, _, _ := strings.Cut(addr, "#"); strings.Contains(p, "/") && path.Ext(p) != "" {
		a.Files = []string{p}
	} else if n := graphask.Name(addr); n != "" && !strings.Contains(addr, ",") {
		a.Names = []string{n}
	}
	return a
}

// withNote is text with the view's lead before it and its note after it; with c, the note says the
// tier of an answer over that coverage.
func withNote(text string, v GraphView, c *graph.Coverage) mcp.Result {
	if v.Lead != "" {
		text = v.Lead + "\n" + text
	}
	note := v.Note
	if c != nil && v.For != nil {
		note = v.For(*c)
	}
	if note != "" {
		text += "\n\n[i] " + note
	}
	return mcp.Text(text)
}

// --- usages ---

// usagesDescription: before a signature change, agents call usages beside their first Read (41 of
// 50 runs of the agent bench's ts500 and java500 signature cells, tk-knobs, 2026-12-19), at no turn
// but its answer's tokens. Neither this card saying rename and signature find every use, nor
// signature's saying it finds every caller, nor this card without "before any search" changed it.
const usagesDescription = "Who calls or uses address, at file:line, and whether that is complete; transitive=true: all that reach it. Call it before any search."

const addressDescription = "Type.method, Type.field, Type, symbol id, file:<path> (importers, anchors), or an anchor, for uses no compiler checks (scripts, SQL, YAML, CI): route:GET /x/{}, table:t, column:t.c, env:NAME, config:key, image:repo, port:N, job:j; route:* lists a kind."

func (s *Set) usagesTool() mcp.Tool {
	spec := mcp.Spec{Name: "usages", Description: usagesDescription, ReadOnly: true,
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String(addressDescription)),
			mcp.P("transitive", mcp.Boolean()),
			mcp.P("max_hops", mcp.Integer()),
			mcp.P("token_budget", mcp.Integer()),
			mcp.P("fresh", mcp.Boolean(freshDescription)),
			mcp.P("dir", mcp.String()),
		}, "address")}
	return &tool{quietGoal(spec), func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		address, err := required(c, "address")
		if err != nil {
			return mcp.Result{}, err
		}
		v, stop, err := s.view(ctx, c)
		if stop != nil || err != nil {
			return deref(stop), err
		}
		text, cov := usagesText(v, address, c.Flag("transitive"), c.Count("max_hops", defaultMaxHops, 1, 50), usagesBudget(c), callform.Of(ctx))
		if p, ok := strings.CutPrefix(address, "file:"); ok && v.Stale != nil {
			if lead := v.Stale(lineSuffix().ReplaceAllString(p, "")); lead != "" {
				text = mcp.WithNewline(lead) + text
			}
		}
		return withNote(text, v, cov), nil
	}}
}

// lineSuffix is a trailing ":<line>" on a file address.
var lineSuffix = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`:\d+$`) })

// usagesText answers usages for address: a file's importers and anchors, a kind's anchors,
// everything that reaches it, or its uses; with the coverage it rests on (nil for a kind's
// anchors). The calls it names are in form.
func usagesText(v GraphView, address string, transitive bool, maxHops, budget int, form callform.Form) (string, *graph.Coverage) {
	g := v.Graph
	if p, ok := strings.CutPrefix(address, "file:"); ok {
		p = lineSuffix().ReplaceAllString(p, "")
		r := query.FileUsages(g, p)
		if v.MovesFile != nil && r.Code && v.MovesFile(p) {
			r.Move = form.MoveFile(graph.FileID(p), "")
		}
		return r.Text(budget), &r.Coverage
	}
	if k, ok := query.Listing(g, address); ok {
		k.Form = form
		return k.Text(budget), nil
	}
	if id, ok := graph.ParseAnchor(address); ok && g.Has(id) {
		address = id
	}
	if transitive {
		// A callable's transitive usages (a method's, a constructor's, a top-level function's) are
		// its callers, and theirs (the old engine's answer for a method; Java has no other
		// callable); anything else's are everything that depends on it.
		r := query.Impact(g, maxHops, address)
		if nodes, _ := query.Resolve(g, address); len(nodes) > 0 && !slices.ContainsFunc(nodes, func(n graph.Node) bool {
			return !callable(n.Kind)
		}) {
			r = query.Callers(g, maxHops, address)
		}
		return r.Text(budget), &r.Coverage
	}
	r := textuse.Usages(g, v.Root, address)
	r.Form = form
	return r.Text(budget), &r.Coverage
}

// callable reports whether a declaration of kind k is called: its transitive usages are callers.
func callable(k graph.DeclKind) bool {
	return k == graph.KindMethod || k == graph.KindConstructor || k == graph.KindFunction
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return strconv.Itoa(n) + " " + noun + "s"
}

func deref(r *mcp.Result) mcp.Result {
	if r == nil {
		return mcp.Result{}
	}
	return *r
}

// --- find ---

func (s *Set) findTool() mcp.Tool {
	spec := mcp.Spec{Name: "find", ReadOnly: true,
		Description: "Declarations by kind, visibility, annotated, name (glob, Owner.member or qualified), extends or implements (every subtype; with a member's name or kind, their members); each a comma list.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("name", mcp.String()),
			mcp.P("kind", mcp.String()),
			mcp.P("visibility", mcp.String()),
			mcp.P("extends", mcp.String()),
			mcp.P("implements", mcp.String()),
			mcp.P("annotated", mcp.String()),
			mcp.P("token_budget", mcp.Integer()),
			mcp.P("fresh", mcp.Boolean(freshDescription)),
			mcp.P("dir", mcp.String()),
		})}
	return &tool{quietGoal(spec), func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		v, stop, err := s.view(ctx, c)
		if stop != nil || err != nil {
			return deref(stop), err
		}
		g := v.Graph
		names := c.List("name")
		if len(names) == 0 {
			names = []string{"*"}
		}
		f := findFilter{names: names, kinds: c.List("kind"), vis: c.List("visibility"), extends: c.List("extends"), implements: c.List("implements")}
		if as := c.List("annotated"); len(as) > 0 {
			for i, a := range as {
				as[i] = strings.TrimPrefix(a, "@")
			}
			f.ann = supertypeSet(g, as)
		}
		merged := f.find(g)
		merged.Pattern = strings.Join(names, ",")
		merged.Name, merged.Form = strings.Join(c.List("name"), ","), callform.Of(ctx)
		for _, k := range []string{"visibility", "extends", "implements", "annotated"} {
			if v := strings.Join(c.List(k), ","); v != "" {
				merged.Filters = append(merged.Filters, callform.Arg{Name: k, Value: v})
			}
		}
		if len(merged.Decls) == 0 && len(f.extends)+len(f.implements) > 0 {
			merged.Instead = f.instead(g, merged)
		}
		slices.SortFunc(merged.Decls, func(a, b graph.Node) int {
			return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Span.Line(), b.Span.Line()), strings.Compare(a.ID, b.ID))
		})
		return withNote(merged.Text(tokenBudget(c)), v, &merged.Coverage), nil
	}}
}

// findFilter is what a find call asks for. extends and implements take every type below the ones
// they name, at any depth, and the members of those types when the kind asks for members or no
// such type has the name.
type findFilter struct {
	names, kinds, vis, extends, implements []string
	ann                                    map[string]bool
}

func (f findFilter) find(g *graph.Graph) query.FindResult {
	var subs map[string]bool
	if len(f.extends) > 0 {
		subs, _ = query.Subtypes(g, supertypeSet(g, f.extends))
	}
	if len(f.implements) > 0 {
		_, impl := query.Subtypes(g, supertypeSet(g, f.implements))
		if subs != nil {
			maps.DeleteFunc(impl, func(id string, _ bool) bool { return !subs[id] })
		}
		subs = impl
	}
	if subs != nil {
		r := f.among(g, query.Below(g, subs, len(f.kinds) > 0))
		if len(r.Decls) > 0 || len(f.kinds) > 0 || slices.Contains(f.names, "*") {
			return r
		}
		return f.among(g, query.Below(g, subs, true))
	}
	if f.ann != nil {
		return f.among(g, query.Referrers(g, f.ann, graph.RelReference, graph.RelRead, graph.RelTypeRef))
	}
	return f.among(g, nil)
}

// among is the matches in cands (nil: the whole graph, its anchors too when only a name is asked).
func (f findFilter) among(g *graph.Graph, cands []graph.Node) query.FindResult {
	narrowed := len(f.extends)+len(f.implements) > 0 || f.ann != nil
	var merged query.FindResult
	seen := map[string]bool{}
	for i, n := range f.names {
		var r query.FindResult
		if narrowed {
			r = query.FindAmong(g, n, cands)
		} else {
			r = query.Find(g, n)
		}
		if i == 0 {
			merged = r
			merged.Decls, merged.Anchors = nil, nil
		}
		for _, a := range r.Anchors {
			if len(f.kinds)+len(f.vis) == 0 && !narrowed && !seen[a.ID] {
				seen[a.ID] = true
				merged.Anchors = append(merged.Anchors, a)
			}
		}
		for _, d := range r.Decls {
			if seen[d.ID] || !keepDecl(d, f.kinds, f.vis) || f.ann != nil && !query.Annotated(g, d.ID, f.ann) {
				continue
			}
			seen[d.ID] = true
			merged.Decls = append(merged.Decls, d)
		}
		for gr := range r.Tally {
			merged.Tally[gr] = max(merged.Tally[gr], r.Tally[gr])
		}
	}
	return merged
}

// instead names the call that has matches when r, by extends or implements, has none: a class is
// extended and an interface implemented, and an agent often knows only that the one is a subtype.
func (f findFilter) instead(g *graph.Graph, r query.FindResult) string {
	if len(f.extends) > 0 && len(f.implements) > 0 {
		return ""
	}
	other := f
	other.extends, other.implements = f.implements, f.extends
	n := len(other.find(g).Decls)
	if n == 0 {
		return ""
	}
	filters := slices.Clone(r.Filters)
	had, has := "implements", "extends"
	if len(f.extends) > 0 {
		had, has = has, had
	}
	for i := range filters {
		if filters[i].Name == had {
			filters[i].Name = has
		}
	}
	if len(f.kinds) > 0 {
		filters = append(filters, callform.Arg{Name: "kind", Value: strings.Join(f.kinds, ",")})
	}
	return fmt.Sprintf("%s has %d where %s has none: %s", has, n, had, r.Form.Find(r.Name, filters...))
}

// supertypeSet is the ids the names resolve to; nil when none are given.
func supertypeSet(g *graph.Graph, names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	out := map[string]bool{}
	for _, n := range names {
		nodes, _ := query.Resolve(g, n)
		for _, x := range nodes {
			out[x.ID] = true
		}
		out["name:"+strings.ToLower(n)] = true
	}
	return out
}

func keepDecl(d graph.Node, kinds, vis []string) bool {
	if len(kinds) > 0 && !slices.ContainsFunc(kinds, func(k string) bool {
		return strings.EqualFold(k, string(d.Kind)) || strings.EqualFold(k, d.Subkind)
	}) {
		return false
	}
	return len(vis) == 0 || slices.ContainsFunc(vis, func(v string) bool { return strings.EqualFold(v, d.Visibility) })
}

// --- read ---

// readMaxLines bounds the source one content view reads per symbol or file; an answer it cuts says
// so and names the next range (shown.cut).
const readMaxLines = 400

var lineRange = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`#line=(\d+)(?:,(\d+))?$`) })

func (s *Set) readTool() mcp.Tool {
	spec := mcp.Spec{Name: "read", ReadOnly: true,
		Description: "A symbol's source instead of whole files: Type, Type.member, Type.*, a path; #line=N,M. The budget picks content, structure or headline.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("view", mcp.OneOf("content", "structure", "headline")),
			mcp.P("token_budget", mcp.Integer()),
			mcp.P("fresh", mcp.Boolean(freshDescription)),
			mcp.P("dir", mcp.String()),
		}, "address")}
	return &tool{quietGoal(spec), func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		address, err := required(c, "address")
		if err != nil {
			return mcp.Result{}, err
		}
		view := c.Str("view")
		if view != "" && view != "content" && view != "structure" && view != "headline" {
			return mcp.Result{}, mcp.InvalidParams("view is content, structure or headline")
		}
		v, stop, err := s.view(ctx, c)
		if stop != nil || err != nil {
			return deref(stop), err
		}
		text := readText(v, address, view, tokenBudget(c))
		if files := readFiles(v, address); !strings.HasPrefix(text, "No node matching") {
			if line, given := shaLine("sha", v.Root, files); line != "" {
				text += "\n" + line
				gaveSHAs(c, v.Root, given)
			}
		}
		return withNote(text, v, nil), nil
	}}
}

// readFiles is the files a read of address shows, for the sha line its answer ends with.
func readFiles(v GraphView, address string) []string {
	if m := lineRange().FindStringSubmatch(address); m != nil {
		address = strings.TrimSuffix(address, m[0])
	}
	if file := strings.TrimPrefix(address, "file:"); v.Graph.Has(graph.FileID(file)) {
		return []string{file}
	}
	nodes, _ := query.Resolve(v.Graph, strings.TrimSuffix(address, ".*"))
	var out []string
	for _, n := range nodes {
		if n.File != "" && !slices.Contains(out, n.File) {
			out = append(out, n.File)
		}
	}
	return out
}

// readText answers read: a file's lines or outline, a type's members, or
// each named symbol's source, in the richest view the budget fits.
func readText(v GraphView, address, view string, budget int) string {
	g := v.Graph
	from, to := 0, 0
	if m := lineRange().FindStringSubmatch(address); m != nil {
		address = strings.TrimSuffix(address, m[0])
		from, _ = strconv.Atoi(m[1])
		from = max(from, 1)
		to = from
		if m[2] != "" {
			to, _ = strconv.Atoi(m[2])
		}
		if to < from {
			return fmt.Sprintf("%s: the range ends before it starts: #line=<first>,<last>", m[0])
		}
	}
	file := strings.TrimPrefix(address, "file:")
	if g.Has(graph.FileID(file)) {
		if from > 0 {
			sh, err := sourceView(v, file, from, to)
			if err != nil {
				return err.Error()
			}
			return graph.CutLines(append([]string{sh.head()}, sh.lines...), budget, "Ask for fewer lines.")
		}
		out := query.FileOutline(g, file)
		if view == "content" {
			sh, err := sourceView(v, file, 1, 0)
			if err == nil {
				return graph.CutLines(append([]string{file + sh.cut()}, sh.lines...), budget, "Ask for one declaration, or #line=N,M.")
			}
		}
		return out.Text(budget)
	}
	if _, ok := g.UnreadOf(file); ok {
		// A file of the tree the graph did not read: its lines when asked for, after the line
		// that says no declaration of it is known.
		out := query.FileOutline(g, file).Text(budget)
		if from == 0 && view != "content" {
			return out
		}
		sh, err := sourceView(v, file, max(from, 1), to)
		if err != nil {
			return out + "\n" + err.Error()
		}
		head := file + sh.cut()
		if from > 0 {
			head = sh.head()
		}
		return graph.CutLines(append([]string{out, head}, sh.lines...), budget, "Ask for fewer lines, or #line=N,M.")
	}
	if owner, ok := strings.CutSuffix(address, ".*"); ok {
		nodes, closest := query.Resolve(g, owner)
		if len(nodes) == 0 {
			return notFound(owner, closest)
		}
		var lines []string
		for _, n := range nodes {
			lines = append(lines, headline(n))
			for _, m := range bySource(g.Members(n.ID)) {
				if m.Declared() {
					lines = append(lines, "  "+headline(m))
				}
			}
		}
		return graph.CutLines(lines, budget, "Ask for one member.")
	}
	nodes, closest := query.Resolve(g, address)
	if len(nodes) == 0 {
		return notFound(address, closest)
	}
	nodes = outermost(g, nodes)
	views := []string{"content", "structure", "headline"}
	if view != "" {
		views = []string{view}
	}
	var text string
	for _, vw := range views {
		var parts []string
		for _, n := range nodes {
			parts = append(parts, renderNode(v, n, vw))
		}
		text = strings.Join(parts, "\n\n")
		if len(text) <= graph.BudgetBytes(budget) {
			return text
		}
	}
	return graph.CutLines(strings.Split(text, "\n"), budget, "Raise the budget, or ask for one member.")
}

func notFound(q string, closest []graph.Node) string {
	var b strings.Builder
	fmt.Fprintf(&b, "No node matching '%s' found.", q)
	if len(closest) > 0 {
		b.WriteString("\nClosest names:")
		for _, n := range closest {
			fmt.Fprintf(&b, "\n  %s  %s:%d", n.Label(), n.File, n.Span.Line())
		}
	}
	return b.String()
}

// headline is a declaration's signature (or kind and name) and where it is.
func headline(n graph.Node) string {
	head := n.Signature
	if head == "" {
		kind := string(n.Kind)
		if n.Subkind != "" {
			kind = n.Subkind
		}
		head = strings.TrimSpace(n.Visibility + " " + kind + " " + n.Label())
	}
	if n.File == "" {
		return head
	}
	return fmt.Sprintf("%s  %s:%d", head, n.File, n.Span.Line())
}

func renderNode(v GraphView, n graph.Node, view string) string {
	switch view {
	case "headline":
		return headline(n)
	case "structure":
		return strings.Join(structure(v.Graph, n), "\n")
	}
	from, to := extent(v.Graph, n)
	if n.File == "" || from == 0 {
		return headline(n)
	}
	sh, err := sourceView(v, n.File, from, to)
	if err != nil {
		return headline(n) + "\n" + err.Error()
	}
	return strings.Join(append([]string{n.Label() + "  " + sh.head()}, sh.lines...), "\n")
}

// sourceView is lines from..to of a file the graph read, as sourceLines numbers them, then the
// anchors named on the lines it returns (nothing when they name none). Every view of read that
// shows a file's lines takes them from here.
func sourceView(v GraphView, file string, from, to int) (shown, error) {
	sh, err := sourceLines(v.Root, file, from, to)
	if err != nil {
		return shown{}, err
	}
	sh.lines = append(sh.lines, query.AnchorsOn(v.Graph, file, sh.from, sh.last)...)
	return sh, nil
}

// shown is the source lines an answer gives of a file, and what it leaves out of those asked for.
type shown struct {
	file  string
	lines []string // numbered; sourceView adds the anchors on them
	// from and last are the first and last line given; last is from-1 when the file has no line
	// from (it ends before).
	from, last int
	// next is the last line of the range to ask for next, when readMaxLines ended the lines
	// before the range asked for and the file did; 0 when all that was asked for is given.
	next int
}

// head names the lines given, not the ones asked for, and says when they were cut.
func (s shown) head() string {
	if s.last < s.from {
		return fmt.Sprintf("%s: no line %d (the file ends before it)", s.file, s.from)
	}
	return fmt.Sprintf("%s:%d-%d", s.file, s.from, s.last) + s.cut()
}

// cut is what a heading says of lines left out: it stands before them, where no budget cuts it.
func (s shown) cut() string {
	if s.next == 0 {
		return ""
	}
	return fmt.Sprintf("  [!] CUT at %d lines, more follow: next %s#line=%d,%d", readMaxLines, s.file, s.last+1, s.next)
}

// structure is a declaration's outline as the old engine's structure view gives it: every
// declaration inside it, nested, in source order, each at its line number; the outer one with its
// file and range. Locals are left out, and so are members the compiler made (a record's
// accessors, a default constructor: declared at their owner's name).
func structure(g *graph.Graph, n graph.Node) []string {
	type row struct {
		n     graph.Node
		depth int
	}
	var rows []row
	seen := map[string]bool{}
	var walk func(m graph.Node, depth int)
	walk = func(m graph.Node, depth int) {
		if seen[m.ID] || depth > 64 {
			return
		}
		seen[m.ID] = true
		rows = append(rows, row{m, depth})
		kids := slices.DeleteFunc(g.Members(m.ID), func(k graph.Node) bool {
			return !k.Declared() || query.IsLocal(k.ID) || k.File == m.File && k.Span == m.Span
		})
		for _, k := range bySource(kids) {
			walk(k, depth+1)
		}
	}
	walk(n, 0)
	width := 1
	for _, r := range rows {
		width = max(width, len(strconv.Itoa(r.n.Span.Line())))
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		m := r.n
		head := m.Signature
		if head == "" {
			kind := string(m.Kind)
			if m.Subkind != "" {
				kind = m.Subkind
			}
			head = strings.TrimSpace(m.Visibility + " " + kind + " " + m.Name)
		}
		line := fmt.Sprintf("%*d| %s%s", width, m.Span.Line(), strings.Repeat("  ", r.depth), head)
		if r.depth == 0 && m.File != "" {
			from, to := extent(g, m)
			line += fmt.Sprintf("  %s:%d", m.File, from)
			if to > 0 {
				line += fmt.Sprintf("-%d", to)
			}
		}
		lines = append(lines, line)
	}
	return lines
}

// bySource sorts declarations in source order (file, then position), in place.
func bySource(ns []graph.Node) []graph.Node {
	slices.SortFunc(ns, func(a, b graph.Node) int {
		return cmp.Or(strings.Compare(a.File, b.File), cmp.Compare(a.Span.Line(), b.Span.Line()),
			cmp.Compare(a.Span.Start.Col, b.Span.Start.Col), strings.Compare(a.ID, b.ID))
	})
	return ns
}

// extent is the lines a declaration spans: its extent when the extractor
// gave one, else to the line before the next declaration in its file that is
// not inside it (0: none follows, so to the end of the file).
func extent(g *graph.Graph, n graph.Node) (int, int) {
	from := n.Span.Line()
	if n.Extent.Known() {
		if l := n.Extent.Line(); l > 0 && (from == 0 || l < from) {
			from = l
		}
		return from, max(n.Extent.End.Line, from)
	}
	to := 0
	for _, d := range g.FileDecls(n.File) {
		if l := d.Span.Line(); l > from && d.Parent != n.ID && !isInside(g, d, n.ID) {
			to = l - 1
			break
		}
	}
	return from, to
}

// outermost is nodes without the ones inside another of them: a type's constructors share its
// name, and reading the type already shows them.
func outermost(g *graph.Graph, nodes []graph.Node) []graph.Node {
	return slices.DeleteFunc(slices.Clone(nodes), func(d graph.Node) bool {
		return slices.ContainsFunc(nodes, func(o graph.Node) bool { return o.ID != d.ID && isInside(g, d, o.ID) })
	})
}

func isInside(g *graph.Graph, d graph.Node, owner string) bool {
	for i := 0; d.Parent != "" && i < 64; i++ {
		if d.Parent == owner {
			return true
		}
		p, ok := g.Node(d.Parent)
		if !ok {
			return false
		}
		d = p
	}
	return false
}

// sourceLines is lines from..to (to 0: the end) of the file at the
// workspace-relative path, numbered "N| text", at most readMaxLines.
func sourceLines(root, rel string, from, to int) (shown, error) {
	sh := shown{file: rel, from: from, last: from - 1}
	if root == "" {
		return sh, errors.New("the graph names no workspace root to read sources from")
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if !filepath.IsLocal(clean) {
		return sh, fmt.Errorf("%s is outside the workspace", rel)
	}
	f, err := os.Open(filepath.Join(root, clean))
	if err != nil {
		return sh, err
	}
	defer f.Close()
	asked := to
	if to == 0 || to-from >= readMaxLines {
		to = from + readMaxLines - 1
	}
	width := len(strconv.Itoa(to))
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for i := 1; sc.Scan(); i++ {
		if i > to {
			if asked == 0 || asked > to {
				sh.next = to + readMaxLines
				if asked > 0 {
					sh.next = min(sh.next, asked)
				}
			}
			break
		}
		if i >= from {
			sh.lines = append(sh.lines, fmt.Sprintf("%*d| %s", width, i, sc.Text()))
			sh.last = i
		}
	}
	return sh, sc.Err()
}

// --- query ---

// identifier is a word of a question that may name a symbol: letters,
// digits, '_', '.', '#', at least three long, with a letter.
var identifier = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*(?:[.#][A-Za-z_][A-Za-z0-9_]*)*(?:\(\))?`)
})

func (s *Set) queryTool() mcp.Tool {
	spec := mcp.Spec{Name: "query", ReadOnly: true,
		Description: "Answer a question about the code in a token budget: the symbols it names and how they connect, each at file:line, instead of grep and reads.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("question", mcp.String()),
			mcp.P("token_budget", mcp.Integer()),
			mcp.P("fresh", mcp.Boolean(freshDescription)),
			mcp.P("dir", mcp.String()),
		}, "question")}
	return &tool{quietGoal(spec), func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		question, err := required(c, "question")
		if err != nil {
			return mcp.Result{}, err
		}
		v, stop, err := s.view(ctx, c)
		if stop != nil || err != nil {
			return deref(stop), err
		}
		search := query.SearchOf
		if v.Search != nil {
			search = func(*graph.Graph) *query.Search { return v.Search() }
		}
		text, cov := queryText(v.Graph, search(v.Graph), question, v.Aliases, tokenBudget(c), callform.Of(ctx))
		return withNote(text, v, cov), nil
	}}
}

// queryText is the symbols a question names (seeds) and the symbols they connect to, then the
// connections. Seeds are the declarations a code name in the question resolves to (Type.member,
// an exact name), then the ones the question's words rank best (query.Search: words of names,
// doc summaries, annotations and paths, and the project's aliases). The symbols they connect to
// follow by how well the question's words match them, then by how connected they are; a
// connection ranks by its better end, so a budget cut drops what the question did not ask about.
// queryHops is how far an answer walks from the symbols the question names.
const queryHops = 3

func queryText(g *graph.Graph, search *query.Search, question string, aliases map[string][]string, budget int, form callform.Form) (string, *graph.Coverage) {
	var seeds []graph.Node
	seen := map[string]bool{}
	addSeed := func(n graph.Node) {
		if !seen[n.ID] {
			seen[n.ID] = true
			seeds = append(seeds, n)
		}
	}
	for _, w := range identifier().FindAllString(question, -1) {
		if !codeName(w) {
			continue
		}
		nodes, _ := query.Resolve(g, w)
		if len(nodes) > 8 {
			nodes = nodes[:8]
		}
		for _, n := range nodes {
			addSeed(n)
		}
	}
	terms := query.Terms(question, aliases)
	for _, n := range search.Seeds(terms) {
		addSeed(n)
	}
	if len(seeds) == 0 {
		return "No symbol in the question matches a declaration. Name a type or member (Type.member), or use " + form.Find("<glob>") + ".", nil
	}
	// A walk of queryHops from the seeds, breadth first; a hub (a node more connected than all
	// but a hundredth of the graph's) that is no seed is listed and not walked through.
	w := g.Walk(seeds, graph.WalkOptions{Hops: queryHops, Skip: graph.RelContains, HubDegree: search.HubDegree()})
	// The symbols they connect to: the declarations the walk met past the seeds.
	var near []int
	for i := len(seeds); i < len(w.Nodes); i++ {
		if w.Nodes[i].Hop > 0 {
			near = append(near, i)
		}
	}
	// Each one's place among the declarations the question's words match, best first.
	relevance := make(map[string]int, len(near))
	for _, i := range near {
		relevance[w.Nodes[i].ID] = math.MaxInt
	}
	for r, id := range search.Rank(terms) {
		if v, ok := relevance[id]; ok && v == math.MaxInt {
			relevance[id] = r
		}
	}
	type keyed struct{ i, relevance, hop, deg int }
	ks := make([]keyed, len(near))
	for k, i := range near {
		n := &w.Nodes[i]
		ks[k] = keyed{i, relevance[n.ID], n.Hop, n.Degree}
	}
	slices.SortStableFunc(ks, func(a, b keyed) int {
		return cmp.Or(cmp.Compare(a.relevance, b.relevance), cmp.Compare(a.hop, b.hop), cmp.Compare(b.deg, a.deg))
	})
	for k := range ks {
		near[k] = ks[k].i
	}
	// order is each node's place in the answer: the seeds, then the symbols they connect to.
	order := make([]int, len(w.Nodes))
	for i := range order {
		order[i] = math.MaxInt
	}
	for i := range seeds {
		order[i] = i
	}
	for k, i := range near {
		order[i] = len(seeds) + k
	}
	// The connections in order of their ends' places, the nearer first, by index.
	type placed struct{ near, far, k int }
	byPlace := make([]placed, len(w.Edges))
	var t graph.Tally
	for k, e := range w.Edges {
		f, to := order[e.From], order[e.To]
		byPlace[k] = placed{min(f, to), max(f, to), k}
		t.Add(e.Grade)
	}
	slices.SortFunc(byPlace, func(a, b placed) int {
		return cmp.Or(cmp.Compare(a.near, b.near), cmp.Compare(a.far, b.far), cmp.Compare(a.k, b.k))
	})
	// A connection's line, built only when the answer can show it (graph.CutAnswer).
	edgeLine := func(k int) string {
		we := w.Edges[byPlace[k].k]
		e := w.Edge(byPlace[k].k)
		line := fmt.Sprintf("%s -%s-> %s", w.Nodes[we.From].Label(), e.Rel, w.Nodes[we.To].Label())
		if e.File != "" {
			line += fmt.Sprintf("  %s:%d", e.File, e.Span.Line())
		}
		if e.Grade.Marked() {
			line += " (" + e.Grade.String() + ")"
		}
		return line
	}
	nodeLines := []string{}
	for _, n := range seeds {
		nodeLines = append(nodeLines, headline(n))
	}
	for _, i := range near {
		nodeLines = append(nodeLines, headline(w.Nodes[i].Node))
	}
	head := fmt.Sprintf("%s the question names, %s they connect to, %s.", plural(len(seeds), "symbol"),
		plural(len(near), "symbol"), plural(len(w.Edges), "connection"))
	cov, complete := query.CodeCoverage(g, t, "connect to them")
	head += " " + complete
	nodeLines = append([]string{head}, nodeLines...)
	return graph.CutAnswer(nodeLines, len(w.Edges), edgeLine, len(seeds)+1, budget), &cov
}

// codeName reports whether a word of a question is written as code: a qualified or member name
// (Type.member, Type#member, a call()), or one with a capital past its first letter, a digit or an
// underscore (PricingPolicy, WEEKEND_PERCENT); it resolves to the declarations of that name.
func codeName(w string) bool {
	if strings.ContainsAny(w, ".#(_0123456789") {
		return true
	}
	for i, r := range w {
		if i > 0 && unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// --- refactoring ---

// quietGoal is spec taking goal quietly, at no cost to its card, where the card does not ask for
// it: an agent passes it by habit, to the tools that edit (a refusal of it cost a turn in 2 of 3
// runs of signature) and to the graph's reads before them (usages refused it on the agent bench).
func quietGoal(spec mcp.Spec) mcp.Spec {
	if _, ok := spec.Input.Prop(goalArg); !ok {
		spec.Quiet = append(spec.Quiet, mcp.P(goalArg, goal()))
	}
	return spec
}

// refactorTool is a refactoring's tool. Each takes goal: on its card where it asks for it (rename),
// else quietly (quietGoal), as run does.
func (s *Set) refactorTool(spec mcp.Spec, op string, fields func(c *mcp.Call) (RefactorRequest, error)) mcp.Tool {
	return &tool{quietGoal(spec), func(ctx context.Context, c *mcp.Call) (mcp.Result, error) {
		req, err := fields(c)
		if err != nil {
			return mcp.Result{}, err
		}
		dir, err := c.RequiredDir()
		if err != nil {
			return mcp.Result{}, err
		}
		req.Op, req.Dir, req.Session, req.Goal, req.Env = op, dir, c.Label(), c.Str(goalArg), c.Env()
		if c.Has("base_sha") {
			if s.b.Graphs == nil {
				return mcp.Result{}, mcp.InvalidParams("base_sha needs the code graph, which this jk daemon lacks")
			}
			v, err := s.b.Graphs.Graph(ctx, dir)
			if err != nil {
				return failed(err)
			}
			refused, err := s.checkBaseSHA(c, v, req.Address)
			if err != nil {
				return mcp.Result{}, err
			}
			if refused != "" {
				return mcp.ErrorText(refused), nil
			}
		}
		if s.refac.Available(op) {
			res, err := s.refac.Refactor(ctx, req)
			if err == nil {
				text := mcp.WithNewline(res.Text)
				if held := heldSHAs(c, res.Root, res.Files); !res.IsError {
					if line, _ := shaLine("new_sha", res.Root, held); line != "" {
						text += line + "\n"
					}
				}
				out := mcp.Result{Text: text, IsError: res.IsError}
				if callform.Of(ctx) == callform.CLI && len(res.Listed) > 0 {
					// The command line's -O jsonl record: every use left unedited, the prose the
					// text gives one line included. A host shown structuredContent in place of the
					// text would lose the answer, so an agent's call has none.
					out.Structured = mcp.Obj("text", text, "isError", res.IsError, "candidates", res.Listed)
				}
				return out, nil
			}
			if !errors.Is(err, ErrRefactorUnavailable) {
				return failed(err)
			}
		}
		return s.notAvailable(ctx, c, spec.Name, req), nil
	}}
}

// notAvailable answers a refactoring this daemon cannot make yet: nothing
// was edited, and, where the graph knows them, the uses to edit by hand, so
// the answer still saves the agent its search.
func (s *Set) notAvailable(ctx context.Context, c *mcp.Call, name string, req RefactorRequest) mcp.Result {
	text := name + " is not available yet in this jk: nothing was edited."
	if name == "extract_interface" || s.b.Graphs == nil {
		return mcp.ErrorText(text + " Make the edit by hand.\n")
	}
	v, err := s.b.Graphs.Graph(ctx, req.Dir)
	if err != nil || v.Graph == nil {
		return mcp.ErrorText(text + " Make the edit by hand.\n")
	}
	uses, _ := usagesText(GraphView{Graph: v.Graph}, req.Address, false, defaultMaxHops, defaultTokenBudget, callform.Of(ctx))
	return mcp.ErrorText(text + " Edit these by hand:\n\n" + uses + "\n")
}

const renameDescription = "Rename or move Type.method, Type.field+get/set, Type, a.pkg, env:X, file:path to `to` (qualified: moves it); edits, proves: done unless it says otherwise."

func (s *Set) renameTool() mcp.Tool {
	spec := mcp.Spec{Name: "rename", Description: renameDescription,
		Input: withGoal([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("to", mcp.String()),
			mcp.P("also", mcp.String("Apply listed uses it did not edit: c1,c3 / c2-c5 / declared / inferred / all; a judgment one (SQL column, message key) by id.")),
			mcp.P("check", mcp.Boolean()),
			mcp.P("base_sha", mcp.String()),
			mcp.P("dir", mcp.String()),
		}, "address", "to")}
	return s.refactorTool(spec, "rename", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		to, err := required(c, "to")
		if err != nil {
			return RefactorRequest{}, err
		}
		if also := c.Str("also"); also != "" && !alsoRE().MatchString(strings.ReplaceAll(also, " ", "")) {
			return RefactorRequest{}, mcp.InvalidParams("also takes ids (c1,c3), ranges (c2-c5), declared, inferred, strings, comments or all")
		}
		return RefactorRequest{Address: address, To: to, Also: c.Str("also"), Check: c.Flag("check")}, nil
	})
}

// alsoRE is rename's also: ids, ranges, or a class of uses.
var alsoRE = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^(?:all|declared|inferred|ambiguous|text|strings|comments|(?:[a-z]\d+(?:-[a-z]?\d+)?)(?:,[a-z]\d+(?:-[a-z]?\d+)?)*)$`)
})

func (s *Set) deleteTool() mcp.Tool {
	spec := mcp.Spec{Name: "delete",
		Description: "Delete Type.method (every overload), Type.field or Type if nothing uses it, then compile; else writes nothing and lists each use at file:line.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("kind", mcp.OneOf("method", "field", "type")),
			mcp.P("base_sha", mcp.String(baseSHADescription)),
			mcp.P("dir", mcp.String()),
		}, "address")}
	return s.refactorTool(spec, "delete", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		kind := c.Str("kind")
		if kind != "" && kind != "method" && kind != "field" && kind != "type" {
			return RefactorRequest{}, mcp.InvalidParams("kind is method, field or type")
		}
		return RefactorRequest{Address: address, Kind: kind}, nil
	})
}

func (s *Set) moveTool() mcp.Tool {
	spec := mcp.Spec{Name: "move",
		Description: "Move a static Type.method or Type.field to the type `to`. Edits every use and import, proves it, or writes nothing and lists the hazards. A file moves by rename.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("to", mcp.String()),
			mcp.P("base_sha", mcp.String(baseSHADescription)),
			mcp.P("dir", mcp.String()),
		}, "address", "to")}
	return s.refactorTool(spec, "move", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		to, err := required(c, "to")
		if err != nil {
			return RefactorRequest{}, err
		}
		return RefactorRequest{Address: address, To: to}, nil
	})
}

func (s *Set) pullUpTool() mcp.Tool {
	spec := mcp.Spec{Name: "pull_up",
		Description: "Pull instance Type.method (every overload) or Type.field up to the type Type extends; proves it, or writes nothing and lists the hazards.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("to", mcp.String("The type Type extends; the default.")),
			mcp.P("base_sha", mcp.String(baseSHADescription)),
			mcp.P("dir", mcp.String()),
		}, "address")}
	return s.refactorTool(spec, "pull-up", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		return RefactorRequest{Address: address, To: strings.TrimSpace(c.Str("to"))}, nil
	})
}

// signatureDescription and signatureParams are the signature card: the one place the params
// syntax is said. A declaration in another language's form is read as the file's language's, so
// the example is valid in every language the tool changes.
const (
	signatureDescription = "Before editing a method or function, add or drop its parameters here, at every call (address a or a,b), then use them; compiles."
	signatureParams      = "Each an old name or position (1 is the first), `...` the rest, or `name: T <- arg` (old names mean their arguments; `a else b`: the first a call sees), e.g. [\"...\", \"n: T <- x\"]. A rest one without dots (`xs: T[]`) takes them as a list."
)

func (s *Set) signatureTool() mcp.Tool {
	spec := mcp.Spec{Name: "signature", Description: signatureDescription,
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("params", mcp.Strings(signatureParams)),
			mcp.P("propagate", mcp.BooleanOrInteger("Callers with none to pass take it too, N≥1 levels up (true: 1)")),
			mcp.P("uncalled", mcp.Boolean("Callers nothing in the workspace calls take it too; false: they pass arg")),
			mcp.P("check", mcp.Boolean("Also run tests (≤90 s)")),
			mcp.P("dir", mcp.String()),
		}, "address", "params")}
	return s.refactorTool(spec, "signature", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		var params []string
		switch v := c.Args["params"].(type) {
		case []any:
			for _, x := range v {
				p, ok := x.(string)
				if !ok {
					return RefactorRequest{}, mcp.InvalidParams("params is a list of strings")
				}
				params = append(params, p)
			}
		case []string:
			params = v
		default:
			return RefactorRequest{}, mcp.InvalidParams("params is a list of strings, one parameter each ([] for none)")
		}
		if len(params) == 0 {
			params = []string{""}
		}
		levels, err := propagateLevels(c)
		if err != nil {
			return RefactorRequest{}, err
		}
		return RefactorRequest{Address: address, Params: params, Propagate: levels, KeepUncalled: !c.FlagOr("uncalled", true), Check: c.Flag("check")}, nil
	})
}

// propagateLevels is how many levels of callers signature's propagate threads a new parameter
// through: true is the direct callers, a number of 1 or more that many levels, false or absent
// none. A number below 1 is refused: 0 is false said otherwise, and a call meaning none says
// false.
func propagateLevels(c *mcp.Call) (int, error) {
	switch v := c.Args["propagate"].(type) {
	case nil:
		return 0, nil
	case bool:
		if v {
			return 1, nil
		}
		return 0, nil
	}
	n, ok := c.Int("propagate")
	if !ok || n < 1 {
		return 0, mcp.InvalidParams("propagate is true, false or a number of levels of callers, 1 or more: %v", c.Args["propagate"])
	}
	return int(min(n, math.MaxInt32)), nil
}

func (s *Set) extractInterfaceTool() mcp.Tool {
	spec := mcp.Spec{Name: "extract_interface",
		Description: "Create interface `to` from public methods of type `address`, which implements it; switches each variable, parameter, field and return type that uses only them, proves it compiles, and lists every other use with its reason, at file:line.",
		Input: mcp.ObjectOf([]mcp.Prop{
			mcp.P("address", mcp.String()),
			mcp.P("to", mcp.String()),
			mcp.P("methods", mcp.String("a,b: every overload of each; default every public one that overrides nothing")),
			mcp.P("switch", mcp.Boolean()),
			mcp.P("base_sha", mcp.String(baseSHADescription)),
			mcp.P("dir", mcp.String()),
		}, "address", "to")}
	return s.refactorTool(spec, "extract-interface", func(c *mcp.Call) (RefactorRequest, error) {
		address, err := required(c, "address")
		if err != nil {
			return RefactorRequest{}, err
		}
		to, err := required(c, "to")
		if err != nil {
			return RefactorRequest{}, err
		}
		return RefactorRequest{Address: address, To: to, Methods: c.Str("methods"), Switch: c.FlagOr("switch", true)}, nil
	})
}
