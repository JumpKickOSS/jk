package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// A person reads a pack's error with the paths below where they stand said from there; an agent
// reads the pack's own words.
func TestBelowDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shop")
	at := func(parts ...string) string { return filepath.Join(append([]string{dir}, parts...)...) }
	for _, c := range []struct{ msg, want string }{
		{"no build in " + at("app", "pom.xml") + ": add one", "no build in " + filepath.Join("app", "pom.xml") + ": add one"},
		{at("a") + " and " + at("b"), "a and b"},
		{"in " + dir, "in " + dir},                             // the directory itself is named
		{at("..", "shopping", "a"), at("..", "shopping", "a")}, // a sibling whose name begins alike
		{"/mnt" + at("a"), "/mnt" + at("a")},                   // another directory that ends alike
		{"no path at all", "no path at all"},
	} {
		if got := belowDir(output.Decision{}, dir, c.msg); got != c.want {
			t.Errorf("%q: %q, want %q", c.msg, got, c.want)
		}
		if got := belowDir(output.Decision{Machine: true}, dir, c.msg); got != c.msg {
			t.Errorf("-O jsonl changed %q to %q", c.msg, got)
		}
	}
}

// A failure said past the renderer is still the console's: a person's line on stderr, an error
// record on stdout under -O jsonl with stderr empty.
func TestAFailureWithNoConsoleOpenIsARecord(t *testing.T) {
	h := newHarness(t, nil)
	missing := filepath.Join(t.TempDir(), "none", "tool.json")
	if code := h.run("tool", "exec", missing); code != tui.ExitFailure || !strings.Contains(h.err.String(), "jk: x Tool > ") {
		t.Fatalf("exit %d, stderr %q", code, h.err.String())
	}
	h = newHarness(t, nil)
	h.d.submit = func(context.Context, *rpc.Request, protocol.SubmitParams) (any, error) {
		return protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded, Run: &protocol.RunCommand{Program: "app", Argv: []string{missing}}}, nil
	}
	code := h.run("-O", "jsonl", "run")
	if code != tui.ExitFailure || h.err.String() != "" || !strings.Contains(h.out.String(), `"type":"error","title":"Run","message":"app: `) {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, h.out.String(), h.err.String())
	}
}

// A line names a few agents and counts the rest; the record has them all.
func TestNameFew(t *testing.T) {
	five := []string{"a", "b", "c", "d", "e"}
	if got := nameFew(five, "a, b, c, d, e"); got != "a, b, c, d, e" {
		t.Error(got)
	}
	if got := nameFew(append(five, "f"), "all"); got != "a, b, c, d and 2 more" {
		t.Error(got)
	}
}
