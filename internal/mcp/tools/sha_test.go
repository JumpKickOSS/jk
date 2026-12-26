package tools

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// writingRefactor edits a/Shop.x (or files, when set), as an engine would, and says which files
// it wrote.
type writingRefactor struct {
	root  string
	calls int
	files []string
}

func (w *writingRefactor) Available(op string) bool { return op == "rename" || op == "delete" }
func (w *writingRefactor) Refactor(_ context.Context, r RefactorRequest) (RefactorResult, error) {
	w.calls++
	files := w.files
	if files == nil {
		files = []string{"a/Shop.x"}
	}
	for _, rel := range files {
		f := filepath.Join(w.root, filepath.FromSlash(rel))
		b, _ := os.ReadFile(f)
		if err := os.WriteFile(f, append(b, []byte("// edited\n")...), 0o644); err != nil {
			return RefactorResult{}, err
		}
	}
	return RefactorResult{Text: "Renamed. The task is done.", Root: w.root, Files: files}, nil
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

// The command line opens a session per call (cmd/jk/mcpcall.go, Jk-Calls: cli), which nothing
// earlier was given in: its answer names every edited file's sha, as an anonymous call's does; an
// agent's session that read nothing gets none.
func TestNewSHAOnACallThatCannotRemember(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls string // Jk-Calls
		want  bool
	}{
		{"the command line: every edited file's", "cli", true},
		{"an agent's session that read nothing: none", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			v := fixtureGraph(t, true)
			r.b.Graphs = fakeGraphs{v}
			r.b.Refactor = &writingRefactor{root: v.Root}
			_, h := mcptest.NewHTTP(t, r.server(t))
			headers := map[string]string{"Accept": "application/json"}
			if tc.calls != "" {
				headers[mcp.CallsHeader] = tc.calls
			}
			status, hdr, body := h.Post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"jk","version":"1"}}}`, headers)
			if status != 200 {
				t.Fatalf("initialize: %d %s", status, body)
			}
			headers[mcp.SessionHeader] = hdr.Get(mcp.SessionHeader)
			_, _, body = h.Post(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"rename","arguments":{"address":"Shop.total","to":"sum","dir":`+strconv.Quote(r.dir)+`}}}`, headers)
			if got := strings.Contains(body, "new_sha a/Shop.x@"+fileSHA(v.Root, "a/Shop.x")); got != tc.want {
				t.Errorf("new_sha %v, want %v: %s", got, tc.want, body)
			}
		})
	}
}

// read marks exactly the files whose sha it printed: each file of a read of two (Shop declared in
// a/Shop.x and b/Shop.x), and not one it could not read, so new_sha after an edit of both names
// those and only those.
func TestReadMarksTheShasItPrinted(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing bool // b/Shop.x not on disk when read
		want    []string
		lacks   []string
	}{
		{"both read: both in new_sha", false, []string{"a/Shop.x@", "b/Shop.x@"}, nil},
		{"one not on disk: its sha not printed, nor in new_sha", true, []string{"a/Shop.x@"}, []string{"b/Shop.x@"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			root := t.TempDir()
			writeSources(t, root)
			two := frag("b/Shop.x", graph.Exact, "code")
			two.Decls = []graph.Decl{{Symbol: "lang . . . b/Shop#", Kind: graph.KindType, Subkind: "class", Name: "Shop", Span: graph.SpanOn(1, 7, 11)}}
			if !tc.missing {
				if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "b", "Shop.x"), []byte("class Shop {}\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			l := graph.NewLinker("tools-test")
			for _, f := range append(fixtureFragmentsTier(true), two) {
				if err := l.Put(f); err != nil {
					t.Fatal(err)
				}
			}
			v := GraphView{Graph: l.Graph(), Root: root}
			r.b.Graphs = fakeGraphs{v}
			if got := readFiles(v, "Shop"); len(got) != 2 {
				t.Fatalf("read of Shop shows %v, want two files", got)
			}
			if err := os.MkdirAll(filepath.Join(root, "b"), 0o755); err != nil {
				t.Fatal(err)
			}
			r.b.Refactor = &writingRefactor{root: root, files: []string{"a/Shop.x", "b/Shop.x"}}
			c, _ := r.client(t, "http", nil)
			res := c.Tool("read", map[string]any{"address": "Shop", "dir": r.dir})
			if strings.Contains(res.Text, "b/Shop.x@") != !tc.missing {
				t.Fatalf("read: %q", res.Text)
			}
			res = c.Tool("rename", map[string]any{"goal": "g", "address": "Shop.total", "to": "sum", "dir": r.dir})
			line := res.Text[strings.Index(res.Text, "new_sha"):]
			for _, w := range tc.want {
				if !strings.Contains(line, w) {
					t.Errorf("new_sha lacks %s: %q", w, line)
				}
			}
			for _, w := range tc.lacks {
				if strings.Contains(line, w) {
					t.Errorf("new_sha has %s: %q", w, line)
				}
			}
		})
	}
}

// A sha line names at most newSHAMax files, and the files it gives (what read marks as held) are
// exactly the ones it names: a file past the cap was not given, so a later new_sha leaves it out.
func TestShaLineGivesWhatItNames(t *testing.T) {
	root := t.TempDir()
	for _, n := range []int{0, 1, newSHAMax, newSHAMax + 6} {
		var files []string
		for i := range n {
			f := "f" + strconv.Itoa(i) + ".x"
			if err := os.WriteFile(filepath.Join(root, f), []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
		}
		line, given := shaLine("sha", root, files)
		if want := min(n, newSHAMax); len(given) != want {
			t.Errorf("%d files: %d given, want %d", n, len(given), want)
		}
		for _, f := range files {
			if named, held := strings.Contains(line, " "+f+"@"), slices.Contains(given, f); named != held {
				t.Errorf("%d files: %s named %v, given %v: %q", n, f, named, held, line)
			}
		}
		if n > newSHAMax && !strings.HasSuffix(line, " +6 more (read gives their sha)") {
			t.Errorf("%d files: %q", n, line)
		}
	}
}

// Only the files a sha line names are read: the rest are counted, here ones that are not there.
func TestShaLineReadsOnlyWhatItNames(t *testing.T) {
	root := t.TempDir()
	var files []string
	for i := range newSHAMax + 2000 {
		f := "f" + strconv.Itoa(i) + ".x"
		if i < newSHAMax {
			if err := os.WriteFile(filepath.Join(root, f), []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		files = append(files, f)
	}
	if line, given := shaLine("sha", root, files); len(given) != newSHAMax || !strings.HasSuffix(line, " +2000 more (read gives their sha)") {
		t.Errorf("%d given: %q", len(given), line)
	}
}

// BenchmarkShaLine is the sha line of a rename that edited 2,000 files of 8 KiB.
func BenchmarkShaLine(b *testing.B) {
	root := b.TempDir()
	var files []string
	for i := range 2000 {
		f := "f" + strconv.Itoa(i) + ".x"
		if err := os.WriteFile(filepath.Join(root, f), []byte(strings.Repeat("0123456\n", 1024)), 0o644); err != nil {
			b.Fatal(err)
		}
		files = append(files, f)
	}
	for b.Loop() {
		shaLine("sha", root, files)
	}
}
