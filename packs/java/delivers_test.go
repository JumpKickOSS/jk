package javapack_test

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaPlansMarkWhatTheVerbMakes proves the plan of a verb that exists for one thing marks the
// action that makes it, by which jkd knows the job made something; a build marks none.
func TestJavaPlansMarkWhatTheVerbMakes(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	b := newBuilder(t, f, dir)
	b.build() // the lock and the toolchain
	for _, c := range []struct {
		verb, want string
		req        *protocol.BuildRequest
	}{
		{"build", "", nil},
		{"install", "app:java:install", nil},
		{"docs", "app:java:javadoc", nil},
		{"assemble", "app:java:assemble", &protocol.BuildRequest{Assemble: &protocol.AssembleRequest{Mode: "fat"}}},
	} {
		plan, err := b.m.Plan(t.Context(), pack.PlanRequest{Verb: c.verb, Request: c.req, Members: []pack.Member{b.member}, ResolveMode: protocol.ResolveLock})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for id, a := range plan.Actions {
			if a.Delivers {
				got = append(got, id)
			}
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %v deliver, want %q", c.verb, got, c.want)
		}
	}
}
