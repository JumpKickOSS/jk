// Package outline holds the outline tier's extractors ([graph.Outline]): for the file types every
// repository has that are no code (YAML and JSON with Kubernetes manifests, Helm charts, compose
// files and OpenAPI documents; container build files; shell scripts; Makefiles; Markdown;
// protobuf; Terraform and HCL; GitHub Actions and GitLab CI workflows; CODEOWNERS and forge
// templates; TOML and properties), the declarations and structure of a file with their line
// ranges, and the anchors it names (images, ports, services, jobs; the environment variables and
// configuration keys internal/graph/extract/envconfig reads from the same files are left to it)
// and the files it names by path. Never a reference to a symbol.
//
// Every format is one file of this package behind one interface ([format]): a hand-written
// scanner, measured against the tree-sitter grammars of the same formats (docs/spikes/outline.md):
// 29–149 MB/s from bytes to fragment and a heap of the facts only, where the grammars parsed at
// 1–56 MB/s, held 4–90 MB of trees, and put errors into valid Makefiles, Dockerfiles, protobuf
// and TOML files.
// A scanner reads the first [MaxBytes] of a file; the rest is a gap ([graph.File.Gaps]), so an
// answer over it is not read whole. A format costs nothing in a repository without its files.
//
// SQL is the SQL harness's (packs/sql), not this package's.
package outline

import (
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Version is the version of every extractor in this package.
const Version = "1"

// MaxBytes is how much of a file a scanner reads: past it, the rest of the file is one gap.
const MaxBytes = 1 << 20

// maxDecls bounds the declarations of one file, maxKids those of one parent: past them, the
// rest are a gap (a lock file's thousand entries would bury its structure and cost the heap).
const (
	maxDecls = 2000
	maxKids  = 200
)

// Scheme is the symbol scheme of every outline declaration: "outline . . . `<path>`/<names>#".
const Scheme = "outline"

// format is one file type's scanner: what it is called, the file kind it gives, the paths it
// reads, and the reading.
type format struct {
	name  string
	kind  func(p string) string
	rules []graph.Rule
	read  func(d *doc)
}

// extractor is a format as a [graph.Extractor] of the outline tier.
type extractor struct{ f format }

func (x extractor) Name() string     { return "outline-" + x.f.name }
func (x extractor) Version() string  { return Version }
func (x extractor) Tier() graph.Tier { return graph.Outline }
func (x extractor) Extract(p string, src []byte) (*graph.Fragment, error) {
	d := newDoc(x, p, src)
	x.f.read(d)
	return d.build(), nil
}

// formats is every format, in registration order.
var formats = []format{
	yamlFormat, jsonFormat, dockerfileFormat, shellFormat, makefileFormat, markdownFormat,
	protoFormat, hclFormat, codeownersFormat, tomlFormat, propertiesFormat,
}

// Register adds every format's extractor to r.
func Register(r *graph.Registry) error {
	for _, f := range formats {
		if err := r.Register(extractor{f}, f.rules...); err != nil {
			return err
		}
	}
	return nil
}

// Extractors is every format's extractor, by format name ("yaml", "dockerfile").
func Extractors() map[string]graph.Extractor {
	out := map[string]graph.Extractor{}
	for _, f := range formats {
		out[f.name] = extractor{f}
	}
	return out
}

func kind(k string) func(string) string { return func(string) string { return k } }

func base(f func(string) bool) func(string) bool {
	return func(p string) bool { return f(path.Base(p)) }
}

// doc is one file being read: its lines (within MaxBytes) and the fragment it builds.
type doc struct {
	b     *graph.Builder
	path  string
	lines []string
	// starts are the byte offsets of the lines in the text read.
	starts []int
	ns     graph.Descriptor
	ids    map[string]int
	kids   map[string]int
	descs  map[string][]graph.Descriptor // a recorded symbol's descriptors
	decls  int
	gaps   []graph.Gap
	capped bool
	// valuesKeys counts the configuration keys a values file defined (helmValues).
	valuesKeys int
}

func newDoc(x extractor, p string, src []byte) *doc {
	k := x.f.kind(p)
	d := &doc{b: graph.NewBuilder(x, p, src, k), path: p, ns: graph.Descriptor{Kind: graph.Namespace, Name: p},
		ids: map[string]int{}, kids: map[string]int{}, descs: map[string][]graph.Descriptor{}}
	text := string(src)
	if len(text) > MaxBytes {
		cut := strings.LastIndexByte(text[:MaxBytes], '\n') + 1
		rest := text[cut:]
		n := strings.Count(text[:cut], "\n") + 1
		first, _, _ := strings.Cut(rest, "\n")
		d.gaps = append(d.gaps, graph.Gap{Line: n, Text: cutText(first, 40), Why: fmt.Sprintf("past the outline tier's %d KiB budget", MaxBytes>>10)})
		text = text[:cut]
	}
	text = strings.TrimPrefix(text, "\uFEFF")
	for off := 0; off < len(text); {
		i := strings.IndexByte(text[off:], '\n')
		line := text[off:]
		next := len(text)
		if i >= 0 {
			line, next = text[off:off+i], off+i+1
		}
		d.lines = append(d.lines, strings.TrimSuffix(line, "\r"))
		d.starts = append(d.starts, off)
		off = next
	}
	return d
}

func (d *doc) build() *graph.Fragment {
	f := d.b.Build()
	if len(d.gaps) > 0 {
		f.Files[0].Gaps = d.gaps
	}
	return f
}

// cutText is s cut to n bytes at a rune boundary, with "…" when cut.
func cutText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// decl is one declaration a format found.
type decl struct {
	parent string // the parent's symbol, "" at the top
	name   string
	kind   graph.DeclKind
	sub    string
	line   int // 1-based
	col    int // 1-based byte column of the name ("0": the line only)
	end    int // the last line of its extent (0: its own line)
	sig    string
}

// dropped is the "symbol" add returns for a declaration it did not record: its children are not
// recorded either (they would otherwise land at the top of the file).
const dropped = "\x00dropped"

// add records x and returns its symbol, or dropped: no name, a dropped parent, or the file's
// budget of declarations spent (a gap says so).
func (d *doc) add(x decl) string {
	if x.name == "" || x.line <= 0 || x.parent == dropped {
		return dropped
	}
	if d.decls >= maxDecls || d.kids[x.parent] >= maxKids {
		if !d.capped {
			why := fmt.Sprintf("more than %d declarations in the file, not outlined", maxDecls)
			if d.decls < maxDecls {
				why = fmt.Sprintf("more than %d entries at one level, not outlined", maxKids)
			}
			d.gaps = append(d.gaps, graph.Gap{Line: x.line, Text: cutText(d.line(x.line), 40), Why: why})
			d.capped = true
		}
		return dropped
	}
	d.decls++
	d.kids[x.parent]++
	name := x.name
	key := x.parent + "\x00" + name
	if n := d.ids[key]; n > 0 {
		name += "~" + strconv.Itoa(n+1)
	}
	d.ids[key]++
	descs := []graph.Descriptor{d.ns}
	if x.parent != "" {
		descs = slices.Clone(d.descs[x.parent])
	}
	descs = append(descs, graph.Descriptor{Kind: graph.Type, Name: name})
	sym := graph.Symbol{Scheme: Scheme, Descriptors: descs}.String()
	d.descs[sym] = descs
	sp := graph.LineSpan(x.line)
	if x.col > 0 {
		sp = graph.SpanOn(x.line, x.col, x.col+len(x.name))
	}
	end := max(x.end, x.line)
	ext := graph.Span{Start: graph.Pos{Line: x.line, Col: 1}, End: graph.Pos{Line: end, Col: len(d.line(end)) + 1}}
	d.b.Decl(graph.Decl{Symbol: sym, Kind: x.kind, Subkind: x.sub, Name: x.name, Span: sp, Extent: ext,
		Parent: x.parent, Signature: cutText(x.sig, 160)})
	return sym
}

// line is line n's text ("" past the end).
func (d *doc) line(n int) string {
	if n < 1 || n > len(d.lines) {
		return ""
	}
	return d.lines[n-1]
}

// anchor records that the file defines or uses (rel) anchor name of kind, declared, at the
// 1-based byte column col of line n (0: the line), from the declaration from ("" the file).
func (d *doc) anchor(from, kind, name, rel string, n, col int) {
	name = strings.TrimSpace(name)
	if name == "" || n <= 0 {
		return
	}
	from = d.from(from)
	d.b.Anchor(from, kind, name, rel, graph.Declared, d.span(n, col, len(name)))
}

// envMention records a name that may read environment variable name: it links only to a
// variable some file sets or reads.
func (d *doc) envMention(from, name string, n, col int) {
	from = d.from(from)
	d.b.Mention(graph.Mention{From: from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: name, Span: d.span(n, col, len(name))})
}

// file records that the file names the file at p: relative to its own directory, or to the root
// with a leading "/". It links only to a file the graph holds.
func (d *doc) file(from, p string, n, col int) {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" || strings.ContainsAny(p, "*?[]{}$<>|\"'`") || strings.Contains(p, "://") {
		return
	}
	from = d.from(from)
	d.b.Mention(graph.Mention{From: from, Kind: graph.MentionFile, Text: p, Span: d.span(n, col, len(p))})
}

// from is a fact's holder: the file itself in place of a declaration not recorded.
func (d *doc) from(sym string) string {
	if sym == dropped {
		return ""
	}
	return sym
}

func (d *doc) span(n, col, width int) graph.Span {
	if col <= 0 {
		return graph.LineSpan(n)
	}
	return graph.SpanOn(n, col, col+width)
}

// col is the 1-based byte column of sub in line n, searching from byte from (0 when absent).
func (d *doc) col(n int, sub string, from int) int {
	l := d.line(n)
	if from > len(l) || sub == "" {
		return 0
	}
	if i := strings.Index(l[from:], sub); i >= 0 {
		return from + i + 1
	}
	return 0
}

// indentOf is the count of leading spaces and tabs of s.
func indentOf(s string) int { return len(s) - len(strings.TrimLeft(s, " \t")) }

// unquote drops one pair of matching quotes around s.
func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}
