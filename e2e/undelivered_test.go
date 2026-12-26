package e2e

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// A verb that exists for one thing is no success where it made none: each of them, in a project
// whose pack plans nothing of the kind, exits as a configuration error that says so and names the
// member, in the three outputs, and runs nothing. `jk image` said "Build successful" there.
func TestAVerbThatMakesNothingFails(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	for _, verb := range []string{"install", "publish", "native", "docs", "assemble", "image"} {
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
