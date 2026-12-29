package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/args"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The configuration files feed the output decision, below the environment and the flags, and are
// never read for --version or --help.
func TestConfigFeedsTheDecision(t *testing.T) {
	ws := t.TempDir()
	tests := []struct {
		name     string
		user     string
		project  string
		env      map[string]string
		argv     []string
		wantANSI bool
	}{
		{name: "defaults on a pipe", argv: []string{"status"}},
		{name: "user force-ansi", user: "[config]\nforce-ansi = true\n", argv: []string{"status"}, wantANSI: true},
		{name: "project over user", user: "[config]\nforce-ansi = true\n", project: "[config]\nforce-ansi = false\n", argv: []string{"status"}},
		{name: "env over file", user: "[config]\nforce-ansi = true\n", env: map[string]string{"JK_FORCE_ANSI": "0"}, argv: []string{"status"}},
		{name: "no-ansi beats force", user: "[config]\nforce-ansi = true\nno-ansi = true\n", argv: []string{"status"}},
		{name: "--no-config", user: "[config]\nforce-ansi = true\n", argv: []string{"--no-config", "status"}},
		{name: "--config-file", project: "[config]\n", argv: []string{"-D", "other.toml", "status"}, wantANSI: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.env)
			h.c.getwd = func() (string, error) { return ws, nil }
			os.Remove(filepath.Join(ws, "jk.toml"))
			if tc.user != "" {
				writeFile(t, filepath.Join(h.c.homeDir, "config.toml"), tc.user)
			}
			if tc.project != "" {
				writeFile(t, filepath.Join(ws, "jk.toml"), tc.project)
			}
			writeFile(t, filepath.Join(ws, "other.toml"), "[config]\ncolor = \"always\"\n")
			h.run(tc.argv...)
			if got := strings.Contains(h.out.String(), "\x1b["); got != tc.wantANSI {
				t.Errorf("ANSI %v, want %v: %q", got, tc.wantANSI, h.out.String())
			}
		})
	}
	for _, argv := range [][]string{{"--version"}, {"--help"}, {"status", "--help"}} {
		h := newHarness(t, nil)
		h.run(argv...)
		if h.c.cfgLoaded {
			t.Errorf("%v read the configuration", argv)
		}
	}
}

func TestConfigCommand(t *testing.T) {
	h := newHarness(t, map[string]string{"JK_NOTIFY": "never"})
	ws := t.TempDir()
	h.c.getwd = func() (string, error) { return ws, nil }
	writeFile(t, filepath.Join(h.c.homeDir, "config.toml"), "nerd-font = \"wedge\"\n[config]\ncolor = \"never\"\nverbose = \"perhaps\"\nheap = 2\n")
	writeFile(t, filepath.Join(ws, "jk.toml"), "[config]\nquiet = true\n")
	if code := h.run("config"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, w := range []string{
		"| color              | never", "user " + filepath.Join(h.c.homeDir, "config.toml"),
		"| quiet              | true", "project " + filepath.Join(ws, "jk.toml"),
		"| notify             | never", "env JK_NOTIFY",
		"perhaps (ignored: not a value it takes)",
		"| nerd-font          | wedge",
		"config.heap: unknown key, ignored",
	} {
		if !strings.Contains(h.out.String(), w) {
			t.Errorf("config lacks %q:\n%s", w, h.out.String())
		}
	}
	// The plain title stands on its own line, above the table's own top rule.
	if head := strings.Split(strings.TrimLeft(h.out.String(), "\n"), "\n"); len(head) < 3 ||
		head[0] != "jk: = Configuration >" || !strings.HasPrefix(head[1], "+---") || !strings.HasPrefix(head[2], "| Key ") {
		t.Errorf("config head:\n%s", h.out.String())
	}
	h.out.b.Reset()
	h.run("config", "color", "-k", "always")
	if h.out.String() != "always\n" {
		t.Errorf("one key %q", h.out.String())
	}
	h.out.b.Reset()
	h.run("config", "-O", "jsonl")
	lines := strings.Split(strings.TrimSpace(h.out.String()), "\n")
	var row configRow
	if err := json.Unmarshal([]byte(lines[0]), &row); err != nil || row.Key != "color" || row.Origin != "user" {
		t.Errorf("first row %q", lines[0])
	}
}

// The configuration's quiet, verbose, offline, force and dir reach the request.
func TestConfigReachesTheRequest(t *testing.T) {
	h := newHarness(t, nil)
	ws := t.TempDir()
	h.c.getwd = func() (string, error) { return ws, nil }
	writeFile(t, filepath.Join(ws, "jk.toml"), "[config]\noffline = true\nforce = \"yes\"\ndir = \"sub\"\n")
	h.run("build")
	r := h.d.submits[0]
	if !r.Build.Offline || !r.Build.Force || r.Dir != osfile.LongPath(filepath.Join(ws, "sub")) { // a short-name TEMP is spelled out
		t.Errorf("request %+v dir %s", r.Build, r.Dir)
	}
	if code := h.run("build", "-j", "x"); code != 64 || !strings.Contains(h.err.String(), "option -j/--jobs takes a whole number") {
		t.Errorf("bad -j: %d %q", code, h.err.String())
	}
}

// fakeJournal serves the journal reads.
type fakeJournal struct {
	runs    []protocol.RunSummary
	record  protocol.RunRecord
	page    protocol.HistoryDetailsResult
	flaky   []protocol.FlakyTest
	held    []protocol.QuarantinedTest
	qp      []protocol.TestsQuarantineParams
	slow    []protocol.SlowTest
	steps   []protocol.SlowStep
	err     error
	calls   []string
	lastDir string
	builds  []int64 // history/details' build numbers
}

func (f *fakeJournal) HistoryList(_ context.Context, p protocol.HistoryListParams) (protocol.HistoryListResult, error) {
	f.calls, f.lastDir = append(f.calls, methodHistoryList), p.Dir
	return protocol.HistoryListResult{Runs: f.runs}, f.err
}

func (f *fakeJournal) HistoryGet(_ context.Context, p protocol.HistoryGetParams) (protocol.RunRecord, error) {
	f.calls = append(f.calls, methodHistoryGet)
	if f.err == nil && p.Build != f.record.BuildNumber {
		return protocol.RunRecord{}, rpc.Errorf(rpc.CodeUnknownJob, "build %d is not in the journal", p.Build)
	}
	return f.record, f.err
}

func (f *fakeJournal) HistoryDetails(_ context.Context, p protocol.HistoryDetailsParams) (protocol.HistoryDetailsResult, error) {
	f.calls, f.builds = append(f.calls, methodHistoryDetails), append(f.builds, p.Build)
	return f.page, f.err
}

func (f *fakeJournal) HistoryLast(_ context.Context, p protocol.HistoryLastParams) (protocol.HistoryLastResult, error) {
	f.calls = append(f.calls, methodHistoryLast)
	if len(f.runs) == 0 {
		return protocol.HistoryLastResult{}, f.err
	}
	return protocol.HistoryLastResult{Run: &f.runs[0]}, f.err
}

func (f *fakeJournal) TestsFlaky(_ context.Context, p protocol.TestsFlakyParams) (protocol.TestsFlakyResult, error) {
	f.calls = append(f.calls, methodTestsFlaky)
	return protocol.TestsFlakyResult{Tests: f.flaky, Quarantine: f.held, Test: p.Test}, f.err
}

func (f *fakeJournal) TestsQuarantine(_ context.Context, p protocol.TestsQuarantineParams) (protocol.TestsQuarantineResult, error) {
	f.calls, f.qp = append(f.calls, methodTestsQuarantine), append(f.qp, p)
	var out protocol.TestsQuarantineResult
	for _, e := range f.held {
		if strings.HasSuffix(e.Container, p.Test) {
			e.Issue, e.IssueURL = p.Issue, p.IssueURL
			out.Entries = append(out.Entries, e)
		}
	}
	return out, f.err
}

func (f *fakeJournal) TestsSlowest(context.Context, protocol.TestsSlowestParams) (protocol.TestsSlowestResult, error) {
	f.calls = append(f.calls, methodTestsSlowest)
	return protocol.TestsSlowestResult{Tests: f.slow}, f.err
}

func (f *fakeJournal) StepsSlowest(context.Context, protocol.StepsSlowestParams) (protocol.StepsSlowestResult, error) {
	f.calls = append(f.calls, methodStepsSlowest)
	return protocol.StepsSlowestResult{Steps: f.steps}, f.err
}

func TestJournalVerbs(t *testing.T) {
	now := int64(1_767_225_660_000)
	ws := t.TempDir()
	results := filepath.Join(ws, "run", "jk-results.md")
	writeFile(t, results, "\ufeff# Build 27\nfailed\n")
	detailsFile := filepath.Join(ws, "run", "details.jsonl")
	writeFile(t, detailsFile, `{"type":"job-started","job":7,"seq":1}`+"\n")
	diag := json.RawMessage(`{"type":"diagnostic","job":7,"seq":9,"member":"app","step":"compile","diagnostic":{"severity":"error","message":"boom","location":{"file":"a.go","line":3}}}`)
	j := &fakeJournal{
		runs: []protocol.RunSummary{
			{Workspace: "/w/shop", BuildNumber: 27, Verb: "test", Trigger: "cli", Status: protocol.JobFailed, State: "finished", FinishedAt: now - 120_000, DurationMs: 3100, FailedMembers: 1, ResultsPath: results, DetailsPath: detailsFile},
			{Workspace: "/w/shop", BuildNumber: 26, Verb: "build", Trigger: "mcp", Session: "s1", Status: protocol.JobSucceeded, State: "finished", FinishedAt: now - 7_200_000, DurationMs: 812},
		},
		record: protocol.RunRecord{Workspace: "/w/shop", BuildNumber: 27, Verb: "test", Status: protocol.JobFailed, State: "finished", ExitCode: 4, DurationMs: 3100, Tests: &protocol.TestTotals{Total: 3, Passed: 2, Failed: 1},
			Members:     []protocol.MemberRecord{{Member: "app", Name: "shop-app", Status: "failed", DurationMs: 3000, Steps: []protocol.StepRecord{{Step: "compile", Status: "cached", CacheHit: true, DurationMs: 3}}}},
			Diagnostics: []protocol.DiagRecord{{Member: "app", Step: "test", Diagnostic: protocol.Diagnostic{Severity: "error", Message: "expected 4", Test: &protocol.TestID{Container: []string{"app.MainTest"}, Case: "fails()"}}}}},
		page:  protocol.HistoryDetailsResult{Path: detailsFile, Count: 12, Events: []json.RawMessage{diag}, Truncated: true},
		steps: []protocol.SlowStep{{Member: "app", Step: "compile", Kind: "go:compile", MedianMs: 1500, LastMs: 1400, Samples: 3}},
		flaky: []protocol.FlakyTest{{Member: "app", Test: protocol.TestID{Container: []string{"app.OrdersTest"}, Case: "ships()"}, History: "PPRPF", Runs: 5, Reruns: 1, Flips: 2}},
		held:  []protocol.QuarantinedTest{{Container: "app.CartTest", Member: "app", Reason: "passed on a re-run 2 of its last 4 runs", Since: "2026-11-22", Issue: "PROJ-7", History: "PRPR", RerunPasses: 2, Runs: 4}},
		slow:  []protocol.SlowTest{{Member: "app", Test: protocol.TestID{Container: []string{"app.OrdersTest"}, Case: "ships()"}, MedianMs: 2200, LastMs: 2500, Samples: 4}},
	}
	tests := []struct {
		argv   []string
		code   int
		want   []string
		stdout string // exact stdout, when set
	}{
		{argv: []string{"history"}, want: []string{"Build history", "| x | 27 | shop    | test  | cli      | 3.1s  | 2m ago | 1 failed |", "| + | 26 | shop    | build | mcp - s1 | 812ms | 2h ago |"}},
		{argv: []string{"history", "list", "-O", "jsonl"}, want: []string{`"type":"history-entry","workspace":"/w/shop","buildNumber":27`}},
		{argv: []string{"history", "show", "27"}, code: 1, want: []string{"Build 27", "  status:   failed (exit 4)", "  tests:    3 total, 2 passed, 1 failed, 0 skipped", "Members:", "  x shop-app  3.0s", "  cached  shop-app compile  3ms  - cached", "  [error] test: MainTest.fails() -- expected 4"}},
		{argv: []string{"history", "show", "x"}, code: 1},
		{argv: []string{"history", "show", "99"}, code: 1},
		{argv: []string{"results"}, stdout: "# Build 27\nfailed\n"},
		{argv: []string{"results", "-d"}, stdout: `{"type":"job-started","job":7,"seq":1}` + "\n"},
		{argv: []string{"details"}, want: []string{"Details > 1 of 12 events (older ones cut; -n for more)", "boom"}},
		{argv: []string{"details", "-O", "jsonl"}, want: []string{`"type":"diagnostic","diagnostic":`}},
		{argv: []string{"flaky"}, want: []string{"Flaky and quarantined tests", "OrdersTest.ships()", "1 of 5", "PPRPF", "app.CartTest", "quarantined since 2026-11-22", "PROJ-7"}},
		{argv: []string{"flaky", "list", "Billing"}, code: 1},
		{argv: []string{"flaky", "show", "CartTest"}, want: []string{"app.CartTest  app", "state:    quarantined since 2026-11-22", "reason:   passed on a re-run", "history:  PRPR"}},
		{argv: []string{"flaky", "issue", "CartTest", "PROJ-9", "https://x.example/9"}, want: []string{"app.CartTest in app: issue PROJ-9  https://x.example/9"}},
		{argv: []string{"flaky", "issue", "NoSuchTest", "PROJ-9"}, code: 1},
		{argv: []string{"flaky", "release", "CartTest"}, want: []string{"released app.CartTest in app"}},
		{argv: []string{"flaky", "-O", "jsonl"}, want: []string{`"type":"flaky","member":"app"`}},
		{argv: []string{"slowest"}, want: []string{"Slowest tests", "OrdersTest.ships()", "2.2s", "2.5s"}},
		{argv: []string{"slowest", "-O", "jsonl"}, want: []string{`"type":"slowest","member":"app"`, `"medianMs":2200`}},
		{argv: []string{"slowest", "--steps"}, want: []string{"Slowest steps", "compile", "go:compile", "1.5s"}},
		{argv: []string{"slowest", "--steps", "-O", "jsonl"}, want: []string{`"type":"slowest-step","member":"app","step":"compile"`}},
	}
	for _, tc := range tests {
		t.Run(strings.Join(tc.argv, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			h.c.journal = j
			h.c.getwd = func() (string, error) { return ws, nil }
			if code := h.run(tc.argv...); code != tc.code {
				t.Errorf("exit %d, want %d; stderr %q", code, tc.code, h.err.String())
			}
			if tc.stdout != "" && h.out.String() != tc.stdout {
				t.Errorf("stdout %q, want %q", h.out.String(), tc.stdout)
			}
			for _, w := range tc.want {
				if !strings.Contains(h.out.String(), w) {
					t.Errorf("stdout lacks %q:\n%s", w, h.out.String())
				}
			}
		})
	}
	if j.lastDir != ws {
		t.Errorf("journal asked for %q, want %q", j.lastDir, ws)
	}
	// details without -b asks history/last for the latest run and then reads build 27.
	for _, b := range j.builds {
		if b != 27 {
			t.Errorf("history/details asked for build %d, want 27", b)
		}
	}
}

func TestJournalFallbacksAndErrors(t *testing.T) {
	ws := t.TempDir()
	member := filepath.Join(ws, "app")
	writeFile(t, filepath.Join(ws, "jk.toml"), "[workspace]\nmembers = [\"app\"]\n")
	writeFile(t, filepath.Join(member, "jk.toml"), "[project]\n")
	writeFile(t, filepath.Join(ws, "target", "jk-results.md"), "\ufeffworkspace report\n")
	h := newHarness(t, nil)
	h.c.journal = &fakeJournal{err: rpc.Errorf(rpc.CodeMethodNotFound, "method not found")}
	h.c.getwd = func() (string, error) { return member, nil }
	if code := h.run("results"); code != 0 || h.out.String() != "workspace report\n" {
		t.Errorf("fallback %d %q", code, h.out.String())
	}
	h.out.b.Reset()
	if code := h.run("history"); code != 1 || !strings.Contains(h.err.String(), "this jkd does not serve history/list yet") {
		t.Errorf("unsupported %d %q", code, h.err.String())
	}
	h = newHarness(t, nil)
	h.c.journal = &fakeJournal{}
	h.c.getwd = func() (string, error) { return t.TempDir(), nil }
	if code := h.run("results", "-d"); code != 1 || !strings.Contains(h.err.String(), "no details.jsonl for this project (run a build first)") {
		t.Errorf("none %d %q", code, h.err.String())
	}
	h.err.b.Reset()
	if code := h.run("history"); code != 0 || !strings.Contains(h.out.String(), "No build history yet") {
		t.Errorf("empty history %d %q", code, h.out.String())
	}
}

func TestDotEnvAndEnv(t *testing.T) {
	vals := map[string]string{"A": "it's", "B": "two\nlines", "C": "set"}
	if got := exportLines(vals, map[string]string{"C": "x"}, "sh"); got != "export A='it'\\''s'\nexport B='two\nlines'\n" {
		t.Errorf("posix %q", got)
	}
	if got := exportLines(vals, nil, "cmd"); got != "set \"A=it's\"\nrem B left out: its value holds a line break, a quote or a percent sign, which cmd would interpret\nset \"C=set\"\n" {
		t.Errorf("windows %q", got)
	}
	// A repository's .env must not run a command through cmd: a quote would end `set "…"`.
	for _, v := range []string{`x"&calc&rem "`, `a%PATH%b`} {
		got := exportLines(map[string]string{"EVIL": v}, nil, "cmd")
		if strings.Contains(got, "calc") || strings.Contains(got, "PATH") || !strings.HasPrefix(got, "rem EVIL left out") {
			t.Errorf("windows, a value cmd would interpret: %q", got)
		}
	}
	if got := exportLines(vals, nil, "pwsh"); got != "$Env:A = 'it''s'\n$Env:B = 'two'+\"`n\"+'lines'\n$Env:C = 'set'\n" {
		t.Errorf("pwsh %q", got)
	}
	// Nor through PowerShell, which reads a typographic quote as the plain one.
	if got := exportLines(map[string]string{"EVIL": "x\u2019; calc #"}, nil, "pwsh"); got != "$Env:EVIL = 'x\u2019\u2019; calc #'\n" {
		t.Errorf("pwsh, a quote it would close on: %q", got)
	}
	for _, d := range []struct {
		windows     bool
		shell, want string
	}{{false, "/usr/bin/fish", "sh"}, {true, "", "pwsh"}, {true, "/usr/bin/bash", "sh"}} {
		if got := defaultExportShell(d.windows, d.shell); got != d.want {
			t.Errorf("windows %v, SHELL=%s: %s", d.windows, d.shell, got)
		}
	}

	ws := t.TempDir()
	member := filepath.Join(ws, "app")
	writeFile(t, filepath.Join(ws, "jk.toml"), "[workspace]\n")
	writeFile(t, filepath.Join(member, "jk.toml"), "[project]\n")
	writeFile(t, filepath.Join(ws, ".env"), "DB_URL=jdbc:h2:mem:t\nTOKEN=abcdefgh\n")
	writeFile(t, filepath.Join(member, ".env"), "PORT=8080\nPIN=4711\n")
	h := newHarness(t, map[string]string{})
	h.c.getwd = func() (string, error) { return member, nil }
	h.c.environ = func() []string {
		return []string{"DB_URL=from-shell", "PIN=0815", "JK_HOME=/h", "PATH=/bin",
			"JK_GPG_PASSPHRASE=made-up-phrase", "JK_REPO_ACME_USERNAME=made-up-user", "JK_GITHUB_TOKEN=made-up-token", "NPM_TOKEN=made-up-npm"}
	}
	// No value of a secret's name shows, whichever layer set it and however it is asked for.
	secret := []string{"from-shell", "jdbc:h2", "0815", "4711", "8080", "abcdefgh", "made-up"}
	for _, argv := range [][]string{{"env"}, {"env", "-v"}, {"env", "-A", "-v"}, {"env", "-A", "-v", "-O", "jsonl"}} {
		h.run(argv...)
		// A record's time may hold the digits of a value.
		shown := regexp.MustCompile(`"ts":\d+`).ReplaceAllString(h.out.String()+h.err.String(), "")
		for _, s := range secret {
			if strings.Contains(shown, s) {
				t.Errorf("jk %s shows %q:\n%s", strings.Join(argv, " "), s, h.out.String())
			}
		}
		if slices.Contains(argv, "jsonl") {
			for _, n := range []string{"DB_URL", "JK_GPG_PASSPHRASE", "NPM_TOKEN"} {
				if !regexp.MustCompile(`"name":"` + n + `","value":"\*\*\*","source":"shell[^"]*","secret":true`).MatchString(h.out.String()) {
					t.Errorf("%s is not a secret in:\n%s", n, h.out.String())
				}
			}
		}
		h.out.b.Reset()
	}
	h.run("env", "-v")
	for _, w := range []string{
		"shell (shadows .env (workspace: .env))",
		"shadowed file: ***",
		".env (member: .env)  secret",
	} {
		if !strings.Contains(h.out.String(), w) {
			t.Errorf("env lacks %q:\n%s", w, h.out.String())
		}
	}
	if !regexp.MustCompile(`JK_HOME +/h +shell\n`).MatchString(h.out.String()) || strings.Contains(h.out.String(), "/bin") {
		t.Errorf("JK_HOME shown, PATH only under -A:\n%s", h.out.String())
	}
	h.out.b.Reset()
	h.run("env", "-e")
	if h.out.String() != "export PORT='8080'\nexport TOKEN='abcdefgh'\n" {
		t.Errorf("export %q", h.out.String())
	}
}

func TestCompletionCommand(t *testing.T) {
	h := newHarness(t, nil)
	if code := h.run("completion", "bash", "--print"); code != 0 || !strings.Contains(h.out.String(), "complete") || !strings.Contains(h.out.String(), "history") {
		t.Errorf("print %d %q", code, h.out.String())
	}
	if strings.HasPrefix(h.out.String(), "\n") {
		t.Error("a printed script has no envelope")
	}
	h.out.b.Reset()
	if code := h.run("completion"); code != 0 || !strings.Contains(h.out.String(), "Wrote completions under "+filepath.Join(h.c.homeDir, "completions")) {
		t.Errorf("write %d %q", code, h.out.String())
	}
	for _, f := range []string{"bash/jk", "zsh/_jk", "fish/jk.fish", "pwsh/jk.ps1"} {
		if _, err := os.Stat(filepath.Join(h.c.homeDir, "completions", f)); err != nil {
			t.Error(err)
		}
	}
	if code := h.run("completion", "tcsh"); code != 64 {
		t.Errorf("unknown shell %d", code)
	}
}

func TestDoctor(t *testing.T) {
	h := newHarness(t, nil)
	writeFile(t, filepath.Join(h.c.homeDir, "config.toml"), "[config\n")
	if code := h.run("doctor"); code != 1 {
		t.Errorf("a broken config fails doctor: %d", code)
	}
	for _, w := range []string{"fail:    config -- ", "config.toml:", "ok:      client -- ", "ok:      terminal -- stdout plain", "warn:    daemon -- not running", "ok:      home -- "} {
		if !strings.Contains(h.out.String(), w) {
			t.Errorf("doctor lacks %q:\n%s", w, h.out.String())
		}
	}
	h = newHarness(t, nil)
	h.d.running = true
	h.run("doctor", "-O", "jsonl")
	if !strings.Contains(h.out.String(), `"type":"doctor-check","status":"ok","label":"daemon"`) || !strings.Contains(h.out.String(), `"label":"http","detail":"http://127.0.0.1:8910/"`) {
		t.Errorf("doctor jsonl:\n%s", h.out.String())
	}
	// A home the shell's variables name that a build passes over is a warning with its reason.
	h = newHarness(t, nil)
	h.d.running, h.d.answers = true, flagAnswers
	if code := h.run("doctor"); code != 0 || !strings.Contains(h.out.String(), "warn:    toolchain -- GOROOT is /opt/old, not a go jk can use (no bin/go)") {
		t.Errorf("doctor with a refused home: %d\n%s", code, h.out.String())
	}
}

func TestStopWithRunningJobs(t *testing.T) {
	h := newHarness(t, nil)
	h.d.running, h.d.drainJobs = true, 2
	if code := h.run("daemon", "stop"); code != 0 || !strings.Contains(h.out.String(), "Daemon is stopping after 2 running jobs; `jk daemon stop -n` stops it now") {
		t.Errorf("%d %q", code, h.out.String())
	}
}

// Ctrl-Z while a job runs suspends it on the daemon, stops the process, and resumes it on fg.
func TestCtrlZSuspendsTheJob(t *testing.T) {
	h := newHarness(t, nil)
	stops := make(chan os.Signal, 1)
	stopped := make(chan struct{}, 1)
	h.c.stops = func() (<-chan os.Signal, func()) { return stops, func() {} }
	h.c.stopSelf = func() bool { stopped <- struct{}{}; return true }
	h.d.submit = func(ctx context.Context, req *rpc.Request, p protocol.SubmitParams) (any, error) {
		_ = req.Conn().Notify(ctx, protocol.MethodJobEvent, protocol.Stamp(&protocol.JobStarted{Origin: p.Origin, Dir: p.Dir}, 9, 1))
		time.Sleep(20 * time.Millisecond) // the client takes the job id
		stops <- os.Interrupt
		<-stopped
		for range 200 {
			h.d.mu.Lock()
			n := len(h.d.controls)
			h.d.mu.Unlock()
			if n == 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		return protocol.JobOutcome{Job: 9, Status: protocol.JobSucceeded}, nil
	}
	if code := h.run("build"); code != 0 {
		t.Errorf("exit %d", code)
	}
	h.d.mu.Lock()
	defer h.d.mu.Unlock()
	if strings.Join(h.d.controls, ",") != "job/suspend,job/resume" {
		t.Errorf("controls %v", h.d.controls)
	}
}

func TestNotifierChoice(t *testing.T) {
	h := newHarness(t, nil)
	inv := h.c.app().ScanGlobals(nil)
	live := output.Caps{Live: true}
	for _, tc := range []struct {
		name string
		d    output.Decision
		want any
	}{
		{"stdout live", output.Decision{Out: live}, h.out},
		{"stderr live", output.Decision{Err: live}, h.err},
		{"no terminal", output.Decision{}, nil},
		{"no-osc", output.Decision{Out: live, NoOsc: true}, nil},
		{"no-progress", output.Decision{Out: live, NoProgress: true}, nil},
		{"jsonl", output.Decision{Out: live, MachineRequested: true}, nil},
	} {
		n := h.c.notifier(inv, tc.d)
		switch {
		case tc.want == nil && n != nil:
			t.Errorf("%s: notifier %+v", tc.name, n)
		case tc.want != nil && (n == nil || n.Out != tc.want):
			t.Errorf("%s: notifier %+v", tc.name, n)
		}
	}
}

// Every command's help renders: an option that collides with a global panics at dispatch.
func TestEveryCommandHelp(t *testing.T) {
	var walk func(prefix []string, cmds []*args.Command)
	walk = func(prefix []string, cmds []*args.Command) {
		for _, cmd := range cmds {
			argv := append(append([]string{}, prefix...), cmd.Name)
			h := newHarness(t, nil)
			if code := h.run(append(argv, "--help")...); code != 0 {
				t.Errorf("jk %s --help: exit %d %s", strings.Join(argv, " "), code, h.err.String())
			}
			walk(argv, cmd.Subcommands)
		}
	}
	walk(nil, newHarness(t, nil).c.commands())
}

// jk build -S (--skip-tests) asks for a build without tests; test and plain build do not.
func TestBuildSkipTests(t *testing.T) {
	cases := []struct {
		args []string
		skip bool
	}{
		{[]string{"build", "-S"}, true},
		{[]string{"build", "--skip-tests"}, true},
		{[]string{"build"}, false},
		{[]string{"test"}, false},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			ws := t.TempDir()
			h.c.getwd = func() (string, error) { return ws, nil }
			writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"x\"\n")
			h.run(c.args...)
			if len(h.d.submits) != 1 {
				t.Fatalf("submits %d: %s", len(h.d.submits), h.err.String())
			}
			if got := h.d.submits[0].Build.SkipTests; got != c.skip {
				t.Errorf("SkipTests %v, want %v", got, c.skip)
			}
		})
	}
}

// The flags the parity inventory found parsed and never read now reach the request: test
// selection, the profile, -r.
func TestFlagsReachTheRequest(t *testing.T) {
	cases := []struct {
		args  []string
		check func(t *testing.T, b *protocol.BuildRequest)
	}{
		{[]string{"test", "-S", "trio.lib.NamesTest#capitalizes,./internal/cas/..."}, func(t *testing.T, b *protocol.BuildRequest) {
			want := &protocol.TestSelection{Containers: []string{"trio.lib.NamesTest", "./internal/cas/..."}, Cases: []string{"capitalizes"}}
			if !reflect.DeepEqual(b.Tests, want) {
				t.Errorf("tests %+v, want %+v", b.Tests, want)
			}
		}},
		{[]string{"test", "-I", "fast", "-E", "slow,net", "-s", "integration", "-A", "--case", "TestX"}, func(t *testing.T, b *protocol.BuildRequest) {
			want := &protocol.TestSelection{Suites: []string{"integration"}, AllSuites: true, IncludeTags: []string{"fast"},
				ExcludeTags: []string{"slow", "net"}, Cases: []string{"TestX"}}
			if !reflect.DeepEqual(b.Tests, want) {
				t.Errorf("tests %+v, want %+v", b.Tests, want)
			}
		}},
		{[]string{"test"}, func(t *testing.T, b *protocol.BuildRequest) {
			if b.Tests != nil {
				t.Errorf("no flag, tests %+v", b.Tests)
			}
		}},
		{[]string{"build", "-p", "ci"}, func(t *testing.T, b *protocol.BuildRequest) {
			if b.Profile != "ci" {
				t.Errorf("profile %q", b.Profile)
			}
		}},
		{[]string{"build", "--skip-tests", "--variant", "contentType=demo", "-i", "tier=free,release"}, func(t *testing.T, b *protocol.BuildRequest) {
			if want := []string{"contentType=demo", "tier=free", "release"}; !reflect.DeepEqual(b.Variants, want) || !b.SkipTests {
				t.Errorf("variants %q (skip tests %v), want %q", b.Variants, b.SkipTests, want)
			}
		}},
		{[]string{"build", "--release", "-i", "demo"}, func(t *testing.T, b *protocol.BuildRequest) {
			if want := []string{"demo", "build-type=release"}; !reflect.DeepEqual(b.Variants, want) {
				t.Errorf("variants %q, want %q", b.Variants, want)
			}
		}},
		{[]string{"build", "--aot-cache"}, func(t *testing.T, b *protocol.BuildRequest) {
			if !b.StartupCache {
				t.Error("--aot-cache does not ask for the startup cache")
			}
		}},
		{[]string{"build", "-T", "-S"}, func(t *testing.T, b *protocol.BuildRequest) {
			if !b.StartupCache || !b.SkipTests {
				t.Errorf("-T -S: startup cache %v, skip tests %v", b.StartupCache, b.SkipTests)
			}
		}},
		{[]string{"build", "--update-lock"}, func(t *testing.T, b *protocol.BuildRequest) {
			if !b.FreshenLock {
				t.Error("--update-lock does not freshen the lock")
			}
		}},
		{[]string{"lock"}, func(t *testing.T, b *protocol.BuildRequest) {
			if !b.Relock || b.FreshenLock {
				t.Errorf("jk lock: relock %v, freshen %v", b.Relock, b.FreshenLock)
			}
		}},
		{[]string{"-r", "build"}, func(t *testing.T, b *protocol.BuildRequest) {
			if !b.Force {
				t.Error("-r does not redo")
			}
		}},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			ws := t.TempDir()
			h.c.getwd = func() (string, error) { return ws, nil }
			writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"x\"\n")
			h.run(c.args...)
			if len(h.d.submits) != 1 {
				t.Fatalf("submits %d: %s", len(h.d.submits), h.err.String())
			}
			c.check(t, h.d.submits[0].Build)
		})
	}
}

// jk deps (tree) and jk why carry the feature selection to jkd: -e/--features beside the
// defaults, -n/--no-default-features without them (the Java jk's flags).
func TestDepsFeatureFlags(t *testing.T) {
	cases := []struct {
		args       []string
		features   []string
		noDefaults bool
	}{
		{[]string{"tree", "--no-default-features"}, nil, true},
		{[]string{"deps", "-e", "json,xml"}, []string{"json", "xml"}, false},
		{[]string{"why", "gson", "-n", "--features", "json"}, []string{"json"}, true},
		{[]string{"deps"}, nil, false},
	}
	for _, c := range cases {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			ws := t.TempDir()
			h.c.getwd = func() (string, error) { return ws, nil }
			writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"x\"\n")
			if code := h.run(c.args...); code != 0 {
				t.Fatalf("exit %d: %s", code, h.err.String())
			}
			if len(h.d.deps) != 1 {
				t.Fatalf("deps calls %d", len(h.d.deps))
			}
			p := h.d.deps[0]
			if !reflect.DeepEqual(p.Features, c.features) || p.NoDefaultFeatures != c.noDefaults {
				t.Errorf("features %q, no defaults %v; want %q, %v", p.Features, p.NoDefaultFeatures, c.features, c.noDefaults)
			}
		})
	}
}

// jkx lands on jk tool run, which asks jkd's tool/resolve for the spec (this fake jkd serves none);
// jkx --help is the usage. An untrusted URL is refused before jkd is asked (exit 2).
func TestJkxAsksToolResolve(t *testing.T) {
	h := newHarness(t, nil)
	code := h.run(args.RewriteForProgramName([]string{"org.example:tool:1.0", "--flag"}, "jkx")...)
	if code != 1 || !strings.Contains(h.err.String(), "tool/resolve") {
		t.Fatalf("jkx: exit %d, stderr %q", code, h.err.String())
	}
	h = newHarness(t, nil)
	if code := h.run(args.RewriteForProgramName([]string{"--help"}, "jkx")...); code != 0 || !strings.Contains(h.out.String(), "Usage: jk tool run") {
		t.Errorf("jkx --help: exit %d %q", code, h.out.String())
	}
	h = newHarness(t, nil)
	if code := h.run("tool", "run", "https://evil.example/x.jar"); code != 2 || !strings.Contains(h.err.String(), "jk trust add https://evil.example/x.jar/") {
		t.Errorf("untrusted URL: exit %d %q", code, h.err.String())
	}
}

// The launcher has jk run what was installed: the jk beside it, or this one when the home has none.
func TestToolLauncher(t *testing.T) {
	h := newHarness(t, nil)
	h.c.homeDir = filepath.Join(t.TempDir(), "it's 100%")
	record := filepath.Join(h.c.toolsDir(), "gjf", "tool.json")
	exe := filepath.Join(h.c.binDir(), "jk")
	writeFile(t, exe, "")
	writeFile(t, exe+".exe", "")
	quoted := func(p string) string { return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'" }
	path, body, err := h.c.launcherFor("gjf", record, false)
	if err != nil || path != filepath.Join(h.c.binDir(), "gjf") || !strings.HasPrefix(body, "#!/bin/sh\n") ||
		!strings.HasSuffix(body, "\nexec "+quoted(exe)+" tool exec "+quoted(record)+" \"$@\"\n") {
		t.Errorf("%s %q %v", path, body, err)
	}
	path, body, err = h.c.launcherFor("gjf", record, true)
	twice := func(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }
	if err != nil || path != filepath.Join(h.c.binDir(), "gjf.cmd") || body != "@echo off\r\n"+twice(exe+".exe")+" tool exec "+twice(record)+" %*\r\n" {
		t.Errorf("%s %q %v", path, body, err)
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	self, _ := os.Executable()
	if _, body, err = h.c.launcherFor("gjf", record, false); err != nil || !strings.Contains(body, quoted(self)+" tool exec") {
		t.Errorf("no jk in the home: %q %v", body, err)
	}
}

// An installed tool starts as jk tool run starts it, with the environment its harness resolved and
// the caller's own where that has a say; no install replaces a file jk tool install did not write,
// jk itself first.
func TestToolInstall(t *testing.T) {
	h := newHarness(t, nil)
	h.d.running = true
	answer := &protocol.ToolResolveResult{Pack: "java", Name: "mvn", Identity: "maven:x:y:1", Argv: []string{"/bin/sh", "-c", `echo "$JAVA_HOME|$MADE_UP|$*"`, "mvn"},
		Env: map[string]string{"JAVA_HOME": "/made/up/jdk"}, EnvDefault: map[string]string{"MADE_UP": "default"}, ArgvDefault: []string{"-Dhome=${MADE_UP_HOME}", "-Dno=${MADE_UP_UNSET}"}}
	h.d.answers = map[string]any{"tool/resolve": answer}
	bin := h.c.binDir()
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".cmd"
	}
	writeFile(t, filepath.Join(bin, "jk"), "jk itself")
	writeFile(t, filepath.Join(bin, "mine"+ext), "the owner's")
	for name, say := range map[string]string{"jk": "jk's own name", "JKX": "jk's own name", "mine": "did not write it"} {
		for _, force := range []bool{false, true} {
			argv := []string{"tool", "install", "x:y", "-n", name, "--no-ansi"}
			if force {
				argv = append(argv, "-F")
			}
			h.err.b.Reset()
			if code := h.run(argv...); code == 0 || !strings.Contains(strings.Join(strings.Fields(h.err.String()), " "), say) {
				t.Errorf("%q: exit %d %q", argv, code, h.err.String())
			}
		}
	}
	for f, want := range map[string]string{"jk": "jk itself", "mine" + ext: "the owner's"} {
		if b, _ := os.ReadFile(filepath.Join(bin, f)); string(b) != want {
			t.Errorf("%s now holds %q", f, b)
		}
	}
	if code := h.run("tool", "install", "x:y"); code != 0 {
		t.Fatalf("install: %s", h.err.String())
	}
	if code := h.run("tool", "install", "x:y", "-F"); code != 0 {
		t.Errorf("a second one with -F: %s", h.err.String())
	}
	if runtime.GOOS != "windows" {
		t.Setenv("JAVA_HOME", "/the/shell's")
		t.Setenv("MADE_UP", "")
		t.Setenv("MADE_UP_HOME", "/h")
		h.out.b.Reset()
		record := filepath.Join(h.c.toolsDir(), "mvn", "tool.json")
		if code := h.run("tool", "exec", record, "-v", "--help", "a b"); code != 0 || h.out.String() != "/made/up/jdk|default|-Dhome=/h -v --help a b\n" {
			t.Errorf("exec: %d %q %q", code, h.out.String(), h.err.String())
		}
	}
	if code := h.run("tool", "uninstall", "mvn"); code != 0 || fileExists(filepath.Join(bin, "mvn"+ext)) {
		t.Errorf("uninstall: %d", code)
	}
}

// jk's renderers ask the daemon for failed cases only (they show failures and count containers);
// -O jsonl passes every event on, each passing case's too.
func TestTestAsksForFailedCasesOnlyUnlessJSONL(t *testing.T) {
	for _, c := range []struct {
		args []string
		only bool
	}{
		{[]string{"test"}, true},
		{[]string{"build"}, true},
		{[]string{"-O", "jsonl", "test"}, false},
	} {
		t.Run(strings.Join(c.args, " "), func(t *testing.T) {
			h := newHarness(t, nil)
			ws := t.TempDir()
			h.c.getwd = func() (string, error) { return ws, nil }
			writeFile(t, filepath.Join(ws, "jk.toml"), "name = \"x\"\n")
			h.run(c.args...)
			if len(h.d.submits) != 1 {
				t.Fatalf("submits %d: %s", len(h.d.submits), h.err.String())
			}
			if got := h.d.submits[0].FailedCasesOnly; got != c.only {
				t.Errorf("FailedCasesOnly %v, want %v", got, c.only)
			}
		})
	}
}
