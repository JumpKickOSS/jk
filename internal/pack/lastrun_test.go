package pack

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

func TestDiffSorted(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after []string
		added, gone   []string
	}{
		{"same", []string{"a\x00file"}, []string{"a\x00file"}, nil, nil},
		{"one appeared", []string{"a\x00file"}, []string{"a\x00file", "out-1.txt\x00file"}, []string{"out-1.txt"}, nil},
		{"one went", []string{"a\x00file", "b\x00dir"}, []string{"b\x00dir"}, nil, []string{"a"}},
		{"a kind changed", []string{"a\x00file"}, []string{"a\x00dir"}, []string{"a"}, []string{"a"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			added, gone := diffSorted(c.before, c.after)
			if !slices.Equal(added, c.added) || !slices.Equal(gone, c.gone) {
				t.Errorf("added %q gone %q, want %q %q", added, gone, c.added, c.gone)
			}
		})
	}
}

func TestMovedReads(t *testing.T) {
	was := map[string]string{"env:MODE": "a", "read:data/x.txt": "d1", "listing:data": "l"}
	got := movedReads(was, map[string]string{"env:MODE": "b", "read:data/x.txt": "d1", "listing:data": "l"})
	if got != "what its last run read moved: $MODE" {
		t.Errorf("got %q", got)
	}
	got = movedReads(was, map[string]string{"env:MODE": "a", "read:data/x.txt": "d2", "listing:data": "l2"})
	if !strings.Contains(got, "data/x.txt") || !strings.Contains(got, "the listing of data") {
		t.Errorf("got %q", got)
	}
}

// TestSettleOutReads: what a test run read under the output root is sorted by what was there
// before it: its own output is no input, an unchanged file is one (whatever its time), and a
// changed one, or one written in the run that jk took nothing of before, keeps the run out.
func TestSettleOutReads(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "target")
	x := &Executor{m: &Manager{cfg: Config{OutputRoot: out}}}
	put := func(rel, body string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	src := put("src/data.txt", "s")
	old := put("target/old.txt", "o")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	same := put("target/same.txt", "same")
	sameBefore, _ := readToken(same)
	start := time.Now().Add(-time.Second)
	own := filepath.Join(out, "own.txt")
	before := map[string]string{own: "absent", same: sameBefore}
	put("target/own.txt", "mine")
	put("target/same.txt", "same") // rewritten alike in the run
	rs := &protocol.ExecReads{Files: []string{src, old, same, own}}
	kept, exempt, outs, why := x.settleOutReads(rs, before, start)
	if why != "" {
		t.Fatalf("not kept: %s", why)
	}
	if want := []string{src, old, same}; !slices.Equal(kept.Files, want) {
		t.Errorf("inputs %q, want %q", kept.Files, want)
	}
	if !exempt[same] || exempt[old] {
		t.Errorf("exempt %v", exempt)
	}
	if want := []string{old, same, own}; !slices.Equal(outs, want) {
		t.Errorf("outs %q, want %q", outs, want)
	}
	put("target/same.txt", "other")
	if _, _, _, why := x.settleOutReads(rs, before, start); !strings.Contains(why, "changed while the tests ran") {
		t.Errorf("a changed file: %q", why)
	}
	fresh := put("target/copy.txt", "c")
	rs = &protocol.ExecReads{Files: []string{fresh}}
	if _, _, _, why := x.settleOutReads(rs, nil, start); !strings.Contains(why, "written while the tests ran") {
		t.Errorf("a file written in the run with nothing taken before: %q", why)
	}
}

// A last run keeps the paths under the workspace relative to it, so another checkout of the same
// inputs reads them as its own; a path outside stays as it was.
func TestRelReads(t *testing.T) {
	base := filepath.Join(t.TempDir(), "ws")
	other := filepath.Join(filepath.Dir(base), "elsewhere", "f")
	in := protocol.ExecReads{
		Env:   []string{"HOME"},
		Files: []string{filepath.Join(base, "data", "a.txt"), other},
		Dirs:  []protocol.ReadDir{{Path: base, Except: []string{"x"}}, {Path: filepath.Join(base, "data")}},
	}
	rel := relReads(base, in)
	want := []string{"data/a.txt", other}
	if !slices.Equal(rel.Files, want) || rel.Dirs[0].Path != "." || rel.Dirs[1].Path != "data" {
		t.Fatalf("relative %+v", rel)
	}
	second := filepath.Join(filepath.Dir(base), "ws2")
	got := absReads(second, rel)
	if got.Files[0] != filepath.Join(second, "data", "a.txt") || got.Files[1] != other || got.Dirs[0].Path != second {
		t.Fatalf("absolute in another checkout %+v", got)
	}
	if back := absReads(base, rel); !slices.Equal(back.Files, in.Files) || back.Dirs[1].Path != in.Dirs[1].Path {
		t.Fatalf("round trip %+v", back)
	}
	if relPath("", other) != other {
		t.Error("no base changed a path")
	}
}
