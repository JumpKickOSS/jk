package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

func TestGroupTotal(t *testing.T) {
	for _, c := range []struct {
		name                        string
		n                           int
		failed, notRun, interrupted []string
		want                        string
	}{
		{"all passed", 3, nil, nil, nil, "ex · 3 workspaces · 1.5s"},
		{"one", 1, nil, nil, nil, "ex · 1 workspace · 1.5s"},
		{"failed", 3, []string{"b", "c"}, nil, nil, "ex · 3 workspaces, 2 failed: b, c · 1.5s"},
		{"not run after a failure", 3, []string{"a"}, []string{"b"}, nil, "ex · 3 workspaces, 1 failed: a; not run: b · 1.5s"},
		{"interrupted", 3, []string{"a"}, nil, []string{"c"}, "ex · 3 workspaces, 1 failed: a; interrupted: c · 1.5s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := groupTotal("ex", c.n, c.failed, c.notRun, c.interrupted, 1500*time.Millisecond); got != c.want {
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

// A member runs once every member it runs after has succeeded; one that failed or did not run
// leaves it unrun, saying which; an interrupt while it waits ends the wait.
func TestMemberRunWaitAfter(t *testing.T) {
	ended := func(code int, notRun string) *memberRun {
		r := &memberRun{done: make(chan struct{}), code: code, notRun: notRun}
		close(r.done)
		return r
	}
	for _, tc := range []struct {
		name   string
		before *memberRun
		cancel bool
		want   string
	}{
		{"after a success it runs", ended(tui.ExitOK, ""), false, ""},
		{"after a failure it does not", ended(tui.ExitFailure, ""), false, "it runs after a, which failed"},
		{"after one not run it does not", ended(tui.ExitOK, "it runs after z, which failed"), false, "it runs after a, which did not run"},
		{"an interrupt ends the wait", &memberRun{done: make(chan struct{})}, true, "interrupted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &memberRun{member: protocol.GroupMember{Path: "b", After: []string{"a"}}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			if got := r.waitAfter(ctx, map[string]*memberRun{"a": tc.before}); got != tc.want {
				t.Errorf("waitAfter = %q, want %q", got, tc.want)
			}
		})
	}
}
