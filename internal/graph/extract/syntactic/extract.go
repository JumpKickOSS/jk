package syntactic

import (
	"bytes"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	ts "github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

type language uint8

const (
	langGo language = iota + 1
	langJava
	langTS
	langTSX
	langJS
	// langVue is a single-file component, whose scripts parse as one of the three above (sfc.go).
	langVue
)

var langNames = map[language]string{
	langGo: "go-syntax", langJava: "java-syntax", langTS: "ts-syntax", langTSX: "tsx-syntax", langJS: "js-syntax",
	langVue: "vue-syntax",
}

// grammar is the tree-sitter grammar of a language that parses with it (Go
// parses with go/parser: golang.go).
func grammar(l language) *ts.Language {
	switch l {
	case langJava:
		return java.Language()
	case langTS:
		return typescript.Language()
	case langTSX:
		return tsx.Language()
	}
	return javascript.Language()
}

// ParseSlots is how many tree-sitter parses run at once in this process,
// across every extractor of the languages that parse with it: GOMAXPROCS
// when first used. A parse is CPU bound, so more callers than cores only
// stretch each parse's wall time toward its deadline; extra callers wait for
// a slot, off the clock.
func ParseSlots() int { return cap(slots()) }

// ParseBytes bounds the source bytes tree-sitter parses at once across the
// process (a parse's arenas and GLR scratch run to about a thousand times its
// source: a 50 KB file can hold 90 MB while it parses). A file larger than the
// bound parses alone. Waiting for it, like waiting for a slot, is off the clock.
var ParseBytes = 128 << 10

var (
	slotsOnce sync.Once
	slotsCh   chan struct{}
	// inFlight and peakInFlight count running parses (for tests).
	inFlight, peakInFlight atomic.Int64

	bytesMu   sync.Mutex
	bytesCond = sync.NewCond(&bytesMu)
	bytesUsed int
)

// MaxParses bounds ParseSlots (0: GOMAXPROCS); set before the first parse.
var MaxParses = 0

func slots() chan struct{} {
	slotsOnce.Do(func() {
		n := runtime.GOMAXPROCS(0)
		if MaxParses > 0 {
			n = min(n, MaxParses)
		}
		slotsCh = make(chan struct{}, max(1, n))
	})
	return slotsCh
}

// drainEvery is how many source bytes are parsed between two drains of the
// tree-sitter arena pools: the runtime keeps every released arena under 128 MB
// in a process-wide free list that the collector cannot reclaim, so a bulk
// index would otherwise end holding most of a gigabyte of empty arenas.
var drainEvery int64 = 1 << 20

var parsedSince atomic.Int64

// ReleaseMemory drops the tree-sitter runtime's cached arenas (after a bulk
// index; the next parse allocates afresh). The runtime's pool of record pages,
// at most 128 MiB, it drops itself after they lie unused for 30 seconds.
func ReleaseMemory() {
	parsedSince.Store(0)
	ts.DrainArenaPools()
}

// acquireSlot blocks until a parse of n source bytes may start and returns its
// release.
func acquireSlot(n int) func() {
	w := min(max(n, 1), ParseBytes)
	bytesMu.Lock()
	for bytesUsed > 0 && bytesUsed+w > ParseBytes {
		bytesCond.Wait()
	}
	bytesUsed += w
	bytesMu.Unlock()
	ch := slots()
	ch <- struct{}{}
	k := inFlight.Add(1)
	for {
		p := peakInFlight.Load()
		if k <= p || peakInFlight.CompareAndSwap(p, k) {
			break
		}
	}
	return func() {
		inFlight.Add(-1)
		<-ch
		bytesMu.Lock()
		bytesUsed -= w
		bytesMu.Unlock()
		bytesCond.Broadcast()
		if parsedSince.Add(int64(n)) >= drainEvery {
			ReleaseMemory()
		}
	}
}

// extractor is one language's syntactic extractor. A tree-sitter language
// holds a pool of parsers, one per goroutine that is extracting, each with
// the memory budget of the options; the deadline is set per parse from the
// file's size. Go holds none: it parses with go/parser (golang.go).
type extractor struct {
	lang    language
	opts    Options
	name    string
	version string
	once    sync.Once
	grammar *ts.Language
	parsers sync.Pool
	// code are a component extractor's extractors of its scripts, by their language (sfc.go).
	code map[language]*extractor
}

func newExtractor(l language, o Options) *extractor {
	x := &extractor{lang: l, opts: o, name: langNames[l], version: o.version(l)}
	switch l {
	case langGo:
		return x
	case langVue:
		x.code = map[language]*extractor{}
		for _, c := range []language{langTS, langTSX, langJS} {
			x.code[c] = newExtractor(c, o)
		}
		return x
	}
	x.parsers.New = func() any {
		p := ts.NewParser(x.language())
		warm(l, p)
		if o.MemoryBudget != 0 {
			p.SetMemoryBudgetBytes(o.MemoryBudget)
		}
		return p
	}
	return x
}

// warmSource is what warm parses: any source pays the grammar's first-use cost.
var warmSource = map[language][]byte{
	langJava: []byte("class A { void m() { int x = f(1); } }\n"),
	langTS:   []byte("const x: number = f(1);\n"),
	langTSX:  []byte("const x = <a b={f(1)} />;\n"),
	langJS:   []byte("const x = f(1);\n"),
}

var warmed [langJS + 1]sync.Once

// warm parses a few bytes with the language's first parser, once a process, under no limit: a
// grammar's first parse builds what every later one reuses (12 ms of CPU for TypeScript, 9 ms for
// Java, ten times that under the race detector, against well under a millisecond after), and that
// cost is no file's, so it must not count against the limit of the file that happens to be first.
func warm(l language, p *ts.Parser) {
	warmed[l].Do(func() {
		defer func() { _ = recover() }() // a parser panic here is the first file's to meet, in parse
		p.SetTimeoutMicros(0)
		if tree, _ := p.Parse(warmSource[l]); tree != nil {
			tree.Release()
		}
	})
}

// language loads the grammar on first use, so registering costs nothing.
func (x *extractor) language() *ts.Language {
	x.once.Do(func() { x.grammar = grammar(x.lang) })
	return x.grammar
}

func (x *extractor) Name() string { return x.name }

// ReadsCode reports whether x is one of this package's extractors of source code: the facts of
// a type checker (the exact tier) for a file supersede everything it would read there.
func ReadsCode(x graph.Extractor) bool {
	_, ok := x.(*extractor)
	return ok
}

// Supersedes reports whether a type checker's facts for a file's content src supersede everything
// x would read there: x reads code (ReadsCode), and src names none of the packages whose forms
// give anchors (javaroutes.go's and javaclients.go's frameworks, goroutes.go's and goclients.go's
// routers and clients, os for the environment), which no type checker reports. A file that
// compiles names the package of every form it uses, so the test is a byte search. A TypeScript or
// JavaScript file is never superseded: fetch and process.env need no import.
func Supersedes(x graph.Extractor, src []byte) bool {
	e, ok := x.(*extractor)
	if !ok {
		return false
	}
	var pkgs []string
	switch e.lang {
	case langJava:
		pkgs = javaAnchorPkgs
	case langGo:
		pkgs = goAnchorPkgs
	default:
		return false
	}
	for _, p := range pkgs {
		if bytes.Contains(src, []byte(p)) {
			return false
		}
	}
	return true
}

func (x *extractor) Version() string  { return x.version }
func (x *extractor) Tier() graph.Tier { return graph.Syntactic }

// Extract parses src whole under the parse limit ([Options.DeadlineFor]), reads the facts off
// the tree and releases it. A parse the limit stopped has an empty tree: no facts, with the file
// marked Partial and Stopped.
func (x *extractor) Extract(p string, src []byte) (f *graph.Fragment, err error) {
	if x.lang == langVue {
		return x.extractSFC(p, src)
	}
	b := graph.NewBuilder(x, p, src, "code")
	var partial, stopped bool
	if x.lang == langGo {
		partial = x.parseGo(b, p, src)
	} else {
		partial, stopped = x.parse(b, p, src)
	}
	f = b.Build()
	f.Files[0].Partial = partial || stopped
	f.Files[0].Stopped = stopped
	return f, nil
}

// starvedWall is how many times the limit a parse's second run may take in wall time (parseTree).
const starvedWall = 32

// parseTree parses src under the limit, which counts the parse's own CPU time (underLimit). The
// goroutine stays on its thread meanwhile, so the thread's CPU is the parse's.
func parseTree(parser *ts.Parser, src []byte, limit time.Duration) (tree *ts.Tree, err error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	underLimit(limit, threadCPU, func(wall time.Duration, spent func() bool) bool {
		if tree != nil {
			tree.Release()
		}
		parser.SetTimeoutMicros(uint64(max(wall.Microseconds(), 1)))
		if spent != nil {
			parser.SetProgressCallback(func(ts.ParseState) bool { return spent() })
			defer parser.SetProgressCallback(nil)
		}
		tree, err = parser.Parse(src)
		return tree != nil && timedOut(tree)
	})
	return tree, err
}

// underLimit runs a parse under a limit on its CPU time, of which cpu is the thread's clock. The
// parser's own timeout is wall time, so the first run gets the limit as that: a machine with a
// core to spare needs no more. A run it stopped while the thread was on the CPU less than half the
// time (the machine was busy, not the file slow) is followed by one more, with starvedWall times
// the wall time and a check the parser makes as it goes: it stops once that run has used the limit.
// So a parse uses at most one and a half times its limit in CPU, and what passes between two checks,
// however the machine's load changes. Where the thread's CPU time is not known the limit is wall
// time, one run. run reports whether the wall time stopped it; spent is nil in a run without the check.
func underLimit(limit time.Duration, cpu func() (time.Duration, bool), run func(wall time.Duration, spent func() bool) bool) {
	c0, ok := cpu()
	if !run(limit, nil) || !ok {
		return
	}
	c1, ok := cpu()
	if !ok || c1-c0 >= limit/2 {
		return
	}
	run(starvedWall*limit, func() bool {
		c, ok := cpu()
		return !ok || c-c1 >= limit
	})
}

// timedOut reports whether the wall timeout stopped the parse or its error-recovery passes.
func timedOut(tree *ts.Tree) bool {
	return tree.ParseStopReason() == ts.ParseStopTimeout || tree.RetryStopReason() == ts.ParseStopTimeout
}

// limitStopped reports whether a limit the parse was given (its time, memory or work) stopped it
// before the end of the source.
func limitStopped(tree *ts.Tree) bool {
	switch tree.ParseStopReason() {
	case ts.ParseStopTimeout, ts.ParseStopCancelled, ts.ParseStopMemoryBudget,
		ts.ParseStopIterationLimit, ts.ParseStopStackDepthLimit, ts.ParseStopNodeLimit:
		return true
	}
	r := tree.RetryStopReason()
	return r == ts.ParseStopTimeout || r == ts.ParseStopCancelled
}

func (x *extractor) parse(b *graph.Builder, p string, src []byte) (partial, stopped bool) {
	release := acquireSlot(len(src))
	defer release()
	parser := x.parsers.Get().(*ts.Parser)
	healthy := false
	var tree *ts.Tree
	defer func() {
		// A parser or walker panic must not take the daemon down: the file
		// keeps the facts found so far, marked partial, and the parser,
		// whose state is unknown, is dropped.
		if r := recover(); r != nil {
			partial = true
		}
		if tree != nil {
			tree.Release()
		}
		if healthy {
			x.parsers.Put(parser)
		}
	}()
	tree, err := parseTree(parser, src, x.opts.DeadlineFor(len(src)))
	if tree == nil {
		healthy = err == nil
		return err != nil, false
	}
	// A tree with a syntax error is partial as a Go file with one is (golang.go): error recovery
	// may have swallowed declarations whole (an unbalanced call in a method body hid every
	// member after it). What such a parse did not read is unknown, not removed: an edited file
	// keeps the declarations its last compile named (graph's keepStaleDecls), and no answer over
	// it is complete. A parse the limit (time, memory) stopped is Stopped too: its tree is empty.
	root := tree.RootNode()
	stopped = limitStopped(tree)
	partial = stopped || tree.ParseStoppedEarly() || root.HasError()
	if root != nil {
		w := &base{b: b, src: src, lang: x.language(), partial: partial}
		switch x.lang {
		case langJava:
			newJavaWalker(w, x.opts, p).run(root)
		default:
			newTSWalker(w, x.opts, p, x.lang).run(root)
		}
	}
	healthy = true
	return partial, stopped
}

// base is what every language walker shares: the builder, the source and
// the grammar, local symbol numbering and lexical scopes.
type base struct {
	b      *graph.Builder
	src    []byte
	lang   *ts.Language
	scheme string
	locals int
	scope  *scope
	// partial says the parse stopped early: the tree covers a prefix.
	partial bool
	// ctx is the context the references and mentions made now carry ("annotation" while an
	// annotation's type is read), "" for none.
	ctx string
}

// binding is what a name in a scope stands for.
type binding struct {
	name string
	// sym is the symbol a use links to with a Ref ("" when none).
	sym string
	// typ is the qualified name of the declared type, when the syntax says.
	typ string
	// quals are qualified names a use mentions (imported names).
	quals []string
	// member says a use is a member of quals[0] ("<owner>#<name>").
	member bool
	// unique asks for a Unique name mention as a fallback.
	unique bool
	// module is the qualified prefix of a namespace import ("<module>").
	module []string
	// external marks a name known to come from outside the workspace: uses
	// produce nothing.
	external bool
	// typeOwner is the qualified name a member access through this name is
	// on (a class, enum or namespace used as a value).
	typeOwner string
	// orig is the exported name of an import renamed by `as`.
	orig string
	// env marks a parameter that is the environment object (its default or its type says so):
	// a member read through it reads a variable.
	env bool
}

type scope struct {
	parent *scope
	names  []*binding
	fn     bool // a function scope (where `var` lands)
}

func (w *base) push(fn bool) { w.scope = &scope{parent: w.scope, fn: fn} }
func (w *base) pop()         { w.scope = w.scope.parent }

func (w *base) bind(bd *binding) {
	if bd.name == "" || bd.name == "_" || w.scope == nil {
		return
	}
	w.scope.names = append(w.scope.names, bd)
}

// lookup is the innermost binding of name.
func (w *base) lookup(name string) *binding {
	for s := w.scope; s != nil; s = s.parent {
		for i := len(s.names) - 1; i >= 0; i-- {
			if s.names[i].name == name {
				return s.names[i]
			}
		}
	}
	return nil
}

// boundInside reports whether name is bound in a scope inside the outermost (a function's
// parameter or local, a block's), shadowing whatever the file names so at its top.
func (w *base) boundInside(name string) bool {
	for s := w.scope; s != nil && s.parent != nil; s = s.parent {
		for _, bd := range s.names {
			if bd.name == name {
				return true
			}
		}
	}
	return false
}

// inCurrent is the binding of name in the innermost scope only.
func (w *base) inCurrent(name string) *binding {
	if w.scope == nil {
		return nil
	}
	for i := len(w.scope.names) - 1; i >= 0; i-- {
		if w.scope.names[i].name == name {
			return w.scope.names[i]
		}
	}
	return nil
}

func (w *base) typ(n *ts.Node) string {
	if n == nil {
		return ""
	}
	return n.Type(w.lang)
}

func (w *base) text(n *ts.Node) string {
	if n == nil {
		return ""
	}
	s, e := n.StartByte(), n.EndByte()
	if int(e) > len(w.src) || s > e {
		return ""
	}
	return string(w.src[s:e])
}

// raw is n's source bytes, not copied: a map index or comparison of string(raw(n)) allocates
// nothing, which matters on paths every call and member access of a file takes.
func (w *base) raw(n *ts.Node) []byte {
	if n == nil {
		return nil
	}
	a, b := n.StartByte(), n.EndByte()
	if int(b) > len(w.src) || a > b {
		return nil
	}
	return w.src[a:b]
}

// textIs reports whether n's text is s, without copying it.
func (w *base) textIs(n *ts.Node, s string) bool {
	if n == nil {
		return false
	}
	a, b := n.StartByte(), n.EndByte()
	return int(b-a) == len(s) && int(b) <= len(w.src) && string(w.src[a:b]) == s
}

func (w *base) field(n *ts.Node, name string) *ts.Node {
	if n == nil {
		return nil
	}
	return n.ChildByFieldName(name, w.lang)
}

// fields is every child of n in the field name, but for empty (missing)
// ones.
func (w *base) fields(n *ts.Node, name string) []*ts.Node {
	var out []*ts.Node
	if n == nil {
		return nil
	}
	for i := 0; i < n.ChildCount(); i++ {
		if n.FieldNameForChild(i, w.lang) == name {
			if c := n.Child(i); c.IsNamed() && !c.IsMissing() && c.EndByte() > c.StartByte() {
				out = append(out, c)
			}
		}
	}
	return out
}

// name is n's name field, nil when absent or empty: a parse error can leave
// a zero-width MISSING name, which no symbol may carry.
func (w *base) name(n *ts.Node) *ts.Node {
	c := w.field(n, "name")
	if c == nil || c.IsMissing() || c.EndByte() <= c.StartByte() {
		return nil
	}
	return c
}

// lineIndent is the column (0-based, bytes) of the first non-blank byte of
// the line holding byte offset off.
func (w *base) lineIndent(off uint32) int {
	start := int(off)
	for start > 0 && w.src[start-1] != '\n' {
		start--
	}
	i := start
	for i < len(w.src) && (w.src[i] == ' ' || w.src[i] == '\t') {
		i++
	}
	return i - start
}

// firstOf is n's first named child of one of the types.
func (w *base) firstOf(n *ts.Node, types ...string) *ts.Node {
	if n == nil {
		return nil
	}
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		t := w.typ(c)
		for _, want := range types {
			if t == want {
				return c
			}
		}
	}
	return nil
}

// hasToken reports whether n has an anonymous child with the text tok.
func (w *base) hasToken(n *ts.Node, tok string) bool {
	for i := 0; i < n.ChildCount(); i++ {
		c := n.Child(i)
		if !c.IsNamed() && w.typ(c) == tok {
			return true
		}
	}
	return false
}

func span(n *ts.Node) graph.Span {
	s, e := n.StartPoint(), n.EndPoint()
	return graph.Span{
		Start: graph.Pos{Line: int(s.Row) + 1, Col: int(s.Column) + 1},
		End:   graph.Pos{Line: int(e.Row) + 1, Col: int(e.Column) + 1},
	}
}

// local declares a local symbol for name at nameNode and binds it.
func (w *base) local(nameNode, extent *ts.Node, kind graph.DeclKind, subkind, parent, typ string) *binding {
	if extent == nil {
		extent = nameNode
	}
	return w.localAt(w.text(nameNode), span(nameNode), span(extent), kind, subkind, parent, typ)
}

// localAt declares a local symbol for name at sp and binds it.
func (w *base) localAt(name string, sp, extent graph.Span, kind graph.DeclKind, subkind, parent, typ string) *binding {
	if name == "" || name == "_" {
		return nil
	}
	sym := ids.Local(w.locals).String()
	w.locals++
	w.b.Decl(graph.Decl{Symbol: sym, Kind: kind, Subkind: subkind, Name: name, Span: sp, Extent: extent, Parent: parent})
	bd := &binding{name: name, sym: sym, typ: typ}
	w.bind(bd)
	return bd
}

func (w *base) ref(from, to, rel string, at *ts.Node) { w.refAt(from, to, rel, span(at)) }

func (w *base) refAt(from, to, rel string, sp graph.Span) {
	if to == "" {
		return
	}
	w.b.Ref(graph.Ref{From: from, To: to, Rel: rel, Span: sp, Context: w.ctx})
}

func (w *base) qualified(from, text, rel string, at *ts.Node, kinds ...graph.DeclKind) {
	w.qualifiedAt(from, text, rel, span(at), kinds...)
}

func (w *base) qualifiedAt(from, text, rel string, sp graph.Span, kinds ...graph.DeclKind) {
	if text == "" {
		return
	}
	w.b.Mention(graph.Mention{From: from, Kind: graph.MentionQualified, Text: text, Rel: rel, Span: sp,
		Scheme: w.scheme, DeclKinds: kinds, Context: w.ctx})
}

// extOwner is the owner of a receiver whose type the syntax knows comes
// from outside the workspace (java.lang.String, Go's error): a member access
// on it produces nothing.
const extOwner = "!"

func (w *base) member(from, owner, name, rel string, at *ts.Node) {
	w.memberAt(from, owner, name, rel, span(at))
}

func (w *base) memberAt(from, owner, name, rel string, sp graph.Span) {
	if owner == "" || owner == extOwner || name == "" {
		return
	}
	w.b.Mention(graph.Mention{From: from, Kind: graph.MentionMember, Text: owner + "#" + name, Rel: rel,
		Span: sp, Scheme: w.scheme, Context: w.ctx})
}

func (w *base) uniqueName(from, name, rel string, at *ts.Node, kinds ...graph.DeclKind) {
	w.uniqueNameAt(from, name, rel, span(at), kinds...)
}

func (w *base) uniqueNameAt(from, name, rel string, sp graph.Span, kinds ...graph.DeclKind) {
	if name == "" {
		return
	}
	w.b.Mention(graph.Mention{From: from, Kind: graph.MentionName, Text: name, Rel: rel, Span: sp,
		Scheme: w.scheme, DeclKinds: kinds, Unique: true, Context: w.ctx})
}

// use emits the facts of a use of binding bd at n.
func (w *base) use(from string, bd *binding, rel string, n *ts.Node, kinds ...graph.DeclKind) {
	w.useAt(from, bd, rel, span(n), kinds...)
}

// useAt emits the facts of a use of binding bd at sp.
func (w *base) useAt(from string, bd *binding, rel string, sp graph.Span, kinds ...graph.DeclKind) {
	if bd.external {
		return
	}
	if bd.sym != "" {
		w.refAt(from, bd.sym, rel, sp)
		return
	}
	for i, q := range bd.quals {
		if bd.member && i == 0 {
			owner, name, _ := strings.Cut(q, "#")
			w.memberAt(from, owner, name, rel, sp)
			continue
		}
		w.qualifiedAt(from, q, rel, sp)
	}
	if bd.unique {
		name := bd.name
		if bd.orig != "" {
			name = bd.orig
		}
		w.uniqueNameAt(from, name, rel, sp, kinds...)
	}
}

// signature is the source between start and end on one line: whitespace
// runs collapsed, comments kept, cut at 200 bytes.
func (w *base) signature(start, end uint32) string {
	if int(end) > len(w.src) || start >= end {
		return ""
	}
	return strings.TrimRight(oneLine(w.src[start:end], 200), ";")
}

func oneLine(b []byte, limit int) string {
	var sb strings.Builder
	space := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			space = true
			continue
		}
		if space && sb.Len() > 0 {
			sb.WriteByte(' ')
		}
		space = false
		sb.WriteByte(c)
		if sb.Len() >= limit {
			s := sb.String()
			for len(s) > 0 && !utf8.ValidString(s) {
				s = s[:len(s)-1]
			}
			return s + "…"
		}
	}
	return sb.String()
}

func isComment(t string) bool {
	return t == "comment" || t == "line_comment" || t == "block_comment"
}

// doc is the first sentence of the comment block directly above n (ending
// on the line before it or on its own line), "" when there is none.
func (w *base) doc(n *ts.Node) string {
	if n == nil {
		return ""
	}
	line := n.StartPoint().Row
	var parts []string
	for c := n.PrevSibling(); c != nil && isComment(w.typ(c)); c = c.PrevSibling() {
		if c.EndPoint().Row+1 < line {
			break
		}
		parts = append(parts, w.text(c))
		line = c.StartPoint().Row
		if len(parts) > 40 {
			break
		}
	}
	return docText(parts)
}

// docText is the first sentence of a comment block given as its comments,
// last first.
func docText(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	var sb strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		sb.WriteString(commentText(parts[i]))
		sb.WriteByte('\n')
	}
	return firstSentence(sb.String())
}

// commentText strips comment markers: //, /* */, /** */ and leading '*'.
func commentText(c string) string {
	if rest, ok := strings.CutPrefix(c, "//"); ok {
		return strings.TrimPrefix(rest, "/")
	}
	c = strings.TrimPrefix(c, "/*")
	c = strings.TrimPrefix(c, "*")
	c = strings.TrimSuffix(c, "*/")
	lines := strings.Split(c, "\n")
	for i, l := range lines {
		l = strings.TrimSpace(l)
		lines[i] = strings.TrimPrefix(l, "*")
	}
	return strings.Join(lines, "\n")
}

// firstSentence is text up to its first sentence end or blank line, on one
// line, without a leading Javadoc block tag section.
func firstSentence(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			if len(out) > 0 {
				break
			}
			continue
		}
		if strings.HasPrefix(l, "@") || strings.HasPrefix(l, "go:") || strings.HasPrefix(l, "nolint") {
			if len(out) > 0 {
				break
			}
			continue
		}
		out = append(out, l)
	}
	s := strings.Join(out, " ")
	for i := 0; i+1 < len(s); i++ {
		if s[i] == '.' && s[i+1] == ' ' {
			s = s[:i+1]
			break
		}
	}
	if len(s) > 300 {
		s = s[:300]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		s += "…"
	}
	return s
}

// capitalized reports whether name starts with an upper-case letter.
func capitalized(name string) bool {
	r, _ := utf8.DecodeRuneInString(name)
	return unicode.IsUpper(r)
}
