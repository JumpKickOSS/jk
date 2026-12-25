package gograph

import (
	"bufio"
	"context"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/proc"
)

// Which passes run (planPasses)
//
// The files the host pass leaves are read by build constraints before any go list runs: each goes
// to the first pass, in order, whose configuration builds it (go/build's MatchFile, the go
// command's own reading of file names and //go:build lines, plus import "C" against the pass's
// cgo setting). A pass no file goes to is not listed, so a member whose only constrained files
// are for windows lists windows alone (cobra: five other platforms before, each compiling the
// standard library for itself on a cold cache).
//
//  1. CGO_ENABLED=0 on this platform, when cgo is on here: the !cgo fallbacks of cgo packages.
//  2. Each other platform, cgo off.
//  3. Each platform, cgo on, without running cgo (no C compiler for another platform, and none
//     needed here when the host has none): import "C" is an opaque package (go/types'
//     FakeImportC): uses of Go symbols bind as they do anywhere, a C name is nothing a Go symbol
//     could be.
//  4. Groups of custom build tags (integration, sqlite_vtable, …): per file the fewest of its
//     tags that build it, merged into one group while every file of the group is still built
//     with the union, and the union builds in each directory of the group just what the group's
//     tags or the file's own build there, no two of those declaring one top-level name: `man`
//     and `generate` files of one package main (each a main of its own, beside a main.go that is
//     !man && !generate) are two groups, not one package with three mains. At most maxTagPasses
//     groups. A group is on this platform, or on the first
//     other platform where a set of the file's tags builds it when none builds it here (a
//     bench && !linux file on Linux: no platform pass sets bench, no tag pass here builds it).
//
//  5. Programs: a file with custom tags whose package, built with the fewest of them, declares
//     one of its top-level names again in another file (a man.go or docs.go with a func main of
//     its own, beside the package's main.go) is no package any tag set builds: the go command
//     builds it as a program of files named on its command line (go run -tags man man.go app.go;
//     //go:generate go run docs.go app.go). Such a file is read so, one pass each, at most
//     maxProgramPasses: the file and its directory's files those tags build that declare none
//     of its names, named, with the member's tags alone (a named file's constraint is not
//     consulted, and a tag such as generate set for every dependency can break one).
//
// Every one of these passes lists without export data and checks the dependencies from source
// without function bodies (Member.ExportDeps compiles them instead): nothing compiles for another
// platform or tag set, and cgo never runs.
//
// Files no pass builds stay with their syntactic facts.

// maxTagPasses bounds the tag groups of one module.
const maxTagPasses = 4

// maxProgramPasses bounds the programs of named files of one module (a listing each).
const maxProgramPasses = 4

// passSpec is a planned pass: its configuration and the files predicted for it.
type passSpec struct {
	name   string
	goos   string
	goarch string
	cgo    bool
	tags   []string
	source bool // listed without export data, dependencies type-checked from source
	files  map[string]bool
	// named are the files of a program (absolute), listed by name rather than as a package:
	// files is then the one file the program is read for.
	named []string
}

func (s *passSpec) context() *build.Context {
	c := build.Default
	c.GOOS, c.GOARCH, c.CgoEnabled = s.goos, s.goarch, s.cgo
	c.BuildTags = s.tags
	c.ToolTags = slices.Clone(build.Default.ToolTags)
	return &c
}

// constrained is what the planner knows of one file left by the host pass.
type constrained struct {
	rel, abs string
	usesC    bool
	tags     []string // custom tags its constraint names
	at       int      // the tag passes' target that builds it (tagGroups)
}

func (f *constrained) builtBy(c *build.Context) bool {
	ok, err := c.MatchFile(filepath.Dir(f.abs), filepath.Base(f.abs))
	return err == nil && ok && (!f.usesC || c.CgoEnabled)
}

// usesCgo reports whether the file at path imports "C".
func usesCgo(path string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		return false
	}
	for _, im := range f.Imports {
		if p, err := strconv.Unquote(im.Path.Value); err == nil && p == "C" {
			return true
		}
	}
	return false
}

// planPasses assigns remaining's files (workspace-relative) to passes; hostCgo is whether cgo is
// on for this platform's builds, base the member's own build tags, which every pass sets.
func planPasses(root string, remaining map[string]bool, plats []string, hostCgo bool, base []string) []*passSpec {
	host, arch := runtime.GOOS, runtime.GOARCH
	base = union(nil, base)
	var cands []*passSpec
	if hostCgo {
		cands = append(cands, &passSpec{name: "CGO_ENABLED=0", goos: host, goarch: arch, tags: base})
	}
	for _, goos := range plats {
		cands = append(cands, &passSpec{name: "GOOS=" + goos, goos: goos, goarch: passArch(goos, arch), tags: base})
	}
	if !hostCgo {
		cands = append(cands, &passSpec{name: "cgo", goos: host, goarch: arch, cgo: true, source: true, tags: base})
	}
	for _, goos := range plats {
		cands = append(cands, &passSpec{name: "GOOS=" + goos + " cgo", goos: goos, goarch: passArch(goos, arch), cgo: true, source: true, tags: base})
	}
	rels := make([]string, 0, len(remaining))
	for f := range remaining {
		rels = append(rels, f)
	}
	slices.Sort(rels)
	var left []*constrained
	ctxs := make([]*build.Context, len(cands))
	for i, c := range cands {
		ctxs[i] = c.context()
	}
	for _, rel := range rels {
		f := &constrained{rel: rel, abs: filepath.Join(root, filepath.FromSlash(rel))}
		f.usesC = usesCgo(f.abs)
		placed := false
		for i, c := range cands {
			if f.builtBy(ctxs[i]) {
				if c.files == nil {
					c.files = map[string]bool{}
				}
				c.files[rel] = true
				placed = true
				break
			}
		}
		if !placed {
			f.tags = slices.DeleteFunc(BuildTags(root, map[string]bool{rel: true}), func(t string) bool { return slices.Contains(base, t) })
			if len(f.tags) > 0 {
				left = append(left, f)
			}
		}
	}
	var out []*passSpec
	for _, c := range cands {
		if len(c.files) > 0 {
			out = append(out, c)
		}
	}
	return append(out, tagGroups(left, plats, host, arch, hostCgo, base)...)
}

// tagTarget is a platform a tag group may run on, and cgo as its platform passes have it.
type tagTarget struct {
	goos, goarch string
	cgo          bool
}

// tagGroups groups files that need custom tags into at most maxTagPasses passes, each on one
// platform: this one for a file some set of its tags builds here, else the first of plats where
// one does (cgo off there unless the file needs it). A file no set of its tags builds on any of
// them stays syntactic.
func tagGroups(left []*constrained, plats []string, host, arch string, hostCgo bool, base []string) []*passSpec {
	targets := []tagTarget{{host, arch, hostCgo}}
	for _, goos := range plats {
		targets = append(targets, tagTarget{goos, passArch(goos, arch), false})
	}
	var placed []*constrained
	dirs := dirFiles{}
	var programs []*passSpec
	for _, f := range left {
		f.at = slices.IndexFunc(targets, func(t tagTarget) bool {
			need, _ := fewestTags(f, t.goos, t.goarch, t.cgo, base)
			return need != nil
		})
		if f.at < 0 {
			continue
		}
		tt := targets[f.at]
		need, cgo := fewestTags(f, tt.goos, tt.goarch, tt.cgo, base)
		own := &passSpec{goos: tt.goos, goarch: tt.goarch, cgo: tt.cgo || cgo, tags: union(base, need)}
		named := dirs.program(f.abs, own.context())
		if named == nil {
			placed = append(placed, f)
			continue
		}
		if len(programs) < maxProgramPasses {
			p := &passSpec{name: "program " + f.rel, goos: tt.goos, goarch: tt.goarch, cgo: own.cgo, source: true,
				tags: base, files: map[string]bool{f.rel: true}, named: named}
			if tt.goos != host {
				p.name = "GOOS=" + tt.goos + " " + p.name
			}
			programs = append(programs, p)
		}
	}
	left = placed
	var out []*passSpec
	for len(left) > 0 && len(out) < maxTagPasses {
		tt := targets[left[0].at]
		g := &passSpec{goos: tt.goos, goarch: tt.goarch, cgo: tt.cgo, tags: base, files: map[string]bool{}}
		var in []*constrained
		var rest []*constrained
		for _, f := range left {
			if targets[f.at] != tt {
				rest = append(rest, f)
				continue
			}
			need, cgo := fewestTags(f, tt.goos, tt.goarch, tt.cgo, base)
			try := &passSpec{goos: tt.goos, goarch: tt.goarch, cgo: g.cgo || cgo, tags: union(g.tags, need)}
			ctx := try.context()
			if !f.builtBy(ctx) || slices.ContainsFunc(in, func(o *constrained) bool { return !o.builtBy(ctx) }) {
				rest = append(rest, f)
				continue
			}
			own, was := (&passSpec{goos: tt.goos, goarch: tt.goarch, cgo: cgo, tags: union(base, need)}).context(), g.context()
			if len(in) > 0 && slices.ContainsFunc(append(slices.Clone(in), f), func(o *constrained) bool {
				dir := filepath.Dir(o.abs)
				var by []*build.Context
				if slices.ContainsFunc(in, func(i *constrained) bool { return filepath.Dir(i.abs) == dir }) {
					by = append(by, was)
				}
				if filepath.Dir(f.abs) == dir {
					by = append(by, own)
				}
				return !dirs.merges(dir, by, ctx)
			}) {
				rest = append(rest, f)
				continue
			}
			g.tags, g.cgo = try.tags, try.cgo
			in = append(in, f)
			g.files[f.rel] = true
		}
		if len(in) == 0 {
			break
		}
		g.name = "-tags=" + strings.Join(g.tags, ",")
		if tt.goos != host {
			g.name = "GOOS=" + tt.goos + " " + g.name
		}
		if g.cgo != tt.cgo {
			g.name += " cgo"
		}
		g.source = g.cgo // export data would compile the package's C once per group
		out = append(out, g)
		left = rest
	}
	return append(out, programs...)
}

// dirFiles holds, by directory, the Go files in it (read once per plan).
type dirFiles map[string][]*dirFile

// dirFile is a Go file of a directory, its package clause and top-level names read on demand.
type dirFile struct {
	constrained
	read  bool
	pkg   string
	names []string // top-level functions (no methods), types, variables and constants; no _ or init
}

func (d dirFiles) of(dir string) []*dirFile {
	fs, ok := d[dir]
	if !ok {
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") {
				abs := filepath.Join(dir, e.Name())
				fs = append(fs, &dirFile{constrained: constrained{abs: abs, usesC: usesCgo(abs)}})
			}
		}
		d[dir] = fs
	}
	return fs
}

// merges reports whether union, the tags of a group and a file's own together, builds in dir
// just what the configurations by of the files there (the group's, the file's) build, and no two
// of those files of one package declare a top-level name both: a tag must not take out a file
// the other's build has (main.go behind !man && !generate) nor bring in a second main.
func (d dirFiles) merges(dir string, by []*build.Context, union *build.Context) bool {
	var built []*dirFile
	for _, f := range d.of(dir) {
		u := f.builtBy(union)
		if u != slices.ContainsFunc(by, func(c *build.Context) bool { return f.builtBy(c) }) {
			return false
		}
		if u {
			built = append(built, f)
		}
	}
	seen := map[string]bool{}
	for _, f := range built {
		f.parse()
		for _, n := range f.names {
			k := f.pkg + "." + n
			if seen[k] {
				return false
			}
			seen[k] = true
		}
	}
	return true
}

// program is the program file is built in when its package, built by ctx, declares one of
// file's top-level names in another file: file and the other files ctx builds there (tests
// aside) that declare none of its names, absolute and sorted. nil when the package builds.
func (d dirFiles) program(file string, ctx *build.Context) []string {
	fs := d.of(filepath.Dir(file))
	i := slices.IndexFunc(fs, func(f *dirFile) bool { return f.abs == file })
	if i < 0 {
		return nil
	}
	self := fs[i]
	self.parse()
	clash := false
	var named []string
	for _, f := range fs {
		if f == self || !f.builtBy(ctx) || strings.HasSuffix(f.abs, "_test.go") {
			continue
		}
		f.parse()
		if f.pkg != self.pkg {
			continue
		}
		if slices.ContainsFunc(f.names, func(n string) bool { return slices.Contains(self.names, n) }) {
			clash = true
			continue
		}
		named = append(named, f.abs)
	}
	if !clash {
		return nil
	}
	named = append(named, file)
	slices.Sort(named)
	return named
}

func (f *dirFile) parse() {
	if f.read {
		return
	}
	f.read = true
	af, err := parser.ParseFile(token.NewFileSet(), f.abs, nil, parser.SkipObjectResolution)
	if af == nil || err != nil {
		return
	}
	f.pkg = af.Name.Name
	add := func(id *ast.Ident) {
		if id.Name != "_" && id.Name != "init" {
			f.names = append(f.names, id.Name)
		}
	}
	for _, decl := range af.Decls {
		switch dd := decl.(type) {
		case *ast.FuncDecl:
			if dd.Recv == nil {
				add(dd.Name)
			}
		case *ast.GenDecl:
			for _, sp := range dd.Specs {
				switch sp := sp.(type) {
				case *ast.TypeSpec:
					add(sp.Name)
				case *ast.ValueSpec:
					for _, n := range sp.Names {
						add(n)
					}
				}
			}
		}
	}
}

// fewestTags is the smallest subset of f's custom tags that builds it on goos/arch with the base
// tags (with cgo as given, else with cgo on and true); nil when none does. Subsets are tried by
// size, up to 2^10 of them.
func fewestTags(f *constrained, goos, arch string, cgoOn bool, base []string) ([]string, bool) {
	tags := f.tags
	if len(tags) > 10 {
		tags = tags[:10]
	}
	for _, cgo := range []bool{cgoOn, true} {
		var best []string
		for mask := 1; mask < 1<<len(tags); mask++ {
			var set []string
			for i, t := range tags {
				if mask&(1<<i) != 0 {
					set = append(set, t)
				}
			}
			if best != nil && len(set) >= len(best) {
				continue
			}
			s := &passSpec{goos: goos, goarch: arch, cgo: cgo, tags: union(base, set)}
			if f.builtBy(s.context()) {
				best = set
			}
		}
		if best != nil {
			return best, cgo
		}
		if cgoOn {
			break
		}
	}
	return nil, false
}

func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, t := range b {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// hostCgo reports whether cgo is on for this member's builds here (go env CGO_ENABLED in the
// member's environment: the go command turns it off when no C compiler is found).
func (m *Member) hostCgo(ctx context.Context) bool {
	m.cmu.Lock()
	defer m.cmu.Unlock()
	if m.cgo != nil {
		return *m.cgo
	}
	on := false
	bin := m.GoBin
	if bin == "" {
		bin = "go"
	}
	cmd := proc.CommandContext(ctx, bin, "env", "CGO_ENABLED", "GOVERSION")
	cmd.Env = m.env()
	if dir := m.Dir; dir != "" {
		cmd.Dir = dir
	} else {
		cmd.Dir = m.Root
	}
	if out, err := cmd.Output(); err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		on = strings.TrimSpace(lines[0]) == "1"
		m.cgo = &on
		m.minor = -1
		if len(lines) > 1 {
			v := strings.TrimSpace(lines[1]) // go1.27.3, go1.28rc1
			if rest, ok := strings.CutPrefix(v, "go1."); ok {
				end := strings.IndexFunc(rest, func(r rune) bool { return r < '0' || r > '9' })
				if end < 0 {
					end = len(rest)
				}
				if n, err := strconv.Atoi(rest[:end]); err == nil {
					m.minor = n
				}
			}
		}
	}
	return on
}

// goVersion is the minor version of the member's go command (1.<minor>); -1 when unknown.
func (m *Member) goVersion(ctx context.Context) int {
	m.hostCgo(ctx)
	m.cmu.Lock()
	defer m.cmu.Unlock()
	if m.cgo == nil {
		return -1
	}
	return m.minor
}

// neverBuilt reports whether no configuration of a toolchain at Go 1.<minor> builds the file:
// its //go:build line requires the ignore tag (a conjunct of the expression: the go command's
// convention for a file no build includes), or no choice of the other tags and platforms
// satisfies it at that version (sentry-go's !go1.23 fallbacks under Go 1.27). minor < 0: unknown,
// the version terms count as free.
func neverBuilt(path string, minor int) bool {
	x := buildExpr(path)
	if x == nil {
		return false
	}
	if requires(x, "ignore") {
		return true
	}
	if minor < 0 {
		return false
	}
	var free []string
	constraint.Expr.Eval(x, func(tag string) bool {
		if _, ok := goMinor(tag); !ok && !slices.Contains(free, tag) {
			free = append(free, tag)
		}
		return false
	})
	if len(free) > 10 {
		return false
	}
	for mask := 0; mask < 1<<len(free); mask++ {
		if x.Eval(func(tag string) bool {
			if n, ok := goMinor(tag); ok {
				return n <= minor
			}
			return mask&(1<<slices.Index(free, tag)) != 0
		}) {
			return false
		}
	}
	return true
}

// goMinor is N of a go1.N release tag.
func goMinor(tag string) (int, bool) {
	rest, ok := strings.CutPrefix(tag, "go1.")
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil
}

// buildExpr is the file's //go:build expression; nil without one.
func buildExpr(path string) constraint.Expr {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "//") {
			return nil // constraints come before the package clause
		}
		if !constraint.IsGoBuild(line) {
			continue
		}
		x, err := constraint.Parse(line)
		if err != nil {
			return nil
		}
		return x
	}
	return nil
}

func requires(x constraint.Expr, tag string) bool {
	switch e := x.(type) {
	case *constraint.TagExpr:
		return e.Tag == tag
	case *constraint.AndExpr:
		return requires(e.X, tag) || requires(e.Y, tag)
	}
	return false
}

// cgoBlind reports whether a type error in a pass that checks cgo sources with import "C"
// opaque comes from that opacity: in a file that imports "C", about an operand whose type is
// C's or invalid for want of it (go-sqlite3: unsafe.Sizeof((*C.uint)(nil)) as an array length).
// Such a file's uses of Go symbols still bind; the error is the pass's blindness, not the file's.
func cgoBlind(msg string) bool {
	return strings.Contains(msg, "C.") || strings.Contains(msg, "invalid type") || strings.Contains(msg, "invalid operand")
}
