package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// Golden tests of what jk prints, through the real jk and jkd, in the three audiences' modes
// (AGENTS.md, "Output: three audiences"): ANSI (a terminal's colour and chrome, forced with
// JK_FORCE_ANSI since the harness has no terminal; no live region), plain (--no-ansi) and -O jsonl.
// Each golden is something a person would be annoyed to see regress. The output is scrubbed of
// what differs between machines and runs (times, sizes, paths, ports, hashes, process ids,
// dates) by scrubOutput alone, so a golden is the same on every machine.
//
// To change one on purpose: go test ./e2e -run 'Golden' -update-output-goldens, read the diff,
// and run again without the flag. An update run always fails, so it never passes a gate, and it
// is refused under CI.
var updateGoldens = flag.Bool("update-output-goldens", false, "rewrite e2e/testdata/golden from this run's output (the run fails; read the diff, run again without it)")

// outMode is one audience's mode of a run.
type outMode struct {
	name  string
	args  []string // after the verb's own
	extra []string // environment
}

var (
	modeANSI  = outMode{name: "ansi", extra: []string{"JK_FORCE_ANSI=1", "NO_COLOR="}}
	modePlain = outMode{name: "plain", args: []string{"--no-ansi"}}
	modeQuiet = outMode{name: "plain -q", args: []string{"--no-ansi", "-q"}}
	modeJSONL = outMode{name: "jsonl", args: []string{"-O", "jsonl"}}
	modePipe  = outMode{name: "pipe"} // no flag: a pipe is plain
	allModes  = []outMode{modeANSI, modePlain, modeJSONL}
)

// golden collects one golden file's runs: each a command in a mode, scrubbed.
type golden struct {
	t    *testing.T
	e    *env
	name string
	subs []string // pairs: what a path is, what the golden says
	b    strings.Builder
	// jk is the executable run (this tree's jk unless set) and extra the environment every run
	// adds before its mode's.
	jk    string
	extra []string
}

// newGolden starts testdata/golden/<name>.txt; paths are the directories to name in it, each
// "placeholder=path" (the env's home, user home and temp root are added).
func newGolden(t *testing.T, e *env, name string, paths ...string) *golden {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the goldens are Unix output: paths, the console's encoding and line ends differ on Windows")
	}
	g := &golden{t: t, e: e, name: name}
	for _, p := range paths {
		k, v, _ := strings.Cut(p, "=")
		g.sub(v, "<"+k+">")
	}
	g.sub(e.home, "<JK_HOME>")
	g.sub(e.user, "<USER>")
	g.sub(filepath.Dir(e.home), "<TMP>")
	g.sub(os.TempDir(), "<TMP>")
	return g
}

func (g *golden) sub(path, placeholder string) {
	if path == "" {
		return
	}
	g.subs = append(g.subs, path, placeholder)
	if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
		g.subs = append(g.subs, real, placeholder)
	}
}

// run runs jk in dir with args in each mode, records each and returns the last result.
func (g *golden) run(dir string, modes []outMode, args ...string) result {
	g.t.Helper()
	var r result
	for _, m := range modes {
		argv := append(append([]string{}, args...), m.args...)
		jk := g.jk
		if jk == "" {
			jk = filepath.Join(bin, exe("jk"))
		}
		r = g.e.run(dir, append(append([]string{}, g.extra...), m.extra...), jk, argv...)
		fmt.Fprintf(&g.b, "== %s: jk %s\nexit %d\n", m.name, strings.Join(argv, " "), r.code)
		for _, s := range [][2]string{{"stdout", r.stdout}, {"stderr", r.stderr}} {
			if s[1] == "" {
				continue
			}
			text := s[1]
			if m.name == modeJSONL.name && s[0] == "stdout" {
				text = scrubRecords(text)
			}
			fmt.Fprintf(&g.b, "-- %s\n%s", s[0], scrubOutput(text, g.subs))
			if !strings.HasSuffix(text, "\n") {
				g.b.WriteString("\n")
			}
		}
	}
	return r
}

// warm runs jk in dir with args once in each mode's environment, unrecorded: a job's environment
// is one of its inputs, so the recorded runs then find the cache each mode left.
func (g *golden) warm(dir string, args ...string) {
	g.t.Helper()
	for _, m := range []outMode{modeANSI, modePlain} {
		if r := g.e.run(dir, m.extra, filepath.Join(bin, exe("jk")), args...); r.code != 0 {
			g.t.Fatalf("jk %s (%s): %s", strings.Join(args, " "), m.name, r)
		}
	}
}

// check compares the runs with the golden file, or rewrites it under -update-output-goldens.
func (g *golden) check() {
	g.t.Helper()
	path := filepath.Join("testdata", "golden", g.name+".txt")
	got := g.b.String()
	if *updateGoldens {
		if os.Getenv("CI") != "" {
			g.t.Fatal("-update-output-goldens is refused under CI: a golden changes on purpose, on a workstation")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			g.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			g.t.Fatal(err)
		}
		g.t.Errorf("rewrote %s: read its diff, then run again without -update-output-goldens", path)
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		g.t.Fatalf("%v (a new golden is written with -update-output-goldens)", err)
	}
	if string(want) != got {
		g.t.Errorf("%s differs from this run's output (%s); if the change is meant, rerun with -update-output-goldens and review the diff:\n%s",
			path, firstDiff(string(want), got), got)
	}
}

// firstDiff names the first line where want and got differ.
func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d: want %q, got %q", i+1, a, b)
		}
	}
	return "no line differs"
}

// The scrubs, in order: each turns what differs between machines or runs into a placeholder.
var scrubs = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`\b(127\.0\.0\.1|localhost|\[::1\]):\d+`), "$1:<PORT>"},
	{regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}([ T]\d{2}:\d{2}(:\d{2})?(\.\d+)?Z?)?`), "<DATE>"},
	{regexp.MustCompile(`\b\d{2}:\d{2}:\d{2}\b`), "<CLOCK>"},
	{regexp.MustCompile(`\b[0-9a-f]{12,}\b(\+dirty)?`), "<HEX>"},
	// A jk built outside a checkout (by go test in a copied tree) has no commit to name.
	{regexp.MustCompile(`\bcommit unknown\b`), "commit <HEX>"},
	{regexp.MustCompile(`\bpid \d+`), "pid <PID>"},
	{regexp.MustCompile(`\b\d+(\.\d+)? ?(B|KiB|MiB|GiB|kB|KB|MB|GB)\b`), "<SIZE>"},
	{regexp.MustCompile(`\b(\d+h)?(\d+m)?\d+(\.\d+)? ?(ns|µs|us|ms|s|m|h)\b`), "<T>"},
	{regexp.MustCompile(`\b` + runtime.GOOS + `/` + runtime.GOARCH + `\b`), "<PLATFORM>"},
}

// scrubOutput is s with each path of subs (pairs: path, placeholder; the longest path first) and
// each machine- or run-dependent value replaced.
func scrubOutput(s string, subs []string) string {
	type pair struct{ from, to string }
	var ps []pair
	for i := 0; i+1 < len(subs); i += 2 {
		ps = append(ps, pair{subs[i], subs[i+1]})
	}
	sort.SliceStable(ps, func(i, j int) bool { return len(ps[i].from) > len(ps[j].from) })
	for _, p := range ps {
		s = strings.ReplaceAll(s, p.from, p.to)
	}
	// The scrubs read the text between escape sequences (an SGR's "0m" is no duration), then
	// each escape is written \e.
	var b strings.Builder
	at := 0
	for _, loc := range escapes.FindAllStringIndex(s, -1) {
		b.WriteString(scrubText(s[at:loc[0]]))
		b.WriteString(strings.ReplaceAll(s[loc[0]:loc[1]], "\x1b", `\e`))
		at = loc[1]
	}
	b.WriteString(scrubText(s[at:]))
	return strings.ReplaceAll(b.String(), "\x1b", `\e`)
}

// escapes are a terminal's control sequences: CSI (colour, cursor) and OSC (title, link, progress).
var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)`)

func scrubText(s string) string {
	for _, sc := range scrubs {
		s = sc.re.ReplaceAllString(s, sc.with)
	}
	return s
}

// volatileRecords are the -O jsonl record types whose number and values follow the machine's
// speed (estimates and progress), left out of a golden.
var volatileRecords = map[string]bool{"eta": true, "progress": true}

// volatileKeys are fields that differ on every run (clocks, sequence numbers, measured times,
// learned weights), dropped from a golden's records wherever they nest.
var volatileKeys = map[string]bool{"ts": true, "seq": true, "job": true, "origin": true, "durationMs": true, "waitMs": true,
	"remainingMs": true, "replayedFrom": true, "weight": true, "key": true, "wallMs": true, "startedAt": true, "endedAt": true}

// scrubRecords is a -O jsonl stream with its volatile records and fields removed, each record
// written again with its keys sorted; a line that is no record stays as it is.
func scrubRecords(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		var rec map[string]any
		if json.Unmarshal([]byte(l), &rec) != nil {
			b.WriteString(l + "\n")
			continue
		}
		if t, _ := rec["type"].(string); volatileRecords[t] {
			continue
		}
		dropKeys(rec)
		out, _ := json.Marshal(rec)
		b.Write(out)
		b.WriteString("\n")
	}
	return b.String()
}

func dropKeys(v any) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if volatileKeys[k] {
				delete(x, k)
				continue
			}
			dropKeys(c)
		}
	case []any:
		for _, c := range x {
			dropKeys(c)
		}
	}
}

// The scrub turns each machine- or run-dependent value into its placeholder, and leaves the
// words around it.
func TestScrubOutput(t *testing.T) {
	subs := []string{"/var/tmp/x/home", "<JK_HOME>", "/var/tmp/x", "<TMP>", "/var/tmp/x/w/tiny", "<DIR>"}
	for _, c := range []struct{ in, want string }{
		{"jk: + Build > Build successful. Built project - took 3.1s", "jk: + Build > Build successful. Built project - took <T>"},
		{"2 actions in 0 ms", "2 actions in <T>"},
		{"Indexed   9ms 21s ago", "Indexed   <T> <T> ago"},
		{"took 1m2.5s", "took <T>"},
		{"| cas     | 4.5 MiB |    13 |", "| cas     | <SIZE> |    13 |"},
		{"http://127.0.0.1:44271/mcp", "http://127.0.0.1:<PORT>/mcp"},
		{"commit 85f446b069fe+dirty - " + runtime.GOOS + "/" + runtime.GOARCH, "commit <HEX> - <PLATFORM>"},
		{"client -- 0.0.0-dev - commit unknown - x", "client -- 0.0.0-dev - commit <HEX> - x"},
		{"daemon -- pid 1376532", "daemon -- pid <PID>"},
		{"last pruned 2026-12-09 00:34", "last pruned <DATE>"},
		{"until 09:41:35, and", "until <CLOCK>, and"},
		{"/var/tmp/x/w/tiny/calc and /var/tmp/x/home/cache", "<DIR>/calc and <JK_HOME>/cache"},
		{"\x1b[1mok\x1b[0m", `\e[1mok\e[0m`},
		{"1 test skipped, 6 replayed", "1 test skipped, 6 replayed"},
	} {
		if got := scrubOutput(c.in, subs); got != c.want {
			t.Errorf("scrubOutput(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	in := `{"schema":1,"ts":1,"type":"eta","remainingMs":4}` + "\n" +
		`{"schema":1,"ts":2,"seq":3,"type":"step-finished","status":"cached","key":"ab","durationMs":0,"result":{"replayedFrom":5,"outcome":"passed"}}` + "\n"
	if got, want := scrubRecords(in), `{"result":{"outcome":"passed"},"schema":1,"status":"cached","type":"step-finished"}`+"\n"; got != want {
		t.Errorf("scrubRecords = %q, want %q", got, want)
	}
}

// The Go fixture through the verbs a person runs most, in the three modes: a build that is up to
// date, one that fails to compile, a workspace build with a warning, the cached test run, jk
// agents, the steps' table, the code graph's answer and status, the wrapper, the doctor's report
// and a usage error.
func TestGoldenGoVerbs(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	g := newGolden(t, e, "go-verbs", "DIR="+dir)
	g.warm(dir, "build")
	g.run(dir, allModes, "build")
	g.run(dir, allModes, "test")
	g.run(dir, []outMode{modeQuiet}, "test")
	g.run(dir, allModes, "tasks")
	// The first question may wait for the type-checked pass and say so; the goldens are the
	// answer once the graph is exact.
	if r := e.jk(dir, "code", "usages", "Add"); r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	g.run(dir, []outMode{modePlain, modeQuiet}, "code", "usages", "Add")
	g.run(dir, []outMode{modePlain}, "code", "usages", "Add", "-v")
	g.run(dir, []outMode{modePlain, modeQuiet}, "code", "status")
	g.run(dir, []outMode{modePlain}, "doctor")
	g.run(dir, []outMode{modePlain, modeJSONL}, "build", "--nosuchflag")
	g.run(dir, []outMode{modePlain, modeJSONL}, "nosuchverb")

	// A compile error: the error in the compiler's shape, the failure chip, nothing else.
	write(t, filepath.Join(dir, "calc", "broken.go"), "package calc\n\nfunc Broken() int { return \"x\" }\n")
	g.run(dir, allModes, "build")
	if err := os.Remove(filepath.Join(dir, "calc", "broken.go")); err != nil {
		t.Fatal(err)
	}
	g.check()
}

// jk agents and the files it leaves: what it wired, its two hints, and -q's one line.
func TestGoldenAgents(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	g := newGolden(t, e, "agents", "DIR="+dir)
	// Every agent jk knows is wired, not those this machine happens to have.
	g.extra = []string{"JK_AGENTS=all"}
	g.run(dir, []outMode{modePlain}, "agents")
	g.run(dir, []outMode{modeANSI, modeQuiet, modeJSONL}, "agents")
	g.run(dir, []outMode{modePlain, modeQuiet}, "wrapper")
	g.check()
}

// A workspace whose member no pack claims: the warning a person must act on, in each mode, and
// the member that did build.
func TestGoldenWorkspaceWarning(t *testing.T) {
	e := newEnv(t)
	ws := filepath.Join(t.TempDir(), "ws")
	copyTree(t, filepath.Join("testdata", "tiny"), filepath.Join(ws, "tiny"))
	writeAll(t, filepath.Join(ws, "docs", "jk.toml"), "name = \"docs\"\n")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\n\n[workspace]\nmembers = [\"tiny\", \"docs\"]\n")
	g := newGolden(t, e, "workspace-warning", "DIR="+ws)
	g.warm(ws, "build")
	g.run(ws, allModes, "build")
	g.check()
}

// jk new from the Java pack's template and jk pack's list, in the three modes: what was made and
// wired, in one settled line and its hints; the packs this jk runs.
func TestGoldenJavaNewAndPacks(t *testing.T) {
	e := javaEnv(t)
	top := t.TempDir()
	if err := os.Mkdir(filepath.Join(top, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	g := newGolden(t, e, "java-new-packs", "TOP="+top, "PACKS="+filepath.Join(root, "packs"))
	// Every agent jk knows is wired, not those this machine happens to have.
	g.extra = []string{"JK_AGENTS=all"}
	for _, m := range allModes {
		name := "demo-" + strings.ReplaceAll(m.name, " ", "")
		if r := g.run(top, []outMode{m}, "new", "-t", "library", "-U", "com.acme", name); r.code != 0 {
			t.Fatalf("jk new (%s): %s", m.name, r)
		}
	}
	g.run(top, allModes, "pack", "list")
	g.check()
}
