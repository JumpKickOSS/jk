package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A program a pack's describe file lists (the Java pack's mvn) runs as `jk tool run -- <name>
// ARGS...`: every argument after the name is the program's; a name no pack lists stays unknown.
func TestProgramVerbRunsThroughToolResolve(t *testing.T) {
	packs := t.TempDir()
	dir := filepath.Join(packs, "lang")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"pack.json":     `{"pack": "lang", "describe": "describe.json"}`,
		"describe.json": `{"pack": "lang", "programs": ["greet"]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) (int, string) {
		h := newHarness(t, nil)
		h.c.environ = func() []string { return []string{"JK_PACKS=" + packs} }
		code := h.run(args...)
		return code, h.out.String() + h.err.String()
	}
	// No daemon answers here: the call reaching tool/resolve's dial is the proof of the dispatch.
	if code, out := run("greet", "-q", "--help"); code == 0 || !strings.Contains(out, "tool run") {
		t.Errorf("jk greet: exit %d %q, want it run through jk tool run", code, out)
	}
	if code, out := run("nosuch", "-q"); code == 0 || strings.Contains(out, "tool run") {
		t.Errorf("jk nosuch: exit %d %q, want an unknown command", code, out)
	}
}
