package syntactic

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// The default tree-sitter parse limit, used when [Options.Deadline] is zero,
// grows with the file: DefaultDeadline plus DefaultDeadlinePerKiB for every KiB
// of input, at most DefaultDeadlineMax, of the parse's own CPU time (doc.go).
// Tree-sitter's parse speed varies about tenfold with the code's shape
// (BENCH.md), and a fixed bound cut the slowest large files short.
const (
	DefaultDeadline       = 300 * time.Millisecond
	DefaultDeadlinePerKiB = 10 * time.Millisecond
	DefaultDeadlineMax    = 3 * time.Second
)

// Options configure the extractors. They are part of every extractor's
// [graph.Extractor.Version], so a change of options changes the cache key.
type Options struct {
	// GoModules are the workspace's Go modules. A file's package import path
	// is the module path of the module with the longest Root that holds the
	// file, followed by the file's directory relative to that Root.
	GoModules []GoModule
	// Java names the package fields of Java symbols, per source root: the
	// entry with the longest Root that holds the file applies ("" holds
	// every file). With no matching entry the fields are empty.
	Java []JavaRoot
	// TS are the TypeScript and JavaScript package roots: the entry with the
	// longest Root that holds the file gives its package fields, and the
	// module name is the file's path relative to that Root ([ids.TSModule]).
	// With no matching entry the root is the workspace root and the package
	// fields are empty.
	TS []TSRoot
	// Deadline, DeadlinePerKiB and DeadlineMax bound the CPU time of each
	// tree-sitter parse (every language but Go, whose go/parser needs no
	// bound) at Deadline plus DeadlinePerKiB per KiB of the file, at most
	// DeadlineMax (0: no cap). With Deadline 0 all three take their defaults
	// ([DefaultDeadline], [DefaultDeadlinePerKiB], [DefaultDeadlineMax]);
	// with Deadline set, the other two are used as given, so Deadline alone
	// is a fixed bound. A parse that runs out yields the facts of its partial
	// tree, and the fragment's file is marked [graph.File.Partial] and
	// [graph.File.Stopped]. Time spent waiting for a parse slot (see
	// [ParseSlots]) or off the CPU does not count.
	Deadline       time.Duration
	DeadlinePerKiB time.Duration
	DeadlineMax    time.Duration
	// MemoryBudget caps one tree-sitter parse's arena and scratch memory in
	// bytes; 0 keeps the parser's default (the larger of 512 MiB and 512
	// bytes per input byte). A parse that exceeds it is stopped like one past its
	// deadline.
	MemoryBudget int64
}

// GoModule is one Go module of the workspace.
type GoModule struct {
	// Root is the workspace-relative, slash-separated directory holding its
	// go.mod; "" or "." for the workspace root.
	Root string
	// Path is the module path from the go.mod's module directive.
	Path string
}

// JavaRoot gives the package fields of the Java files under Root.
type JavaRoot struct {
	Root    string
	Package ids.Package
}

// TSRoot is one TypeScript or JavaScript package root.
type TSRoot struct {
	Root    string
	Package ids.Package
}

// codeVersion changes whenever the facts emitted for some input change: Java's, Go's (its walker
// is go/ast's, the others' tree-sitter's) and TypeScript's and JavaScript's, each its own.
const (
	codeVersion   = "8"
	goCodeVersion = "11"
	tsCodeVersion = "10"
)

// deadlines is the effective base, per-KiB step and cap.
func (o Options) deadlines() (base, perKiB, max time.Duration) {
	if o.Deadline <= 0 {
		return DefaultDeadline, DefaultDeadlinePerKiB, DefaultDeadlineMax
	}
	return o.Deadline, max0(o.DeadlinePerKiB), max0(o.DeadlineMax)
}

func max0(d time.Duration) time.Duration { return max(d, 0) }

// DeadlineFor is the parse limit (CPU time) of a file of size bytes under o.
func (o Options) DeadlineFor(size int) time.Duration {
	base, perKiB, limit := o.deadlines()
	d := base + time.Duration(int64(perKiB)*int64(size)/1024)
	if limit > 0 && d > limit {
		d = max(limit, base)
	}
	return d
}

// version is codeVersion plus a digest of the options one language reads.
func (o Options) version(l language) string {
	h := sha256.New()
	base, perKiB, limit := o.deadlines()
	fmt.Fprintf(h, "%d\x00%d\x00%d\x00%d\x00", base, perKiB, limit, o.MemoryBudget)
	switch l {
	case langGo:
		for _, m := range o.GoModules {
			fmt.Fprintf(h, "go\x00%s\x00%s\x00", cleanRoot(m.Root), m.Path)
		}
	case langJava:
		for _, j := range o.Java {
			fmt.Fprintf(h, "java\x00%s\x00%s\x00%s\x00%s\x00", cleanRoot(j.Root), j.Package.Manager, j.Package.Name, j.Package.Version)
		}
	default:
		for _, t := range o.TS {
			fmt.Fprintf(h, "ts\x00%s\x00%s\x00%s\x00%s\x00", cleanRoot(t.Root), t.Package.Manager, t.Package.Name, t.Package.Version)
		}
	}
	v := codeVersion
	switch l {
	case langGo:
		v = goCodeVersion
	case langTS, langTSX, langJS, langVue:
		v = tsCodeVersion
	}
	return v + "+" + hex.EncodeToString(h.Sum(nil))[:12]
}

// cleanRoot is root as a clean slash path, "" for the workspace root.
func cleanRoot(root string) string {
	root = strings.Trim(path.Clean("/"+strings.ReplaceAll(root, "\\", "/")), "/")
	return root
}

// under reports whether the slash path p lies inside root ("" holds all) and
// returns p relative to root.
func under(root, p string) (string, bool) {
	if root == "" {
		return p, true
	}
	if rest, ok := strings.CutPrefix(p, root+"/"); ok {
		return rest, true
	}
	return "", false
}

// goPackage is the module path and import path of the package holding the
// Go file at p. A file outside every module gets its directory as the import
// path and an empty module.
func (o Options) goPackage(p string) (module, importPath string) {
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	best := -1
	for i, m := range o.GoModules {
		r := cleanRoot(m.Root)
		if r != "" && dir != r && !strings.HasPrefix(dir, r+"/") {
			continue
		}
		if best < 0 || len(r) > len(cleanRoot(o.GoModules[best].Root)) {
			best = i
		}
	}
	if best < 0 {
		if dir == "" {
			return "", "."
		}
		return "", dir
	}
	m := o.GoModules[best]
	r := cleanRoot(m.Root)
	rel := dir
	if r != "" {
		rel = strings.TrimPrefix(strings.TrimPrefix(dir, r), "/")
	}
	if rel == "" {
		return m.Path, m.Path
	}
	return m.Path, m.Path + "/" + rel
}

// javaPackage is the package fields of the Java file at p.
func (o Options) javaPackage(p string) ids.Package {
	best, bestLen := ids.Package{}, -1
	for _, j := range o.Java {
		r := cleanRoot(j.Root)
		if _, ok := under(r, p); ok && len(r) > bestLen {
			best, bestLen = j.Package, len(r)
		}
	}
	return best
}

// tsRoot is the package root (clean, "" for the workspace) and package fields
// of the TypeScript or JavaScript file at p.
func (o Options) tsRoot(p string) (string, ids.Package) {
	root, pkg, bestLen := "", ids.Package{}, -1
	for _, t := range o.TS {
		r := cleanRoot(t.Root)
		if _, ok := under(r, p); ok && len(r) > bestLen {
			root, pkg, bestLen = r, t.Package, len(r)
		}
	}
	return root, pkg
}

// NewGo is the Go extractor: *.go files.
func NewGo(o Options) graph.Extractor { return newExtractor(langGo, o) }

// NewJava is the Java extractor: *.java files.
func NewJava(o Options) graph.Extractor { return newExtractor(langJava, o) }

// NewTypeScript is the TypeScript extractor: *.ts, *.mts and *.cts files.
func NewTypeScript(o Options) graph.Extractor { return newExtractor(langTS, o) }

// NewTSX is the TSX extractor: *.tsx files.
func NewTSX(o Options) graph.Extractor { return newExtractor(langTSX, o) }

// NewJavaScript is the JavaScript extractor: *.js, *.jsx, *.mjs and *.cjs.
func NewJavaScript(o Options) graph.Extractor { return newExtractor(langJS, o) }

// NewVue is the single-file component extractor: *.vue files, their scripts read as TypeScript or
// JavaScript in place (sfc.go).
func NewVue(o Options) graph.Extractor { return newExtractor(langVue, o) }

// Register adds the Go, Java, TypeScript, TSX, JavaScript and component extractors to r with
// their file rules.
func Register(r *graph.Registry, o Options) error {
	for _, e := range fileLangs {
		rules := make([]graph.Rule, len(e.globs))
		for i, g := range e.globs {
			rules[i] = graph.Rule{Glob: g}
		}
		if err := r.Register(newExtractor(e.lang, o), rules...); err != nil {
			return err
		}
	}
	return nil
}

// fileLangs are the languages read here and their files.
var fileLangs = []struct {
	lang  language
	globs []string
}{
	{langGo, []string{"*.go"}},
	{langJava, []string{"*.java"}},
	{langTS, []string{"*.ts", "*.mts", "*.cts"}},
	{langTSX, []string{"*.tsx"}},
	{langJS, []string{"*.js", "*.jsx", "*.mjs", "*.cjs"}},
	{langVue, []string{"*.vue"}},
}

// langOf is the language of the file p by fileLangs, 0 for one not read here.
func langOf(p string) language {
	base := strings.ToLower(path.Base(p))
	for _, e := range fileLangs {
		for _, g := range e.globs {
			if ok, _ := path.Match(g, base); ok {
				return e.lang
			}
		}
	}
	return 0
}
