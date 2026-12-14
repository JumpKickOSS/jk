package graphsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/gopack/gograph"
	"jumpkick.build/jk/internal/graph"
)

// trackedGo is every Go file the service would track under root.
func trackedGo(t *testing.T, root string) []string {
	all, _, _, err := walk(root, walkOpts{})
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

// TestExactPassProfile measures one exact pass over a tree through gograph.Member, then the
// same pass again with nothing changed (BENCH.md):
//
//	JK_GRAPHSVC_DIR=<copy> JK_GOCACHE=<dir|cold> go test ./internal/graphsvc -run TestExactPassProfile -v
//
// JK_GOCACHE=cold gives the pass a fresh, empty build cache under /var/tmp (removed after).
func TestExactPassProfile(t *testing.T) {
	root := os.Getenv("JK_GRAPHSVC_DIR")
	if root == "" || testing.Short() {
		t.Skip("set JK_GRAPHSVC_DIR")
	}
	ctx := context.Background()
	files := trackedGo(t, root)
	env := []string{"GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod"}
	switch c := os.Getenv("JK_GOCACHE"); c {
	case "":
	case "cold":
		d, err := os.MkdirTemp("/var/tmp", "jkgraph-gocache-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		env = append(env, "GOCACHE="+d)
	default:
		env = append(env, "GOCACHE="+c)
	}
	m := &gograph.Member{Env: env, Root: root, Dir: root}
	for _, what := range []string{"first", "again (nothing changed)"} {
		p0 := time.Now()
		r, err := m.Extract(ctx, files)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("member %s: %d fragments, %d diagnostics, %v", what, len(r.Fragments), len(r.Diagnostics), time.Since(p0).Round(time.Millisecond))
		t.Logf("  facts digest %s", factsDigest(factsByFile(t, r.Fragments)))
		for _, p := range m.LastPasses() {
			t.Logf("  %s", p)
		}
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
