package gomod

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWorkAndApart(t *testing.T) {
	root := t.TempDir()
	write := func(p, text string) {
		t.Helper()
		p = filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	write("ws/go.work", "go 1.25\n\nuse (\n\t.\n\t./used/\n)\n")
	write("ws/go.mod", "module m\n")
	write("ws/used/go.mod", "module m/used\n")
	write("ws/left/go.mod", "module m/left\n")
	write("other.work", "go 1.25\n\nuse ./ws/left\n")
	write("alone/go.mod", "module alone\n")
	write("bad/go.work", "use (\n")
	off := []string{"GOWORK=off"}
	for _, c := range []struct {
		name, dir  string
		env        []string
		work       string // relative to root, "" for none
		apart, bad bool
	}{
		{name: "a module the go.work uses", dir: "ws/used", work: "ws/go.work"},
		{name: "the go.work's own directory", dir: "ws", work: "ws/go.work"},
		{name: "a module below that it does not use", dir: "ws/left", work: "ws/go.work", apart: true},
		{name: "no go.work above", dir: "alone"},
		{name: "GOWORK=off", dir: "ws/left", env: off},
		{name: "GOWORK names another", dir: "ws/left", env: []string{"GOWORK=" + at("other.work")}, work: "other.work"},
		{name: "one that does not use it", dir: "ws/used", env: []string{"GOWORK=" + at("other.work")}, work: "other.work", apart: true},
		{name: "the last value of a name wins", dir: "ws/used", env: []string{"GOWORK=off", "GOWORK="}, work: "ws/go.work"},
		{name: "a go.work that does not parse is an error, not none", dir: "bad", work: "bad/go.work", bad: true},
		{name: "one that is named and not there is an error", dir: "ws", env: []string{"GOWORK=" + at("none.work")}, work: "none.work", bad: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			want := ""
			if c.work != "" {
				want = at(c.work)
			}
			if got, err := Work(c.env, at(c.dir)); err != nil || got != want {
				t.Errorf("Work: %q, %v; want %q", got, err, want)
			}
			env, err := Apart(c.env, at(c.dir))
			if (err != nil) != c.bad {
				t.Fatalf("Apart: %v", err)
			}
			if got := slices.Equal(env, off); got != c.apart || !got && len(env) > 0 {
				t.Errorf("Apart: %q", env)
			}
		})
	}
}

func TestAt(t *testing.T) {
	base := t.TempDir()
	for in, want := range map[string]string{"./a": filepath.Join(base, "a"), "../b/": filepath.Join(filepath.Dir(base), "b"), ".": base, filepath.Join(base, "c", "..", "d"): filepath.Join(base, "d")} {
		if got := At(base, in); got != want {
			t.Errorf("At(%q) = %q, want %q", in, got, want)
		}
	}
}
