package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/packs/java/javatest"
)

// What a Java, Kotlin or Groovy user meets on day one (docs/parity-audit.md): every scenario of a
// jk-examples checkout (JK_E2E_EXAMPLES=<its directory>, read only: each is copied first), in
// the Java jk's flat manifest format, rewritten by the pack's jk-manifest-rewrite, relocked, then
// built, tested and run through jkd, and each `jk` command of its scenario.toml's check list
// run too. One row per scenario is logged (and written to JK_E2E_DAYONE_OUT/<id>/ with every
// command's output). The stores are copies of this machine's (as JK_E2E_TEMPLATES_SEED=all);
// JK_E2E_NETWORK=1 lets jkd fetch what they lack. JK_E2E_EXAMPLES_ONLY=<dir,…> narrows it.
// A record, not a gate: it fails only when no scenario ran.
func TestJavaDayOneExamples(t *testing.T) {
	src := os.Getenv("JK_E2E_EXAMPLES")
	if src == "" {
		t.Skip("JK_E2E_EXAMPLES=<a jk-examples checkout> builds, tests and runs each scenario")
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores { return seedAll(t, javatest.Seed(t, dir, nil)) })
	// The scenarios' scripts run jk from PATH: this build's, ahead of the (filtered) PATH.
	for i, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			e.vars[i] = "PATH=" + bin + string(os.PathListSeparator) + v
		}
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	rewrite := filepath.Join(root, "packs", "java", "bin", exe("jk-manifest-rewrite"))
	// A program the pack runs by name (jk mvn …) prints the program's own output, never jk's
	// JSON lines: its checks run as written.
	var desc struct {
		Programs []string `json:"programs"`
	}
	if b, err := os.ReadFile(filepath.Join(root, "packs", "java", "describe.json")); err == nil {
		_ = json.Unmarshal(b, &desc)
	}
	var dirs []string
	_ = filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return nil
		}
		switch d.Name() {
		case ".git", "node_modules", "target", "checkout", "bench":
			return filepath.SkipDir
		}
		if _, err := os.Stat(filepath.Join(p, "scenario.toml")); err == nil {
			rel, _ := filepath.Rel(src, p)
			dirs = append(dirs, filepath.ToSlash(rel))
		}
		return nil
	})
	if only := os.Getenv("JK_E2E_EXAMPLES_ONLY"); only != "" {
		dirs = slices.DeleteFunc(dirs, func(d string) bool { return !slices.Contains(strings.Split(only, ","), d) })
	}
	out := os.Getenv("JK_E2E_DAYONE_OUT")
	top := t.TempDir()
	var table []string
	for _, rel := range dirs {
		var sc struct {
			Needs []string `toml:"needs"`
			Check []string `toml:"check"`
			Dev   bool     `toml:"dev"`
		}
		if b, err := os.ReadFile(filepath.Join(src, rel, "scenario.toml")); err == nil {
			_ = toml.Unmarshal(b, &sc)
		}
		id := strings.NewReplacer("/", "-").Replace(rel)
		dir := filepath.Join(top, id)
		copyScenario(t, filepath.Join(src, rel), dir)
		log := dayOneLog{dir: out, id: id}
		cells := []string{rel, strings.Join(sc.Needs, ",")}
		projects := dayOneProjects(dir, sc.Check)
		if len(projects) == 0 {
			why := "no jk.toml"
			if _, err := os.Stat(filepath.Join(dir, "setup.sh")); err == nil {
				why = "an upstream checkout its setup.sh makes (not run)"
			}
			table = append(table, "| "+strings.Join(append(cells, why, "", "", "", "", ""), " | ")+" |")
			continue
		}
		var steps [5][]string
		for _, p := range projects {
			pdir, plog := filepath.Join(dir, p), log
			prefix := ""
			if p != "." {
				prefix, plog.id = p+": ", id+"/"+p
			}
			// The rewrite: the Java jk's flat jk.toml to jkd's, for the root and every member.
			rw := exec.Command(rewrite, ".")
			rw.Dir = pdir
			b, err := rw.CombinedOutput()
			plog.write("rewrite", string(b))
			if err != nil {
				steps[0] = append(steps[0], prefix+"refused: "+firstLine(string(b)))
			} else {
				steps[0] = append(steps[0], prefix+fmt.Sprintf("ok (%d files)", strings.Count(string(b), "rewrote")))
			}
			// The old lock is not a lock jkd reads: relock from the rewritten manifests' exact pins.
			steps[1] = append(steps[1], prefix+dayOneStep(t, e, pdir, &plog, "lock", "lock"))
			steps[2] = append(steps[2], prefix+dayOneStep(t, e, pdir, &plog, "build", "build"))
			steps[3] = append(steps[3], prefix+dayOneStep(t, e, pdir, &plog, "test", "test"))
			run := dayOneRun(t, e, pdir, &plog)
			// A jk dev scenario's app needs what [dev.sidecars] starts (a database): jk run starts
			// none under either jk (the Java jk's ExecPlans resolves sidecars for dev alone).
			if sc.Dev && strings.HasPrefix(run, "exit") && fileHas(filepath.Join(dir, "jk.toml"), "[dev.sidecars]") {
				run += " (a jk dev scenario: jk run starts no [dev.sidecars], under the Java jk too)"
			}
			steps[4] = append(steps[4], prefix+run)
		}
		for _, st := range steps {
			cells = append(cells, strings.Join(st, "; "))
		}
		// The scenario's own checks past jk build: jk commands as above, anything else through sh
		// (its scripts find this jk on PATH); a script of the examples repository is not copied.
		var checks []string
		noFormatFirstOffline(t, dir)
		for i, c := range sc.Check {
			f := strings.Fields(c)
			switch {
			case c == "jk build" || len(f) == 0:
				continue
			case strings.Contains(c, "../../../scripts/"):
				checks = append(checks, "`"+c+"`: not run (a script outside the scenario)")
			case f[0] == "jk" && !strings.ContainsAny(c, "&|;") && (len(f) < 2 || !slices.Contains(desc.Programs, f[1])):
				checks = append(checks, "`"+c+"`: "+dayOneStep(t, e, dir, &log, strings.Join(f[1:], "_"), f[1:]...))
			default:
				r := e.run(dir, nil, "sh", "-c", c)
				log.write(fmt.Sprintf("check%d", i), r.String())
				if r.code == 0 {
					checks = append(checks, "`"+c+"`: pass")
				} else {
					checks = append(checks, fmt.Sprintf("`%s`: exit %d: %s", c, r.code, firstLine(lastOutputLine(r.stdout+r.stderr))))
				}
			}
		}
		cells = append(cells, strings.Join(checks, "; "))
		// The lock the steps left, beside their output: what the lock and guard rows were read from.
		if b, err := os.ReadFile(filepath.Join(dir, "jk-lock.toml")); err == nil {
			log.write("jk-lock.toml", string(b))
		}
		row := "| " + strings.Join(cells, " | ") + " |"
		t.Log(row)
		table = append(table, row)
	}
	t.Logf("each jk-examples scenario, rewritten, relocked, built, tested, run and checked:\n| scenario | needs | rewrite | lock | build | test | run | other checks |\n|---|---|---|---|---|---|---|---|\n%s", strings.Join(table, "\n"))
	if len(table) == 0 {
		t.Fatal("no scenario found under " + src)
	}
}

// seedAll adds to s copies of every package of this machine's Maven repository and its jk
// store's central records (reflinked where the file system can), never linked: Central throttles.
func seedAll(t *testing.T, s javatest.Stores) javatest.Stores {
	real := javatest.RealPaths()
	for _, c := range [][2]string{{real.M2, s.M2}, {filepath.Join(real.Store, "repos", "central"), filepath.Join(s.Store, "repos", "central")}} {
		if _, err := os.Stat(c[0]); err != nil {
			continue
		}
		if err := os.MkdirAll(c[1], 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-a", "--reflink=auto", c[0]+"/.", c[1]+"/").CombinedOutput(); err != nil {
			t.Fatalf("seeding %s: %v %s", c[1], err, out)
		}
	}
	return s
}

// copyScenario copies a scenario without what a build leaves or a checkout holds (.git files and
// directories, target, node_modules, and a front end's build output and caches, so a front end
// that is not built is not found built): git in the copy never reaches the source's repository.
func copyScenario(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch d.Name() {
		case ".git", "target", "node_modules", "checkout", ".next", ".svelte-kit", ".angular":
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(from, p)
		if d.IsDir() && d.Name() == "dist" && fileExists(filepath.Join(filepath.Dir(p), "package.json")) {
			return filepath.SkipDir
		}
		dst := filepath.Join(to, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(l, dst)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
}

type dayOneLog struct{ dir, id string }

func (l dayOneLog) write(step, text string) {
	if l.dir == "" {
		return
	}
	d := filepath.Join(l.dir, l.id)
	_ = os.MkdirAll(d, 0o755)
	_ = os.WriteFile(filepath.Join(d, step+".log"), []byte(text), 0o644)
}

// dayOneStep runs jk -O jsonl <args> in dir and says how it ended: "pass" with its wall (and the
// cases run, for a test), or the exit code and the first error it reported.
func dayOneStep(t *testing.T, e *env, dir string, log *dayOneLog, name string, args ...string) string {
	t.Helper()
	r := e.jk(dir, append([]string{"-O", "jsonl"}, args...)...)
	log.write(name, r.String())
	wall := r.wall.Round(100 * time.Millisecond)
	if r.code == 0 {
		if args[0] == "test" {
			n := 0
			for _, ev := range looseEvents(r.stdout) {
				if res, ok := ev["result"].(map[string]any); ok && ev["type"] == "test-case" && res["outcome"] == "passed" {
					n++
				}
			}
			if n == 0 {
				return fmt.Sprintf("exit 0, no case ran (%v)", wall)
			}
			return fmt.Sprintf("pass (%d cases, %v)", n, wall)
		}
		return fmt.Sprintf("pass (%v)", wall)
	}
	return fmt.Sprintf("exit %d: %s", r.code, firstError(r))
}

// firstError is the first error a jk -O jsonl run reported: an error diagnostic, else a failed
// test case, else the last line of its standard error.
func firstError(r result) string {
	evs := looseEvents(r.stdout)
	for _, ev := range evs {
		if d, ok := ev["diagnostic"].(map[string]any); ok && ev["type"] == "diagnostic" && d["severity"] == "error" {
			msg := fmt.Sprint(d["message"])
			if f, ok := d["file"].(string); ok && f != "" {
				msg = filepath.Base(f) + ": " + msg
			}
			return firstLine(msg)
		}
	}
	for _, ev := range evs {
		if res, ok := ev["result"].(map[string]any); ok && ev["type"] == "test-case" && res["outcome"] == "failed" {
			// The case is the result's test id: its container path and its name.
			name := "?"
			if id, ok := res["test"].(map[string]any); ok {
				var parts []string
				if c, ok := id["container"].([]any); ok && len(c) > 0 {
					parts = append(parts, fmt.Sprint(c[len(c)-1]))
				}
				parts = append(parts, fmt.Sprint(id["case"]))
				name = strings.Join(parts, " ")
			}
			msg, _ := res["message"].(string)
			return firstLine(fmt.Sprintf("test %s failed: %s", name, msg))
		}
	}
	for _, ev := range evs {
		if ev["type"] == "error" || ev["type"] == "job-failed" {
			return firstLine(fmt.Sprint(ev["message"]))
		}
	}
	lines := strings.Split(strings.TrimSpace(r.stderr+"\n"+r.stdout), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "{") {
			return firstLine(l)
		}
	}
	return "(no message)"
}

// looseEvents is the JSON lines of out, skipping any other line (a child's own output).
func looseEvents(out string) []map[string]any {
	var evs []map[string]any
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal([]byte(strings.TrimSpace(sc.Text())), &m) == nil {
			evs = append(evs, m)
		}
	}
	return evs
}

// started is what a server prints once it listens (Spring Boot, Micronaut, Quarkus, Ktor, Netty,
// Grails), so a run still going at the deadline that printed it is a pass.
var started = regexp.MustCompile(`(?i)started \S+ in [0-9.]+ ?s|startup completed|listening on|responding at|application started|started in [0-9.]+s|bound to|echo server|✓ ready in [0-9.]+ ?m?s`)

// dayOneRun runs jk run in dir, the program's ports chosen by the system, and stops it (an
// interrupt, as a terminal's ^C, which jk forwards) after a minute: a program that exits 0, or
// one still serving at the deadline that said it started, passes.
func dayOneRun(t *testing.T, e *env, dir string, log *dayOneLog) string {
	t.Helper()
	extra := []string{"SERVER_PORT=0", "MICRONAUT_SERVER_PORT=-1", "QUARKUS_HTTP_PORT=0", "PORT=0", "KTOR_DEPLOYMENT_PORT=0"}
	saved := e.timeout
	e.timeout = 75 * time.Second
	r := e.runInterruptible(dir, extra, 60*time.Second, "run")
	e.timeout = saved
	log.write("run", r.String())
	all := r.stdout + r.stderr
	wall := r.wall.Round(100 * time.Millisecond)
	switch {
	case r.code == 0:
		return fmt.Sprintf("pass (%v)", wall)
	case strings.Contains(all, "nothing to run"):
		return fmt.Sprintf("exit %d: nothing to run (no program planned)", r.code)
	case r.code == interrupted && started.MatchString(all):
		return fmt.Sprintf("pass (serving: %s)", firstLine(started.FindString(all)))
	case r.code == interrupted:
		return "still running at 60 s, no start line: " + firstLine(lastOutputLine(all))
	}
	return fmt.Sprintf("exit %d: %s", r.code, firstLine(lastOutputLine(all)))
}

// interrupted is the exit code dayOneRun reads as "stopped at the deadline".
const interrupted = -2

func lastOutputLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" && !strings.HasPrefix(l, "Picked up JAVA_TOOL_OPTIONS") {
			return l
		}
	}
	return "(no output)"
}

// runInterruptible runs jk <args> in dir and, if it is still running after `after`, interrupts it
// (jk forwards the interrupt to the program it runs) and kills it 15 s later: the result's code
// is then interrupted.
func (e *env) runInterruptible(dir string, extra []string, after time.Duration, args ...string) result {
	e.t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), extra...)
	if err := e.checkEnv(cmd.Env); err != nil {
		e.t.Fatalf("jk %v: %v", args, err)
	}
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	t0 := time.Now()
	unlock := dieWithTest(cmd)
	err := cmd.Start()
	unlock()
	if err != nil {
		e.t.Fatalf("jk %v: %v", args, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stopped := false
	select {
	case err = <-done:
	case <-time.After(after):
		stopped = true
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case err = <-done:
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			err = <-done
		}
	}
	reg.noteDaemon(e.home)
	r := result{stdout: out.String(), stderr: errb.String(), wall: time.Since(t0)}
	if ee, ok := err.(*exec.ExitError); ok {
		r.code = ee.ExitCode()
	}
	if stopped {
		r.code = interrupted
	}
	return r
}

// dayOneProjects is the jk projects of a scenario: its root when it has a jk.toml, else each
// directory under it holding one, in the order its checks first name them (a plugin before the
// project that uses it), the rest after.
func dayOneProjects(dir string, checks []string) []string {
	if _, err := os.Stat(filepath.Join(dir, "jk.toml")); err == nil {
		return []string{"."}
	}
	var found []string
	entries, _ := os.ReadDir(dir)
	for _, en := range entries {
		if _, err := os.Stat(filepath.Join(dir, en.Name(), "jk.toml")); en.IsDir() && err == nil {
			found = append(found, en.Name())
		}
	}
	all := strings.Join(checks, "\n")
	pos := func(p string) int {
		if i := strings.Index(all, "cd "+p); i >= 0 {
			return i
		}
		return len(all)
	}
	slices.SortStableFunc(found, func(a, b string) int { return pos(a) - pos(b) })
	return found
}

// fileHas reports whether the file at p holds text.
func fileHas(p, text string) bool {
	b, err := os.ReadFile(p)
	return err == nil && strings.Contains(string(b), text)
}
