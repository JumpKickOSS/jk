// Package syntactic is the syntactic tier of the code graph for Go, Java,
// TypeScript, TSX and JavaScript: one [graph.Extractor] per language that
// parses a file, reads declarations, references and mentions off the tree,
// and releases it. Go parses with the standard library's go/parser and walks
// go/ast; the others with the pure-Go tree-sitter runtime (gotreesitter). It
// needs no toolchain and works on code that does not compile.
//
// # Parsing
//
// Go: go/parser, whole file, comments kept, no object resolution, every
// error collected, a fresh token.FileSet per file. It is linear, and on this
// repository (650 files, 4.7 MB, 24 workers) parsing and walking took 0.13-0.17 s
// with a 17-20 MiB heap peak, where the tree-sitter engine took 1.5-1.7 s and
// 870-960 MiB (TestParsePeak), so it takes no parse slot and no deadline. A file
// with a syntax error is read again a declaration at a time (Broken files,
// below) and marked [graph.File.Partial]: the parser drops what it cannot
// read, so its facts may be incomplete, and an answer over it does not call
// itself complete.
//
// Tree-sitter: every parse runs under a limit of its own CPU time that grows
// with the file ([Options.DeadlineFor]: by default 300 ms plus 10 ms per KiB,
// at most 3 s), so a pathological file cannot stall the graph and a busy
// machine does not cut a small file short (a parse of 600 bytes cut at 300 ms
// of wall time lost every fact of its file beside a loaded build). Tree-sitter
// stops on wall time only: a run its wall timeout stopped while its thread had
// the CPU less than half that time runs again with twice the wall time, until
// it finishes or its runs' CPU reaches the limit, six runs at most; where the
// platform does not say a thread's CPU time the limit is wall time. Each parse
// also has an optional memory budget, runs in one of [ParseSlots] process-wide
// slots (GOMAXPROCS; waiting for a slot does not count against the limit), on
// a parser taken from a per-extractor pool (a
// parser is never shared between goroutines), over the whole file (no
// incremental reparse). A parse a limit (time, memory) stopped has an empty
// tree: the file yields no facts and is marked [graph.File.Partial] and
// [graph.File.Stopped]. A tree with a syntax error is partial too, as a
// Go file with one is (error recovery can swallow declarations whole). A panic inside the parser or a walker
// yields the facts found so far, marked partial, and the parser is dropped.
// Extraction is pure but for that limit: a file that parses within it
// always gives the same fragment.
//
// Grammars are imported one package each (never the catalog) and loaded on
// first use, so registering costs nothing until a file of that language is
// read. A grammar's first parse in a process builds what every later one
// reuses (12 ms of CPU for TypeScript against well under a millisecond after):
// it is made on a few bytes of its own, off the clock, so the cost never counts
// against the limit of the file that happens to come first.
//
// # Ids
//
// Symbols follow package ids (see its documentation), built with its
// helpers, so they equal what an exact-tier extractor writes wherever the
// syntax determines them. The tables below say which construct gives which
// id and facts; the section after them lists where they cannot match.
//
// # Go
//
// The package import path is the module path of the [GoModule] with the
// longest Root holding the file, plus the file's directory relative to that
// Root; a file named *_test.go in package p_test gets path + "_test" (the
// external test package). A file outside every module gets its directory as
// the import path ("." at the root) and an empty module.
//
//	package clause            `p`/                kind module/package, at the name, in every file
//	func F                    `p`/F().            function
//	method M of T or *T       `p`/T#M().          method, Parent `p`/T# (even when T is in another file)
//	type T struct             `p`/T#              type/struct; fields `p`/T#F. (field)
//	embedded field T or *q.T  `p`/T#T.            field/embedded, and a supertype fact (below)
//	type I interface          `p`/I#              interface; methods `p`/I#M(). (method)
//	type A = B, type D int    `p`/A#, `p`/D#      type/alias, type/defined
//	const C, var V            `p`/C., `p`/V.      constant, variable ("_" is not declared)
//	parameters, receivers,    local <n>           parameter (receiver, type-parameter), variable,
//	results, type parameters,                     constant, type: Parent is the enclosing function
//	locals, types in bodies                       or type
//
// Visibility is public for an exported name, else package. Signature is the
// header up to the body ("func (c *Cart) Add(it Item) error", "type Cart
// struct"); Doc the first sentence of its doc comment
// (go/ast's: the comment group ending on the line above, not a trailing
// comment of that line).
//
// References. A name in a body resolves by lexical scope (blocks, if/for/
// switch clauses, func literals, short variable redeclaration, shadowing):
// a local or a package-level name of the same file is a Ref to its symbol
// (read, write, call or type); a predeclared name (len, error, nil, …)
// produces nothing; any other bare name is a MentionQualified
// "<import path>.<name>" (same package, other file) and one per dot import.
// pkg.Name through the import table is a MentionQualified
// "<imported path>.Name". x.f where the type of x is known from syntax — a
// receiver, a parameter or variable with an explicit named type, T{…},
// &T{…}, new(T), a conversion to a type of this file, a field of a struct of
// this file, an element of a slice or map whose element type is known — is
// a MentionMember "<qualified T>#f" (call for a call, write when assigned,
// else read); a member of a value of type error produces nothing; any other
// member is a MentionName f, Unique, kinds method and field (the linker
// narrows such a name to a callable candidate for a call, then to candidates
// of the file's own and imported packages, and links what is left, inferred
// when one, ambiguous when a few: [graph.MaxUniqueAmbiguous]). A key of a
// struct literal is a member write. An import is a MentionQualified of its
// path, relation import, which links to the package declaration.
//
// Supertypes. An embedded field of a struct and an embedded interface of an
// interface are relation inherits from the type to the embedded one (a Ref
// when it is declared in the same file, else a MentionQualified), so a
// member mention finds promoted fields and methods the way the linker walks
// supertypes. Go has no inheritance; "inherits" stands for embedding here.
//
// Broken files. gofmt starts every package-level declaration in column 1,
// so a file with a syntax error is cut before each func, type, const or var
// token in column 1 (found by go/scanner, so lines inside a raw string or a
// comment do not count), with the comment lines directly above it, and each
// piece is parsed on its own behind a stand-in package clause: an error
// stays inside its declaration, and a lost closing brace no longer swallows
// the declarations after it. The header (package clause and imports) is
// parsed as it is; a file without a package clause still yields its
// declarations. When an error ends a function early (a lost opening brace
// ends it at its signature, a stray closing brace inside its body), what
// follows it in its piece, indented declarations included, is parsed again
// as the rest of its body. A package-level declaration whose name no tree
// holds is declared from its line, tagged "recovered", with the line as its
// extent: a line where func or type starts in column 1, and the lines of a
// const or var group.
//
// # Java
//
// Package fields come from the [JavaRoot] with the longest Root holding the
// file ("." for each field when none matches); the namespaces from the
// package declaration.
//
//	package a.b               a/b/                     module/package, at the name, in every file
//	class, interface, enum,   a/b/C#, a/b/Outer#Inner# type/class, interface/interface, enum/enum,
//	record, @interface                                 type/record, interface/annotation
//	method m (n-th of name)   a/b/C#m(+n).             method; annotation element: method/element
//	constructor (n-th)        a/b/C#`<init>`(+n).      constructor (compact: constructor/compact)
//	field f, interface const  a/b/C#f.                 field; constant when static final or in an
//	                                                   interface
//	enum constant             a/b/E#A.                 constant/enum-constant
//	record component          a/b/R#x.                 field/component (private)
//	parameters, locals, type  local <n>                parameter (varargs, type-parameter),
//	parameters, local classes                          variable (resource, pattern), type
//
// Overloads are numbered in source order per name and type (ids.Overload),
// constructors among constructors. Visibility comes from the modifiers;
// none is package, but public for interface and annotation members and enum
// constants, and private for enum constructors. Tags are the modifiers and
// "@Annotation" names. Signature is the header from the first modifier
// after the annotations up to the body.
//
// Type names resolve, in order: a type parameter (to its local, and for
// member access to its first bound), the enclosing types and their nested
// types, the file's top-level types (a Ref), a single-type import (a
// MentionQualified of it), a common java.lang type (nothing), else a guess:
// MentionQualified "<package>.Name", one per wildcard import (four at most),
// and a MentionName Name, Unique, kinds type, interface and enum. A dotted
// name resolves through its head when the head is a known type, else as a
// fully qualified name. Imports: a single-type import is a MentionQualified
// "a.b.C" and a wildcard one "a.b" (the package declaration), relation
// import; import static a.B.m is a MentionMember "a.B#m", import static a.B.*
// a MentionQualified "a.B".
//
// References. A local is a Ref; a field of the current or an enclosing
// type of this file is a Ref; a static-imported name is a member of its
// owner; another bare name is a MentionMember "<current type>#name" (an
// inherited field). A call m(…) without a receiver goes to the innermost
// enclosing type of this file declaring m, a static import, or the current
// type (MentionMember, the linker walking supertypes). A receiver's type is
// known for this and super, a local or field with a declared type (var takes
// the initializer's new T(…) or cast), new T(…), a cast, and a type name (a
// static access). A call on a type of this file links straight to the one
// overload whose arity fits; otherwise it is a MentionMember. new T(…) is a
// type reference and a call of T#`<init>` (straight to the constructor that
// fits, or to T itself when T declares none); this(…) and super(…) likewise.
// A method reference T::m or T::new is a call. extends is relation inherits
// (for an interface too), implements relation implements. A member of a
// receiver whose type is unknown is a MentionName, Unique (kinds method, or
// field and constant). A member of a java.lang type produces nothing.
//
// Broken files. A type keyword and name inside an ERROR node start a
// recovered type that owns the members that follow (no visibility, tagged
// "recovered"). In a file with errors, a top-level or recovered type that
// starts indented is nested in the last less indented one (an error that
// closed the outer class early leaves its nested types at the top).
//
// # TypeScript, TSX and JavaScript
//
// One scheme for all three ("ts"). The module is the file's path relative
// to the [TSRoot] with the longest Root holding it (the workspace root when
// none does) without its extension (ids.TSModule); package fields from that
// root.
//
//	class C (and abstract)    `m`/C#               type/class (type/abstract-class)
//	method, constructor       `m`/C#m(), `m`/C#constructor().   method, constructor
//	get/set p                 `m`/C#p.             property/getter, property/setter
//	field p, #p, ctor param   `m`/C#p., `m`/C#`#p`. property (parameter-property)
//	interface I, members      `m`/I#, I#p., I#m(). interface; property, method
//	type T = …                `m`/T#               type/alias
//	enum E, members           `m`/E#, `m`/E#A.     enum; constant/enum-member
//	function f, declare fn    `m`/f().             function (generator, signature)
//	const/let/var v           `m`/v.               constant or variable; function/arrow (or
//	                                               /function) when the value is a function
//	namespace N (a.b.c)       `m`/N/, `m`/N/x.     module/namespace; members inside it
//	export default class {}   `m`/default#, default().  the name the checker gives it
//	parameters, locals,       local <n>            parameter (type-parameter), variable,
//	everything in a body                           constant, function, type
//
// Visibility: an exported module or namespace member (an export statement
// or an export list) is public, any other private, except in a file that is no
// module (no import or export, nothing CommonJS), whose top-level names every
// script of the page sees: public; a class member has its
// accessibility modifier, private for #p, else public. Tags are the modifier
// keywords and "@decorator" names.
//
// Imports. A relative specifier ("./x", "../y") is a MentionModule of the
// workspace-relative path with suffixes ids.TSExtensions, relation import;
// a specifier with a .js-family extension also mentions the path without it
// (ESM TypeScript imports "./x.js" for x.ts). Each named import is a
// MentionQualified "<module>.<name>" and "<module>/index.<name>" (when the
// specifier has no extension). require("./x") and import("./x") are module
// mentions too; export * from and export {…} from use relation exports. A
// bare package specifier produces nothing, and names imported from it
// produce nothing where they are used.
//
// References. Names resolve by lexical scope: function and block scopes,
// var hoisted to its function, declarations of a block bound before its
// statements (functions and classes are usable before they appear), catch
// and for bindings, destructuring patterns. A local or a declaration of this
// module is a Ref; an imported name is a MentionQualified of each of its
// module names and a MentionName of its exported name, Unique; a namespace
// import's member ns.f is a MentionQualified "<module>.f". A member access
// is a MentionMember "<owner>#name" when the owner is known: this (the class),
// super (the extends target), a class, enum or namespace of this module or
// an imported name, a local with a type annotation or new C() initializer.
// Otherwise a member is a MentionName, Unique (kinds method, property,
// constant), and a bare unknown name (not a well-known global) a MentionName,
// Unique. JSX: an element whose name is capitalized or dotted is a call of
// that name; intrinsic elements produce nothing. extends is inherits,
// implements implements, interface extends inherits.
//
// Broken files. A class keyword and name left loose at the top of the tree
// (truncation, a missing brace) start a recovered class that owns the
// members after them; a property name followed by parameters is a recovered
// method whose body is the indented statements that follow.
//
// # Anchors in code
//
// Every walker records the anchors its code names by a literal: environment variables (Go's
// os.Getenv and kin; TypeScript's and JavaScript's process.env, import.meta.env, Bun and Deno),
// routes a server declares (an anchor it defines) and routes a client requests (an inferred
// mention the linker fits to a defined route). The forms read, and those not, are listed in
// goroutes.go, goclients.go, javaroutes.go, javaclients.go and tsanchors.go; the path rules
// they use are in routes.go. Each is syntax only: a route is the framework's when the receiver
// was made by its constructor in the file, its declared type or an annotation is imported from
// the framework, or the file imports it, never by a checked type. The exact tier keeps them
// (graph.Linker keeps the facts only the syntactic tier has). A prefix one file puts on the
// routes another declares is a mount (graph.MountFact; tsmounts.go, gomounts.go, javamounts.go),
// which the graph service applies across files (graph.Mounts).
//
// # Where a syntactic id cannot match the exact tier
//
// Beyond the list in package ids:
//
//   - Go: a file outside every module (the exact tier has the build's own
//     name for its package); a declaration recovered from a line of a broken
//     file has no subkind and the line as its extent.
//   - Java: implicit members are not declared (default constructor, a
//     record's canonical constructor and accessors, an enum's values and
//     valueOf); where the exact tier numbers an implicit constructor among
//     the explicit ones, the explicit constructors' disambiguators shift.
//     Members of anonymous classes, enum constant bodies and local classes
//     have no declarations. A type recovered from a broken file is nested by
//     indentation, which can be wrong.
//   - TypeScript: a constructor is C#constructor(). (scip-typescript writes
//     `<constructor>`); accessors are terms C#p.; a named default export is
//     declared under its local name; members of object literals and type
//     literals are not declared; the contents of declare module "x" are not
//     declared.
//   - Every language: a type name the syntax cannot resolve is mentioned
//     under a guessed qualified name and a Unique name; neither links when
//     the guess is wrong and the name is not unique.
//
// # Parser limitations seen
//
// gotreesitter before v0.59.0 read these languages with an engine of its own,
// which misparsed some valid code (Go's nested function literals, one reason
// Go moved to go/parser; a Java switch, minified JavaScript) and whose speed
// varied about tenfold with the code's shape. Since then they parse on its port
// of tree-sitter's C core; see BENCH.md.
package syntactic
