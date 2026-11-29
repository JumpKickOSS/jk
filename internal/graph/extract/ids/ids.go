// Package ids builds the symbol ids the language extractors share, so that a
// syntactic-tier fact and an exact-tier fact about one declaration carry the
// same id and the exact one supersedes the syntactic one by id, not only by
// span. It has no dependencies beyond internal/graph: a type-checker-based
// extractor uses it as well as the tree-sitter one.
//
// # Go
//
//	go gomod <module path> . `<import path>`/<descriptors>
//
// The scheme is "go", the manager "gomod", the package field the module path
// of the module that holds the package ("" for the standard library and for a
// package whose module is not known), the version always empty (a workspace
// module has none, and a syntactic extractor cannot know a dependency's). The
// first descriptor is one namespace holding the whole import path; then, as
// go/types qualifies objects:
//
//	package-level type T           `p`/T#
//	method M of T or *T            `p`/T#M().
//	field F of struct T            `p`/T#F.
//	method M of interface I        `p`/I#M().
//	func F                         `p`/F().
//	package-level var or const V   `p`/V.
//	the package itself             `p`/
//
// Go has no overloads, so a method's disambiguator is always empty. Type
// parameters are not part of an id. Anything declared inside a function is a
// local symbol ("local <n>"), as is a method or field of a type declared
// inside a function.
//
// # Java
//
//	java <manager> <package> <version> <pkg segments>/…/<Type>#…<member>
//
// Package fields come from the build (the extractor's options); the syntactic
// tier writes what it is given and "." for what it is not. Every segment of
// the package declaration is one namespace, a nested type follows its owner
// (Outer#Inner#), a field or enum constant is a term (Type#f.), a method
// Type#m(<dis>). and a constructor Type#`<init>`(<dis>). The disambiguator
// is the overload's position among the members of that name in its type, in
// source order: "" for the first, "+1" for the second, and so on (as
// scip-java numbers them). Anonymous and local classes are local symbols.
//
// # TypeScript and JavaScript
//
//	ts <manager> <package> <version> `<module>`/<descriptors>
//
// One scheme for both languages, since one module system links them. The
// module is the file's path relative to the package root with its extension
// removed (src/a/b.ts and src/a/b.js both give src/a/b; index files keep
// their name). Declarations follow the export name where the syntax says it:
// class C#, interface I#, type alias T#, enum E# with members E#A., function
// f()., variable or constant v., class member C#m(). or C#p., namespace N/.
//
// # Where a syntactic id cannot match the exact one
//
//   - Java overloads, when the exact tier uses another disambiguator scheme
//     (an erased signature): the syntactic tier only knows source order.
//   - Package fields (manager, package, version) the syntactic extractor was
//     not given.
//   - TypeScript default exports (the checker names them "default"),
//     re-exports under another name, and declaration merging.
//   - Local symbols: every extractor numbers its own.
//
// The linker reconciles these by position: an exact declaration whose name
// span starts where a syntactic declaration's does replaces it, and facts
// from the syntactic id follow the exact one; a syntactic reference or
// mention at a span where the exact tier has an occurrence is dropped.
// Mentions resolve by [graph.Symbol.Qualified], which ignores the package
// fields and disambiguators, so a qualified name written by either tier finds
// the declaration of the other.
package ids

import (
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Schemes of the shared ids.
const (
	SchemeGo   = "go"
	SchemeJava = "java"
	SchemeTS   = "ts"
)

// Package names the package fields of a symbol: the package manager, the
// package's name and its version, each "" when not known.
type Package struct {
	Manager, Name, Version string
}

// Go is the symbol of descs inside the package at importPath of module.
// With no descs it is the package itself.
func Go(module, importPath string, descs ...graph.Descriptor) graph.Symbol {
	d := make([]graph.Descriptor, 0, 1+len(descs))
	d = append(d, graph.Descriptor{Kind: graph.Namespace, Name: importPath})
	return graph.Symbol{Scheme: SchemeGo, Manager: "gomod", Package: module, Descriptors: append(d, descs...)}
}

// Java is the symbol of descs inside the Java package javaPackage ("a.b.c",
// "" for the unnamed package).
func Java(p Package, javaPackage string, descs ...graph.Descriptor) graph.Symbol {
	var d []graph.Descriptor
	if javaPackage != "" {
		for _, seg := range strings.Split(javaPackage, ".") {
			d = append(d, graph.Descriptor{Kind: graph.Namespace, Name: seg})
		}
	}
	return graph.Symbol{Scheme: SchemeJava, Manager: p.Manager, Package: p.Name, Version: p.Version,
		Descriptors: append(d, descs...)}
}

// JavaConstructor is the name a constructor's method descriptor carries.
const JavaConstructor = "<init>"

// Overload is the disambiguator of the n-th (0-based) member of one name in
// its type: "" for the first, "+1" for the second.
func Overload(n int) string {
	if n <= 0 {
		return ""
	}
	return "+" + strconv.Itoa(n)
}

// TS is the symbol of descs inside module (see [TSModule]).
func TS(p Package, module string, descs ...graph.Descriptor) graph.Symbol {
	d := make([]graph.Descriptor, 0, 1+len(descs))
	d = append(d, graph.Descriptor{Kind: graph.Namespace, Name: module})
	return graph.Symbol{Scheme: SchemeTS, Manager: p.Manager, Package: p.Name, Version: p.Version,
		Descriptors: append(d, descs...)}
}

var tsExtensions = []string{".d.ts", ".d.mts", ".d.cts", ".tsx", ".ts", ".mts", ".cts", ".jsx", ".js", ".mjs", ".cjs"}

// TSModule is the module name of a file at a slash-separated path relative to
// its package root: the path without its script extension.
func TSModule(path string) string {
	for _, ext := range tsExtensions {
		if strings.HasSuffix(path, ext) && len(path) > len(ext) {
			return path[:len(path)-len(ext)]
		}
	}
	return path
}

// TSExtensions are the suffixes a module mention tries after the bare path,
// in order, so `import "./b"` finds b.ts, b.tsx, b.js, … or b/index.*.
var TSExtensions = []string{".ts", ".tsx", ".d.ts", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts",
	"/index.ts", "/index.tsx", "/index.js", "/index.jsx"}

// Local is the n-th local symbol of a file.
func Local(n int) graph.Symbol { return graph.LocalSymbol(strconv.Itoa(n)) }

// Descriptor shorthands.

// Type is a type descriptor.
func Type(name string) graph.Descriptor { return graph.Descriptor{Kind: graph.Type, Name: name} }

// Term is a term descriptor (field, constant, variable).
func Term(name string) graph.Descriptor { return graph.Descriptor{Kind: graph.Term, Name: name} }

// Method is a method descriptor with a disambiguator.
func Method(name, dis string) graph.Descriptor {
	return graph.Descriptor{Kind: graph.Method, Name: name, Disambiguator: dis}
}

// Namespace is a namespace descriptor.
func Namespace(name string) graph.Descriptor {
	return graph.Descriptor{Kind: graph.Namespace, Name: name}
}
