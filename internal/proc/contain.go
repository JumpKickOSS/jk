package proc

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Containment constants.
const (
	// OOMScoreAdj is written to a worker's oom_score_adj: high enough that a worker is the kernel's
	// victim before the session or the daemon, short of 1000, which would ignore how much memory
	// the worker actually holds.
	OOMScoreAdj = 800
	// containReserveFloor and the tenth below are what the workers group leaves the rest of the
	// host: the larger of 2 GiB and 10% of the host budget.
	containReserveFloor = 2 * GiB
	childPrefix         = "w"
	sharedChild         = "shared"
	maxPendingCapKills  = 16
	maxPendingPeaks     = 64
)

// ContainMode is which containment is active.
type ContainMode string

// Containment modes.
const (
	// ContainNone: not Linux, or not installed.
	ContainNone ContainMode = "none"
	// ContainScoreOnly: oom_score_adj only; the report's reason says why the cgroup was not used.
	ContainScoreOnly ContainMode = "score-only"
	// ContainCgroup: workers run in a cgroup v2 group with memory.max.
	ContainCgroup ContainMode = "cgroup"
)

// ContainReport is containment as a status line reads it.
type ContainReport struct {
	Mode      ContainMode
	Reason    string
	MaxBytes  int64 // -1 unless cgroup mode
	PerWorker bool  // each worker runs in its own capped group
}

func (r ContainReport) String() string {
	switch r.Mode {
	case ContainCgroup:
		s := fmt.Sprintf("cgroup (max %s", FormatBytes(r.MaxBytes))
		if r.PerWorker {
			s += ", per-worker caps"
		}
		return s + ")"
	case ContainScoreOnly:
		if r.Reason == "" {
			return "score-only"
		}
		return "score-only (" + r.Reason + ")"
	default:
		return "none"
	}
}

// ContainPlan is the decision PlanContainment reads off a /proc and /sys tree.
type ContainPlan struct {
	Mode     ContainMode
	Reason   string
	MaxBytes int64
	// MoveSelf and EnableMemory: this process must move into an "engine" child group and enable
	// the memory controller below its own group before workers can have one.
	MoveSelf, EnableMemory bool
	Own, Workers           string
}

// WorkersBudget is the workers group's limit from the host: memTotal (MemTotal, or -1) lowered to
// enclosingMax (the tightest enclosing cgroup memory.max, or -1), less the larger of 2 GiB and 10%
// of that. -1 when the host does not cover the reserve.
func WorkersBudget(memTotal, enclosingMax int64) int64 {
	budget := int64(-1)
	if memTotal > 0 {
		budget = memTotal
	}
	if enclosingMax > 0 && enclosingMax < cgroupUnlimited {
		if budget > 0 {
			budget = min(budget, enclosingMax)
		} else {
			budget = enclosingMax
		}
	}
	if budget <= 0 {
		return -1
	}
	limit := budget - max(containReserveFloor, budget/10)
	if limit <= 0 {
		return -1
	}
	return limit
}

// WorkerCap is memory.max for one worker's own group: three quarters of budget, so a runaway leaves
// the rest a quarter, never below the worker's lease and never above the budget, rounded down to a
// 4 KiB page. -1 when the budget is unknown.
func WorkerCap(lease, budget int64) int64 {
	if budget <= 0 {
		return -1
	}
	return min(budget, max(max(0, lease), budget/4*3)) &^ 4095
}

// PlanContainment reads root as a filesystem root (its proc/ and sys/fs/cgroup/) and decides the
// mode for process selfPID. It moves nothing. linux is false on every other OS, which is none.
func PlanContainment(root string, linux bool, selfPID int) ContainPlan {
	if !linux {
		return ContainPlan{Mode: ContainNone}
	}
	scoreOnly := func(why string) ContainPlan { return ContainPlan{Mode: ContainScoreOnly, Reason: why} }
	mount := filepath.Join(root, "sys", "fs", "cgroup")
	if _, err := os.Stat(filepath.Join(mount, "cgroup.controllers")); err != nil {
		return scoreOnly("cgroup v2 is not mounted")
	}
	own := ownCgroup(root)
	if own == "" {
		return scoreOnly("this process has no cgroup")
	}
	controllers, ok := readText(filepath.Join(own, "cgroup.controllers"))
	if !ok {
		return scoreOnly("this process has no cgroup")
	}
	if !hasWord(controllers, "memory") {
		return scoreOnly("the memory controller is not delegated")
	}
	if !canCreateChild(own) {
		return scoreOnly("cannot create a child cgroup")
	}
	memTotal := int64(-1)
	if text, ok := readText(filepath.Join(root, "proc", "meminfo")); ok {
		memTotal = meminfoBytes(text, "MemTotal")
	}
	_, enclosing := tightestLimit(groupsUp(own, mount))
	if memTotal <= 0 && enclosing <= 0 {
		return scoreOnly("host memory is unknown")
	}
	limit := WorkersBudget(memTotal, enclosing)
	if limit <= 0 {
		return scoreOnly("host memory is below the reserve")
	}
	workers := filepath.Join(own, "workers")
	if subtree, ok := readText(filepath.Join(own, "cgroup.subtree_control")); ok && hasWord(subtree, "memory") {
		return ContainPlan{Mode: ContainCgroup, MaxBytes: limit, Own: own, Workers: workers}
	}
	procs, ok := readText(filepath.Join(own, "cgroup.procs"))
	if !ok {
		return scoreOnly("this process has no cgroup")
	}
	members := pids(procs)
	if !slices.Contains(members, selfPID) {
		return scoreOnly("this process is not a member of its cgroup")
	}
	if len(members) != 1 {
		return scoreOnly("other processes share this cgroup")
	}
	return ContainPlan{Mode: ContainCgroup, MaxBytes: limit, MoveSelf: true, EnableMemory: true, Own: own, Workers: workers}
}

// MemoryKill is how an exited worker was killed by the kernel for memory. CapBytes is positive
// when it was stopped at its own cap, -1 for a kill of the shared group.
type MemoryKill struct {
	Killed   bool
	CapBytes int64
}

// AtCap reports a kill at the worker's own cap: a retry with more heap does not help, the memory
// was outside what the worker was told it may use.
func (k MemoryKill) AtCap() bool { return k.Killed && k.CapBytes > 0 }

// Containment places workers. The zero of every method is a no-op outside cgroup or score-only
// mode, so callers use it the same on every OS.
type Containment struct {
	root  string
	linux bool
	alive func(int) bool
	log   func(string)

	mu          sync.Mutex
	mode        ContainMode
	reason      string
	max         int64
	workers     string
	perWorker   bool
	oomCounter  string
	oomKills    int64
	children    map[int]*containChild
	capKills    []pidValue
	residentPks []pidValue
}

type containChild struct {
	dir     string
	capB    int64
	label   string
	settled bool
}

type pidValue struct {
	pid int
	v   int64
}

// NoContainment contains nothing.
func NoContainment() *Containment { return &Containment{mode: ContainNone, max: -1} }

// InstallContainment decides the mode for this process on the running host and, when its cgroup
// can be delegated, arranges "engine" and "workers" groups under it. A failure leaves the score
// alone. Off Linux it is NoContainment.
func InstallContainment(log func(string)) *Containment {
	return installContainment("/", runtime.GOOS == "linux", os.Getpid(), ProcessAlive, log)
}

func installContainment(root string, linux bool, selfPID int, alive func(int) bool, log func(string)) *Containment {
	if log == nil {
		log = func(string) {}
	}
	c := &Containment{root: root, linux: linux, alive: alive, log: log, max: -1, children: map[int]*containChild{}}
	plan := PlanContainment(root, linux, selfPID)
	c.mode, c.reason = plan.Mode, plan.Reason
	switch plan.Mode {
	case ContainNone:
		return c
	case ContainScoreOnly:
		c.oomCounter = oomCounter(root)
		c.oomKills = max(0, counterAt(c.oomCounter, "oom_kill"))
		return c
	}
	fail := func(moved bool, why string) *Containment {
		if moved {
			_ = writeText(filepath.Join(plan.Own, "cgroup.procs"), strconv.Itoa(selfPID))
		}
		c.mode, c.reason, c.workers = ContainScoreOnly, why, ""
		c.oomCounter = oomCounter(root)
		c.oomKills = max(0, counterAt(c.oomCounter, "oom_kill"))
		return c
	}
	if err := os.MkdirAll(filepath.Join(plan.Own, "engine"), 0o755); err != nil {
		return fail(false, "cannot create a child cgroup")
	}
	if err := os.MkdirAll(plan.Workers, 0o755); err != nil {
		return fail(false, "cannot create a child cgroup")
	}
	moved := false
	if plan.MoveSelf {
		if err := writeText(filepath.Join(plan.Own, "engine", "cgroup.procs"), strconv.Itoa(selfPID)); err != nil {
			return fail(false, "could not move this process into its cgroup")
		}
		moved = true
	}
	if plan.EnableMemory {
		if err := writeText(filepath.Join(plan.Own, "cgroup.subtree_control"), "+memory"); err != nil {
			return fail(moved, "could not enable the memory controller")
		}
	}
	if err := writeText(filepath.Join(plan.Workers, "memory.max"), strconv.FormatInt(plan.MaxBytes, 10)); err != nil {
		return fail(moved, "could not set the worker memory limit")
	}
	capSwap(plan.Workers)
	c.workers = plan.Workers
	c.max = plan.MaxBytes
	c.oomKills = max(0, counterAt(filepath.Join(plan.Workers, "memory.events"), "oom_kill"))
	c.perWorker = enablePerWorker(plan.Workers)
	c.log("worker containment " + c.reportLocked().String())
	return c
}

// Report is the mode as a status line reads it.
func (c *Containment) Report() ContainReport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reportLocked()
}

func (c *Containment) reportLocked() ContainReport {
	r := ContainReport{Mode: c.mode, Reason: c.reason, MaxBytes: -1, PerWorker: c.perWorker}
	if c.mode == ContainCgroup {
		r.MaxBytes = c.max
	}
	return r
}

// MaxBytes is the workers group's memory.max, or -1 outside cgroup mode: the lease budget when no
// override applies.
func (c *Containment) MaxBytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode != ContainCgroup {
		return -1
	}
	return c.max
}

// Contain raises pid's OOM score and, in cgroup mode, moves it into the workers group: into its
// own group capped at capBytes when per-worker groups are on and capBytes is positive. label names
// it if the kernel kills it at that cap. Failures are silent: the worker runs uncontained. The move
// happens after the start, so the child runs in this process's group for that moment.
func (c *Containment) Contain(pid int, capBytes int64, label string) {
	if !c.linux {
		return
	}
	_ = writeText(filepath.Join(c.root, "proc", strconv.Itoa(pid), "oom_score_adj"), strconv.Itoa(OOMScoreAdj))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.mode != ContainCgroup || c.workers == "" {
		return
	}
	target := c.workers
	if c.perWorker {
		target = filepath.Join(c.workers, sharedChild)
		if own := c.ownGroup(pid, capBytes, label); own != "" {
			target = own
		}
	}
	_ = writeText(filepath.Join(target, "cgroup.procs"), strconv.Itoa(pid))
}

func (c *Containment) ownGroup(pid int, capBytes int64, label string) string {
	if capBytes <= 0 {
		return ""
	}
	dir := filepath.Join(c.workers, childPrefix+strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	if err := writeText(filepath.Join(dir, "memory.max"), strconv.FormatInt(capBytes, 10)); err != nil {
		os.Remove(dir)
		return ""
	}
	capSwap(dir)
	c.children[pid] = &containChild{dir: dir, capB: capBytes, label: label}
	return dir
}

// MemoryKillOf classifies the exit of worker pid. killed says the kernel's SIGKILL ended it. Its
// own group having counted an oom_kill is a kill at its cap; otherwise a new oom_kill on the
// workers group, or that group at its memory.max, is a group kill. Score-only, a new oom_kill on
// this process's counter is this worker's: its raised score made it the victim. One observation
// consumes one kill.
func (c *Containment) MemoryKillOf(pid int, killed bool) MemoryKill {
	none := MemoryKill{CapBytes: -1}
	if !killed {
		return none
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.mode {
	case ContainScoreOnly:
		now := counterAt(c.oomCounter, "oom_kill")
		if c.oomCounter == "" || now < 0 || now <= c.oomKills {
			return none
		}
		c.oomKills = now
		return MemoryKill{Killed: true, CapBytes: -1}
	case ContainCgroup:
		c.sweepLocked()
		if v, ok := takePid(&c.capKills, pid); ok {
			return MemoryKill{Killed: true, CapBytes: v}
		}
		now := counterAt(filepath.Join(c.workers, "memory.events"), "oom_kill")
		increased := now >= 0 && now > c.oomKills
		if increased {
			c.oomKills = now
		}
		if increased || c.atMax() {
			return MemoryKill{Killed: true, CapBytes: -1}
		}
	}
	return none
}

// ResidentPeak is the anonymous peak of exited worker pid's own group, its children included:
// memory.peak less the page cache memory.stat still charges it. 0 when it had no own group or the
// kernel keeps no peak. One call consumes it.
func (c *Containment) ResidentPeak(pid int) int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.perWorker {
		return 0
	}
	c.sweepLocked()
	v, _ := takePid(&c.residentPks, pid)
	return v
}

// Sweep settles the groups of workers that have exited: a kill count there is a cap kill, logged
// and kept for MemoryKillOf; the peak is kept for ResidentPeak; an empty group is removed, one a
// lingering descendant still occupies is tried again next time.
func (c *Containment) Sweep() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sweepLocked()
}

func (c *Containment) sweepLocked() {
	for pid, ch := range c.children {
		if c.alive(pid) {
			continue
		}
		if !ch.settled {
			ch.settled = true
			if peak := anonymousPeak(ch.dir); peak > 0 {
				pushPid(&c.residentPks, pidValue{pid, peak}, maxPendingPeaks)
			}
			if kills := counterAt(filepath.Join(ch.dir, "memory.events"), "oom_kill"); kills > 0 {
				// memory.events is hierarchical: the same kill shows on workers, counted here.
				c.oomKills += kills
				pushPid(&c.capKills, pidValue{pid, ch.capB}, maxPendingCapKills)
				c.log(fmt.Sprintf("%s pid %d %s", ch.label, pid, CapKillPhrase(ch.capB)))
			}
		}
		if removeGroup(ch.dir) == nil {
			delete(c.children, pid)
		}
	}
}

// CapKillPhrase is what a diagnostic says of a worker killed at its own cap.
func CapKillPhrase(capBytes int64) string {
	size := ""
	if capBytes > 0 {
		size = " of " + FormatBytes(capBytes)
	}
	return "killed for memory at its worker cap" + size + "; the memory was outside what it was told it may use, so a larger limit does not help"
}

func (c *Containment) atMax() bool {
	maxText, ok1 := readText(filepath.Join(c.workers, "memory.max"))
	curText, ok2 := readText(filepath.Join(c.workers, "memory.current"))
	limit := cgroupLimit(maxText, ok1)
	cur := cgroupCounter("x "+strings.TrimSpace(curText), ok2, "x")
	return limit > 0 && cur >= limit
}

func takePid(list *[]pidValue, pid int) (int64, bool) {
	for i, pv := range *list {
		if pv.pid == pid {
			*list = append((*list)[:i], (*list)[i+1:]...)
			return pv.v, true
		}
	}
	return 0, false
}

func pushPid(list *[]pidValue, pv pidValue, most int) {
	if len(*list) >= most {
		*list = (*list)[1:]
	}
	*list = append(*list, pv)
}

func anonymousPeak(group string) int64 {
	text, ok := readText(filepath.Join(group, "memory.peak"))
	peak := cgroupLimit(text, ok)
	if peak <= 0 {
		return -1
	}
	return max(0, peak-max(0, counterAt(filepath.Join(group, "memory.stat"), "file")))
}

// removeGroup removes dir and the groups below it, deepest first. Only directories are removed: a
// cgroup's files go with it.
func removeGroup(dir string) error {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			if err := removeGroup(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
		}
	}
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// enablePerWorker turns on the memory controller below workers so each worker can have its own
// cap, and makes the shared group a worker joins when its own cannot be made. False when refused:
// a group that already holds processes cannot hand the controller down.
func enablePerWorker(workers string) bool {
	if procs, ok := readText(filepath.Join(workers, "cgroup.procs")); ok && strings.TrimSpace(procs) != "" {
		return false
	}
	if err := writeText(filepath.Join(workers, "cgroup.subtree_control"), "+memory"); err != nil {
		return false
	}
	return os.MkdirAll(filepath.Join(workers, sharedChild), 0o755) == nil
}

// capSwap pins swap at zero so memory.max cannot be absorbed by swap; absent on a host with none.
func capSwap(group string) {
	p := filepath.Join(group, "memory.swap.max")
	if _, err := os.Stat(p); err == nil {
		_ = writeText(p, "0")
	}
}

// oomCounter is where a score-only process counts the kernel's OOM kills: its own group's
// memory.events, or, where that has no oom_kill (cgroup v1, a container's root group), the host's
// proc/vmstat. "" when neither can be read.
func oomCounter(root string) string {
	if own := ownCgroup(root); own != "" {
		p := filepath.Join(own, "memory.events")
		if counterAt(p, "oom_kill") >= 0 {
			return p
		}
	}
	p := filepath.Join(root, "proc", "vmstat")
	if counterAt(p, "oom_kill") >= 0 {
		return p
	}
	return ""
}

func counterAt(path, key string) int64 {
	if path == "" {
		return -1
	}
	text, ok := readText(path)
	return cgroupCounter(text, ok, key)
}

func canCreateChild(own string) bool {
	probe := filepath.Join(own, "jkd-containment-probe")
	if err := os.Mkdir(probe, 0o755); err != nil && !os.IsExist(err) {
		return false
	}
	os.Remove(probe)
	return true
}

func hasWord(text, word string) bool { return slices.Contains(strings.Fields(text), word) }

func pids(text string) []int {
	var out []int
	for _, f := range strings.Fields(text) {
		if n, err := strconv.Atoi(f); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func writeText(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_TRUNC|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(text + "\n")
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
