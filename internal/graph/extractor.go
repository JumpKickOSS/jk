package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
)

// An Extractor turns one file's bytes into its fragment. It must be pure: the
// same path, bytes and version give the same fragment, with no I/O and no state
// between calls, so its output can be cached by [CacheKey] and extracted on any
// goroutine. Extractors that need a whole compilation unit (a type checker) are
// not Extractors; they emit Fragments through the pack protocol.
type Extractor interface {
	// Name identifies the extractor in fragments and cache keys.
	Name() string
	// Version changes whenever the output for some input changes.
	Version() string
	// Tier is the tier of every fragment it emits.
	Tier() Tier
	// Extract reads src, the bytes of the file at the slash-separated
	// workspace-relative path. A file it cannot read yields an empty fragment,
	// not an error; an error is for a broken extractor.
	Extract(path string, src []byte) (*Fragment, error)
}

// CacheKey is the content-addressed key of an extractor's output for one file:
// the extractor's name and version, the path (ids and relative mentions depend
// on it) and the content digest.
func CacheKey(x Extractor, path, digest string) string {
	h := sha256.New()
	for _, s := range []string{"graph-fragment", x.Name(), x.Version(), x.Tier().String(), path, digest} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// Digest is the content digest a [File] records: "sha256:<hex>".
func Digest(src []byte) string {
	sum := sha256.Sum256(src)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// A Rule matches workspace-relative paths. Every set field must match.
type Rule struct {
	// Glob is matched with [path.Match] against the base name when it has no
	// '/', else against the whole path ("Dockerfile", "*.yml", ".github/workflows/*.yml").
	Glob string
	// Fold matches Glob ignoring case.
	Fold bool
	// Match, when set, must also accept the path.
	Match func(path string) bool
}

func (r Rule) matches(p string) bool {
	if r.Glob != "" {
		target, glob := p, r.Glob
		if !strings.Contains(glob, "/") {
			target = path.Base(p)
		}
		if r.Fold {
			target, glob = strings.ToLower(target), strings.ToLower(glob)
		}
		if ok, _ := path.Match(glob, target); !ok {
			return false
		}
	}
	return r.Match == nil || r.Match(p)
}

// compiled is the rule's matcher: a base-name suffix or literal compare where the glob is
// "*<literal>" or a literal (most are: "*.java", "Dockerfile"), else [Rule.matches]. Every
// refresh asks it of every file in the workspace.
func (r Rule) compiled() func(string) bool {
	const meta = `*?[\`
	g := r.Glob
	if g == "" || strings.Contains(g, "/") {
		return r.matches
	}
	if r.Fold {
		g = strings.ToLower(g)
	}
	var base func(string) bool
	switch {
	case !strings.ContainsAny(g, meta):
		if r.Fold {
			base = func(b string) bool { return strings.ToLower(b) == g }
		} else {
			base = func(b string) bool { return b == g }
		}
	case g[0] == '*' && !strings.ContainsAny(g[1:], meta):
		suf := g[1:]
		base = func(b string) bool {
			if r.Fold {
				b = strings.ToLower(b)
			}
			return strings.HasSuffix(b, suf)
		}
	default:
		return r.matches
	}
	return func(p string) bool {
		b := p
		if i := strings.LastIndexByte(p, '/'); i >= 0 {
			b = p[i+1:]
		}
		if b == "" { // path.Base of "" and of "a/" differ from the name; keep the general rule
			return r.matches(p)
		}
		return base(b) && (r.Match == nil || r.Match(p))
	}
}

// A Registry maps paths to the extractors that read them.
type Registry struct {
	entries []registryEntry
}

type registryEntry struct {
	rules []Rule
	match []func(string) bool // the rules, compiled
	x     Extractor
}

// Register adds x for paths any of rules matches. Extractors are returned in
// registration order. Registering two extractors with one name fails.
func (r *Registry) Register(x Extractor, rules ...Rule) error {
	if len(rules) == 0 {
		return fmt.Errorf("extractor %s: no rules", x.Name())
	}
	for _, e := range r.entries {
		if e.x.Name() == x.Name() {
			return fmt.Errorf("extractor %s registered twice", x.Name())
		}
	}
	for _, rule := range rules {
		if rule.Glob != "" {
			if _, err := path.Match(rule.Glob, ""); err != nil {
				return fmt.Errorf("extractor %s: glob %q: %w", x.Name(), rule.Glob, err)
			}
		}
	}
	match := make([]func(string) bool, len(rules))
	for i, rule := range rules {
		match[i] = rule.compiled()
	}
	r.entries = append(r.entries, registryEntry{rules: rules, match: match, x: x})
	return nil
}

// For is every extractor whose rules match p, in registration order.
func (r *Registry) For(p string) []Extractor {
	var out []Extractor
	for _, e := range r.entries {
		for _, m := range e.match {
			if m(p) {
				out = append(out, e.x)
				break
			}
		}
	}
	return out
}

// Fingerprint is a digest of every registered extractor's name, version and
// tier: a graph built under another fingerprint was built by other code.
func (r *Registry) Fingerprint() string {
	h := sha256.New()
	for _, e := range r.entries {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", e.x.Name(), e.x.Version(), e.x.Tier())
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// ExtractorFunc adapts a function to [Extractor].
type ExtractorFunc struct {
	ExtractorName    string
	ExtractorVersion string
	ExtractorTier    Tier
	Func             func(path string, src []byte) (*Fragment, error)
}

func (f ExtractorFunc) Name() string    { return f.ExtractorName }
func (f ExtractorFunc) Version() string { return f.ExtractorVersion }
func (f ExtractorFunc) Tier() Tier      { return f.ExtractorTier }
func (f ExtractorFunc) Extract(p string, src []byte) (*Fragment, error) {
	return f.Func(p, src)
}

// A Builder collects one file's fragment. Every fact is on file 0.
type Builder struct {
	f Fragment
	// routeText are the route mentions read off a string's text alone ([Builder.RouteText]).
	routeText []Mention
}

// NewBuilder starts the fragment of the file at path with content src, of kind
// fileKind, from extractor x.
func NewBuilder(x Extractor, path string, src []byte, fileKind string) *Builder {
	return &Builder{f: Fragment{
		Unit: path, Tier: x.Tier(), Extractor: x.Name(), Version: x.Version(),
		Files: []File{{Path: path, Digest: Digest(src), Kind: fileKind}},
	}}
}

// Path is the file's path.
func (b *Builder) Path() string { return b.f.Files[0].Path }

// Decl adds a declaration.
func (b *Builder) Decl(d Decl) { d.File = 0; b.f.Decls = append(b.f.Decls, d) }

// Ref adds a reference.
func (b *Builder) Ref(r Ref) { r.File = 0; b.f.Refs = append(b.f.Refs, r) }

// Mention adds a mention.
func (b *Builder) Mention(m Mention) { m.File = 0; b.f.Mentions = append(b.f.Mentions, m) }

// Anchor adds an anchor fact from from ("" for the file).
func (b *Builder) Anchor(from, kind, name, rel string, grade Grade, span Span) {
	b.f.Anchors = append(b.f.Anchors, AnchorFact{From: from, Kind: kind, Name: name, Rel: rel, Grade: grade, Span: span})
}

// RouteOn adds a route anchor declared on the router with key scope, which another file may mount
// under a prefix ([MountFact]).
func (b *Builder) RouteOn(scope, from, name, rel string, grade Grade, span Span) {
	b.f.Anchors = append(b.f.Anchors, AnchorFact{From: from, Kind: AnchorRoute, Name: name, Rel: rel, Grade: grade, Span: span, Scope: scope})
}

// Mount adds a mount fact.
func (b *Builder) Mount(m MountFact) { m.File = 0; b.f.Mounts = append(b.f.Mounts, m) }

// Request adds a request through a client wrapper.
func (b *Builder) Request(r RequestFact) { r.File = 0; b.f.Requests = append(b.f.Requests, r) }

// RouteText adds a request of a route read off text alone, with no call that makes it: "GET
// /orders" written whole, a table's row of a method and a path, a curl line in a document. It
// links, inferred, only to a route some file defines (as every request does), and it is dropped
// when its line holds a route fact read off the code itself (a definition, a client's request, a
// request through a client wrapper), which says more about the same text.
func (b *Builder) RouteText(from, text string, span Span) {
	b.routeText = append(b.routeText, Mention{From: from, Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: text,
		Rel: RelUses, Span: span})
}

// Build is the canonical fragment.
func (b *Builder) Build() *Fragment {
	f := b.f.Clone()
	if len(b.routeText) > 0 {
		taken := map[int]bool{}
		for _, a := range f.Anchors {
			if a.Kind == AnchorRoute {
				taken[a.Span.Line()] = true
			}
		}
		for _, m := range f.Mentions {
			if m.AnchorKind == AnchorRoute {
				taken[m.Span.Line()] = true
			}
		}
		for _, r := range f.Requests {
			taken[r.Span.Line()] = true
		}
		seen := map[Span]bool{}
		for _, m := range b.routeText {
			if !taken[m.Span.Line()] && !seen[m.Span] {
				seen[m.Span] = true
				f.Mentions = append(f.Mentions, m)
			}
		}
	}
	f.Canonicalize()
	return f
}
