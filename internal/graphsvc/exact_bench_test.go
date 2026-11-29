package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/graph"
)

// legacyExtract is the Go pack's graph/extract as of 41a5898 (internal/gopack/pack.go), copied
// to measure it beside gograph.Member: per module, the host pass, then six GOOS passes and a
// build-tag pass in sequence, each a go/packages load (go list -export) of the packages with
// files still unread. It logs each pass's wall.
func legacyExtract(t *testing.T, ctx context.Context, root string, env []string, files []string) ([]*graph.Fragment, time.Duration) {
	start := time.Now()
	byModule := map[string]map[string]bool{}
	hasMod := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		mod, ok := gograph.ModuleOf(root, filepath.Join(root, filepath.Dir(filepath.FromSlash(f))), hasMod)
		if !ok {
			continue
		}
		if byModule[mod] == nil {
			byModule[mod] = map[string]bool{}
		}
		byModule[mod][f] = true
	}
	mods := make([]string, 0, len(byModule))
	for m := range byModule {
		mods = append(mods, m)
	}
	slices.Sort(mods)
	var out []*graph.Fragment
	for _, mod := range mods {
		remaining := byModule[mod]
		passes := [][]string{nil}
		for _, goos := range []string{"linux", "darwin", "windows", "freebsd", "solaris", "plan9"} {
			if goos != runtime.GOOS {
				passes = append(passes, []string{"GOOS=" + goos, "CGO_ENABLED=0"})
			}
		}
		for i := 0; i <= len(passes) && len(remaining) > 0; i++ {
			var penv, flags []string
			if i < len(passes) {
				penv = passes[i]
			} else {
				tags := gograph.BuildTags(root, remaining)
				if len(tags) == 0 {
					break
				}
				flags = []string{"-tags=" + strings.Join(tags, ",")}
			}
			patterns := legacyPatterns(mod, root, remaining)
			p0 := time.Now()
			x := &gograph.Extractor{Env: append(slices.Clone(env), penv...), BuildFlags: flags, Root: root}
			r, err := x.Extract(ctx, mod, patterns...)
			if err != nil {
				t.Logf("  legacy pass %s %v %v: %v", relTo(root, mod), penv, flags, err)
				continue
			}
			n := 0
			for _, f := range r.Fragments {
				g := gograph.Restrict(f, remaining)
				if g == nil {
					continue
				}
				out = append(out, g)
				for _, file := range g.Files {
					delete(remaining, file.Path)
					n++
				}
			}
			t.Logf("  legacy pass %-28s %-34s %3d packages loaded, %3d files read, %v", relTo(root, mod), fmt.Sprint(penv, flags), len(patterns), n, time.Since(p0).Round(time.Millisecond))
		}
	}
	return out, time.Since(start)
}

func relTo(root, p string) string {
	if r, err := filepath.Rel(root, p); err == nil {
		return filepath.ToSlash(r)
	}
	return p
}

func legacyPatterns(mod, root string, files map[string]bool) []string {
	set := map[string]bool{}
	for f := range files {
		rel, err := filepath.Rel(mod, filepath.Join(root, filepath.FromSlash(filepath.Dir(f))))
		if err != nil {
			continue
		}
		set["./"+filepath.ToSlash(rel)] = true
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	slices.Sort(out)
	return out
}

// trackedGo is every Go file the service would track under root.
func trackedGo(t *testing.T, root string) []string {
	all, _, err := walk(root, walkOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for p := range all {
		if strings.HasSuffix(p, ".go") {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// TestExactPassProfile measures one exact pass over a tree, the legacy way and through
// gograph.Member (BENCH.md):
//
//	JK_GRAPHSVC_DIR=<copy> JK_GOCACHE=<dir|cold> go test ./internal/graphsvc -run TestExactPassProfile -v
//
// JK_GOCACHE=cold gives each arm a fresh, empty build cache under /var/tmp (removed after).
func TestExactPassProfile(t *testing.T) {
	root := os.Getenv("JK_GRAPHSVC_DIR")
	if root == "" || testing.Short() {
		t.Skip("set JK_GRAPHSVC_DIR")
	}
	ctx := context.Background()
	files := trackedGo(t, root)
	cacheFor := func(arm string) string {
		c := os.Getenv("JK_GOCACHE")
		if c != "cold" {
			return c
		}
		d, err := os.MkdirTemp("/var/tmp", "jkgraph-gocache-"+arm+"-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		return d
	}
	base := []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod"}
	arms := os.Getenv("JK_ARMS")
	if arms == "" {
		arms = "legacy,member"
	}
	facts := map[string]map[string]string{}
	for _, arm := range strings.Split(arms, ",") {
		env := slices.Clone(base)
		if c := cacheFor(arm); c != "" {
			env = append(env, "GOCACHE="+c)
		}
		switch arm {
		case "legacy":
			frags, wall := legacyExtract(t, ctx, root, env, files)
			t.Logf("legacy: %d fragments, %v", len(frags), wall.Round(time.Millisecond))
			facts[arm] = factsByFile(t, frags)
		case "member":
			m := &gograph.Member{Env: env, Root: root, Dir: root}
			for i, what := range []string{"first", "again (nothing changed)"} {
				p0 := time.Now()
				r, err := m.Extract(ctx, files)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("member %s: %d fragments, %d diagnostics, %v", what, len(r.Fragments), len(r.Diagnostics), time.Since(p0).Round(time.Millisecond))
				facts[arm] = factsByFile(t, r.Fragments)
				t.Logf("  facts digest %s", factsDigest(facts[arm]))
				for _, p := range m.LastPasses() {
					t.Logf("  %s", p)
				}
				_ = i
			}
		}
	}
	if a, b := facts["legacy"], facts["member"]; a != nil && b != nil {
		same, differ, only := 0, 0, 0
		for p, fa := range a {
			switch fb, ok := b[p]; {
			case !ok:
				only++
				t.Logf("  only legacy: %s", p)
			case fa == fb:
				same++
			default:
				differ++
				t.Logf("  facts differ: %s", p)
				logDiff(t, fa, fb)
			}
		}
		t.Logf("legacy vs member: %d files same, %d differ, %d only in legacy, %d only in member", same, differ, only, len(b)-same-differ)
	}
}

// factsByFile is each file's facts in binary form (unit cleared), for comparing results.
func factsByFile(t *testing.T, frags []*graph.Fragment) map[string]string {
	out := map[string]string{}
	for _, f := range frags {
		for _, part := range f.SplitByFile() {
			part.Unit = ""
			part.Canonicalize()
			b, err := part.MarshalBinary()
			if err != nil {
				t.Fatal(err)
			}
			out[part.Files[0].Path] = string(b)
		}
	}
	return out
}

func logDiff(t *testing.T, a, b string) {
	var fa, fb graph.Fragment
	if fa.UnmarshalBinary([]byte(a)) != nil || fb.UnmarshalBinary([]byte(b)) != nil {
		return
	}
	set := func(f *graph.Fragment) map[string]bool {
		out := map[string]bool{}
		for _, d := range f.Decls {
			out["decl "+d.Symbol+" "+d.Signature] = true
		}
		for _, r := range f.Refs {
			out["ref "+r.From+" -"+r.Rel+"-> "+r.To+" "+r.Span.String()] = true
		}
		return out
	}
	sa, sb := set(&fa), set(&fb)
	for k := range sa {
		if !sb[k] {
			t.Logf("    legacy only: %s", k)
		}
	}
	for k := range sb {
		if !sa[k] {
			t.Logf("    member only: %s", k)
		}
	}
}

func factsDigest(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte(m[k]))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
