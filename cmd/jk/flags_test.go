package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// flagVerbs are the verbs the flag discipline runs, each against a daemon that answers what it
// serves and an empty object for everything else: so each verb renders an answer or fails, and
// both paths are held to the rules.
var flagVerbs = [][]string{
	{"version"}, {"status"}, {"daemon", "status"}, {"ping"}, {"storage"}, {"cache", "usage"}, {"cache", "dir"},
	{"config"}, {"env"}, {"doctor"}, {"jobs"}, {"agents"}, {"toolchain", "list"}, {"toolchain", "verify"},
	{"code", "status"}, {"code", "find", "Add"}, {"selective"}, {"clean"}, {"stats"}, {"history"}, {"flaky"},
	{"slowest"}, {"trust", "list"}, {"pack", "list"}, {"self", "status"}, {"template", "list"},
	{"wrapper"}, {"new", "demo"}, {"import"}, {"build"}, {"test"}, {"explain", "x"}, {"cancel", "x"},
	{"nosuchverb"}, {"build", "--nosuchflag"}, {"deps", "tree"},
}

// located is a diagnostic in the compiler's shape: path:line:col: severity: message.
var located = regexp.MustCompile(`^\S+:\d+:\d+: (error|warning|notice|info): `)

// flagAnswers make the verbs that print notes print them.
var flagAnswers = map[string]any{
	"toolchains/list": protocol.ToolchainsResult{Kinds: []string{"go"},
		Installs: []protocol.ToolchainInstall{{Kind: "go", Identity: "1.25.0", Version: "1.25.0", Source: "path:go", Home: "/opt/go"}},
		Refused:  []protocol.ToolchainRefused{{Kind: "go", Variable: "GOROOT", Home: "/opt/old", Reason: "no bin/go"}},
		Notes:    []string{"a toolchain note"}},
	"workspace/clean": protocol.CleanResult{Root: "/contract/ws", Removed: []protocol.CleanedPath{{Path: "/contract/ws/out", Bytes: 10, Files: 1}},
		Bytes: 10, Note: "caches kept"},
	"project/templates": protocol.TemplatesResult{Templates: []protocol.TemplateInfo{
		{ID: "java/spring-boot/webmvc-security-actuator-jpa-h2", Language: "java", Description: "Spring Boot API + Vite/React SPA: a node web module JumpKick builds and the app serves"},
		{ID: "go/cli", Language: "go", Description: "short"}}},
	"graph/status": protocol.GraphStatusResult{Workspace: "/contract/ws", State: "ready", Note: "a graph note", Files: 1,
		Members: []protocol.GraphMemberStatus{{Member: "services/billing-gateway", Note: "exact pass running 20ms, over the 10ms it took last time; the rest waits for a question"}}},
	"graph/find": protocol.GraphFindResult{Pattern: "Add", Text: "1 match\n" + protocol.GraphCompleteLine + "every file read.", Complete: true, Note: "tier exact"},
}

// Every verb under each global output flag: -O jsonl prints only JSON lines on stdout and nothing
// on stderr (a failure, a usage error and a hint are records too); -q prints no hint; --no-ansi
// and every other mode off a terminal print no escape and no line over 80 columns; a terminal
// takes its colour; the notes a verb has are hints, shown without -q.
func TestFlagDiscipline(t *testing.T) {
	modes := []struct {
		name  string
		flags []string
		tty   bool
	}{
		{"plain", nil, false},
		{"tty", nil, true},
		{"quiet", []string{"-q"}, true},
		{"quiet plain", []string{"-q", "--no-ansi"}, false},
		{"verbose", []string{"-v", "--no-ansi"}, false},
		{"agent", []string{"-a"}, false},
		{"no-ansi", []string{"--no-ansi"}, true},
		{"no-progress", []string{"--no-progress"}, true},
		{"jsonl", []string{"-O", "jsonl"}, false},
		{"jsonl tty", []string{"-O", "jsonl"}, true},
	}
	for _, verb := range flagVerbs {
		for _, m := range modes {
			name := strings.Join(verb, " ") + " " + m.name
			h := newHarness(t, map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"})
			h.d.answers = flagAnswers
			h.d.agentNotes = []string{"Agents ignore AGENTS.md until you trust this folder"}
			h.d.running = true
			h.c.terminal = output.Fixed{Out: m.tty, Err: m.tty, Columns: 80}
			ws := t.TempDir()
			h.c.getwd = func() (string, error) { return ws, nil }
			writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\n")
			h.c.environ = func() []string { return []string{"JK_HOME=" + h.c.homeDir, "HOME=" + ws} }
			argv := append(append([]string{}, verb...), m.flags...)
			h.run(argv...)
			out, errs := h.out.String(), h.err.String()
			both := out + errs
			switch {
			case strings.Contains(m.name, "jsonl"):
				if strings.TrimSpace(errs) != "" {
					t.Errorf("%s: stderr under -O jsonl: %q", name, errs)
				}
				for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
					var rec map[string]any
					if l == "" && out == "" {
						continue
					}
					if err := json.Unmarshal([]byte(l), &rec); err != nil || rec["type"] == nil {
						t.Errorf("%s: a stdout line that is no record: %q", name, l)
					}
				}
				continue
			case m.tty && !strings.Contains(m.name, "no-ansi"):
				// A terminal: colour is allowed; the line budget is the plain mode's to keep.
			default:
				if strings.Contains(both, "\x1b") {
					t.Errorf("%s: an escape off a terminal or under --no-ansi:\n%s", name, both)
				}
				for _, l := range strings.Split(both, "\n") {
					if located.MatchString(l) {
						continue // a compiler's own words at a file and line: never cut
					}
					// The budget is for jk's words. A path is data and as long as the machine makes it
					// (a runner's temp directory), so a deep absolute path counts as a short one; a
					// failure's line carries the system's own words (an OS error's text), never cut.
					if strings.HasPrefix(l, "jk: x ") {
						continue
					}
					if c := term.Columns(deepPath.ReplaceAllString(l, "/p")); c > tui.PlainBudget {
						t.Errorf("%s: a line of %d columns: %q", name, c, l)
					}
				}
			}
			if strings.HasPrefix(m.name, "quiet") && strings.Contains(term.StripANSI(both), "note: ") {
				t.Errorf("%s: a hint under -q:\n%s", name, both)
			}
		}
	}
}

// The verbs with notes show them as hints, so the -q check above is not empty; -O jsonl carries
// each note's text.
func TestFlagDisciplineHintsShow(t *testing.T) {
	for _, tc := range []struct {
		verb []string
		note string
	}{{[]string{"agents"}, "Agents ignore AGENTS.md"}, {[]string{"toolchain", "list"}, "a toolchain note"}, {[]string{"clean"}, "caches kept"},
		{[]string{"code", "status"}, "a graph note"}, {[]string{"code", "find", "Add"}, "tier exact"}} {
		verb := tc.verb
		h := newHarness(t, nil)
		h.d.answers = flagAnswers
		h.d.agentNotes = []string{"Agents ignore AGENTS.md until you trust this folder"}
		ws := t.TempDir()
		h.c.getwd = func() (string, error) { return ws, nil }
		h.run(verb...)
		if !strings.Contains(h.out.String(), "  note: "+tc.note) {
			t.Errorf("%v shows no hint:\n%s%s", verb, h.out.String(), h.err.String())
		}
		h = newHarness(t, nil)
		h.d.answers = flagAnswers
		h.d.agentNotes = []string{"Agents ignore AGENTS.md until you trust this folder"}
		h.c.getwd = func() (string, error) { return ws, nil }
		h.run(append(verb, "-O", "jsonl")...)
		if !strings.Contains(h.out.String(), tc.note) {
			t.Errorf("%v -O jsonl lacks %q:\n%s", verb, tc.note, h.out.String())
		}
	}
}

// jk code status names the files a parse limit stopped, not only their number: the first ten for a
// person, all of them for a machine; and its tier is the files', not the passes'.
func TestCodeStatusNamesStoppedFiles(t *testing.T) {
	var files []string
	for i := range 12 {
		files = append(files, fmt.Sprintf("gen/f%02d.ts", i))
	}
	run := func(args ...string) string {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{"graph/status": protocol.GraphStatusResult{Workspace: "/ws", State: "ready", Files: 20, SyntacticFiles: 20, PartialFiles: 12, StoppedFiles: files, Tier: "syntactic"}}
		ws := t.TempDir()
		h.c.getwd = func() (string, error) { return ws, nil }
		if code := h.run(append([]string{"code", "status"}, args...)...); code != 0 {
			t.Fatalf("%v: exit %d: %s", args, code, h.err.String())
		}
		return strings.Join(strings.Fields(term.StripANSI(h.out.String())), " ")
	}
	if out := run("--no-ansi"); !strings.Contains(out, "a parse stopped at its limit in gen/f00.ts, ") || !strings.Contains(out, "gen/f09.ts and 2 more") || strings.Contains(out, "gen/f10.ts") || !strings.Contains(out, "Tier syntactic") {
		t.Errorf("text: %s", out)
	}
	if out := run("-O", "jsonl"); !strings.Contains(out, `"gen/f11.ts"]`) {
		t.Errorf("jsonl: %s", out)
	}
}

// jk code status says why a workspace is exact beside files with only a parser's facts: a type
// checker reads none of them.
func TestCodeStatusExactBesideOtherFiles(t *testing.T) {
	for _, c := range []struct {
		syntactic int
		want      string
	}{{0, "Tier exact Member"}, {241, "Tier exact (no type checker reads the 241 syntactic only: "}} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{"graph/status": protocol.GraphStatusResult{Workspace: "/ws", State: "ready", Files: 2527, ExactFiles: 2032, SyntacticFiles: c.syntactic, Tier: "exact", Members: []protocol.GraphMemberStatus{{Member: ".", Exact: true}}}}
		ws := t.TempDir()
		h.c.getwd = func() (string, error) { return ws, nil }
		if code := h.run("code", "status", "--no-ansi"); code != 0 {
			t.Fatalf("exit %d: %s", code, h.err.String())
		}
		if out := strings.Join(strings.Fields(term.StripANSI(h.out.String())), " "); !strings.Contains(out, c.want) {
			t.Errorf("%d syntactic: %s", c.syntactic, out)
		}
	}
}

// deepPath is an absolute path of three or more elements, with or without a drive letter.
var deepPath = regexp.MustCompile("(?:[A-Za-z]:)?(?:[\\\\/][^\\s\\\\/:\"']+){3,}")

// jk agents -R that could not take everything out is a warning the person acts on, in every mode:
// a non-zero exit, a headline that does not say Removed, each warning with its remedy (kept under
// -q); under -O jsonl the records carry it and stderr stays empty.
func TestAgentsRemoveNotWholeWarns(t *testing.T) {
	const w = "Left conf/x.jsonc alone: it may hold jk's entry, which jk cannot take out (not strict JSON (x)); take jk's entry out by hand, or take the file out of the files= list in AGENTS.md's begin marker, then run jk agents -R again"
	for _, mode := range [][]string{{"--no-ansi"}, {"-q", "--no-ansi"}, {"-O", "jsonl"}} {
		h := newHarness(t, nil)
		h.d.answers = flagAnswers
		h.d.agentWarnings = []string{w}
		h.d.agentChanges = []protocol.AgentsFileChange{{File: ".mcp.json", Change: "removed"}}
		ws := t.TempDir()
		h.c.getwd = func() (string, error) { return ws, nil }
		code := h.run(append([]string{"agents", "-R"}, mode...)...)
		out, errs := h.out.String(), h.err.String()
		if code == 0 {
			t.Errorf("%v: exit 0", mode)
		}
		if strings.Contains(out+errs, "Removed jk's wiring") {
			t.Errorf("%v: says Removed:\n%s%s", mode, out, errs)
		}
		if mode[0] == "-O" {
			if errs != "" {
				t.Errorf("-O jsonl wrote to stderr: %q", errs)
			}
			if !strings.Contains(out, `"type":"warning"`) || !strings.Contains(out, `"warnings":[`) || !strings.Contains(out, "then run jk agents -R again") {
				t.Errorf("-O jsonl lacks the warning:\n%s", out)
			}
			continue
		}
		if !strings.Contains(errs, "then run jk agents -R again") || !strings.Contains(errs, "not all removed") {
			t.Errorf("%v: no warning on stderr:\n%s\n%s", mode, out, errs)
		}
	}
}
