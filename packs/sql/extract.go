// Package sqlpack is the SQL harness: SQL files read into the code graph (tables and columns
// as the graph's table: and column: anchors) and static mode (a catalog built by applying
// migrations in order). PostgreSQL is parsed exactly by its own parser compiled to WebAssembly
// (pgwasm); a statement it rejects, and a file in another dialect, is read by a token floor
// whose facts are leads (inferred) and counted as not followed.
//
// It is built into jkd and costs nothing until a workspace has a .sql file: the extractor is a
// path rule, and the parser is decompressed and compiled on the first statement.
package sqlpack

import (
	"context"
	"sort"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/packs/sql/catalog"
	"jumpkick.build/jk/packs/sql/pgwasm"
)

// Options configure the harness in a process.
type Options struct {
	// CacheDir holds the parser's compiled code across processes ("" compiles in each).
	CacheDir string
}

var (
	parsersMu sync.Mutex
	parsers   = map[string]*pgwasm.Parser{}
)

// SharedParser is the process's parser for a cache directory: one compiled module however
// many registries (workspaces) read SQL.
func SharedParser(cacheDir string) *pgwasm.Parser {
	parsersMu.Lock()
	defer parsersMu.Unlock()
	p := parsers[cacheDir]
	if p == nil {
		p = pgwasm.New(pgwasm.Config{CacheDir: cacheDir})
		parsers[cacheDir] = p
	}
	return p
}

// Register adds the SQL extractor to r for *.sql files.
func Register(r *graph.Registry, o Options) error {
	return r.Register(&Extractor{cacheDir: o.CacheDir}, graph.Rule{Glob: "*.sql", Fold: true})
}

// Registrar is Register with o, in the form a host's extractor hook takes.
func Registrar(o Options) func(*graph.Registry) error {
	return func(r *graph.Registry) error { return Register(r, o) }
}

// Extractor reads one SQL file into its fragment: each statement split, parsed and folded
// alone (a table altered here but created in another file is assumed to exist).
type Extractor struct {
	cacheDir string
	parser   *pgwasm.Parser // set in tests; else the shared one, made on first use
}

// Version changes with the parser module and with what this package emits.
var extractorVersion = "6+" + pgwasm.ModuleSum()[:12]

func (x *Extractor) Name() string     { return "sql" }
func (x *Extractor) Version() string  { return extractorVersion }
func (x *Extractor) Tier() graph.Tier { return graph.Syntactic }

func (x *Extractor) parse() *pgwasm.Parser {
	if x.parser != nil {
		return x.parser
	}
	return SharedParser(x.cacheDir)
}

// Extract emits, per statement, the tables and columns it creates (defines), changes
// (alters), removes or renames away (drops) and names in a query or as a foreign key's target (uses; in a migration a query's are alters: it
// ran once, and a later rename is no reason to change it). Exact
// facts are declared; the floor's are inferred. A file that undoes a migration defines
// nothing: what it names, it alters. The file's place in its series of migrations is its
// order, and each statement it could not follow is a gap: the file is not read whole.
func (x *Extractor) Extract(p string, src []byte) (*graph.Fragment, error) {
	b := graph.NewBuilder(x, p, src, "sql")
	text := string(src)
	lines := lineStarts(text)
	undo := Undoes(p)
	in := newInterp(&catalog.Catalog{}, true)
	in.once = undo || Order(p) != "" && !repeats(p)
	type key struct {
		rel, kind, name, from string
		at                    int
	}
	seen := map[key]bool{}
	declared := map[string]bool{}
	in.effects = func(e Effect) {
		if e.Sym != nil {
			// An undo file declares and drops no key, index or enum.
			if undo {
				return
			}
			sp := spanAt(text, lines, e.At, e.Len)
			switch {
			case e.Rel == graph.RelDrops:
				b.Ref(graph.Ref{To: e.Sym.ID, Rel: graph.RelDrops, Span: sp})
			case !declared[e.Sym.ID]:
				declared[e.Sym.ID] = true
				b.Decl(graph.Decl{Symbol: e.Sym.ID, Kind: e.Sym.Kind, Subkind: e.Sym.Subkind, Name: e.Sym.Name,
					Span: sp, Extent: sp, Parent: e.Sym.Parent, Signature: e.Sym.Signature})
			}
			return
		}
		rel := e.Rel
		from := e.From
		if undo {
			from = ""
			if rel == graph.RelDefines || rel == graph.RelDrops {
				rel = RelAlters
			}
		}
		if e.lead && in.once {
			rel = RelAlters
		}
		k := key{rel, e.Kind, e.Name, from, e.At}
		if seen[k] {
			return
		}
		seen[k] = true
		if e.lead {
			b.Mention(graph.Mention{Kind: graph.MentionAnchor, AnchorKind: e.Kind, Text: e.Name, Rel: rel, Span: spanAt(text, lines, e.At, e.Len)})
			return
		}
		grade := graph.Declared
		if e.floor {
			grade = graph.Inferred
		}
		b.Anchor(from, e.Kind, e.Name, rel, grade, spanAt(text, lines, e.At, e.Len))
	}
	gaps := newGapList(Sniff(text))
	readInto(context.Background(), x.parse(), in, p, text, func(o outcome, st Stmt, why string) {
		if o == refused {
			gaps.add(st, why)
		}
	})
	f := b.Build()
	f.Files[0].Order = Order(p)
	f.Files[0].Gaps = gaps.list()
	return f, nil
}

// maxGaps is how many statements not followed a file names; the rest are counted in one more.
const maxGaps = 100

// gapList collects the statements of one file the interpreter could not follow, as the graph
// keeps them ([graph.File.Gaps]): each with its line, its first words and why. A file in another
// dialect is one gap (every statement, the floor's leads), not one per statement.
type gapList struct {
	dialect string
	foreign int // statements of a file in another dialect
	gaps    []graph.Gap
	more    int
	last    int // the line of the last statement counted in more
}

func newGapList(dialect string) *gapList { return &gapList{dialect: dialect} }

func (g *gapList) add(st Stmt, why string) {
	switch {
	case g.dialect != DialectPostgres:
		g.foreign++
	case len(g.gaps) < maxGaps:
		g.gaps = append(g.gaps, graph.Gap{Line: max(st.Line, 1), Text: firstWords(st.Text), Why: why})
	default:
		g.more++
		g.last = st.Line
	}
}

func (g *gapList) list() []graph.Gap {
	out := g.gaps
	if g.foreign > 0 {
		out = append([]graph.Gap{{Line: 1, Text: count(g.foreign, "statement") + " (the whole file)",
			Why: g.dialect + " SQL: no exact parser for it in jkd, so the token floor read tables and columns only (inferred)"}}, out...)
	}
	if g.more > 0 {
		out = append(out, graph.Gap{Line: max(g.last, 1), Text: count(g.more, "more statement"), Why: "not followed either (the first " + itoa(maxGaps) + " are named)"})
	}
	return out
}

// firstWords are a statement's first words, on one line and cut to about 60 bytes.
func firstWords(text string) string {
	w := strings.Fields(text)
	var b strings.Builder
	for _, f := range w {
		if b.Len() > 0 && b.Len()+1+len(f) > 60 {
			b.WriteString(" …")
			break
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		if len(f) > 60 {
			cut := 57
			for cut > 0 && f[cut]&0xC0 == 0x80 {
				cut--
			}
			b.WriteString(f[:cut] + "…")
			break
		}
		b.WriteString(f)
	}
	return b.String()
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return itoa(n) + " " + noun + "s"
}

// lineStarts are the byte offsets where each line of text starts.
func lineStarts(text string) []int {
	out := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			out = append(out, i+1)
		}
	}
	return out
}

// spanAt is the span of n bytes at offset at, or with n == 0 the line holding at.
func spanAt(text string, lines []int, at, n int) graph.Span {
	if at < 0 || at > len(text) {
		return graph.Span{}
	}
	l := sort.Search(len(lines), func(i int) bool { return lines[i] > at }) // first line after
	if n == 0 {
		return graph.LineSpan(l)
	}
	start := at - lines[l-1]
	return graph.SpanOn(l, start+1, start+1+n)
}
