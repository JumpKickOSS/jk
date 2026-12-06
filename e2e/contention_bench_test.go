//go:build linux

package e2e

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/packs/java/manifest"
)

// holdEnv makes this test binary a memory holder (contendHold) instead of a test run.
const holdEnv = "JK_E2E_HOLD_BYTES"

// burnEnv makes this test binary burn that many threads of CPU (contendBurn) instead.
const burnEnv = "JK_E2E_BURN_THREADS"

func init() {
	if v := os.Getenv(burnEnv); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			os.Exit(2)
		}
		contendBurn(n)
	}
	if v := os.Getenv(holdEnv); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			os.Exit(2)
		}
		contendHold(n)
	}
}

// contendHold takes n bytes of anonymous memory, writes every byte, says "held" on stdout and
// keeps them until it is killed (or its parent dies: Pdeathsig).
func contendHold(n int64) {
	b, err := syscall.Mmap(-1, 0, int(n), syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	// Incompressible: a zram swap device would otherwise keep the pages for nothing.
	x := uint64(0x9E3779B97F4A7C15)
	for i := 0; i+8 <= len(b); i += 8 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		binary.LittleEndian.PutUint64(b[i:], x)
	}
	fmt.Println("held")
	for {
		time.Sleep(time.Hour)
	}
}

// contendBurn keeps n threads busy until it is killed.
func contendBurn(n int) {
	runtime.GOMAXPROCS(n)
	for i := 0; i < n; i++ {
		go func() {
			x := uint64(i)
			for {
				x = x*6364136223846793005 + 1
			}
		}()
	}
	fmt.Println("held")
	select {}
}

// TestContention is the contention rig (JK-WP3BG): real jobs run while a holder process keeps a
// set amount of memory (or busy threads take CPU), in alternated arms that differ only in jkd's
// environment (a JK_* switch under test; the lease budget cut under pressure, JK-1TG12, was
// measured on it and dropped: docs/design/leases.md section 20). Run the whole test binary inside one
// memory-limited scope, so the squeeze is the scope's and nothing else on the machine is touched:
//
//	systemd-run --user --scope -p MemoryMax=12G -p MemorySwapMax=0 ./e2e.test -test.run 'TestContention$' ...
//
// JK_E2E_CONTEND names the scenarios, comma-separated: "jk" (jk's Java tree, cold build -S),
// "assertj" (assertj's tests, cold; cloned under JK_E2E_CONTEND_WORK, fetched once with
// JK_E2E_NETWORK=1), "two" (both at once, one daemon). JK_E2E_CONTEND_HOLDS lists the outside loads
// in bytes ("0,6g": quiet and 6 GiB), JK_E2E_CONTEND_HOLD_AT the seconds into the job the holder
// starts (0: before it), JK_E2E_CONTEND_ARMS the arms as jkd environments ("off=JK_X=0;on=JK_X=1";
// one arm, "main", with nothing added, by default), JK_E2E_CONTEND_PAIRS the rounds (3). Every run starts from the same
// state: jkd stopped, no action records or outputs, the journal as its arm's teaching runs left it. The
// figures go to JK_E2E_RTBENCH_OUT (runs.jsonl, summary.txt, each run's output and jkd log, and the
// journal's remembered memory figures after teaching and after each run).
func TestContention(t *testing.T) {
	scen := os.Getenv("JK_E2E_CONTEND")
	if scen == "" {
		t.Skip("a measurement: set JK_E2E_CONTEND=jk,assertj,two")
	}
	scenarios := strings.Split(scen, ",")
	holds := parseList(t, envOr("JK_E2E_CONTEND_HOLDS", "0"))
	// JK_E2E_CONTEND_BURN: outside CPU load instead, threads kept busy ("12,24"); each value runs
	// as a hold would, written "<n>cpu" (a negative hold inside).
	if b := os.Getenv("JK_E2E_CONTEND_BURN"); b != "" {
		holds = nil
		for _, f := range strings.Split(b, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil {
				t.Fatal(err)
			}
			holds = append(holds, -int64(n))
		}
	}
	holdAt, _ := strconv.Atoi(envOr("JK_E2E_CONTEND_HOLD_AT", "0"))
	pairs, _ := strconv.Atoi(envOr("JK_E2E_CONTEND_PAIRS", "3"))
	type arm struct{ name, env string }
	var arms []arm
	// Arms are separated by ";" (a switch's value may hold commas), or by "," when there is no ";".
	armList, sep := envOr("JK_E2E_CONTEND_ARMS", "main="), ";"
	if !strings.Contains(armList, ";") {
		sep = ","
	}
	for _, a := range strings.Split(armList, sep) {
		name, kv, _ := strings.Cut(a, "=")
		arms = append(arms, arm{name, kv})
	}
	needJK := slices.Contains(scenarios, "jk") || slices.Contains(scenarios, "two")
	needAJ := slices.Contains(scenarios, "assertj") || slices.Contains(scenarios, "two")
	var jkSrc string
	if needJK {
		jkSrc = rtSource(t)
	}
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		if !needJK {
			return javatest.Seed(t, dir, []string{})
		}
		s, missing := javatest.SeedLock(t, dir, filepath.Join(jkSrc, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages of jk's lock are missing; JK_E2E_NETWORK=1", len(missing))
		}
		return s
	})
	e.timeout = 30 * time.Minute
	sbLinkJDKs(t, e.user)
	out := newRTOut(t, "contention")
	cg := ownCgroupDir()
	out.logf(t, "cgroup %s, memory.max %s, swap.max %s; load %s", cg, strings.TrimSpace(readOr(filepath.Join(cg, "memory.max"))),
		strings.TrimSpace(readOr(filepath.Join(cg, "memory.swap.max"))), loadAvg())

	trees := map[string]string{}
	if needJK {
		trees["jk"] = filepath.Join(t.TempDir(), "jk")
		copySource(t, jkSrc, trees["jk"])
		if _, err := manifest.RewriteWorkspace(trees["jk"], true); err != nil {
			t.Fatal(err)
		}
	}
	if needAJ {
		work := os.Getenv("JK_E2E_CONTEND_WORK")
		if work == "" {
			t.Skip("JK_E2E_CONTEND_WORK=<dir> holds assertj's clone")
		}
		var p realProject
		for _, rp := range realProjects {
			if rp.name == "assertj" {
				p = rp
			}
		}
		trees["assertj"] = sbCopy(t, sbClone(t, work, p), t.TempDir())
		if r := e.jk(trees["assertj"], "import"); r.code != 0 {
			t.Fatalf("assertj import: %s", r)
		}
	}
	cmds := map[string][]string{
		"jk":      {"-O", "jsonl", "build", "-S"},
		"assertj": {"-O", "jsonl", "test", "--continue"},
	}
	jobs := func(s string) []string {
		if s == "two" {
			return []string{"jk", "assertj"}
		}
		return []string{s}
	}
	journal := filepath.Join(e.home, "journal")
	// wipe leaves what a cold run starts from: no action records, outputs or journal.
	wipe := func() {
		dirs := []string{filepath.Join(e.home, "cache", "actions"), journal}
		for _, tr := range trees {
			dirs = append(dirs, e.out(tr))
		}
		for _, d := range dirs {
			if err := os.RemoveAll(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Teaching, per arm (what an arm changes may change what jkd remembers): each tree's job once
	// under the arm's environment (the first fetches what they need; jkd learns their peaks), then
	// the journal is kept as every measured run of the arm starts from it.
	stopAndWait(t, e)
	imported := filepath.Join(filepath.Dir(e.home), "journal-imported") // as the imports left it
	if err := os.CopyFS(imported, os.DirFS(journal)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	base := slices.Clone(e.vars)
	taught := make([]string, len(arms))
	for i, a := range arms {
		wipe()
		if err := os.CopyFS(journal, os.DirFS(imported)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		e.vars = slices.Clone(base)
		if a.env != "" {
			e.vars = append(e.vars, a.env)
		}
		for _, name := range []string{"jk", "assertj"} {
			if trees[name] == "" {
				continue
			}
			r := e.jk(trees[name], cmds[name]...)
			out.logf(t, "teach %s (%s): exit %d, %.1f s", name, a.name, r.code, r.wall.Seconds())
			if r.code != 0 && r.code != 4 {
				t.Fatalf("teaching %s: %s", name, r)
			}
		}
		stopAndWait(t, e)
		keepRemembered(out, journal, "teach-"+a.name)
		out.keep("teach-"+a.name+"-jkd.log", readOr(transport.Paths(e.home).Log))
		_ = os.Remove(transport.Paths(e.home).Log)
		taught[i] = filepath.Join(filepath.Dir(e.home), fmt.Sprintf("journal-taught-%d", i))
		if err := os.CopyFS(taught[i], os.DirFS(journal)); err != nil {
			t.Fatal(err)
		}
	}
	last := "" // the run whose remembered figures reset keeps, once its daemon has stopped
	reset := func(arm int) {
		stopAndWait(t, e)
		if last != "" {
			keepRemembered(out, journal, last)
			last = ""
		}
		wipe()
		if arm >= 0 {
			if err := os.CopyFS(journal, os.DirFS(taught[arm])); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(transport.Paths(e.home).Log)
	}
	runs, err := os.OpenFile(filepath.Join(outDir(out, t), "runs.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer runs.Close()
	out.logf(t, "| scenario | hold | arm | pair | ok | wall s | jobs (exit, wall, passed/failed) | jkd tree peak MiB | scope peak MiB | OOM kills | memory retries | holds for memory | gave up | PSI some/full s | cuts | load |")
	for pair := 1; pair <= pairs; pair++ {
		for _, s := range scenarios {
			for _, hold := range holds {
				for i := range arms {
					ai := (i + pair - 1) % len(arms) // the first arm alternates from pair to pair
					a := arms[ai]
					reset(ai)
					e.vars = slices.Clone(base)
					if a.env != "" {
						e.vars = append(e.vars, a.env)
					}
					rec := contendRun(t, e, out, s, jobs(s), trees, cmds, hold, holdAt, a.name, pair, cg)
					last = fmt.Sprintf("%s-%s-%s-%d", s, sizeTag(hold), a.name, pair)
					b, _ := json.Marshal(rec)
					fmt.Fprintln(runs, string(b))
				}
			}
		}
	}
	reset(-1)
}

// contendRec is one run's figures.
type contendRec struct {
	Scenario   string    `json:"scenario"`
	Hold       int64     `json:"hold"`
	HoldAt     int       `json:"holdAt"`
	Arm        string    `json:"arm"`
	Pair       int       `json:"pair"`
	OK         bool      `json:"ok"`
	WallS      float64   `json:"wallS"`
	Jobs       []jobRec  `json:"jobs"`
	PeakMiB    int64     `json:"peakMiB"`
	ScopeMiB   int64     `json:"scopePeakMiB"`
	OOMKills   int64     `json:"oomKills"`
	Retries    int       `json:"memoryRetries"`
	Holds      int       `json:"memoryHolds"`
	GaveUp     int       `json:"gaveUp"`
	SomeS      float64   `json:"psiSomeS"`
	FullS      float64   `json:"psiFullS"`
	MaxSome10  float64   `json:"maxSome10"`
	MaxFull10  float64   `json:"maxFull10"`
	Cuts       int       `json:"cuts"`
	HolderDied bool      `json:"holderDied,omitempty"`
	Load       string    `json:"load"`
	Start      time.Time `json:"start"`
}

type jobRec struct {
	Name   string  `json:"name"`
	Exit   int     `json:"exit"`
	WallS  float64 `json:"wallS"`
	Passed int     `json:"passed"`
	Failed int     `json:"failed"`
}

func contendRun(t *testing.T, e *env, out *rtOut, scenario string, names []string, trees map[string]string, cmds map[string][]string,
	hold int64, holdAt int, arm string, pair int, cg string) contendRec {
	t.Helper()
	rec := contendRec{Scenario: scenario, Hold: hold, HoldAt: holdAt, Arm: arm, Pair: pair, Load: loadAvg(), Start: time.Now()}
	tag := fmt.Sprintf("%s-%s-%s-%d", scenario, sizeTag(hold), arm, pair)
	oom0 := cgCounter(filepath.Join(cg, "memory.events"), "oom_kill")
	some0, full0 := psiTotals(filepath.Join(cg, "memory.pressure"))
	// memory.peak reset through one descriptor reads that descriptor's peak since (Linux 6.12).
	peakFile, _ := os.OpenFile(filepath.Join(cg, "memory.peak"), os.O_RDWR, 0)
	if peakFile != nil {
		defer peakFile.Close()
		_, _ = peakFile.WriteString("0")
	}
	var holder *exec.Cmd
	holderDone := make(chan struct{})
	startHolder := func() {
		if hold == 0 {
			return
		}
		self, _ := os.Executable()
		holder = exec.Command(self)
		holder.Env = []string{holdEnv + "=" + strconv.FormatInt(hold, 10)}
		if hold < 0 {
			holder.Env = []string{burnEnv + "=" + strconv.FormatInt(-hold, 10)}
		}
		holder.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
		stdout, _ := holder.StdoutPipe()
		if err := holder.Start(); err != nil {
			t.Fatal(err)
		}
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		if strings.TrimSpace(line) != "held" {
			t.Logf("%s: holder said %q", tag, line)
		}
		go func() { _ = holder.Wait(); close(holderDone) }()
	}
	if holdAt == 0 {
		startHolder()
	}
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	s := newRTSampler(root, func(pid, root int, argv []string) string { return "" })
	stopPSI := make(chan struct{})
	var psiWG sync.WaitGroup
	psiWG.Add(1)
	go func() {
		defer psiWG.Done()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			some, full := psiAvg10(filepath.Join(cg, "memory.pressure"))
			rec.MaxSome10, rec.MaxFull10 = max(rec.MaxSome10, some), max(rec.MaxFull10, full)
			select {
			case <-stopPSI:
				return
			case <-tick.C:
			}
		}
	}()
	t0 := time.Now()
	var late *time.Timer
	lateStarted := make(chan struct{})
	if holdAt > 0 && hold != 0 {
		late = time.AfterFunc(time.Duration(holdAt)*time.Second, func() { startHolder(); close(lateStarted) })
	}
	res := make([]result, len(names))
	var wg sync.WaitGroup
	for i, n := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e2 := *e
			e2.stdoutTo = filepath.Join(outDir(out, t), tag+"-"+n+".jsonl")
			res[i] = e2.run(trees[n], nil, filepath.Join(bin, exe("jk")), cmds[n]...)
		}()
	}
	wg.Wait()
	rec.WallS = time.Since(t0).Seconds()
	if late != nil && !late.Stop() {
		<-lateStarted
	}
	close(stopPSI)
	psiWG.Wait()
	peak, _, _, _ := s.done()
	rec.PeakMiB = peak >> 20
	if peakFile != nil {
		buf := make([]byte, 64)
		if n, err := peakFile.ReadAt(buf, 0); n > 0 || err == nil {
			v, _ := strconv.ParseInt(strings.TrimSpace(string(buf[:n])), 10, 64)
			rec.ScopeMiB = v >> 20
		}
	}
	if holder != nil {
		select {
		case <-holderDone:
			rec.HolderDied = true
		default:
		}
		_ = holder.Process.Kill()
		<-holderDone
	}
	rec.OOMKills = cgCounter(filepath.Join(cg, "memory.events"), "oom_kill") - oom0
	some1, full1 := psiTotals(filepath.Join(cg, "memory.pressure"))
	rec.SomeS, rec.FullS = float64(some1-some0)/1e6, float64(full1-full0)/1e6
	rec.OK = true
	var jobs []string
	for i, n := range names {
		r := res[i]
		events := filepath.Join(outDir(out, t), tag+"-"+n+".jsonl")
		passed, failed, _, _ := jkCasesFile(events)
		text := readOr(events)
		rec.Retries += strings.Count(text, `"core:memory-retry"`)
		rec.Holds += strings.Count(text, `"for":"memory:`)
		rec.GaveUp += strings.Count(text, "gave up")
		rec.Jobs = append(rec.Jobs, jobRec{n, r.code, r.wall.Seconds(), passed, failed})
		ok := r.code == 0 || (r.code == 4 && n == "assertj" && failed < 100)
		rec.OK = rec.OK && ok
		jobs = append(jobs, fmt.Sprintf("%s %d %.1fs %d/%d", n, r.code, r.wall.Seconds(), passed, failed))
		if !ok {
			out.keep(tag+"-"+n+".err", r.String())
		}
	}
	log := readOr(transport.Paths(e.home).Log)
	rec.Cuts = strings.Count(log, "lease budget cut")
	out.keep(tag+"-jkd.log", log)
	out.logf(t, "| %s | %s | %s | %d | %v | %.1f | %s | %d | %d | %d | %d | %d | %d | %.1f/%.1f (max avg10 %.0f/%.0f) | %d | %s |",
		scenario, sizeTag(hold), arm, pair, rec.OK, rec.WallS, strings.Join(jobs, "; "), rec.PeakMiB, rec.ScopeMiB,
		rec.OOMKills, rec.Retries, rec.Holds, rec.GaveUp, rec.SomeS, rec.FullS, rec.MaxSome10, rec.MaxFull10, rec.Cuts, rec.Load)
	return rec
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func parseList(t *testing.T, s string) []int64 {
	var out []int64
	for _, f := range strings.Split(s, ",") {
		f = strings.ToLower(strings.TrimSpace(f))
		mult := int64(1)
		switch {
		case strings.HasSuffix(f, "g"):
			mult, f = 1<<30, strings.TrimSuffix(f, "g")
		case strings.HasSuffix(f, "m"):
			mult, f = 1<<20, strings.TrimSuffix(f, "m")
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			t.Fatalf("size %q: %v", f, err)
		}
		out = append(out, int64(v*float64(mult)))
	}
	return out
}

func sizeTag(n int64) string {
	if n < 0 {
		return fmt.Sprintf("%dcpu", -n)
	}
	if n == 0 {
		return "quiet"
	}
	return fmt.Sprintf("%gg", float64(n)/(1<<30))
}

// keepRemembered keeps what jkd remembers of memory per workspace (the journal's memory.json, written
// as hosts and workers end, so read once the daemon has stopped) as <tag>-memory-<workspace>.json.
func keepRemembered(out *rtOut, journal, tag string) {
	_ = filepath.WalkDir(journal, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "memory.json" {
			out.keep(tag+"-memory-"+filepath.Base(filepath.Dir(p))+".json", readOr(p))
		}
		return nil
	})
}

func outDir(o *rtOut, t *testing.T) string {
	if o.dir == "" {
		o.dir = t.TempDir()
	}
	return o.dir
}

func readOr(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// ownCgroupDir is this process's cgroup v2 directory.
func ownCgroupDir() string {
	for _, line := range strings.Split(readOr("/proc/self/cgroup"), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return filepath.Join("/sys/fs/cgroup", p)
		}
	}
	return ""
}

// cgCounter reads key from a flat-keyed cgroup file, or the file's single number when key is "".
func cgCounter(path, key string) int64 {
	for _, line := range strings.Split(readOr(path), "\n") {
		f := strings.Fields(line)
		if key == "" && len(f) == 1 {
			v, _ := strconv.ParseInt(f[0], 10, 64)
			return v
		}
		if len(f) == 2 && f[0] == key {
			v, _ := strconv.ParseInt(f[1], 10, 64)
			return v
		}
	}
	return 0
}

// psiTotals are a pressure file's some and full totals, in microseconds.
func psiTotals(path string) (some, full int64) {
	for _, line := range strings.Split(readOr(path), "\n") {
		f := strings.Fields(line)
		for _, kv := range f[min(1, len(f)):] {
			if v, ok := strings.CutPrefix(kv, "total="); ok {
				n, _ := strconv.ParseInt(v, 10, 64)
				if f[0] == "some" {
					some = n
				} else if f[0] == "full" {
					full = n
				}
			}
		}
	}
	return
}

// psiAvg10 are a pressure file's some and full avg10.
func psiAvg10(path string) (some, full float64) {
	for _, line := range strings.Split(readOr(path), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, ok := strings.CutPrefix(f[1], "avg10=")
		if !ok {
			continue
		}
		n, _ := strconv.ParseFloat(v, 64)
		if f[0] == "some" {
			some = n
		} else if f[0] == "full" {
			full = n
		}
	}
	return
}
