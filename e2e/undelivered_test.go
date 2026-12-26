package e2e

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A verb that exists for one thing is no success where it made none: each of them, in a project
// whose pack plans nothing of the kind, exits as a configuration error that says so and names the
// member, in the three outputs, and runs nothing. `jk image` said "Build successful" there.
func TestAVerbThatMakesNothingFails(t *testing.T) {
	e := newEnv(t)
	dir, library := fixture(t, "tiny"), filepath.Join(t.TempDir(), "library")
	writeAll(t, filepath.Join(library, "go.mod"), "module example.com/library\n\ngo 1.27\n")
	writeAll(t, filepath.Join(library, "library.go"), "package library\n")
	writeAll(t, filepath.Join(library, "jk.toml"), "name = \"library\"\n")
	for _, verb := range []string{"install", "publish", "native", "docs", "assemble", "image"} {
		dir := dir
		if verb == "image" { // tiny has a program, so an image
			dir = library
		}
		for _, mode := range [][]string{{"--no-ansi"}, {"-q", "--no-ansi"}, {"-O", "jsonl"}} {
			r := e.jk(dir, append(append([]string{}, mode...), verb)...)
			out := r.stdout + r.stderr
			if r.code != protocol.ExitConfig || !strings.Contains(out, "nothing to ") || !strings.Contains(out, "the go pack plans none for ") {
				t.Errorf("%v %s: want the refusal: %s", mode, verb, r)
			}
			if strings.Contains(out, "successful") {
				t.Errorf("%v %s claims success: %s", mode, verb, r)
			}
			if mode[0] == "-O" && !strings.Contains(out, "core:nothing-made") {
				t.Errorf("%s: no code in the records: %s", verb, r)
			}
		}
	}
	if r := e.jk(dir, "--no-ansi", "build"); r.code != 0 {
		t.Errorf("jk build: %s", r)
	}
}
