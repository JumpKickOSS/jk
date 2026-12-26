package graph

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// A Fragment is what one extractor found in one file, or in one compilation
// unit of several files: declarations, references whose target it could name,
// mentions only the whole graph can resolve, and anchors. It is a pure function
// of the inputs it lists (see [File.Digest]) and the extractor's version, so it
// is stored in the content-addressed cache and sent over the pack protocol as
// is. Its JSON form is described by fragment.schema.json.
type Fragment struct {
	// Unit names what the fragment covers: a workspace-relative path for a
	// per-file fragment, a pack-chosen key ("core/src/main") for a unit.
	Unit string
	// Tier is the kind of source; it sets the default grade of Refs and decides
	// which facts win when two tiers describe one file.
	Tier Tier
	// Extractor and Version name what produced the fragment.
	Extractor string
	Version   string
	// Files lists every file the facts are on; facts point into it by index.
	Files    []File
	Decls    []Decl
	Refs     []Ref
	Mentions []Mention
	Anchors  []AnchorFact
	Mounts   []MountFact
	Requests []RequestFact
}

// File is one file a fragment describes.
type File struct {
	// Path is slash-separated and workspace-relative.
	Path string
	// Digest is the content digest the facts were read from ("sha256:<hex>");
	// empty when not known. An exact fragment whose digest differs from the
	// syntactic fragment's for the same file is stale and is not used.
	Digest string
	// Kind is an open word for the file ("code", "document", "config", "env").
	Kind string
	// Partial says the extractor stopped before it read the whole file (a
	// parse deadline, a work limit) or could not read all of it (a syntax
	// error): the facts are what it found, not all there are, and an answer
	// over this file cannot call itself complete. The fragment is as final as a whole one unless
	// Stopped says otherwise: the same bytes read again give the same facts.
	Partial bool
	// Stopped says what stopped the extractor before the end of the file was a limit it was
	// given (its parse time, memory or work), not the file's content: a run under no limit would
	// read more. Stopped implies Partial. Answers name such files (their facts are missing, not
	// absent), and a later refresh reads them again.
	Stopped bool
	// Order places the file in a series of files that apply in turn (migrations), as
	// "<series>\x00<place>": places of one series compare as strings, the later file's greater.
	// A definition such a file makes stands only until a later file of its series drops it
	// ([Graph.AnchorHistory]). Empty for a file in no series.
	Order string
	// Gaps are the parts of the file the extractor read to the end but could not follow (a
	// statement it does not interpret): its facts there may be missing, so the file is not read
	// whole ([Node.Partial]) as with Partial, and the fragment is final.
	Gaps []Gap
}

// Gap is one part of a file its extractor could not follow.
type Gap struct {
	// Line is the 1-based line it starts on.
	Line int `json:"line"`
	// Text is how it starts (its first words, cut short).
	Text string `json:"text"`
	// Why is why it was not followed ("a DO block", "a syntax error: …").
	Why string `json:"why"`
}

// Decl is one declaration.
type Decl struct {
	// Symbol is the declared symbol's id ([Symbol.String]).
	Symbol string
	// Kind is a shared kind ([SharedKinds]); Subkind the pack's finer word.
	Kind    DeclKind
	Subkind string
	// Name is the name as written at Span.
	Name       string
	Visibility string
	File       int
	// Span is the declared name's span; Extent the whole declaration's.
	Span   Span
	Extent Span
	// Parent is the enclosing declaration's symbol, "" at the top of a file.
	Parent string
	// Signature is a one-line, language-specific header for display.
	Signature string
	// Doc is the doc comment's first sentence.
	Doc string
	// Tags are open words (modifiers, annotation names), sorted.
	Tags []string
	// Partial: uses of it may be missing from any facts, exact ones too, because the compiler they
	// are read after leaves no trace of them (a function copied into its callers). No answer about
	// it is complete ([Node.Partial]).
	Partial bool
}

// Ref is a reference whose target the extractor named itself.
type Ref struct {
	// From is the enclosing declaration's symbol, "" for the file itself.
	From string
	// To is the target symbol's id; it need not be declared in the workspace (a
	// library symbol becomes a node without a declaration).
	To   string
	Rel  string
	File int
	Span Span
	// Grade is 0 for the tier's default ([Tier.DefaultGrade]).
	Grade   Grade
	Context string
}

// MentionKind says how the linker resolves a mention's text.
type MentionKind string

const (
	// MentionName is a bare name ("OrderService"), matched to declarations of exactly
	// that name the file may write: a private one only in its own file, a package's only in its
	// namespace, unless the mention is Hidden. A unique match is inferred, several are ambiguous;
	// one of another package (module) the file imports nothing of is ambiguous too. A Unique
	// mention's several candidates are first narrowed (to callables for a call,
	// then to the file's own and imported namespaces); one left is inferred, up
	// to [MaxUniqueAmbiguous] ambiguous, and with none in those namespaces or
	// more than that it links to none.
	MentionName MentionKind = "name"
	// MentionQualified is a qualified name ("com.acme.Shop"), matched to
	// [Symbol.Qualified]: one match takes the tier's grade.
	MentionQualified MentionKind = "qualified"
	// MentionMember is "<qualified owner>#<member>": found on the owner, else on
	// the nearest supertype declaring it (6 hops), the Disambiguator picking an
	// overload. One match takes the tier's grade; several overloads are ambiguous.
	MentionMember MentionKind = "member"
	// MentionFile is a path relative to the mentioning file's directory, or to
	// the root with a leading '/'; the tier's grade.
	MentionFile MentionKind = "file"
	// MentionModule is a workspace-relative path tried with each of Suffixes
	// ("" first); the tier's grade.
	MentionModule MentionKind = "module"
	// MentionAnchor is a name of an AnchorKind, linked only to an anchor some
	// file defines or uses, inferred: a config key or "prefix.*" (25 at most), an
	// env variable, a port, a table, a column ("col@t1,t2": ambiguous when more
	// than one table has it), a route request ("GET /orders/42": the routes it
	// fits with the most literal segments; declared when Literal and the route's
	// own method and template).
	MentionAnchor MentionKind = "anchor"
)

// Mention is a reference the extractor saw but cannot resolve alone.
type Mention struct {
	From string
	Kind MentionKind
	Text string
	// Rel is the edge's relation; "" for the kind's usual one (import for a
	// module, call for a member, uses for an anchor, reference otherwise).
	Rel     string
	File    int
	Span    Span
	Context string
	// Scheme limits name, qualified and member matches to one scheme.
	Scheme string
	// DeclKinds limits name and qualified matches to these kinds.
	DeclKinds     []DeclKind
	Disambiguator string
	AnchorKind    string
	Suffixes      []string
	Unique        bool
	Literal       bool
	// Hidden says a name mention may name a declaration its own visibility hides from the file: a
	// template's expression, or a call a language resolves at run time without looking at it.
	Hidden bool
}

// RequestFact is a route request passed to a client wrapper another file may define
// ([MountFact] with Client): Text is the request as a route mention writes it ("GET /orders",
// "*" for a method the call does not name), its path the argument the wrapper keyed Scope puts
// under its prefix, its method the wrapper's when it fixes one. [Mounts.Apply] turns it into a
// route mention, inferred; one no client wrapper resolves is no lead and links nothing.
type RequestFact struct {
	From  string
	Text  string
	Scope string
	File  int
	Span  Span
}

// AnchorFact is an anchor a file or symbol defines, uses or drops, graded by
// the extractor.
type AnchorFact struct {
	From string
	Kind string
	// Name is the name as written; the anchor id is its [AnchorKey].
	Name  string
	Rel   string
	Grade Grade
	File  int
	Span  Span
	// Scope is, for a route, the key of the router it is declared on when another file may mount
	// that router under a prefix ([MountFact]); "" for none.
	Scope string
}

// MountFact says the router with key Scope serves its routes under Prefix on the router with key
// Under ("" for one served as it is): a router another file mounts (Express's app.use("/api",
// router), chi's Mount, a group handed to another package's function, Spring's context path). A
// key is any string the two files spell alike. Unknown says the prefix is computed: the routes
// keep their own paths, inferred. A Fallback mount applies only while no other names Scope.
// [Mounts] resolves them.
//
// With Client, it is a client wrapper instead: a function whose argument at key Scope (a
// function's key and the argument's place) is a request's path, which it puts under Prefix (a URL
// as clientPath reads it: "\x00/api" for a computed base and "/api") with Method ("" for the
// caller's), or hands on to the wrapper keyed Under with Prefix before it. Unknown says the
// prefix is computed past its start: the requests passed to it are not read.
type MountFact struct {
	Scope    string
	Prefix   string
	Under    string
	Unknown  bool
	Fallback bool
	Client   bool
	Method   string
	File     int
	Span     Span
}

// DefaultRel is a mention kind's usual relation.
func (k MentionKind) DefaultRel() string {
	switch k {
	case MentionModule:
		return RelImport
	case MentionMember:
		return RelCall
	case MentionAnchor:
		return RelUses
	}
	return RelReference
}

func (m Mention) rel() string {
	if m.Rel != "" {
		return m.Rel
	}
	return m.Kind.DefaultRel()
}

// checkedSyms is the sets Validate notes the symbols it checked in.
var checkedSyms = sync.Pool{New: func() any { return map[string]struct{}{} }}

// Validate reports the first structural error: a bad tier, a file index out of
// range, a symbol that does not parse, a span that runs backwards, an anchor
// kind that is not one.
func (f *Fragment) Validate() error {
	if f.Tier != Syntactic && f.Tier != Exact && f.Tier != Outline {
		return fmt.Errorf("fragment %q: tier %v", f.Unit, f.Tier)
	}
	if len(f.Files) == 0 {
		return fmt.Errorf("fragment %q: no files", f.Unit)
	}
	seen := map[string]bool{}
	for _, file := range f.Files {
		if file.Path == "" || strings.HasPrefix(file.Path, "/") || strings.Contains(file.Path, "\\") {
			return fmt.Errorf("fragment %q: path %q is not slash-separated and relative", f.Unit, file.Path)
		}
		if seen[file.Path] {
			return fmt.Errorf("fragment %q: file %q listed twice", f.Unit, file.Path)
		}
		seen[file.Path] = true
	}
	inRange := func(i int) error {
		if i < 0 || i >= len(f.Files) {
			return fmt.Errorf("fragment %q: file index %d out of range", f.Unit, i)
		}
		return nil
	}
	// A fragment names most symbols many times: each is checked once. The set is pooled and
	// cleared after (it holds the fragment's strings): checking allocates nothing.
	checked := checkedSyms.Get().(map[string]struct{})
	defer func() {
		clear(checked)
		checkedSyms.Put(checked)
	}()
	sym := func(s string, optional bool) error {
		if s == "" && optional {
			return nil
		}
		if _, ok := checked[s]; ok {
			return nil
		}
		if err := checkSymbol(s); err != nil {
			return fmt.Errorf("fragment %q: %w", f.Unit, err)
		}
		checked[s] = struct{}{}
		return nil
	}
	for _, d := range f.Decls {
		if err := errors.Join(inRange(d.File), sym(d.Symbol, false), sym(d.Parent, true), d.Span.Validate(), d.Extent.Validate()); err != nil {
			return err
		}
		if d.Kind == "" {
			return fmt.Errorf("fragment %q: declaration %s has no kind", f.Unit, d.Symbol)
		}
	}
	for _, r := range f.Refs {
		if err := errors.Join(inRange(r.File), sym(r.From, true), sym(r.To, false), r.Span.Validate()); err != nil {
			return err
		}
		if r.Rel == "" {
			return fmt.Errorf("fragment %q: reference to %s has no relation", f.Unit, r.To)
		}
		if r.Grade != 0 && !r.Grade.Valid() {
			return fmt.Errorf("fragment %q: reference to %s has %v", f.Unit, r.To, r.Grade)
		}
	}
	for _, m := range f.Mentions {
		if err := errors.Join(inRange(m.File), sym(m.From, true), m.Span.Validate()); err != nil {
			return err
		}
		switch m.Kind {
		case MentionName, MentionQualified, MentionMember, MentionFile, MentionModule:
		case MentionAnchor:
			if !validAnchorKind(m.AnchorKind) {
				return fmt.Errorf("fragment %q: mention %q: anchor kind %q", f.Unit, m.Text, m.AnchorKind)
			}
		default:
			return fmt.Errorf("fragment %q: mention %q: kind %q", f.Unit, m.Text, m.Kind)
		}
		if m.Text == "" {
			return fmt.Errorf("fragment %q: empty %s mention", f.Unit, m.Kind)
		}
	}
	for _, a := range f.Anchors {
		if err := errors.Join(inRange(a.File), sym(a.From, true), a.Span.Validate()); err != nil {
			return err
		}
		if !validAnchorKind(a.Kind) || strings.TrimSpace(a.Name) == "" || a.Rel == "" || !a.Grade.Valid() {
			return fmt.Errorf("fragment %q: anchor %s:%q needs a kind, a name, a relation and a grade", f.Unit, a.Kind, a.Name)
		}
	}
	for _, m := range f.Mounts {
		if err := errors.Join(inRange(m.File), m.Span.Validate()); err != nil {
			return err
		}
		if m.Scope == "" || m.Scope == m.Under {
			return fmt.Errorf("fragment %q: mount at %q needs a key, other than the one it is under", f.Unit, m.Prefix)
		}
	}
	for _, r := range f.Requests {
		if err := errors.Join(inRange(r.File), sym(r.From, true), r.Span.Validate()); err != nil {
			return err
		}
		if r.Scope == "" || strings.TrimSpace(r.Text) == "" {
			return fmt.Errorf("fragment %q: request %q needs a text and the key of its client", f.Unit, r.Text)
		}
	}
	return nil
}

// Canonicalize puts f in its one canonical order: files by path (indices
// remapped), every list sorted, exact duplicates removed. Two fragments with
// the same facts encode to the same bytes after it.
func (f *Fragment) Canonicalize() {
	order := make([]int, len(f.Files))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(f.Files[a].Path, f.Files[b].Path) })
	remap := make([]int, len(f.Files))
	files := make([]File, len(f.Files))
	for to, from := range order {
		remap[from] = to
		files[to] = f.Files[from]
	}
	f.Files = files
	at := func(i int) int {
		if i >= 0 && i < len(remap) {
			return remap[i]
		}
		return i
	}
	for i := range f.Decls {
		d := &f.Decls[i]
		d.File = at(d.File)
		d.Tags = sortedSet(d.Tags)
	}
	for i := range f.Refs {
		f.Refs[i].File = at(f.Refs[i].File)
	}
	for i := range f.Mentions {
		m := &f.Mentions[i]
		m.File = at(m.File)
		m.DeclKinds = sortedSet(m.DeclKinds)
	}
	for i := range f.Anchors {
		f.Anchors[i].File = at(f.Anchors[i].File)
	}
	for i := range f.Mounts {
		f.Mounts[i].File = at(f.Mounts[i].File)
	}
	for i := range f.Requests {
		f.Requests[i].File = at(f.Requests[i].File)
	}
	f.Decls = sortDedupe(f.Decls, cmpDecl, func(a, b Decl) bool {
		return cmpDecl(a, b) == 0 && a.Doc == b.Doc && a.Signature == b.Signature && slices.Equal(a.Tags, b.Tags)
	})
	f.Refs = sortDedupe(f.Refs, cmpRef, func(a, b Ref) bool { return a == b })
	f.Mentions = sortDedupe(f.Mentions, cmpMention, func(a, b Mention) bool { return cmpMention(a, b) == 0 })
	f.Anchors = sortDedupe(f.Anchors, cmpAnchor, func(a, b AnchorFact) bool { return a == b })
	f.Mounts = sortDedupe(f.Mounts, cmpMount, func(a, b MountFact) bool { return a == b })
	f.Requests = sortDedupe(f.Requests, cmpRequest, func(a, b RequestFact) bool { return a == b })
}

func sortedSet[T cmp.Ordered](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	slices.Sort(s)
	return slices.Compact(s)
}

func sortDedupe[T any](s []T, c func(a, b T) int, eq func(a, b T) bool) []T {
	if len(s) == 0 {
		return nil
	}
	slices.SortStableFunc(s, c)
	return slices.CompactFunc(s, eq)
}

func cmpSpan(a, b Span) int {
	return cmp.Or(cmp.Compare(a.Start.Line, b.Start.Line), cmp.Compare(a.Start.Col, b.Start.Col),
		cmp.Compare(a.End.Line, b.End.Line), cmp.Compare(a.End.Col, b.End.Col))
}

func cmpDecl(a, b Decl) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.Symbol, b.Symbol),
		strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.Subkind, b.Subkind),
		strings.Compare(a.Name, b.Name), strings.Compare(a.Visibility, b.Visibility),
		cmpSpan(a.Extent, b.Extent), strings.Compare(a.Parent, b.Parent),
		strings.Compare(a.Signature, b.Signature), strings.Compare(a.Doc, b.Doc),
		slices.Compare(a.Tags, b.Tags), cmpBool(a.Partial, b.Partial))
}

func cmpRef(a, b Ref) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.From, b.From),
		strings.Compare(a.To, b.To), strings.Compare(a.Rel, b.Rel), cmp.Compare(a.Grade, b.Grade),
		strings.Compare(a.Context, b.Context))
}

func cmpMention(a, b Mention) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.From, b.From),
		strings.Compare(string(a.Kind), string(b.Kind)), strings.Compare(a.AnchorKind, b.AnchorKind),
		strings.Compare(a.Text, b.Text), strings.Compare(a.Rel, b.Rel), strings.Compare(a.Context, b.Context),
		strings.Compare(a.Scheme, b.Scheme), slices.Compare(a.DeclKinds, b.DeclKinds),
		strings.Compare(a.Disambiguator, b.Disambiguator), slices.Compare(a.Suffixes, b.Suffixes),
		cmpBool(a.Unique, b.Unique), cmpBool(a.Literal, b.Literal), cmpBool(a.Hidden, b.Hidden))
}

func cmpRequest(a, b RequestFact) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.From, b.From),
		strings.Compare(a.Text, b.Text), strings.Compare(a.Scope, b.Scope))
}

func cmpAnchor(a, b AnchorFact) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.From, b.From),
		strings.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name), strings.Compare(a.Rel, b.Rel),
		cmp.Compare(a.Grade, b.Grade), strings.Compare(a.Scope, b.Scope))
}

func cmpMount(a, b MountFact) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmpSpan(a.Span, b.Span), strings.Compare(a.Scope, b.Scope),
		strings.Compare(a.Prefix, b.Prefix), strings.Compare(a.Under, b.Under), cmpBool(a.Unknown, b.Unknown),
		cmpBool(a.Fallback, b.Fallback), cmpBool(a.Client, b.Client), strings.Compare(a.Method, b.Method))
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

// The JSON form. Symbol ids are written once, in "symbols", and referred to
// by index; "file" is an index into "files" and is left out when 0; a span is
// [line] (line only), [line, col, endCol] (one line) or
// [line, col, endLine, endCol]; columns are 1-based UTF-8 byte columns.

type wireFragment struct {
	Unit      string        `json:"unit"`
	Tier      Tier          `json:"tier"`
	Extractor string        `json:"extractor"`
	Version   string        `json:"version"`
	Files     []wireFile    `json:"files"`
	Symbols   []string      `json:"symbols,omitempty"`
	Decls     []wireDecl    `json:"decls,omitempty"`
	Refs      []wireRef     `json:"refs,omitempty"`
	Mentions  []wireMention `json:"mentions,omitempty"`
	Anchors   []wireAnchor  `json:"anchors,omitempty"`
	Mounts    []wireMount   `json:"mounts,omitempty"`
	Requests  []wireRequest `json:"requests,omitempty"`
}

type wireRequest struct {
	From  *int   `json:"from,omitempty"`
	Text  string `json:"text"`
	Scope string `json:"scope"`
	File  int    `json:"file,omitzero"`
	Span  Span   `json:"span,omitzero"`
}

type wireMount struct {
	Scope    string `json:"scope"`
	Prefix   string `json:"prefix,omitempty"`
	Under    string `json:"under,omitempty"`
	Unknown  bool   `json:"unknown,omitempty"`
	Fallback bool   `json:"fallback,omitempty"`
	Client   bool   `json:"client,omitempty"`
	Method   string `json:"method,omitempty"`
	File     int    `json:"file,omitzero"`
	Span     Span   `json:"span,omitzero"`
}

type wireFile struct {
	Path    string `json:"path"`
	Digest  string `json:"digest,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Partial bool   `json:"partial,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	Order   string `json:"order,omitempty"`
	Gaps    []Gap  `json:"gaps,omitempty"`
}

type wireDecl struct {
	Sym       int      `json:"sym"`
	Kind      DeclKind `json:"kind"`
	Sub       string   `json:"sub,omitempty"`
	Name      string   `json:"name"`
	Vis       string   `json:"vis,omitempty"`
	File      int      `json:"file,omitzero"`
	Span      Span     `json:"span,omitzero"`
	Extent    Span     `json:"extent,omitzero"`
	Parent    *int     `json:"parent,omitempty"`
	Signature string   `json:"sig,omitempty"`
	Doc       string   `json:"doc,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Partial   bool     `json:"partial,omitempty"`
}

type wireRef struct {
	From    *int   `json:"from,omitempty"`
	To      int    `json:"to"`
	Rel     string `json:"rel"`
	File    int    `json:"file,omitzero"`
	Span    Span   `json:"span,omitzero"`
	Grade   Grade  `json:"grade,omitzero"`
	Context string `json:"ctx,omitempty"`
}

type wireMention struct {
	From          *int        `json:"from,omitempty"`
	Kind          MentionKind `json:"kind"`
	AnchorKind    string      `json:"anchor,omitempty"`
	Text          string      `json:"text"`
	Rel           string      `json:"rel,omitempty"`
	File          int         `json:"file,omitzero"`
	Span          Span        `json:"span,omitzero"`
	Context       string      `json:"ctx,omitempty"`
	Scheme        string      `json:"scheme,omitempty"`
	DeclKinds     []DeclKind  `json:"kinds,omitempty"`
	Disambiguator string      `json:"dis,omitempty"`
	Suffixes      []string    `json:"suffixes,omitempty"`
	Unique        bool        `json:"unique,omitempty"`
	Hidden        bool        `json:"hidden,omitempty"`
	Literal       bool        `json:"literal,omitempty"`
}

type wireAnchor struct {
	From  *int   `json:"from,omitempty"`
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Rel   string `json:"rel"`
	Grade Grade  `json:"grade"`
	File  int    `json:"file,omitzero"`
	Span  Span   `json:"span,omitzero"`
	Scope string `json:"scope,omitempty"`
}

// MarshalJSON writes the canonical JSON form of a copy of f: the receiver is
// not reordered.
func (f *Fragment) MarshalJSON() ([]byte, error) {
	c := f.Clone()
	c.Canonicalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	w := wireFragment{Unit: c.Unit, Tier: c.Tier, Extractor: c.Extractor, Version: c.Version}
	index := map[string]int{}
	of := func(s string) int {
		i, ok := index[s]
		if !ok {
			i = len(w.Symbols)
			index[s] = i
			w.Symbols = append(w.Symbols, s)
		}
		return i
	}
	opt := func(s string) *int {
		if s == "" {
			return nil
		}
		i := of(s)
		return &i
	}
	for _, file := range c.Files {
		w.Files = append(w.Files, wireFile(file))
	}
	for _, d := range c.Decls {
		w.Decls = append(w.Decls, wireDecl{Sym: of(d.Symbol), Kind: d.Kind, Sub: d.Subkind, Name: d.Name,
			Vis: d.Visibility, File: d.File, Span: d.Span, Extent: d.Extent, Parent: opt(d.Parent),
			Signature: d.Signature, Doc: d.Doc, Tags: d.Tags, Partial: d.Partial})
	}
	for _, r := range c.Refs {
		w.Refs = append(w.Refs, wireRef{From: opt(r.From), To: of(r.To), Rel: r.Rel, File: r.File,
			Span: r.Span, Grade: r.Grade, Context: r.Context})
	}
	for _, m := range c.Mentions {
		w.Mentions = append(w.Mentions, wireMention{From: opt(m.From), Kind: m.Kind, AnchorKind: m.AnchorKind,
			Text: m.Text, Rel: m.Rel, File: m.File, Span: m.Span, Context: m.Context, Scheme: m.Scheme,
			DeclKinds: m.DeclKinds, Disambiguator: m.Disambiguator, Suffixes: m.Suffixes,
			Unique: m.Unique, Literal: m.Literal, Hidden: m.Hidden})
	}
	for _, a := range c.Anchors {
		w.Anchors = append(w.Anchors, wireAnchor{From: opt(a.From), Kind: a.Kind, Name: a.Name, Rel: a.Rel,
			Grade: a.Grade, File: a.File, Span: a.Span, Scope: a.Scope})
	}
	for _, m := range c.Mounts {
		w.Mounts = append(w.Mounts, wireMount(m))
	}
	for _, r := range c.Requests {
		w.Requests = append(w.Requests, wireRequest{From: opt(r.From), Text: r.Text, Scope: r.Scope, File: r.File, Span: r.Span})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(w); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// UnmarshalJSON reads the JSON form and validates it.
func (f *Fragment) UnmarshalJSON(b []byte) error {
	var w wireFragment
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&w); err != nil {
		return fmt.Errorf("fragment: %w", err)
	}
	var bad error
	for _, s := range w.Symbols {
		if err := checkSymbol(s); err != nil {
			return fmt.Errorf("fragment %q: %w", w.Unit, err)
		}
	}
	sym := func(i int) string {
		if i < 0 || i >= len(w.Symbols) {
			bad = fmt.Errorf("fragment %q: symbol index %d out of range", w.Unit, i)
			return ""
		}
		return w.Symbols[i]
	}
	opt := func(p *int) string {
		if p == nil {
			return ""
		}
		return sym(*p)
	}
	out := Fragment{Unit: w.Unit, Tier: w.Tier, Extractor: w.Extractor, Version: w.Version}
	for _, file := range w.Files {
		out.Files = append(out.Files, File(file))
	}
	for _, d := range w.Decls {
		out.Decls = append(out.Decls, Decl{Symbol: sym(d.Sym), Kind: d.Kind, Subkind: d.Sub, Name: d.Name,
			Visibility: d.Vis, File: d.File, Span: d.Span, Extent: d.Extent, Parent: opt(d.Parent),
			Signature: d.Signature, Doc: d.Doc, Tags: d.Tags, Partial: d.Partial})
	}
	for _, r := range w.Refs {
		out.Refs = append(out.Refs, Ref{From: opt(r.From), To: sym(r.To), Rel: r.Rel, File: r.File,
			Span: r.Span, Grade: r.Grade, Context: r.Context})
	}
	for _, m := range w.Mentions {
		out.Mentions = append(out.Mentions, Mention{From: opt(m.From), Kind: m.Kind, AnchorKind: m.AnchorKind,
			Text: m.Text, Rel: m.Rel, File: m.File, Span: m.Span, Context: m.Context, Scheme: m.Scheme,
			DeclKinds: m.DeclKinds, Disambiguator: m.Disambiguator, Suffixes: m.Suffixes,
			Unique: m.Unique, Literal: m.Literal, Hidden: m.Hidden})
	}
	for _, a := range w.Anchors {
		out.Anchors = append(out.Anchors, AnchorFact{From: opt(a.From), Kind: a.Kind, Name: a.Name, Rel: a.Rel,
			Grade: a.Grade, File: a.File, Span: a.Span, Scope: a.Scope})
	}
	for _, m := range w.Mounts {
		out.Mounts = append(out.Mounts, MountFact(m))
	}
	for _, r := range w.Requests {
		out.Requests = append(out.Requests, RequestFact{From: opt(r.From), Text: r.Text, Scope: r.Scope, File: r.File, Span: r.Span})
	}
	if bad != nil {
		return bad
	}
	if err := out.Validate(); err != nil {
		return err
	}
	*f = out
	return nil
}

// Clone is a deep copy of f.
func (f *Fragment) Clone() *Fragment {
	c := *f
	c.Files = slices.Clone(f.Files)
	for i := range c.Files {
		c.Files[i].Gaps = slices.Clone(c.Files[i].Gaps)
	}
	c.Decls = slices.Clone(f.Decls)
	for i := range c.Decls {
		c.Decls[i].Tags = slices.Clone(c.Decls[i].Tags)
	}
	c.Refs = slices.Clone(f.Refs)
	c.Mentions = slices.Clone(f.Mentions)
	for i := range c.Mentions {
		c.Mentions[i].DeclKinds = slices.Clone(c.Mentions[i].DeclKinds)
		c.Mentions[i].Suffixes = slices.Clone(c.Mentions[i].Suffixes)
	}
	c.Anchors = slices.Clone(f.Anchors)
	c.Mounts = slices.Clone(f.Mounts)
	c.Requests = slices.Clone(f.Requests)
	return &c
}

// MarshalJSON writes a span as [line], [line, col, endCol] or
// [line, col, endLine, endCol].
func (s Span) MarshalJSON() ([]byte, error) {
	switch {
	case s.Start.Col == 0 && s.End.Col == 0 && (s.End.Line == 0 || s.End.Line == s.Start.Line):
		return fmt.Appendf(nil, "[%d]", s.Start.Line), nil
	case s.Start.Line == s.End.Line:
		return fmt.Appendf(nil, "[%d,%d,%d]", s.Start.Line, s.Start.Col, s.End.Col), nil
	}
	return fmt.Appendf(nil, "[%d,%d,%d,%d]", s.Start.Line, s.Start.Col, s.End.Line, s.End.Col), nil
}

// UnmarshalJSON reads the forms [Span.MarshalJSON] writes.
func (s *Span) UnmarshalJSON(b []byte) error {
	var v []int
	if err := json.Unmarshal(b, &v); err != nil {
		return fmt.Errorf("span: %w", err)
	}
	switch len(v) {
	case 1:
		*s = LineSpan(v[0])
	case 3:
		*s = SpanOn(v[0], v[1], v[2])
	case 4:
		*s = Span{Start: Pos{v[0], v[1]}, End: Pos{v[2], v[3]}}
	default:
		return fmt.Errorf("span: %d numbers, want 1, 3 or 4", len(v))
	}
	return s.Validate()
}

//go:embed fragment.schema.json
var fragmentSchema []byte

// FragmentSchema is the JSON Schema of a fragment's JSON form: the source of
// truth for protocol/schema/graph-fragment.schema.json, which is a copy of it
// that the protocol's tests hold to it byte for byte.
func FragmentSchema() []byte { return bytes.Clone(fragmentSchema) }
