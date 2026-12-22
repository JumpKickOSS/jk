package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
)

// The AGENTS.md section of a group root names, as running over the members, only verbs that do, and
// as running in a member only verbs a group root refuses.
func TestGroupSectionNamesTheVerbs(t *testing.T) {
	over, in, ok := strings.Cut(agents.GroupSection(), "run over every member")
	_, over, found := strings.Cut(over, "From here ")
	in = in[strings.LastIndex(in, "`jk run`"):]
	in, _, ends := strings.Cut(in, " run only in a member")
	if !ok || !found || !ends {
		t.Fatalf("the section's sentences moved:\n%s", agents.GroupSection())
	}
	verbs := func(s string) (out []string) {
		for i, w := range strings.Split(s, "`") {
			if i%2 == 1 {
				out = append(out, strings.TrimPrefix(w, "jk "))
			}
		}
		return out
	}
	if v := verbs(over); len(v) < 5 {
		t.Errorf("verbs over the members: %q", v)
	}
	for _, v := range verbs(over) {
		if !slices.Contains(groupVerbs, v) {
			t.Errorf("the section says jk %s runs over the members; it does not", v)
		}
	}
	for _, v := range verbs(in) {
		if groupRefused[v] == "" {
			t.Errorf("the section says jk %s runs only in a member; a group root does not refuse it", v)
		}
	}
}

func TestGroupTotal(t *testing.T) {
	for _, c := range []struct {
		name                string
		n                   int
		failed, interrupted []string
		want                string
	}{
		{"all passed", 3, nil, nil, "ex · 3 workspaces · 1.5s"},
		{"one", 1, nil, nil, "ex · 1 workspace · 1.5s"},
		{"failed", 3, []string{"b", "c"}, nil, "ex · 3 workspaces, 2 failed: b, c · 1.5s"},
		{"interrupted", 3, []string{"a"}, []string{"c"}, "ex · 3 workspaces, 1 failed: a; interrupted: c · 1.5s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := groupTotal("ex", c.n, c.failed, c.interrupted, 1500*time.Millisecond); got != c.want {
				t.Errorf("groupTotal = %q, want %q", got, c.want)
			}
		})
	}
}

func TestGroupSelectOption(t *testing.T) {
	for verb, want := range map[string]string{"build": "members", "clean": "members", "explain": "member"} {
		if got := groupSelectOption(verb); got != want {
			t.Errorf("groupSelectOption(%s) = %s, want %s", verb, got, want)
		}
	}
}

// A member's run prints what it wrote, both streams in the order written; its output is decided
// as the group's terminal decides, colours kept, but never live.
func TestMemberRunOutput(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tty           bool
		ansi, color   bool
		wantLiveGroup bool
	}{
		{"terminal", true, true, true, true},
		{"pipe", false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, map[string]string{"TERM": "xterm-256color"})
			h.c.terminal = output.Fixed{Out: tc.tty, Err: tc.tty, Columns: 80}
			r := &memberRun{sig: make(chan os.Signal, 1), done: make(chan struct{})}
			mc := h.c.forMember(r, func() {})
			inv := &args.Invocation{}
			if g := h.c.decide(inv, true); g.Out.Live != tc.wantLiveGroup {
				t.Fatalf("the group's stdout live %v, want %v", g.Out.Live, tc.wantLiveGroup)
			}
			d := mc.decide(inv, true)
			if d.Out.Live || d.Err.Live {
				t.Errorf("a member's output is live: %+v", d)
			}
			if d.Out.ANSI != tc.ansi || d.Out.Color != tc.color {
				t.Errorf("a member's stdout ANSI %v colour %v, want %v %v", d.Out.ANSI, d.Out.Color, tc.ansi, tc.color)
			}
			fmt.Fprint(mc.stdout, "one\n")
			fmt.Fprint(mc.stderr, "two\n")
			fmt.Fprint(mc.stdout, "three\n")
			var both strings.Builder
			r.replay(&both, &both)
			if got := both.String(); got != "one\ntwo\nthree\n" {
				t.Errorf("replayed %q, want the write order", got)
			}
			var out, errOut strings.Builder
			fmt.Fprint(mc.stdout, "a\n")
			fmt.Fprint(mc.stderr, "b\n")
			r.replay(&out, &errOut)
			if out.String() != "a\n" || errOut.String() != "b\n" {
				t.Errorf("replayed stdout %q stderr %q, want each on its own stream", out.String(), errOut.String())
			}
		})
	}
}
