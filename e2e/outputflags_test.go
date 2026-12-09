package e2e

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// located is a diagnostic in the compiler's shape (path:line:col: severity: message): the tool's
// own words, never cut to a width.
var located = regexp.MustCompile(`^\S+:\d+:\d+: (error|warning|notice|info): `)

// The output flags through the real jk and jkd, on verbs of every kind (a job, a daemon question,
// a local report, a graph question, a failure and a usage error): -O jsonl prints only JSON
// records on stdout and nothing on stderr; -q prints no hint; --no-ansi prints no escape and no
// line over 80 columns, and so does -q.
func TestOutputFlags(t *testing.T) {
	e := newEnv(t)
	// jk agents wires only AGENTS.md here: with every agent wired (the harness's JK_AGENTS=all)
	// its plain line names fourteen and runs to 135 columns, which the agents golden pins (a
	// wording decision for the verb, not this test's).
	e.vars = append(e.vars, "JK_AGENTS=none")
	host, _ := os.Hostname()
	dir := fixture(t, "tiny")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	for _, verb := range [][]string{
		{"build"}, {"test"}, {"status"}, {"toolchain", "list", "--store"}, {"pack", "list"}, {"cache", "usage"},
		{"tasks"}, {"stats"}, {"clean", "--dry-run"}, {"code", "status"}, {"selective"}, {"agents"},
		{"explain", "x"}, {"nosuchverb"}, {"build", "--nosuchflag"},
	} {
		for _, mode := range [][]string{{"-O", "jsonl"}, {"--no-ansi", "-q"}, {"--no-ansi"}} {
			r := e.jk(dir, append(append([]string{}, verb...), mode...)...)
			name := strings.Join(append(append([]string{}, verb...), mode...), " ")
			if mode[0] == "-O" {
				if strings.TrimSpace(r.stderr) != "" {
					t.Errorf("%s: stderr: %q", name, r.stderr)
				}
				for _, l := range strings.Split(strings.TrimRight(r.stdout, "\n"), "\n") {
					if r.stdout == "" {
						break // nothing to answer (no toolchain in the store)
					}
					var rec map[string]any
					if err := json.Unmarshal([]byte(l), &rec); err != nil || rec["type"] == nil {
						t.Errorf("%s: a stdout line that is no record: %q", name, l)
					}
				}
				continue
			}
			all := r.stdout + r.stderr
			if strings.Contains(all, "\x1b") {
				t.Errorf("%s: an escape:\n%s", name, all)
			}
			for _, l := range strings.Split(all, "\n") {
				// The budget is for jk's words: a deep absolute path and this machine's name are as
				// long as the machine makes them, and a failure's line carries the system's words.
				if strings.HasPrefix(l, "jk: ! ") {
					continue
				}
				own := deepPath.ReplaceAllString(l, "/p")
				if host != "" {
					own = strings.ReplaceAll(own, host, "host")
				}
				if n := utf8.RuneCountInString(own); n > 80 && !located.MatchString(l) {
					t.Errorf("%s: a line of %d columns: %q", name, n, l)
				}
			}
			if len(mode) > 1 && mode[1] == "-q" && strings.Contains(all, "note: ") {
				t.Errorf("%s: a hint under -q:\n%s", name, all)
			}
		}
	}
}

// deepPath is an absolute path of three or more elements, with or without a drive letter.
var deepPath = regexp.MustCompile("(?:[A-Za-z]:)?(?:[\\\\/][^\\s\\\\/:\"']+){3,}")
