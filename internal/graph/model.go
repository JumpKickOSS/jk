package graph

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Grade says how an edge is known. Grades are ordered strongest first.
type Grade uint8

const (
	// Bound: a compiler or generator bound the reference to the symbol.
	Bound Grade = iota + 1
	// Declared: read from the syntax of the code or of a definition file (a
	// parser's tree, an annotation's literal, a config file's key).
	Declared
	// Inferred: a name or string matched; a lead, not a fact.
	Inferred
	// Ambiguous: a name matched more than one candidate; one edge per candidate.
	Ambiguous
)

var gradeNames = [...]string{"", "bound", "declared", "inferred", "ambiguous"}

func (g Grade) String() string {
	if int(g) < len(gradeNames) && g != 0 {
		return gradeNames[g]
	}
	return fmt.Sprintf("Grade(%d)", uint8(g))
}

// Valid reports whether g is one of the four grades.
func (g Grade) Valid() bool { return g >= Bound && g <= Ambiguous }

// Grounded reports whether an answer may count the edge toward completeness:
// bound and declared edges are; inferred and ambiguous ones are leads.
func (g Grade) Grounded() bool { return g == Bound || g == Declared }

// Marked reports whether an answer marks the edge ("(inferred)").
func (g Grade) Marked() bool { return g == Inferred || g == Ambiguous }

// Stronger reports whether g is surer than h.
func (g Grade) Stronger(h Grade) bool { return g != 0 && (h == 0 || g < h) }

// ParseGrade reads a grade's name.
func ParseGrade(s string) (Grade, error) {
	for i, n := range gradeNames {
		if i > 0 && n == s {
			return Grade(i), nil
		}
	}
	return 0, fmt.Errorf("unknown grade %q", s)
}

func (g Grade) MarshalJSON() ([]byte, error) {
	if !g.Valid() {
		return nil, fmt.Errorf("cannot encode %v", g)
	}
	return json.Marshal(g.String())
}

func (g *Grade) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := ParseGrade(s)
	*g = v
	return err
}

// Tally counts edges by grade.
type Tally [Ambiguous + 1]int

// Add counts one edge.
func (t *Tally) Add(g Grade) {
	if g.Valid() {
		t[g]++
	}
}

// Total is the number of edges counted.
func (t Tally) Total() int { return t[Bound] + t[Declared] + t[Inferred] + t[Ambiguous] }

// Complete reports whether the grades allow an answer over these edges to say
// it is complete: it counted at least one edge and every one is bound or
// declared. That is necessary, not sufficient: use [Tally.CompleteOver], which
// also requires every source that could hold such an edge to have been read
// by a type checker.
func (t Tally) Complete() bool { return t.Total() > 0 && t.Grounded() }

// Grounded reports whether no edge counted is inferred or ambiguous (true for
// an empty tally).
func (t Tally) Grounded() bool { return t[Inferred] == 0 && t[Ambiguous] == 0 }

// Coverage is what an answer knows about the sources it read: how many of the
// files that could hold an edge it counts had no exact-tier facts (only a
// parser read them), how many an extractor did not finish or a type checker
// reported problems in ([File.Partial]), and how many nothing read at all
// because the walk skipped them ([Graph.Unread]; counted in Files too). Unsearched counts the
// files of the tree the answer did not search that are no code ([UnreadFile.Unsearched]: no
// graph extractor claims their kind, or they are over the size bound): not in Files and not
// against [Coverage.Exact], since no type checker reads them either, but every answer says how
// many were not searched and why.
//
// NoBuild counts the code files no build compiles ([Graph.NoBuild]: outside every source root
// their member's pack named, a resource that is source text): in Files, read by a parser only,
// and final, so not in Syntactic or Partial and not against [Coverage.Exact].
//
// Outline counts the files the answer rests on that only the outline tier read ([Outline]:
// declarations and structure with line ranges, no references): in Files and against
// [Coverage.Exact], since no type checker read them. An answer about uses does not rest on them
// (they hold none it could see): it counts them as Unsearched.
type Coverage struct {
	Files, Syntactic, Partial, Unread int
	Unsearched                        int
	NoBuild                           int
	Outline                           int
}

// Exact reports whether every involved file had exact-tier facts and was read
// to its end.
func (c Coverage) Exact() bool {
	return c.Syntactic == 0 && c.Partial == 0 && c.Unread == 0 && c.Outline == 0
}

// Tier is the tier an answer over this coverage rests on: "exact" when every
// file it depends on has exact facts read whole, "syntactic" when none has and
// a parser read them, "outline" when only the outline tier read every one, else
// "mixed"; "" when it depends on no file.
func (c Coverage) Tier() string {
	switch {
	case c.Files == 0:
		return ""
	case c.Outline == c.Files:
		return "outline"
	case c.Exact():
		return "exact"
	case c.Outline == 0 && c.Syntactic+c.Unread >= c.Files:
		return "syntactic"
	}
	return "mixed"
}

// CompleteOver reports whether an answer over these edges may call itself
// complete: every edge counted is bound or declared AND every file that could
// hold one was read whole by a type checker. With no edge at all, "nothing
// uses it" is complete under the same coverage.
func (t Tally) CompleteOver(c Coverage) bool { return t.Grounded() && c.Exact() }

// TallyOf counts edges by grade.
func TallyOf(edges []Edge) Tally {
	var t Tally
	for _, e := range edges {
		t.Add(e.Grade)
	}
	return t
}

// Tier is the kind of source a fragment came from.
type Tier uint8

const (
	// Syntactic facts come from a parser or scanner: they exist for broken code
	// and with no toolchain installed.
	Syntactic Tier = iota + 1
	// Exact facts come from the language's own type checker: they exist when the
	// code compiles. For a file they supersede the syntactic facts of the same
	// symbols and occurrences.
	Exact
	// Outline facts come from a file format's scanner, below Syntactic: the
	// declarations and structure of a file that is no code (a manifest, a
	// workflow, a document) with their line ranges, and the anchors it names;
	// never a reference to a symbol. Tiers are compared by name, never by value.
	Outline
)

func (t Tier) String() string {
	switch t {
	case Syntactic:
		return "syntactic"
	case Exact:
		return "exact"
	case Outline:
		return "outline"
	}
	return fmt.Sprintf("Tier(%d)", uint8(t))
}

// DefaultGrade is the grade of a reference whose target the extractor named
// itself: bound for the exact tier, declared for the syntactic and outline ones.
func (t Tier) DefaultGrade() Grade {
	if t == Exact {
		return Bound
	}
	return Declared
}

// ParseTier reads a tier's name.
func ParseTier(s string) (Tier, error) {
	switch s {
	case "syntactic":
		return Syntactic, nil
	case "exact":
		return Exact, nil
	case "outline":
		return Outline, nil
	}
	return 0, fmt.Errorf("unknown tier %q", s)
}

func (t Tier) MarshalJSON() ([]byte, error) {
	if t != Syntactic && t != Exact && t != Outline {
		return nil, fmt.Errorf("cannot encode %v", t)
	}
	return json.Marshal(t.String())
}

func (t *Tier) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := ParseTier(s)
	*t = v
	return err
}

// DeclKind is a declaration's kind: an open vocabulary over this shared set.
// A pack that has a finer word ("record", "trait", "struct", "annotation")
// puts it in [Decl.Subkind] and picks the nearest shared kind here, so a
// question about "types" finds every language's types.
type DeclKind string

const (
	KindModule      DeclKind = "module"    // a package, crate, assembly, namespace
	KindType        DeclKind = "type"      // a class, struct, record, alias
	KindInterface   DeclKind = "interface" // an interface, trait, protocol
	KindEnum        DeclKind = "enum"
	KindFunction    DeclKind = "function"
	KindMethod      DeclKind = "method"
	KindConstructor DeclKind = "constructor"
	KindField       DeclKind = "field"
	KindProperty    DeclKind = "property"
	KindConstant    DeclKind = "constant" // incl. an enum member
	KindVariable    DeclKind = "variable"
	KindParameter   DeclKind = "parameter"
	KindMacro       DeclKind = "macro"
)

// SharedKinds lists the shared declaration kinds.
var SharedKinds = []DeclKind{
	KindModule, KindType, KindInterface, KindEnum, KindFunction, KindMethod, KindConstructor,
	KindField, KindProperty, KindConstant, KindVariable, KindParameter, KindMacro,
}

// IsTypeLike reports whether k declares a type.
func (k DeclKind) IsTypeLike() bool { return k == KindType || k == KindInterface || k == KindEnum }

// IsCallable reports whether k can be called.
func (k DeclKind) IsCallable() bool {
	return k == KindFunction || k == KindMethod || k == KindConstructor || k == KindMacro
}

// Visibilities, most visible first; an open vocabulary like [DeclKind].
// "package" is visible to its own package or module only; "internal" to its
// assembly, module or compilation unit set.
const (
	VisPublic    = "public"
	VisProtected = "protected"
	VisInternal  = "internal"
	VisPackage   = "package"
	VisPrivate   = "private"
)

// Relations an edge may carry: an open vocabulary, these the shared words.
// An occurrence's role is its relation.
const (
	RelContains   = "contains"   // a file or declaration to a declaration inside it
	RelReference  = "reference"  // any other use of a name
	RelCall       = "call"       // a call or construction
	RelRead       = "read"       // a field, property or variable read
	RelWrite      = "write"      // a field, property or variable assignment
	RelImport     = "import"     // an import, include or use of a module or symbol
	RelTypeRef    = "type"       // a name used as a type (a declaration's type, a cast)
	RelInherits   = "inherits"   // a type to its supertype class
	RelImplements = "implements" // a type to an interface it implements
	RelOverrides  = "overrides"  // a method to the supertype method it overrides
	RelExports    = "exports"    // a module re-exporting a symbol
	RelDefines    = "defines"    // a file or symbol to an anchor it defines
	RelUses       = "uses"       // a file or symbol to an anchor it uses
	RelDrops      = "drops"      // a file to an anchor it removes or renames away
	// RelSatisfies is a field to an interface its type satisfies through it alone: with the field
	// gone the type does not, which a check at run time does not say. No use of the interface.
	RelSatisfies = "satisfies"
	// RelMayUse is a place that may have something the facts do not show use a declaration: the
	// edge's context says how ([MayReflect] and its like). No use an answer counts.
	RelMayUse = "may-use"
	// RelAlias is an import's other name for a module or symbol (a path another module replaces) to
	// what it is: a file to the name as it imports it, the edge's context the symbol. No use.
	RelAlias = "alias"
)

// Contexts of a bound use that does not write the name of what it uses: its span has no width.
const (
	UsePositional = "positional" // a field set by its place in a literal
	UseConverted  = "converted"  // a field of a type a value is taken as another type of
	UsePromoted   = "promoted"   // an embedded field a member is reached through
	UseCounted    = "counted"    // a constant whose place gives the user's value
	UseRepeated   = "repeated"   // a constant whose expression the user, with none, repeats
)

// UseBuilt is the context of a use read through a declaration that a build wrote for other members to
// read: it names the source's declaration where the pack could tell it, else the built one, which no
// source file declares ([Graph.Unlisted]).
const UseBuilt = "built"

// Contexts of a [RelMayUse] edge.
const (
	MayReflect = "reflect" // a type a value of which is given where any is taken: its fields may be read there
	MayLayout  = "layout"  // a type whose values' memory is read as such
	MayKey     = "key"     // a type whose members are read by names made at run time (o[k])
	MayCopy    = "copy"    // a type whose values' members are copied to another value whole ({ ...o })
	MayPart    = "part"    // a type another asks some of the members of (Partial<T>)
	MayTag     = "tag"     // a declaration with a mark (a struct tag, a decorator) for code that reads it at run time
	MayLink    = "link"    // a function a directive gives to the linker or to another language
	MayAsm     = "asm"     // a declaration an assembly file of its package names
	MayEnter   = "enter"   // a function the runtime or a test runner calls
	// MayName is a declaration that a framework or a tool uses by its name, from where its file is (a
	// route's handler), and MayPlace one it uses so whatever its name is (a file's default export). Each
	// begins the context, and the framework's name ends it ("name:next").
	MayName  = "name:"
	MayPlace = "place:"
	// MayMembers is a value whose members a framework or a tool reads by their names (a configuration's
	// keys). One it only hands to the project's own code (a directory's exports, a component) has none.
	MayMembers = "members:"
	// MayStandIn is a value put in the place of the declaration's module (a test's mock), whose members
	// the facts could not follow: it may hold one of the declaration's name.
	MayStandIn = "stand-in"
)

// NodeType is the kind of a graph node.
type NodeType uint8

const (
	// SymbolNode is a declared or referenced symbol; its id is a [Symbol]'s text.
	SymbolNode NodeType = iota + 1
	// FileNode is a workspace file; its id is "file:" + its slash-separated
	// workspace-relative path.
	FileNode
	// AnchorNode is a surface code and files name without a compiler checking
	// them (a config key, an env variable, a route); its id is "<kind>:<key>".
	AnchorNode
)

func (t NodeType) String() string {
	switch t {
	case SymbolNode:
		return "symbol"
	case FileNode:
		return "file"
	case AnchorNode:
		return "anchor"
	}
	return fmt.Sprintf("NodeType(%d)", uint8(t))
}

// FileID is the node id of the file at a workspace-relative path.
func FileID(path string) string { return "file:" + path }

// TypeOf classifies a node id: a symbol's text has a space before any ':'
// (its scheme cannot hold either), an anchor or file id has a ':' first.
func TypeOf(id string) NodeType {
	for i := 0; i < len(id); i++ {
		switch id[i] {
		case ' ':
			return SymbolNode
		case ':':
			if id[:i] == "file" {
				return FileNode
			}
			if validAnchorKind(id[:i]) {
				return AnchorNode
			}
			return 0
		}
	}
	return 0
}

// PathOfFileID is the path of a file node id, and false for any other id.
func PathOfFileID(id string) (string, bool) { return strings.CutPrefix(id, "file:") }
