package main

import (
	"encoding/json"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/protocol"
)

// A fetch the daemon makes for a request that is not a job follows the command's own output
// flags: a live row with the terminal's progress on a terminal, terse milestones on plain
// output, a download record on -O jsonl, nothing for -q and agents; every mode keeps the
// blank-line envelope (one blank line before the first chrome, one after the last).
func TestSessionProgressFollowsTheCommandsFlags(t *testing.T) {
	fetch := []protocol.ProgressParams{
		{ID: "java-1.2.3", Title: "java pack 1.2.3", Phase: protocol.PhaseDownload, Total: 50 << 20, Detail: "https://site.example/1.2.3/jk-pack-java-1.2.3.tar.gz"},
		{ID: "java-1.2.3", Title: "java pack 1.2.3", Phase: protocol.PhaseDownload, Done: 25 << 20, Total: 50 << 20},
		{ID: "java-1.2.3", Title: "java pack 1.2.3", Phase: protocol.PhaseVerify, Done: 50 << 20, Total: 50 << 20},
		{ID: "java-1.2.3", Title: "java pack 1.2.3", Phase: protocol.PhaseDone, Done: 50 << 20, Total: 50 << 20, Detail: "/h/pack-payloads/java/1.2.3"},
	}
	for _, tc := range []struct {
		name     string
		argv     []string
		tty      bool
		stdout   []string // substrings stdout must hold
		absent   []string // substrings neither stream may hold
		silent   bool     // no progress text on either human stream
		jsonl    bool
		envelope bool
	}{
		{name: "plain", argv: []string{"--no-ansi"},
			stdout:   []string{"jk: * Download > java pack 1.2.3: 50.0 MiB from site.example\n", "jk: + Download > java pack 1.2.3 50.0 MiB - took "},
			absent:   []string{"/h/pack-payloads", "%", "\x1b"},
			envelope: true},
		{name: "plain verbose", argv: []string{"--no-ansi", "-v"},
			stdout: []string{"jk: + Download > java pack 1.2.3", "  installed in /h/pack-payloads/java/1.2.3"}},
		{name: "live", tty: true,
			stdout:   []string{"\x1b]9;4;1;50\a", "verifying", "\x1b]9;4;0\a", "Download", "java pack 1.2.3 50.0 MiB", "took"},
			absent:   []string{"/h/pack-payloads"},
			envelope: true},
		{name: "live no-osc", tty: true, argv: []string{"--no-osc"}, stdout: []string{"java pack 1.2.3"}, absent: []string{"\x1b]9;4"}},
		{name: "no-progress", tty: true, argv: []string{"--no-progress"}, stdout: []string{"Download", "java pack 1.2.3: 50.0 MiB from site.example"}, absent: []string{"\x1b]9;4", "verifying"}},
		{name: "quiet", argv: []string{"--no-ansi", "-q"}, silent: true},
		{name: "agent", argv: []string{"-a"}, silent: true},
		{name: "jsonl", argv: []string{"-O", "jsonl"}, silent: true, jsonl: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.dial = h.c.progressDial(h.d.dial)
			h.c.terminal = output.Fixed{Out: tc.tty, Err: tc.tty, Columns: 100}
			h.d.progress = fetch
			if code := h.run(append([]string{"agents"}, tc.argv...)...); code != 0 {
				t.Fatalf("exit %d: %s%s", code, h.out, h.err)
			}
			out, errs := h.out.String(), h.err.String()
			for _, w := range tc.stdout {
				if !strings.Contains(out, w) {
					t.Errorf("stdout lacks %q:\n%q", w, out)
				}
			}
			for _, w := range tc.absent {
				if strings.Contains(out+errs, w) {
					t.Errorf("output holds %q:\n%q\n%q", w, out, errs)
				}
			}
			if tc.silent && strings.Contains(out+errs, "java pack") && !tc.jsonl {
				t.Errorf("progress shown:\n%q\n%q", out, errs)
			}
			if tc.jsonl {
				var rec map[string]any
				for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
					var m map[string]any
					if err := json.Unmarshal([]byte(l), &m); err != nil {
						t.Fatalf("stdout line %q does not parse: %v", l, err)
					}
					if m["type"] == "download" {
						rec = m
					}
				}
				if rec == nil || rec["title"] != "java pack 1.2.3" || rec["dir"] != "/h/pack-payloads/java/1.2.3" || rec["phase"] != "done" ||
					rec["from"] != "https://site.example/1.2.3/jk-pack-java-1.2.3.tar.gz" || rec["bytes"] != float64(50<<20) {
					t.Errorf("download record %v in %q", rec, out)
				}
				if strings.Contains(errs, "java pack") {
					t.Errorf("stderr holds progress: %q", errs)
				}
			}
			if tc.envelope && (!strings.HasPrefix(out, "\n") || !strings.HasSuffix(out, "\n\n") || strings.HasSuffix(out, "\n\n\n")) {
				t.Errorf("envelope broken: %q", out)
			}
		})
	}
}
