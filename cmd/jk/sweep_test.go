package main

import (
	"encoding/json"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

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

// A number after --propagate is its levels or a parameter's position: refused before anything is
// asked, with the spelling that says levels (the second review of JK-KMJDM: "--propagate 2" made
// 2 a parameter position).
func TestSignaturePropagateNumberAfterIt(t *testing.T) {
	h := newHarness(t, nil)
	code := h.run("code", "signature", "inv.Inv.Reserve", "...", `reason string <- "auto"`, "--propagate", "2", "--no-ansi")
	if e := h.err.String(); code == 0 || !strings.Contains(e, "Try: --propagate=2") {
		t.Errorf("exit %d, stderr %q", code, e)
	}
	if h.d.dials != 0 {
		t.Errorf("the daemon was asked")
	}
}
