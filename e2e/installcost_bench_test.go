package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestInstallCost measures what jk adds to a locked npm install: raw npm and jk alternated over
// one generated tree (installcost_fixture_test.go), no network, every home private.
//
//	TMPDIR=/var/tmp/<yours>/tmp JK_E2E_INSTALL=5 JK_E2E_INSTALL_FIXTURES=/var/tmp/<yours>/install \
//	  go test ./e2e -run 'TestInstallCost$' -v -count=1 -timeout 60m
//
// The projects and the jk homes are under the temporary directory (TMPDIR; TEMP on Windows), whose
// file system is the one measured; the fixtures, made once and used by every run, in
// JK_E2E_INSTALL_FIXTURES. JK_E2E_INSTALL is the number of pairs, JK_E2E_INSTALL_SHAPES the shapes,
// space separated (front icons: both); JK_E2E_INSTALL_ONLY=cold leaves each pair at the raw install
// and jk's first one: with one pair of one shape, a check of about a minute. Elsewhere than on the
// machine that built it, the test binary runs with JK_E2E_BIN, as scripts/ci/remote-windows.sh runs it.
// =restore goes on to the no-op and the restore.
//
// JK_E2E_INSTALL_ONLY=bump measures instead what a lock that changes often costs: after a first
// install, ten changes of one package each, npm run by jk each time ("jk bump", its phases, and the
// bytes the store grew by).
//
// JK_E2E_INSTALL_BEFORE names directories with other builds' jk, separated as PATH is, each measured
// in each pair too, its rows named for its directory, for a change's before and after alternated.
//
// JK_E2E_INSTALL_JK names another file of the binaries' directory to run as jk: a virus scanner
// that leaves out a process by its name (jk.exe) then scans what jk opens, as it does for most people.
//
// Each pair, npm's half and jk's in turn first (with other builds: all in rotation):
//
//	npm           npm ci, no node_modules
//	npm again     npm ci over the tree it just wrote
//	jk first      no node_modules, a new jk home: npm runs, the tree is stored
//	jk no-op      the next build
//	jk restore    another checkout of the same lock: the tree comes from the store
//	jk known      a lock keyed otherwise with the same packages: npm runs, the store holds the files
//	jk over       npm's tree already there, a new jk home: npm runs over it, the tree is stored
//
// A row where npm runs under jk is its install step's own time (step-finished's durationMs), beside
// the whole command's; any other row is the whole command's: a hit is looked up, and a tree laid
// down, before its step starts. The
// phases of "jk first" are jkd's trace (internal/phases) and are held to the step's time.
func TestInstallCost(t *testing.T) {
	pairs, _ := strconv.Atoi(os.Getenv("JK_E2E_INSTALL"))
	if pairs <= 0 {
		t.Skip("JK_E2E_INSTALL=<pairs> runs it")
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("no npm on PATH")
	}
	alone(t)
	fixtures := os.Getenv("JK_E2E_INSTALL_FIXTURES")
	if fixtures == "" {
		fixtures = t.TempDir()
	}
	work := shortTempDir(t)
	only := os.Getenv("JK_E2E_INSTALL_ONLY")
	want := strings.Fields(os.Getenv("JK_E2E_INSTALL_SHAPES"))
	t.Logf("machine: %s", installMachine(work))
	for _, s := range installShapes {
		if len(want) > 0 && !slices.Contains(want, s.name) {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			project, cache := installFixture(t, s, filepath.Join(fixtures, s.name))
			var rows installRows
			for pair := range pairs {
				b := &installBench{t: t, npm: npm, project: project, cache: cache, rows: &rows, shape: s,
					dir: filepath.Join(work, fmt.Sprintf("run-%d", pair))}
				b.clear()
				jk := b.jkHalf
				if only == "bump" {
					jk = b.bumps
				}
				type half struct {
					name string
					run  func()
				}
				halves := []half{{"jk", func() { jk(bin, "", only) }}}
				if only != "bump" {
					halves = append([]half{{"npm", func() { b.npmHalf(only) }}}, halves...)
				}
				for _, before := range filepath.SplitList(os.Getenv("JK_E2E_INSTALL_BEFORE")) {
					name := filepath.Base(before)
					halves = append(halves, half{name, func() { jk(before, name+": ", only) }})
				}
				var order []string
				for i := range halves {
					h := halves[(i+pair)%len(halves)]
					h.run()
					order = append(order, h.name)
				}
				b.clear()
				t.Logf("pair %d done, in the order %s, load %s", pair+1, strings.Join(order, ", "), loadNow())
				rows.print(t) // after every pair: a series stopped early keeps what it measured
			}
		})
	}
}

type installBench struct {
	t                        *testing.T
	npm, project, cache, dir string
	shape                    installShape
	rows                     *installRows
}

func (b *installBench) clear() { b.remove(b.dir) }

func (b *installBench) remove(dir string) {
	if err := removeHeld(b.t, dir); err != nil {
		b.t.Fatal(err)
	}
}

func (b *installBench) checkout(name string) (root, web string) {
	root = filepath.Join(b.dir, name)
	b.remove(root) // another build of this pair may have left its tree there
	copyTree(b.t, b.project, root)
	return root, filepath.Join(root, "web")
}

func (b *installBench) env() *env {
	e := newEnv(b.t)
	e.vars = append(e.vars, "npm_config_cache="+b.cache, "npm_config_offline=true",
		"npm_config_registry=http://127.0.0.1:9/", "npm_config_replace_registry_host=always")
	return e
}

// done stops e's daemon and removes its home.
func (b *installBench) done(e *env) {
	e.stopDaemon()
	b.remove(e.home)
}

func (b *installBench) runNpm(row string, e *env, web string) {
	r := e.run(web, nil, b.npm, "ci", "--no-audit", "--no-fund", "--prefer-offline")
	if r.code != 0 {
		b.t.Fatalf("npm ci: %s", r)
	}
	b.rows.add(row, r.wall)
}

func (b *installBench) npmHalf(only string) {
	e := b.env()
	_, web := b.checkout("npm")
	b.runNpm("npm", e, web)
	if only == "" {
		b.runNpm("npm again", e, web)
	}
}

// runJk builds root and returns the trace jkd wrote, holding the install step to status.
func (b *installBench) runJk(from, row string, e *env, root, status string) []string {
	trace := filepath.Join(b.dir, "phases")
	before, _ := os.ReadFile(trace) // jkd keeps it open between builds, and appends
	jk := exe("jk")
	if v := os.Getenv("JK_E2E_INSTALL_JK"); v != "" {
		jk = v
	}
	r := e.run(root, nil, filepath.Join(from, jk), "build", "-O", "jsonl")
	if r.code != 0 {
		b.t.Fatalf("%s: %s", row, r)
	}
	for _, ev := range events(b.t, r.stdout) {
		if ev["type"] == "step-finished" && strings.HasSuffix(fmt.Sprint(ev["step"]), ":install") {
			if ev["status"] != status {
				b.t.Fatalf("%s: the install step ended %v, want %s: %s", row, ev["status"], status, r)
			}
			if ms, _ := ev["durationMs"].(float64); status == "succeeded" {
				b.rows.add(row, time.Duration(ms)*time.Millisecond)
			}
			b.rows.add(row+", whole command", r.wall)
		}
	}
	text, _ := os.ReadFile(trace)
	return strings.Split(string(text[min(len(before), len(text)):]), "\n")
}

// jkHalf measures the jk in the directory from, its rows named with prefix.
func (b *installBench) jkHalf(from, prefix string, only string) {
	e := b.env()
	e.vars = append(e.vars, "JK_PHASES="+filepath.Join(b.dir, "phases"))
	root, _ := b.checkout("jk")
	b.phases(prefix, b.runJk(from, prefix+"jk first", e, root, "succeeded"))
	b.rows.figure(prefix+"jkd's peak after jk first, MiB", b.daemonPeak(from, e, root))
	files, size := treeUsage(b.t, filepath.Join(e.home, "cache"))
	b.rows.note(prefix+"store", fmt.Sprintf("%d files, %.1f MiB", files, float64(size)/(1<<20)))
	if only == "cold" {
		b.done(e)
		return
	}
	b.runJk(from, prefix+"jk no-op", e, root, "cached")
	again, _ := b.checkout("jk2")
	b.runJk(from, prefix+"jk restore", e, again, "cached")
	b.rows.figure(prefix+"jkd's peak after jk restore, MiB", b.daemonPeak(from, e, root))
	if only == "restore" {
		b.done(e)
		return
	}
	known, web := b.checkout("jk3")
	for _, f := range []string{"package.json", "package-lock.json"} {
		p := filepath.Join(web, f)
		text, err := os.ReadFile(p)
		if err != nil {
			b.t.Fatal(err)
		}
		writeFile(b.t, p, strings.Replace(string(text), `"name": "web"`, `"name": "web2"`, -1))
	}
	b.runJk(from, prefix+"jk known", e, known, "succeeded")
	b.done(e)

	e = b.env()
	over, web := b.checkout("jk4")
	r := e.run(web, nil, b.npm, "ci", "--no-audit", "--no-fund", "--prefer-offline")
	if r.code != 0 {
		b.t.Fatalf("npm ci: %s", r)
	}
	b.runJk(from, prefix+"jk over", e, over, "succeeded")
	b.done(e)
}

// bumps is jkHalf for a lock that changes one package at a time.
func (b *installBench) bumps(from, prefix string, _ string) {
	e := b.env()
	e.vars = append(e.vars, "JK_PHASES="+filepath.Join(b.dir, "phases"))
	root, web := b.checkout("jk")
	b.runJk(from, prefix+"jk first", e, root, "succeeded")
	stored := func() float64 {
		_, size := treeUsage(b.t, filepath.Join(e.home, "cache"))
		return float64(size) / (1 << 20)
	}
	b.rows.figure(prefix+"store after jk first, MiB", stored())
	for n := range installBumps {
		changed := installBump(b.t, b.shape, b.cache, web, n)
		was := stored()
		b.phases(prefix+"bump: ", b.runJk(from, prefix+"jk bump", e, root, "succeeded"))
		b.rows.figure(prefix+"bump: files changed, MiB", float64(changed)/(1<<20))
		b.rows.figure(prefix+"bump: store grew, MiB", stored()-was)
	}
	b.rows.figure(prefix+"store after ten bumps, MiB", stored())
	b.done(e)
}

// daemonPeak is the most memory e's daemon has had resident.
func (b *installBench) daemonPeak(from string, e *env, dir string) float64 {
	r := e.run(dir, nil, filepath.Join(from, exe("jk")), "daemon", "status", "-O", "jsonl")
	var st struct {
		PID int `json:"pid"`
	}
	if err := json.Unmarshal([]byte(strings.SplitN(r.stdout, "\n", 2)[0]), &st); err != nil || st.PID == 0 {
		b.t.Fatalf("no daemon in its status (%v): %s", err, r)
	}
	if runtime.GOOS == "windows" {
		out, err := exec.Command("powershell", "-NoProfile", "-Command", fmt.Sprintf("(Get-Process -Id %d).PeakWorkingSet64", st.PID)).Output()
		n, perr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		if err != nil || perr != nil {
			b.t.Fatalf("pid %d: %v %v", st.PID, err, perr)
		}
		return n / (1 << 20)
	}
	text, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", st.PID))
	if err != nil {
		b.t.Logf("no peak memory here: %v", err)
		return 0
	}
	_, rest, _ := strings.Cut(string(text), "VmHWM:")
	kib, _ := strconv.ParseFloat(strings.Fields(rest)[0], 64)
	return kib / 1024
}

// phases adds the phases of a first install from jkd's trace. The walls (action.*, store.*) follow
// one another; within them a "busy" figure is work summed over every goroutine that did it.
func (b *installBench) phases(prefix string, trace []string) {
	for _, line := range trace {
		f := strings.Fields(line)
		if len(f) < 5 || (!strings.HasPrefix(f[4], "action.") && !strings.HasPrefix(f[4], "store.")) {
			continue
		}
		kv := map[string]string{}
		for _, p := range f[5:] {
			k, v, _ := strings.Cut(p, "=")
			kv[k] = v
		}
		if !strings.HasSuffix(kv["action"]+kv["task"], ":install") {
			continue
		}
		us, _ := strconv.ParseInt(f[3], 10, 64)
		b.rows.add(prefix+"phase "+f[4], time.Duration(us)*time.Microsecond)
		for _, k := range []string{"walkUs", "readUs", "hashUs", "lookupUs", "writeUs"} {
			if v, err := strconv.ParseInt(kv[k], 10, 64); err == nil {
				b.rows.add(prefix+"busy "+f[4]+" "+strings.TrimSuffix(k, "Us"), time.Duration(v)*time.Microsecond)
			}
		}
	}
}

func treeUsage(t *testing.T, dir string) (files, size int64) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, de fs.DirEntry, err error) error {
		if err != nil || !de.Type().IsRegular() {
			return err
		}
		fi, err := de.Info()
		if err == nil {
			files, size = files+1, size+fi.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, size
}

type installRows struct {
	names []string
	walls map[string][]time.Duration
	notes map[string]string

	figureNames []string
	figures     map[string][]float64
}

func (r *installRows) add(name string, d time.Duration) {
	if r.walls == nil {
		r.walls = map[string][]time.Duration{}
	}
	if _, had := r.walls[name]; !had {
		r.names = append(r.names, name)
	}
	r.walls[name] = append(r.walls[name], d)
}

// figure adds a measurement that is no time.
func (r *installRows) figure(name string, v float64) {
	if r.figures == nil {
		r.figures = map[string][]float64{}
	}
	if _, had := r.figures[name]; !had {
		r.figureNames = append(r.figureNames, name)
	}
	r.figures[name] = append(r.figures[name], v)
}

func (r *installRows) note(name, text string) {
	if r.notes == nil {
		r.notes = map[string]string{}
	}
	r.notes[name] = text
}

func installMedian(ds []time.Duration) time.Duration {
	s := slices.Sorted(slices.Values(ds))
	if len(s) == 0 {
		return 0
	}
	return (s[(len(s)-1)/2] + s[len(s)/2]) / 2
}

func (r *installRows) print(t *testing.T) {
	var b strings.Builder
	b.WriteString("\n| | median | least | most | each |\n|---|---:|---:|---:|---|\n")
	for _, n := range r.names {
		ds := r.walls[n]
		each := make([]string, len(ds))
		for i, d := range ds {
			each[i] = fmt.Sprintf("%.2f", d.Seconds())
		}
		fmt.Fprintf(&b, "| %s | %.2f s | %.2f | %.2f | %s |\n", n, installMedian(ds).Seconds(), slices.Min(ds).Seconds(), slices.Max(ds).Seconds(), strings.Join(each, ", "))
	}
	for _, n := range r.figureNames {
		vs := r.figures[n]
		each := make([]string, len(vs))
		for i, v := range vs {
			each[i] = fmt.Sprintf("%.2f", v)
		}
		s := slices.Sorted(slices.Values(vs))
		fmt.Fprintf(&b, "| %s | %.2f | %.2f | %.2f | %s |\n", n, (s[(len(s)-1)/2]+s[len(s)/2])/2, s[0], s[len(s)-1], strings.Join(each, ", "))
	}
	for _, prefix := range []string{"before: ", ""} {
		var over, own, left []time.Duration
		for i, first := range r.walls[prefix+"jk first"] {
			if len(r.walls["npm"]) == 0 {
				break // the bumps have no npm half
			}
			over = append(over, first-r.walls["npm"][i])
			ran := r.walls[prefix+"phase action.exec"][i]
			own = append(own, first-ran)
			left = append(left, first-ran-r.walls[prefix+"phase action.collect"][i]-r.walls[prefix+"phase action.store"][i])
		}
		if len(over) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\n%sjk first less its pair's npm: median %.2f s (%.2f to %.2f)\n", prefix, installMedian(over).Seconds(), slices.Min(over).Seconds(), slices.Max(over).Seconds())
		fmt.Fprintf(&b, "%sjk first less the npm it ran: median %.2f s (%.2f to %.2f)\n", prefix, installMedian(own).Seconds(), slices.Min(own).Seconds(), slices.Max(own).Seconds())
		fmt.Fprintf(&b, "%sthe step's time in no phase: median %.3f s\n", prefix, installMedian(left).Seconds())
		fmt.Fprintf(&b, "%sstore: %s\n", prefix, r.notes[prefix+"store"])
	}
	t.Log(b.String())
}

// installMachine says what a figure depends on: the system, its load, the file system measured, the
// versions, and on Windows whether Defender scans the directory.
func installMachine(dir string) string {
	say := func(name string, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, name, args...).Output()
		if err != nil {
			return "unknown"
		}
		return strings.Join(strings.Fields(string(out)), " ")
	}
	_ = os.MkdirAll(dir, 0o755)
	out := fmt.Sprintf("%s/%s, %d CPUs, load %s, node %s, npm %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), loadNow(), say("node", "--version"), say("npm", "--version"))
	switch runtime.GOOS {
	case "windows":
		ps := func(script string) string {
			return say("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
		}
		out += ", " + ps("(Get-Volume -FilePath '"+dir+"').FileSystemType") + ", " + ps("[Environment]::OSVersion.VersionString") +
			", Defender real-time " + ps("(Get-MpComputerStatus).RealTimeProtectionEnabled") +
			", excluded here " + ps("$d='"+dir+"'; [bool]((Get-MpPreference).ExclusionPath | Where-Object { $d.StartsWith($_, 'OrdinalIgnoreCase') })")
	case "linux":
		out += ", " + say("stat", "-f", "-c", "%T", dir) + ", kernel " + say("uname", "-r")
	default:
		out += ", kernel " + say("uname", "-r")
	}
	return out
}
