package proc

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

const selfInFixture = 4242

// fixture is a /proc and /sys/fs/cgroup tree as a delegated, private user scope sees it.
type fixture struct {
	root, own string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{root: root, own: filepath.Join(root, "sys/fs/cgroup/user.slice/jkd.scope")}
	f.write(t, "proc/meminfo", "MemTotal:       33554432 kB\nMemAvailable:   20971520 kB\n")
	f.write(t, "proc/self/cgroup", "0::/user.slice/jkd.scope\n")
	f.write(t, "sys/fs/cgroup/cgroup.controllers", "cpu io memory pids\n")
	f.write(t, "sys/fs/cgroup/user.slice/memory.max", "max\n")
	f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.controllers", "memory pids\n")
	f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.subtree_control", "\n")
	f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.procs", strconv.Itoa(selfInFixture)+"\n")
	f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/memory.max", "max\n")
	return f
}

func (f *fixture) write(t *testing.T, rel, text string) {
	t.Helper()
	p := filepath.Join(f.root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func (f *fixture) plan() ContainPlan { return PlanContainment(f.root, true, selfInFixture) }

func TestWorkersBudgetReservesTheLargerOfTwoGiBAndTenPercent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		memTotal, encl int64
		want           int64
	}{
		{"small host: 2 GiB reserve", 8 * GiB, -1, 6 * GiB},
		{"large host: 10% reserve", 64 * GiB, -1, 64*GiB - 64*GiB/10},
		{"a tighter enclosing limit wins", 64 * GiB, 16 * GiB, 14 * GiB},
		{"a looser enclosing limit does not", 8 * GiB, 64 * GiB, 6 * GiB},
		{"only the enclosing limit is known", -1, 10 * GiB, 8 * GiB},
		{"unlimited reads as none", 8 * GiB, cgroupUnlimited, 6 * GiB},
		{"below the reserve", 2 * GiB, -1, -1},
		{"nothing known", -1, -1, -1},
	}
	for _, tt := range tests {
		if got := WorkersBudget(tt.memTotal, tt.encl); got != tt.want {
			t.Errorf("%s: %d, want %d", tt.name, got, tt.want)
		}
	}
}

func TestWorkerCap(t *testing.T) {
	t.Parallel()
	tests := []struct{ lease, budget, want int64 }{
		{GiB, 8 * GiB, 6 * GiB},        // three quarters
		{7 * GiB, 8 * GiB, 7 * GiB},    // never below the lease
		{12 * GiB, 8 * GiB, 8 * GiB},   // never above the budget
		{GiB, 8*GiB + 1000, 6*GiB + 0}, // page-rounded
		{GiB, 0, -1},
	}
	for _, tt := range tests {
		if got := WorkerCap(tt.lease, tt.budget); got != tt.want {
			t.Errorf("WorkerCap(%d, %d) = %d, want %d", tt.lease, tt.budget, got, tt.want)
		}
	}
}

func TestPlanContainment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		setup  func(t *testing.T, f *fixture)
		linux  bool
		mode   ContainMode
		reason string
		check  func(t *testing.T, p ContainPlan)
	}{
		{name: "not linux is none even when the tree looks delegated", linux: false, mode: ContainNone},
		{name: "a delegated private cgroup plans a workers group", linux: true, mode: ContainCgroup,
			check: func(t *testing.T, p ContainPlan) {
				if !p.MoveSelf || !p.EnableMemory || p.MaxBytes != 32*GiB-32*GiB/10 || !strings.HasSuffix(filepath.ToSlash(p.Workers), "jkd.scope/workers") {
					t.Errorf("plan %+v", p)
				}
			}},
		{name: "no cgroup v2 mount is score-only", linux: true, mode: ContainScoreOnly, reason: "cgroup v2 is not mounted",
			setup: func(t *testing.T, f *fixture) { os.Remove(filepath.Join(f.root, "sys/fs/cgroup/cgroup.controllers")) }},
		{name: "an enclosing cap below MemTotal wins", linux: true, mode: ContainCgroup,
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/memory.max", strconv.FormatInt(12*GiB, 10))
			},
			check: func(t *testing.T, p ContainPlan) {
				if p.MaxBytes != 10*GiB {
					t.Errorf("max %d", p.MaxBytes)
				}
			}},
		{name: "a cap on a group above wins", linux: true, mode: ContainCgroup,
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/memory.max", strconv.FormatInt(10*GiB, 10))
			},
			check: func(t *testing.T, p ContainPlan) {
				if p.MaxBytes != 8*GiB {
					t.Errorf("max %d", p.MaxBytes)
				}
			}},
		{name: "memory already enabled below needs no move", linux: true, mode: ContainCgroup,
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.subtree_control", "memory pids")
			},
			check: func(t *testing.T, p ContainPlan) {
				if p.MoveSelf || p.EnableMemory {
					t.Errorf("plan %+v", p)
				}
			}},
		{name: "other processes share the cgroup", linux: true, mode: ContainScoreOnly, reason: "other processes share this cgroup",
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.procs", strconv.Itoa(selfInFixture)+"\n77\n")
			}},
		{name: "this process is not a member", linux: true, mode: ContainScoreOnly, reason: "this process is not a member of its cgroup",
			setup: func(t *testing.T, f *fixture) { f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.procs", "77\n") }},
		{name: "the memory controller is not delegated", linux: true, mode: ContainScoreOnly, reason: "the memory controller is not delegated",
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.controllers", "pids")
			}},
		{name: "a host below the reserve", linux: true, mode: ContainScoreOnly, reason: "host memory is below the reserve",
			setup: func(t *testing.T, f *fixture) { f.write(t, "proc/meminfo", "MemTotal: 1048576 kB\n") }},
		{name: "unknown host memory", linux: true, mode: ContainScoreOnly, reason: "host memory is unknown",
			setup: func(t *testing.T, f *fixture) { os.Remove(filepath.Join(f.root, "proc/meminfo")) }},
		{name: "no cgroup line", linux: true, mode: ContainScoreOnly, reason: "this process has no cgroup",
			setup: func(t *testing.T, f *fixture) { f.write(t, "proc/self/cgroup", "12:memory:/x\n") }},
		{name: "a cgroup path that leaves the mount", linux: true, mode: ContainScoreOnly, reason: "this process has no cgroup",
			setup: func(t *testing.T, f *fixture) { f.write(t, "proc/self/cgroup", "0::/../../etc\n") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			if tt.setup != nil {
				tt.setup(t, f)
			}
			p := PlanContainment(f.root, tt.linux, selfInFixture)
			if p.Mode != tt.mode || p.Reason != tt.reason {
				t.Fatalf("plan %+v, want %s %q", p, tt.mode, tt.reason)
			}
			if tt.check != nil {
				tt.check(t, p)
			}
		})
	}
}

func TestAnUnwritableCgroupCannotTakeAChild(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if runtime.GOOS == "windows" {
		t.Skip("a directory's mode does not stop writes on Windows (and cgroups are Linux's)")
	}
	f := newFixture(t)
	os.Chmod(f.own, 0o555)
	defer os.Chmod(f.own, 0o755)
	if p := f.plan(); p.Mode != ContainScoreOnly || p.Reason != "cannot create a child cgroup" {
		t.Fatalf("plan %+v", p)
	}
}

func alivePids(pids ...int) func(int) bool {
	set := map[int]bool{}
	for _, p := range pids {
		set[p] = true
	}
	return func(p int) bool { return set[p] }
}

func TestInstallArrangesGroupsAndAWorkerJoinsItsOwnCappedGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(t, "proc/77/oom_score_adj", "0")
	alive := map[int]bool{77: true}
	c := installContainment(f.root, true, selfInFixture, func(p int) bool { return alive[p] }, nil)
	r := c.Report()
	if r.Mode != ContainCgroup || !r.PerWorker || r.MaxBytes != 32*GiB-32*GiB/10 {
		t.Fatalf("report %+v", r)
	}
	if got := f.read(t, "sys/fs/cgroup/user.slice/jkd.scope/daemon/cgroup.procs"); got != strconv.Itoa(selfInFixture) {
		t.Errorf("this process moved to %q", got)
	}
	if got := f.read(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.subtree_control"); got != "+memory" {
		t.Errorf("subtree_control %q", got)
	}
	if got := f.read(t, "sys/fs/cgroup/user.slice/jkd.scope/workers/memory.max"); got != strconv.FormatInt(r.MaxBytes, 10) {
		t.Errorf("workers memory.max %q", got)
	}
	c.Contain(77, 6*GiB, "test worker")
	if got := f.read(t, "proc/77/oom_score_adj"); got != "800" {
		t.Errorf("oom_score_adj %q", got)
	}
	w := "sys/fs/cgroup/user.slice/jkd.scope/workers/w77/"
	if f.read(t, w+"cgroup.procs") != "77" || f.read(t, w+"memory.max") != strconv.FormatInt(6*GiB, 10) {
		t.Errorf("own group not arranged")
	}
	// Without a cap it joins the shared group.
	f.write(t, "proc/78/oom_score_adj", "0")
	c.Contain(78, 0, "tool")
	if got := f.read(t, "sys/fs/cgroup/user.slice/jkd.scope/workers/shared/cgroup.procs"); got != "78" {
		t.Errorf("shared group procs %q", got)
	}

	// The worker is killed at its cap and exits.
	f.write(t, w+"memory.events", "low 0\nhigh 0\nmax 3\noom 1\noom_kill 1\n")
	alive[77] = false
	if k := c.MemoryKillOf(&Exit{PID: 77, Code: 3}); k != (MemoryKill{}) {
		t.Errorf("an exit that was not a kill: %+v", k)
	}
	if k := c.MemoryKillOf(&Exit{PID: 77, Code: -1, Signal: "killed", Reason: StopRequested}); k != (MemoryKill{}) {
		t.Errorf("a kill jkd sent: %+v", k)
	}
	if k := c.MemoryKillOf(killedPid(77)); k != (MemoryKill{Cause: KillAtCap, CapBytes: 6 * GiB}) {
		t.Errorf("kill %+v", k)
	}
	if k := c.MemoryKillOf(killedPid(77)); k.Cause == KillAtCap {
		t.Errorf("one kill was observed twice: %+v", k)
	}
	// On cgroupfs the settled group is removed by rmdir; in this fixture its files keep the
	// directory, so the group stays and a later sweep must not count its kill again.
	c.Sweep()
	if k := c.MemoryKillOf(killedPid(77)); k.Cause == KillAtCap {
		t.Errorf("a settled group's kill was counted again: %+v", k)
	}
}

// killedPid is the exit of pid by a SIGKILL this process did not send.
func killedPid(pid int) *Exit { return &Exit{PID: pid, Code: -1, Signal: "killed"} }

// memory.events counts a kill in the victim's group whoever ran out of memory: a worker the host's
// OOM killer took has oom_kill in its own group and no oom, so it was not at its cap. Kills are
// told apart per worker.
func TestAWorkerTheHostKilledWasNotAtItsCap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	alive := map[int]bool{77: true, 78: true, 79: true}
	c := installContainment(f.root, true, selfInFixture, func(pid int) bool { return alive[pid] }, nil)
	for pid := range alive {
		f.write(t, "proc/"+strconv.Itoa(pid)+"/oom_score_adj", "0")
		c.Contain(pid, 6*GiB, "worker")
	}
	workers := "sys/fs/cgroup/user.slice/jkd.scope/workers/"
	f.write(t, workers+"w77/memory.events", "max 0\noom 0\noom_kill 1\n")
	f.write(t, workers+"w78/memory.events", "max 9\noom 1\noom_kill 1\n")
	f.write(t, workers+"w79/memory.events", "max 0\noom 0\noom_kill 0\n")
	f.write(t, workers+"memory.events", "max 9\noom 1\noom_kill 2\n")
	clear(alive)
	for _, tt := range []struct {
		name string
		pid  int
		want MemoryKill
	}{
		{"the host ran out", 77, MemoryKill{Cause: KillByKernel}},
		{"at its cap", 78, MemoryKill{Cause: KillAtCap, CapBytes: 6 * GiB}},
		{"somebody's kill -9", 79, MemoryKill{Cause: KillOutside}},
	} {
		if k := c.MemoryKillOf(killedPid(tt.pid)); k != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.name, k, tt.want)
		}
	}
}

// Pressure is the worst of the host's, this process's groups' and the workers' group's: once jkd
// sits in its own "daemon" group, that group's file alone speaks for nobody else (JK-F89E3).
func TestLinuxPressureIsTheWorstOfHostAndGroups(t *testing.T) {
	t.Parallel()
	const own = "sys/fs/cgroup/user.slice/jkd.scope/"
	calm := "some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n"
	warn := strings.Replace(calm, "some avg10=0.00", "some avg10=20.00", 1)
	critical := strings.Replace(warn, "full avg10=0.00", "full avg10=20.00", 1)
	for _, tt := range []struct {
		name  string
		moved bool // containment moved jkd into its daemon group
		files map[string]string
		want  PressureLevel
	}{
		{"calm", true, nil, PressureNormal},
		{"the host stalls (the editor, the browser)", true, map[string]string{"proc/pressure/memory": critical}, PressureCritical},
		{"the workers stall", true, map[string]string{own + "workers/memory.pressure": critical}, PressureCritical},
		{"the workers stall, jkd not moved", false, map[string]string{own + "workers/memory.pressure": warn}, PressureWarn},
		{"the group above both", true, map[string]string{own + "memory.pressure": warn}, PressureWarn},
		{"jkd itself", true, map[string]string{own + "daemon/memory.pressure": warn}, PressureWarn},
		{"the worst one", true, map[string]string{"proc/pressure/memory": warn, own + "workers/memory.pressure": critical}, PressureCritical},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			for _, p := range []string{"proc/pressure/memory", own + "memory.pressure", own + "daemon/memory.pressure", own + "workers/memory.pressure"} {
				f.write(t, p, calm)
			}
			for p, text := range tt.files {
				f.write(t, p, text)
			}
			if tt.moved {
				f.write(t, "proc/self/cgroup", "0::/user.slice/jkd.scope/daemon\n")
			}
			if got := linuxPressure(f.root); got != tt.want {
				t.Errorf("%v, want %v", got, tt.want)
			}
		})
	}
	if got := linuxPressure(t.TempDir()); got != PressureNormal {
		t.Errorf("a host that names no pressure: %v", got)
	}
}

func TestASigkillIsAMemoryKillWhenTheGroupCountedOneOrIsAtItsMax(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		events string
		atMax  bool
		want   KillCause
	}{
		{name: "oom_kill rose", events: "oom_kill 1\n", want: KillByKernel},
		{name: "at memory.max", events: "oom_kill 0\n", atMax: true, want: KillByKernel},
		{name: "neither", events: "oom_kill 0\n", want: KillOutside},
		{name: "nothing counts", events: "low 0\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/workers/cgroup.procs", "99\n") // per-worker refused
			c := installContainment(f.root, true, selfInFixture, alivePids(), nil)
			if c.Report().PerWorker {
				t.Fatal("per-worker groups need an empty workers group")
			}
			workers := "sys/fs/cgroup/user.slice/jkd.scope/workers/"
			f.write(t, workers+"memory.events", tt.events)
			cur := "0"
			if tt.atMax {
				cur = f.read(t, workers+"memory.max")
			}
			f.write(t, workers+"memory.current", cur)
			if k := c.MemoryKillOf(killedPid(55)); k != (MemoryKill{Cause: tt.want}) {
				t.Fatalf("kill %+v", k)
			}
		})
	}
}

func TestScoreOnlyCountsOOMKillsInItsOwnGroupElseTheHost(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   func(t *testing.T, f *fixture)
		counter string
	}{
		{name: "own group", counter: "sys/fs/cgroup/user.slice/jkd.scope/memory.events",
			setup: func(t *testing.T, f *fixture) {
				f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/memory.events", "oom_kill 2\n")
			}},
		{name: "host vmstat", counter: "proc/vmstat",
			setup: func(t *testing.T, f *fixture) { f.write(t, "proc/vmstat", "nr_free_pages 1\noom_kill 5\n") }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			f.write(t, "sys/fs/cgroup/user.slice/jkd.scope/cgroup.controllers", "pids") // score-only
			tt.setup(t, f)
			c := installContainment(f.root, true, selfInFixture, alivePids(), nil)
			if c.Report().Mode != ContainScoreOnly {
				t.Fatalf("report %+v", c.Report())
			}
			if k := c.MemoryKillOf(killedPid(55)); k.Cause != KillOutside {
				t.Fatalf("no new kill yet: %+v", k)
			}
			text := f.read(t, tt.counter)
			n, _ := strconv.Atoi(text[strings.LastIndex(text, " ")+1:])
			f.write(t, tt.counter, strings.Replace(text, "oom_kill "+strconv.Itoa(n), "oom_kill "+strconv.Itoa(n+1), 1))
			if k := c.MemoryKillOf(killedPid(55)); k.Cause != KillByKernel {
				t.Fatalf("kill %+v", k)
			}
			if k := c.MemoryKillOf(killedPid(55)); k.Cause != KillOutside {
				t.Fatalf("one kill observed twice: %+v", k)
			}
		})
	}
}

func TestContainmentReportPhrases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		r    ContainReport
		want string
	}{
		{ContainReport{Mode: ContainNone}, "none"},
		{ContainReport{Mode: ContainScoreOnly, Reason: "cgroup v2 is not mounted"}, "score-only (cgroup v2 is not mounted)"},
		{ContainReport{Mode: ContainCgroup, MaxBytes: 28 * GiB}, "cgroup (max 28.0 GiB)"},
		{ContainReport{Mode: ContainCgroup, MaxBytes: 28 * GiB, PerWorker: true}, "cgroup (max 28.0 GiB, per-worker caps)"},
	}
	for _, tt := range tests {
		if got := tt.r.String(); got != tt.want {
			t.Errorf("%q, want %q", got, tt.want)
		}
	}
	if !strings.Contains(CapKillPhrase(6*GiB), "at its worker cap of 6.0 GiB") {
		t.Error(CapKillPhrase(6 * GiB))
	}
}

func TestNoContainmentDoesNothing(t *testing.T) {
	t.Parallel()
	c := NoContainment()
	c.Contain(1, GiB, "x")
	c.Sweep()
	if k := c.MemoryKillOf(killedPid(1)); k != (MemoryKill{}) || c.MaxBytes() != -1 || c.Report().Mode != ContainNone {
		t.Fatal("no-op containment acted")
	}
}

func TestHostMemoryIsLoweredToTheTightestCgroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if m := linuxHostMemory(f.root); m.Total != 32*GiB || m.Available != 20*GiB {
		t.Fatalf("plain host %+v", m)
	}
	f.write(t, "sys/fs/cgroup/user.slice/memory.max", strconv.FormatInt(8*GiB, 10))
	f.write(t, "sys/fs/cgroup/user.slice/memory.current", strconv.FormatInt(5*GiB, 10))
	f.write(t, "sys/fs/cgroup/user.slice/memory.stat", "anon 1\ninactive_file "+strconv.FormatInt(GiB, 10)+"\n")
	if m := linuxHostMemory(f.root); m.Total != 8*GiB || m.Available != 4*GiB {
		t.Fatalf("contained host %+v", m)
	}
}
