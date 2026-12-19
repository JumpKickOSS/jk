package tools

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// writingRefactor edits a/Shop.x, as an engine would, and says which file it wrote.
type writingRefactor struct {
	root  string
	calls int
}

func (w *writingRefactor) Available(op string) bool { return op == "rename" || op == "delete" }
func (w *writingRefactor) Refactor(_ context.Context, r RefactorRequest) (RefactorResult, error) {
	w.calls++
	f := filepath.Join(w.root, "a", "Shop.x")
	b, _ := os.ReadFile(f)
	if err := os.WriteFile(f, append(b, []byte("// edited\n")...), 0o644); err != nil {
		return RefactorResult{}, err
	}
	return RefactorResult{Text: "Renamed. The task is done.", Root: w.root, Files: []string{"a/Shop.x"}}, nil
}

var shaRE = regexp.MustCompile(`a/Shop\.x@([0-9a-f]{12})`)

// read ends with the sha of the file it shows; an edit given a base_sha that no longer matches
// refuses and writes nothing; a matching one edits and ends with new_sha, which the next edit
// takes without a re-read.
func TestSafeEditTokens(t *testing.T) {
	both(t, func(t *testing.T, transport string) {
		r := newRig(t)
		v := fixtureGraph(t, true)
		r.b.Graphs = fakeGraphs{v}
		w := &writingRefactor{root: v.Root}
		r.b.Refactor = w
		c, _ := r.client(t, transport, nil)
		res := c.Tool("read", map[string]any{"address": "Shop.total", "dir": r.dir})
		m := shaRE.FindStringSubmatch(res.Text)
		if m == nil || !strings.Contains(res.Text, "\nsha a/Shop.x@"+m[1]) {
			t.Fatalf("read: %q", res.Text)
		}
		if want := fileSHA(v.Root, "a/Shop.x"); m[1] != want {
			t.Fatalf("read's sha %s, the file's %s", m[1], want)
		}
		sha := m[1]

		// The file changes behind the agent's back: the edit is refused, nothing is written.
		f := filepath.Join(v.Root, "a", "Shop.x")
		before, _ := os.ReadFile(f)
		if err := os.WriteFile(f, append(before, ' '), 0o644); err != nil {
			t.Fatal(err)
		}
		res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "base_sha": "a/Shop.x@" + sha})
		if !res.IsError || !strings.HasPrefix(res.Text, "base_sha mismatch: a/Shop.x is now @") || w.calls != 0 {
			t.Fatalf("stale base_sha: %+v, %d calls", res, w.calls)
		}
		// A bare sha is the address's file.
		res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "base_sha": sha})
		if !res.IsError || w.calls != 0 {
			t.Fatalf("stale bare base_sha: %+v", res)
		}
		if err := os.WriteFile(f, before, 0o644); err != nil {
			t.Fatal(err)
		}
		res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "base_sha": "a/Shop.x@" + sha})
		m = shaRE.FindStringSubmatch(res.Text)
		if res.IsError || w.calls != 1 || m == nil || !strings.Contains(res.Text, "\nnew_sha a/Shop.x@") || m[1] != fileSHA(v.Root, "a/Shop.x") {
			t.Fatalf("matching base_sha: %+v", res)
		}
		// The chain: the next edit takes new_sha as its base, with no read between.
		res = c.Tool("call", map[string]any{"tool": "delete", "args": map[string]any{"address": "Shop.items", "base_sha": "a/Shop.x@" + m[1]}})
		if res.IsError || w.calls != 2 {
			t.Fatalf("chained edit: %+v", res)
		}
		for _, bad := range []string{"a/Shop.x@zz", "nothex"} {
			res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "base_sha": bad})
			if !res.IsError || !strings.Contains(res.Text, "base_sha") || w.calls != 2 {
				t.Errorf("base_sha %q: %+v", bad, res)
			}
		}
		res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "base_sha": "a/Gone.x@" + sha})
		if !res.IsError || !strings.Contains(res.Text, "a/Gone.x is gone") {
			t.Errorf("a missing file: %+v", res)
		}
	})
}

// new_sha names only the files whose sha the session was given (by read, or an earlier new_sha):
// the ones it can pass back as base_sha. A session that read nothing gets no new_sha line; one
// that read the file gets its new sha, every edit after. On the agent bench (tk-measure,
// 2026-12-19) a wide change's new_sha line was 1 to 2 KB that no agent used.
func TestNewSHAOnlyForHeldFiles(t *testing.T) {
	for _, tc := range []struct {
		name string
		read bool
		want []bool // per edit: a new_sha line for a/Shop.x
	}{
		{"read nothing: no new_sha", false, []bool{false, false}},
		{"read the file: its new_sha on every edit after", true, []bool{true, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			both(t, func(t *testing.T, transport string) {
				r := newRig(t)
				v := fixtureGraph(t, true)
				r.b.Graphs = fakeGraphs{v}
				r.b.Refactor = &writingRefactor{root: v.Root}
				c, _ := r.client(t, transport, nil)
				if tc.read {
					if res := c.Tool("read", map[string]any{"address": "Shop.total", "dir": r.dir}); !strings.Contains(res.Text, "\nsha a/Shop.x@") {
						t.Fatalf("read: %q", res.Text)
					}
				}
				for i, want := range tc.want {
					res := c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "dir": r.dir})
					m := shaRE.FindStringSubmatch(res.Text)
					got := strings.Contains(res.Text, "\nnew_sha a/Shop.x@")
					if res.IsError || got != want || got && m[1] != fileSHA(v.Root, "a/Shop.x") {
						t.Errorf("edit %d: new_sha %v, want %v: %q", i+1, got, want, res.Text)
					}
				}
			})
		})
	}
}
