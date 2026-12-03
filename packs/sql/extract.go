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
var extractorVersion = "2+" + pgwasm.ModuleSum()[:12]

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
// (alters), removes or renames away (drops) and names as a foreign key's target (uses). Exact
// facts are declared; the floor's are inferred. A file that undoes a migration defines
// nothing: what it names, it alters.
func (x *Extractor) Extract(p string, src []byte) (*graph.Fragment, error) {
	b := graph.NewBuilder(x, p, src, "sql")
	text := string(src)
	lines := lineStarts(text)
	undo := Undoes(p)
	in := newInterp(&catalog.Catalog{}, true)
	type key struct {
		rel, kind, name string
		at              int
	}
	seen := map[key]bool{}
	in.effects = func(e Effect) {
		rel := e.Rel
		if undo && (rel == graph.RelDefines || rel == graph.RelDrops) {
			rel = RelAlters
		}
		k := key{rel, e.Kind, e.Name, e.At}
		if seen[k] {
			return
		}
		seen[k] = true
		grade := graph.Declared
		if e.floor {
			grade = graph.Inferred
		}
		b.Anchor("", e.Kind, e.Name, rel, grade, spanAt(text, lines, e.At, e.Len))
	}
	readInto(context.Background(), x.parse(), in, p, text, func(outcome, Stmt, string) {})
	f := b.Build()
	f.Files[0].Order = Order(p)
	return f, nil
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
