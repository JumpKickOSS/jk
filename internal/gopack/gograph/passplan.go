package gograph

import (
	"bufio"
	"context"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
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
//  4. On this platform, groups of custom build tags (integration, sqlite_vtable, …): per file the
//     fewest of its tags that build it, merged into one group while every file of the group is
//     still built with the union, at most maxTagPasses groups.
//
// Every one of these passes lists without export data and checks the dependencies from source
// without function bodies (Member.ExportDeps compiles them instead): nothing compiles for another
// platform or tag set, and cgo never runs.
//
// Files no pass builds stay with their syntactic facts.

// maxTagPasses bounds the tag groups of one module.
const maxTagPasses = 4

// passSpec is a planned pass: its configuration and the files predicted for it.
type passSpec struct {
	name   string
	goos   string
	goarch string
	cgo    bool
	tags   []string
	source bool // listed without export data, dependencies type-checked from source
	files  map[string]bool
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
// on for this platform's builds.
func planPasses(root string, remaining map[string]bool, plats []string, hostCgo bool) []*passSpec {
	host, arch := runtime.GOOS, runtime.GOARCH
	var cands []*passSpec
	if hostCgo {
		cands = append(cands, &passSpec{name: "CGO_ENABLED=0", goos: host, goarch: arch})
	}
	for _, goos := range plats {
		cands = append(cands, &passSpec{name: "GOOS=" + goos, goos: goos, goarch: passArch(goos, arch)})
	}
	if !hostCgo {
		cands = append(cands, &passSpec{name: "cgo", goos: host, goarch: arch, cgo: true, source: true})
	}
	for _, goos := range plats {
		cands = append(cands, &passSpec{name: "GOOS=" + goos + " cgo", goos: goos, goarch: passArch(goos, arch), cgo: true, source: true})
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
			f.tags = BuildTags(root, map[string]bool{rel: true})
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
	return append(out, tagGroups(left, host, arch, hostCgo)...)
}

// tagGroups groups files that need custom tags into at most maxTagPasses passes on this platform.
func tagGroups(left []*constrained, host, arch string, hostCgo bool) []*passSpec {
	var out []*passSpec
	for len(left) > 0 && len(out) < maxTagPasses {
		g := &passSpec{goos: host, goarch: arch, cgo: hostCgo, files: map[string]bool{}}
		var in []*constrained
		var rest []*constrained
		for _, f := range left {
			need, cgo := fewestTags(f, host, arch, hostCgo)
			if need == nil {
				continue // no set of its own tags builds it here: it stays syntactic
			}
			try := &passSpec{goos: host, goarch: arch, cgo: g.cgo || cgo, tags: union(g.tags, need)}
			ctx := try.context()
			if !f.builtBy(ctx) || slices.ContainsFunc(in, func(o *constrained) bool { return !o.builtBy(ctx) }) {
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
		if g.cgo != hostCgo {
			g.name += " cgo"
		}
		g.source = g.cgo // export data would compile the package's C once per group
		out = append(out, g)
		left = rest
	}
	return out
}

// fewestTags is the smallest subset of f's custom tags that builds it on this platform (with
// cgo as here, else with cgo on and true); nil when none does. Subsets are tried by size, up to
// 2^10 of them.
func fewestTags(f *constrained, host, arch string, hostCgo bool) ([]string, bool) {
	tags := f.tags
	if len(tags) > 10 {
		tags = tags[:10]
	}
	for _, cgo := range []bool{hostCgo, true} {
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
			s := &passSpec{goos: host, goarch: arch, cgo: cgo, tags: set}
			if f.builtBy(s.context()) {
				best = set
			}
		}
		if best != nil {
			return best, cgo
		}
		if hostCgo {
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
	cmd := exec.CommandContext(ctx, bin, "env", "CGO_ENABLED")
	cmd.Env = m.env()
	if dir := m.Dir; dir != "" {
		cmd.Dir = dir
	} else {
		cmd.Dir = m.Root
	}
	if out, err := cmd.Output(); err == nil {
		on = strings.TrimSpace(string(out)) == "1"
		m.cgo = &on
	}
	return on
}

// ignoredByConvention reports whether the file's //go:build line requires the ignore tag (a
// conjunct of the expression): the go command's convention for a file no build includes.
func ignoredByConvention(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "//") {
			return false // constraints come before the package clause
		}
		if !constraint.IsGoBuild(line) {
			continue
		}
		x, err := constraint.Parse(line)
		if err != nil {
			return false
		}
		return requires(x, "ignore")
	}
	return false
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
