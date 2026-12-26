package e2e

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// Golden tests of what jk prints for a person, through the real jk and jkd (AGENTS.md, "Output:
// three audiences"): ANSI (a terminal's colour and chrome, forced with JK_FORCE_ANSI since the
// harness has no terminal; no live region), plain (--no-ansi) and quiet (-q). Each golden is
// something a person would be annoyed to see regress. The agents' channel (-O jsonl) is not pinned
// byte for byte (every added field would churn it): the records' facts are asserted by field
// beside each golden (jsonlRecords), its contract by TestOutputFlags and the schema check of
// TestTinyTest. The output is scrubbed of
// what differs between machines and runs (times, sizes, paths, ports, hashes, process ids,
// dates) by scrubOutput alone, so a golden is the same on every machine. Members' settle lines
// print as each member finishes, so where the product fixes no order between members (neither
// depends on the other's last step) a golden names them with anyOrder and holds their lines as a
// set: their counters still in order, their names sorted.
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
	// humanModes are the modes a golden pins: a person's, at a terminal and in plain output.
	humanModes = []outMode{modeANSI, modePlain}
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
	// unordered are the members whose settle lines may come in any order among themselves.
	unordered []string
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
	quietDisk(t, e)
	g.sub(e.home, "<JK_HOME>")
	g.sub(e.user, "<USER>")
	g.sub(filepath.Dir(e.home), "<TMP>")
	g.sub(os.TempDir(), "<TMP>")
	return g
}

// quietDisk keeps the low-disk warning out of e's runs, however little room this machine has: its
// home remembers a warning given with a byte free, and another comes only when free space falls
// under the last one's (pipeline's spaceCheck, whose tests hold the warning itself).
func quietDisk(t *testing.T, e *env) {
	t.Helper()
	writeFile(t, filepath.Join(e.home, "cache", ".disk-low"), `{"since":"2026-01-01T00:00:00Z","warnedFree":1}`+"\n")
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

// anyOrder says that the settle lines of these members may come in any order among themselves:
// each finishes when its own last step does, and none waits for another's.
func (g *golden) anyOrder(members ...string) { g.unordered = append(g.unordered, members...) }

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
			fmt.Fprintf(&g.b, "-- %s\n%s", s[0], settleAsSet(scrubOutput(text, g.subs), g.unordered))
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

// settleLine reads a member's settle line ("+ [2 of 3] web - took <T>", or its ANSI form with
// each escape written \e): its counter's text and the member's name.
var settleLine = regexp.MustCompile(`^\S+ \[(\d+ of \d+)\] (\S+)`)

var (
	sgr     = regexp.MustCompile(`\\e\[[0-9;]*m`)
	counter = regexp.MustCompile(`\d+ of \d+`)
)

// settleAsSet is the scrubbed text s with each run of consecutive settle lines of the members in
// set sorted by name, each line keeping the counter of the place it moves to: the lines a run
// of such members prints are the same whichever of them finished first.
func settleAsSet(s string, set []string) string {
	if len(set) == 0 {
		return s
	}
	lines := strings.Split(s, "\n")
	name := func(l string) string {
		if m := settleLine.FindStringSubmatch(sgr.ReplaceAllString(l, "")); m != nil && slices.Contains(set, m[2]) {
			return m[2]
		}
		return ""
	}
	for i := 0; i < len(lines); {
		j := i
		for j < len(lines) && name(lines[j]) != "" {
			j++
		}
		if j-i > 1 {
			run := slices.Clone(lines[i:j])
			slices.SortStableFunc(run, func(a, b string) int { return strings.Compare(name(a), name(b)) })
			for k := range run {
				at := counter.FindStringIndex(run[k])
				run[k] = run[k][:at[0]] + counter.FindString(lines[i+k]) + run[k][at[1]:]
			}
			copy(lines[i:j], run)
		}
		i = max(j, i+1)
	}
	return strings.Join(lines, "\n")
}

// The settle lines of members in no fixed order are held as a set: the same text whichever
// finished first, in plain and ANSI output; other lines, other members' and a run broken by
// another line keep their order.
func TestSettleAsSet(t *testing.T) {
	ansi := func(n, name string) string {
		return `\e[1;38;2;0;179;104m✓\e[0m \e[38;2;84;110;122m[\e[0m` + n + `\e[38;2;84;110;122m]\e[0m \e[1;9;38;2;0;179;104m` + name + `\e[0m \e[3;38;2;84;110;122mtook <T>\e[0m`
	}
	set := []string{"@mono/lib", "web"}
	for _, c := range []struct{ in, want string }{
		{"+ [1 of 3] mono - took <T>\n+ [2 of 3] web - took <T>\n+ [3 of 3] @mono/lib - took <T>\njk: + Build",
			"+ [1 of 3] mono - took <T>\n+ [2 of 3] @mono/lib - took <T>\n+ [3 of 3] web - took <T>\njk: + Build"},
		{"+ [1 of 3] mono - took <T>\n+ [2 of 3] @mono/lib - took <T>\n+ [3 of 3] web - took <T>\n",
			"+ [1 of 3] mono - took <T>\n+ [2 of 3] @mono/lib - took <T>\n+ [3 of 3] web - took <T>\n"},
		{ansi("1 of 3", "mono") + "\n" + ansi("2 of 3", "web") + "\n" + ansi("3 of 3", "@mono/lib"),
			ansi("1 of 3", "mono") + "\n" + ansi("2 of 3", "@mono/lib") + "\n" + ansi("3 of 3", "web")},
		// mono is not in the set: its place is pinned.
		{"+ [1 of 3] web - took <T>\n+ [2 of 3] mono - took <T>\n+ [3 of 3] @mono/lib - took <T>",
			"+ [1 of 3] web - took <T>\n+ [2 of 3] mono - took <T>\n+ [3 of 3] @mono/lib - took <T>"},
		// A line between them ends the run.
		{"x [2 of 3] web - failed\n  error: boom\nx [3 of 3] @mono/lib - failed",
			"x [2 of 3] web - failed\n  error: boom\nx [3 of 3] @mono/lib - failed"},
		{"web is not a settle line\n@mono/lib neither", "web is not a settle line\n@mono/lib neither"},
	} {
		if got := settleAsSet(c.in, set); got != c.want {
			t.Errorf("settleAsSet(%q)\n got %q\nwant %q", c.in, got, c.want)
		}
	}
	if in := "+ [2 of 3] web - took <T>\n+ [3 of 3] @mono/lib - took <T>"; settleAsSet(in, nil) != in {
		t.Error("with no set the lines keep their order")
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
}

// The Go goldens in one home, each subtest on a fresh copy of its fixture.
func TestGoldenGoVerbs(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"go verbs", goldenGoVerbs},
		{"agents", goldenAgents},
		{"workspace warning", goldenWorkspaceWarning},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// goldenGoVerbs: the Go fixture through the verbs a person runs most: a build that is up to date,
// one that fails to compile, the cached test run, the steps' table, the code graph's answer and
// status, the doctor's report and a usage error; and the same facts in -O jsonl's records.
func goldenGoVerbs(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	g := newGolden(t, e, "go-verbs", "DIR="+dir)
	g.warm(dir, "build")
	g.run(dir, humanModes, "build")
	g.run(dir, humanModes, "test")
	g.run(dir, []outMode{modeQuiet}, "test")
	g.run(dir, humanModes, "tasks")
	// The first question may wait for the type-checked pass and say so; the goldens are the
	// answer once the graph is exact.
	if r := e.jk(dir, "code", "usages", "Add"); r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	g.run(dir, []outMode{modePlain, modeQuiet}, "code", "usages", "Add")
	g.run(dir, []outMode{modePlain}, "code", "usages", "Add", "-v")
	g.run(dir, []outMode{modePlain, modeQuiet}, "code", "status")
	g.run(dir, []outMode{modePlain}, "doctor")
	g.run(dir, []outMode{modePlain}, "build", "--nosuchflag")
	g.run(dir, []outMode{modePlain}, "nosuchverb")

	// The agents' channel: a build that is up to date, by its records' fields.
	r, recs := jsonlRecords(t, e, dir, 0, "build")
	started, finished := oneRecord(t, recs, "job-started"), oneRecord(t, recs, "job-finished")
	if started["verb"] != "build" || started["dir"] == "" || started["detailsPath"] == "" || jnum(started["buildNumber"]) < 1 {
		t.Errorf("job-started: %v", started)
	}
	if o := jobj(finished["outcome"]); o["status"] != "succeeded" || jnum(o["exitCode"]) != 0 || o["noop"] != "up to date" ||
		jnum(o["buildNumber"]) != jnum(started["buildNumber"]) || o["detailsPath"] != started["detailsPath"] ||
		!strings.HasSuffix(fmt.Sprint(o["resultsPath"]), "jk-results.md") {
		t.Errorf("job-finished: %v", finished)
	}
	if p := oneRecord(t, recs, "phase"); p["phase"] != "plan" || p["status"] != "finished" || !regexp.MustCompile(`^\d+ actions? in `).MatchString(fmt.Sprint(p["label"])) {
		t.Errorf("the plan phase: %v", p)
	}
	steps := map[string]map[string]any{}
	for _, m := range jlist(oneRecord(t, recs, "plan")["members"]) {
		if jobj(m)["member"] != "." || jobj(m)["name"] != "example.com/tiny" || fmt.Sprint(jobj(m)["packs"]) != "[go]" {
			t.Errorf("the plan's member: %v", m)
		}
		for _, st := range jlist(jobj(m)["steps"]) {
			steps[fmt.Sprint(jobj(st)["step"])] = jobj(st)
		}
	}
	if b, tst := steps["go:build"], steps["go:test"]; b["kind"] != "go:build" || b["stage"] != "compile" || b["label"] != "build" ||
		tst["kind"] != "go:test" || tst["stage"] != "test" || tst["label"] != "test example.com/tiny/calc" {
		t.Errorf("the plan's steps: %v", steps)
	}
	if st := stepStatuses(t, r.stdout); st[". go:build"] != "cached" || st[". go:test"] != "cached" {
		t.Errorf("step-finished: %v", st)
	}
	if oneRecord(t, recs, "member-started")["member"] != "." || oneRecord(t, recs, "member-finished")["status"] != "succeeded" {
		t.Errorf("the member's records: %v %v", oneRecord(t, recs, "member-started"), oneRecord(t, recs, "member-finished"))
	}
	for _, c := range recordsOf(recs, "test-case") {
		res := jobj(c["result"])
		switch jobj(res["test"])["case"] {
		case "TestAdd":
			if res["outcome"] != "passed" || !strings.Contains(fmt.Sprint(res["output"]), "--- PASS: TestAdd") {
				t.Errorf("TestAdd: %v", res)
			}
		case "TestSlow":
			if loc := jobj(res["location"]); res["outcome"] != "skipped" || res["message"] != "JK_E2E_SLOW not set" || loc["file"] != "calc/calc_test.go" || jnum(loc["line"]) < 1 {
				t.Errorf("TestSlow: %v", res)
			}
		}
	}
	var calc map[string]any
	for _, c := range recordsOf(recs, "test-container") {
		if fmt.Sprint(jobj(c["result"])["container"]) == "[example.com/tiny/calc]" {
			calc = jobj(c["result"])
		}
	}
	if calc["fromCache"] != true || jnum(calc["tests"]) != 4 || jnum(calc["skipped"]) != 1 || jnum(calc["failed"]) != 0 {
		t.Errorf("the calc container: %v", calc)
	}
	// The steps' table and the usage errors.
	_, recs = jsonlRecords(t, e, dir, 0, "tasks")
	tasks := map[string]map[string]any{}
	for _, task := range recordsOf(recs, "task") {
		tasks[fmt.Sprint(task["step"])] = task
	}
	if task := tasks["go:test"]; task["kind"] != "go:test" || task["member"] != "." || task["stage"] != "test" ||
		task["status"] != "cached" || task["label"] != "test example.com/tiny/calc" {
		t.Errorf("tasks: %v", recs)
	}
	for args, msg := range map[string]string{"build --nosuchflag": "unrecognized option '--nosuchflag'", "nosuchverb": "unrecognized command 'nosuchverb'"} {
		if _, recs := jsonlRecords(t, e, dir, 64, strings.Fields(args)...); len(recs) != 1 || recs[0]["type"] != "error" || recs[0]["title"] != "Usage" || recs[0]["message"] != msg {
			t.Errorf("jk %s -O jsonl: %v", args, recs)
		}
	}

	// A compile error: the error in the compiler's shape, the failure chip, nothing else.
	write(t, filepath.Join(dir, "calc", "broken.go"), "package calc\n\nfunc Broken() int { return \"x\" }\n")
	g.run(dir, humanModes, "build")
	_, recs = jsonlRecords(t, e, dir, 1, "build")
	if s := oneRecord(t, recs, "step-started"); s["step"] != "go:build" || s["kind"] != "go:build" {
		t.Errorf("step-started: %v", s)
	}
	d := jobj(oneRecord(t, recs, "diagnostic")["diagnostic"])
	if loc := jobj(d["location"]); loc["file"] != "calc/broken.go" || jnum(loc["line"]) != 3 || jnum(loc["col"]) < 1 || d["severity"] != "error" ||
		!strings.Contains(fmt.Sprint(d["message"]), "cannot use \"x\"") {
		t.Errorf("diagnostic: %v", d)
	}
	for _, f := range recordsOf(recs, "step-finished") {
		if f["step"] == "go:build" && (f["status"] != "failed" || !strings.Contains(fmt.Sprint(f["label"]), "exited with code 1")) ||
			f["step"] == "go:test" && (f["status"] != "skipped" || f["label"] != "dependency .:go:build failed") {
			t.Errorf("step-finished: %v", f)
		}
	}
	if o := jobj(oneRecord(t, recs, "job-finished")["outcome"]); oneRecord(t, recs, "member-finished")["status"] != "failed" || o["status"] != "failed" ||
		jnum(o["exitCode"]) != 1 || jnum(o["errors"]) != 1 {
		t.Errorf("the failed build's end: %v", o)
	}
	if err := os.Remove(filepath.Join(dir, "calc", "broken.go")); err != nil {
		t.Fatal(err)
	}
	g.check()
}

// goldenAgents: jk agents and the files it leaves: what it wired, its two hints, and -q's one line;
// and what it wired in -O jsonl's record.
func goldenAgents(t *testing.T, e *env) {
	dir := fixture(t, "tiny")
	g := newGolden(t, e, "agents", "DIR="+dir)
	g.run(dir, []outMode{modePlain}, "agents")
	g.run(dir, []outMode{modeANSI, modeQuiet}, "agents")
	g.run(dir, []outMode{modePlain, modeQuiet}, "wrapper")
	g.check()
	_, recs := jsonlRecords(t, e, dir, 0, "agents")
	a := oneRecord(t, recs, "agents")
	if wired := fmt.Sprint(a["wired"]); a["root"] != osfile.RealPath(dir) || !strings.Contains(wired, "claude") || !strings.Contains(wired, "codex") ||
		!strings.Contains(fmt.Sprint(a["notes"]), "Agents ignore AGENTS.md") {
		t.Errorf("agents: %v", a)
	}
}

// goldenWorkspaceWarning: a workspace whose member no pack claims: the warning a person must act
// on, in each mode, and the member that did build; the warning in -O jsonl's records.
func goldenWorkspaceWarning(t *testing.T, e *env) {
	ws := filepath.Join(t.TempDir(), "ws")
	copyTree(t, filepath.Join("testdata", "tiny"), filepath.Join(ws, "tiny"))
	writeAll(t, filepath.Join(ws, "docs", "jk.toml"), "name = \"docs\"\n")
	writeAll(t, filepath.Join(ws, "jk.toml"), "name = \"ws\"\n\n[workspace]\nmembers = [\"tiny\", \"docs\"]\n")
	g := newGolden(t, e, "workspace-warning", "DIR="+ws)
	g.warm(ws, "build")
	g.run(ws, humanModes, "build")
	g.check()
	_, recs := jsonlRecords(t, e, ws, 0, "build")
	if d := jobj(oneRecord(t, recs, "diagnostic")["diagnostic"]); d["code"] != "core:unclaimed" || d["severity"] != "warning" || !strings.Contains(fmt.Sprint(d["message"]), "member docs: no pack claims it") {
		t.Errorf("the unclaimed member's diagnostic: %v", d)
	}
	// Every path a record carries is real (jkd names a workspace and its home by their real
	// paths), however the test's temporary directory and home are spelled.
	if o := jobj(oneRecord(t, recs, "job-finished")["outcome"]); o["status"] != "succeeded" || o["resultsPath"] != osfile.RealPath(filepath.Join(ws, "target", "jk-results.md")) ||
		!strings.HasPrefix(fmt.Sprint(o["detailsPath"]), filepath.Join(osfile.RealPath(e.home), "journal")+string(filepath.Separator)) {
		t.Errorf("job-finished: %v", o)
	}
}

// jsonlRecords runs jk args -O jsonl in dir, wanting exit code, nothing on stderr and a record on
// every line of stdout; it returns the run and its records.
func jsonlRecords(t *testing.T, e *env, dir string, code int, args ...string) (result, []map[string]any) {
	t.Helper()
	r := e.jk(dir, append(append([]string{}, args...), "-O", "jsonl")...)
	if r.code != code || strings.TrimSpace(r.stderr) != "" {
		t.Fatalf("jk %s -O jsonl: want exit %d and nothing on stderr: %s", strings.Join(args, " "), code, r)
	}
	recs := events(t, r.stdout)
	for _, rec := range recs {
		if rec["type"] == nil || jnum(rec["schema"]) != 1 {
			t.Errorf("jk %s -O jsonl: a line that is no record: %v", strings.Join(args, " "), rec)
		}
	}
	return r, recs
}

// recordsOf are the records of typ.
func recordsOf(recs []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, r := range recs {
		if r["type"] == typ {
			out = append(out, r)
		}
	}
	return out
}

// oneRecord is the one record of typ (empty, failing t, when there is none or more).
func oneRecord(t *testing.T, recs []map[string]any, typ string) map[string]any {
	t.Helper()
	if rs := recordsOf(recs, typ); len(rs) == 1 {
		return rs[0]
	}
	t.Errorf("not one %s record in %v", typ, recs)
	return map[string]any{}
}

func jobj(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func jlist(v any) []any { l, _ := v.([]any); return l }

func jnum(v any) float64 { f, _ := v.(float64); return f }

// jk new from the Java pack's template and jk pack's list, in a person's modes: what was made and
// wired, in one settled line and its hints; the packs this jk runs; and both in -O jsonl's records.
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
	for _, m := range humanModes {
		name := "demo-" + strings.ReplaceAll(m.name, " ", "")
		if r := g.run(top, []outMode{m}, "new", "-t", "library", "-U", "com.acme", name); r.code != 0 {
			t.Fatalf("jk new (%s): %s", m.name, r)
		}
	}
	g.run(top, humanModes, "pack", "list")
	g.check()
	_, recs := jsonlRecords(t, e, top, 0, "new", "-t", "library", "-U", "com.acme", "demo-jsonl")
	n := oneRecord(t, recs, "new")
	if files := fmt.Sprint(n["files"]); n["pack"] != "java" || n["template"] != "library" || n["dir"] != filepath.Join(top, "demo-jsonl") ||
		!strings.Contains(files, "jk.toml") || !strings.Contains(files, "src/test/java/com/acme/GreeterTest.java") ||
		!strings.Contains(fmt.Sprint(jobj(n["agents"])["wired"]), "claude") || len(jlist(jobj(n["agents"])["changes"])) == 0 {
		t.Errorf("new: %v", n)
	}
	_, recs = jsonlRecords(t, e, top, 0, "pack", "list")
	if p := oneRecord(t, recs, "pack"); p["pack"] != "java" || p["state"] != "complete" || p["dir"] != filepath.Join(root, "packs", "java") {
		t.Errorf("pack: %v", p)
	}
}
