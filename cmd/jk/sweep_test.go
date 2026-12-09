package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// A daemon that runs but refuses this client (an elevated jkd on Windows) is not said to be "not
// answering": status, stop and doctor say it refuses, in its own words, with its remedy.
func TestRefusingDaemon(t *testing.T) {
	refused := fmt.Errorf("jkd (pid 9) runs elevated and serves no unelevated jk; stop it from an elevated terminal (jk daemon stop): %w", transport.ErrRefused)
	for _, argv := range [][]string{{"status", "--no-ansi"}, {"daemon", "stop", "--no-ansi"}, {"doctor", "--no-ansi"}} {
		h := newHarness(t, nil)
		h.c.dial = func(context.Context, DialRequest) (Daemon, *protocol.HelloResult, error) { return nil, nil, refused }
		h.run(argv...)
		got := h.out.String() + h.err.String()
		if strings.Contains(got, "not answering") || !strings.Contains(got, "runs elevated") || strings.Contains(got, "stop -n") {
			t.Errorf("%v:\n%s", argv, got)
		}
	}
	if got := notAnswering(errors.New("dial: connection reset")); got != "Daemon is not answering: dial: connection reset" {
		t.Errorf("a daemon that does not answer: %q", got)
	}
}

// A person sees a graph answer's completeness line when the answer is not complete; a complete
// one's only under -v.
func TestCompleteLineUnderVerbose(t *testing.T) {
	for _, tc := range []struct {
		text    string
		verbose bool
		shown   bool
	}{
		{"1 match\n" + protocol.GraphCompleteLine + "every file read.", false, false},
		{"1 match\n" + protocol.GraphCompleteLine + "every file read.", true, true},
		{"1 match\nNot complete: 2 files were not read.", false, true},
	} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{"graph/find": protocol.GraphFindResult{Pattern: "Add", Text: tc.text}}
		argv := []string{"code", "find", "Add", "--no-ansi"}
		if tc.verbose {
			argv = append(argv, "-v")
		}
		h.run(argv...)
		out := h.out.String()
		if !strings.Contains(out, "1 match") || strings.Contains(out, "omplete") != tc.shown {
			t.Errorf("%q verbose %v:\n%s", tc.text, tc.verbose, out)
		}
	}
}

// A usage error under -O jsonl is an error record on stdout, nothing on stderr; without it the
// usual screen on stderr.
func TestUsageErrorRecord(t *testing.T) {
	for _, argv := range [][]string{{"nosuchverb"}, {"build", "--nosuchflag"}, {"cache", "dir"}, {"daemon", "nosuch"}, {"toolchain", "pin", "go"}} {
		h := newHarness(t, nil)
		h.run(append(argv, "-O", "jsonl")...)
		var rec map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(h.out.String())), &rec); err != nil || rec["type"] != "error" || rec["message"] == "" {
			t.Errorf("%v: stdout %q", argv, h.out.String())
		}
		if h.err.String() != "" {
			t.Errorf("%v: stderr %q", argv, h.err.String())
		}
		if argv[0] == "cache" {
			continue // its refusal is of -O jsonl alone
		}
		h = newHarness(t, nil)
		h.run(argv...)
		if e := h.err.String(); h.out.String() != "" || !strings.Contains(e, "error:") && !strings.Contains(e, "name what to pin") {
			t.Errorf("%v without -O jsonl: stdout %q stderr %q", argv, h.out.String(), h.err.String())
		}
	}
}
