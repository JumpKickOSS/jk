package packtest

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// failures records what a check says is wrong.
type failures struct {
	testing.TB
	said []string
}

func (f *failures) Helper()                   {}
func (f *failures) Error(a ...any)            { f.said = append(f.said, fmt.Sprint(a...)) }
func (f *failures) Errorf(s string, a ...any) { f.said = append(f.said, fmt.Sprintf(s, a...)) }

const keyedSource = `package p

import "jumpkick.build/jk/protocol"

const role = "lock"

func plan(names []string) protocol.Action {
	in := []protocol.Input{{Role: "source", Glob: "**"}, {Role: role, Path: "x.lock"}, {Role: "tree", Path: ".", Tree: true}}
	add := func(f, as string) { in = append(in, protocol.Input{Role: as, Path: f}) }
	add("a", "module")
	add("b", "embed")
	in = append(in, protocol.Input{Role: "source", Name: "vendor:" + names[0], Digest: "d"}, protocol.Input{Role: "env", Env: "E"})
	return protocol.Action{Toolchain: "t", Inputs: in, Key: protocol.KeyMaterial{Material: []protocol.KeyItem{value("command", "c"), value("config " + names[1], "c")}}}
}

func value(name, v string) protocol.KeyItem { return protocol.KeyItem{Name: name, Value: &v} }
`

func TestKeyKinds(t *testing.T) {
	dir := t.TempDir()
	source := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	source("plan.go", keyedSource)
	source("plan_test.go", "package p\n\nvar _ = protocol.Input{Role: \"test\", Path: \"x\"}\n")
	k := ReadKeyKinds(t, dir)
	want := []string{"embed file", "env variable", "key command", "key config *", "lock file", "module file", "source digest vendor:*", "source files", "toolchain", "tree tree"}
	if got := slices.Sorted(maps.Keys(k.at)); !slices.Equal(got, want) {
		t.Fatalf("kinds %q, want %q", got, want)
	}

	// An edit moves the kind it is of; one named that did not move, or is none, fails, and so does
	// one left out.
	at := t.TempDir()
	v := "x"
	a := protocol.Action{ID: "a", Inputs: []protocol.Input{{Role: "lock", Path: "x.lock"}, {Role: "source", Glob: "**", Exclude: []string{"out/**", "x.lock"}}, {Role: "env", Env: "E"}},
		Key: protocol.KeyMaterial{Material: []protocol.KeyItem{{Name: "config x", Value: &v}}}}
	items := func(env string) Items {
		return Keyed{Root: at, Dir: at, Env: map[string]string{"E": env}}.KeyItems(t, a)
	}
	before := items("1")
	if err := os.WriteFile(filepath.Join(at, "x.lock"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &failures{TB: t}
	k.Moved(f, before, items("1"), "lock file")
	k.Moved(f, before, items("2"), "env variable")
	if len(f.said) != 0 {
		t.Errorf("an edit that moved its kind failed: %v", f.said)
	}
	k.Moved(f, before, items("1"), "source files")
	if len(f.said) != 1 || !strings.Contains(f.said[0], "source files did not move; what did: [lock file]") {
		t.Errorf("a kind that did not move: %v", f.said)
	}
	f.said = nil
	k.Cover(f, "gone file")
	if len(f.said) != 1 || !strings.Contains(f.said[0], `writes no "gone file"`) {
		t.Errorf("a kind the source does not write: %v", f.said)
	}
	f.said = nil
	k.Done(f)
	if len(f.said) != 7 || !slices.ContainsFunc(f.said, func(s string) bool {
		return strings.Contains(s, `plan.go:12: "source digest vendor:*" is in a key and no row`)
	}) {
		t.Errorf("the kinds left out: %d %v", len(f.said), f.said)
	}

	// A role made up at run time is no kind anyone can write a row for.
	source("plan.go", "package p\n\nfunc f(r []string) protocol.Input { return protocol.Input{Role: r[0], Path: \"x\"} }\nvar _ = protocol.Input{Role: \"a\", Path: \"x\"}\n")
	f.said = nil
	ReadKeyKinds(f, dir)
	if len(f.said) != 1 || !strings.Contains(f.said[0], "plan.go:3: a protocol.Input whose role") {
		t.Errorf("a role the source does not say: %v", f.said)
	}
}
