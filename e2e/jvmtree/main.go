// Command jvmtree samples the process tree of one jk home and reports it: every process with its
// role, its launch line (heap cap, collector, class-data archive, other JVM flags), its lifetime and
// its resident memory as a timeline, and for a JVM its Java heap (committed and used, from the
// JVM's own performance counters, which cost the JVM nothing to read). It is how e2e/BENCH.md
// compares the Java-only jk's tree with jkd's: the same sampler on both, the same cases.
//
//	jvmtree sample -match JK_HOME=<home> [-match ...] [-hz 5] -out run.jsonl [-for 60s] [-- command args...]
//	jvmtree report [-at 60s] [-json] run.jsonl...
//
// A process is in the tree when its environment holds one of the -match strings (KEY=value, whole
// entries), or when its parent is in the tree (a test JVM given a fresh environment is still its
// driver's child). With a command, sampling stops when it exits (after -after, default 0); with
// -for, after that long; else on SIGINT or SIGTERM. Linux only (/proc); elsewhere it finds nothing.
//
// The report gives the tree's peak (all processes) and the JVMs' peak (java processes only), when
// each came, the processes alive at that instant with what each held, and one row per process.
// -at gives the tree as it stood that long after the start (the "resident a minute after" figure).
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// event is one line of a sample file.
type event struct {
	Ev   string   `json:"ev"`             // start, jvm, s (sample), exit, end
	T    int64    `json:"t"`              // milliseconds since the sampler started
	PID  int      `json:"pid,omitempty"`  // start, jvm, exit
	PPID int      `json:"ppid,omitempty"` // start
	Argv []string `json:"argv,omitempty"` // start
	Role string   `json:"role,omitempty"` // start
	// jvm: what the JVM says of itself (hsperfdata): its arguments after argument files are read,
	// its main class and arguments, its collector, its heap's maximum.
	VMArgs  string `json:"vmArgs,omitempty"`
	Command string `json:"command,omitempty"`
	GC      string `json:"gc,omitempty"`
	HeapMax int64  `json:"heapMaxKiB,omitempty"`
	// s: one row per live process: pid, RSS, anonymous RSS, heap committed, heap used (KiB; the
	// last two 0 when the process is no JVM or its counters are not readable yet).
	P [][5]int64 `json:"p,omitempty"`
	// end: the load average when sampling stopped, and the wrapped command's exit code.
	Load string `json:"load,omitempty"`
	Code int    `json:"code,omitempty"`
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "sample":
		os.Exit(sampleMain(os.Args[2:]))
	case "report":
		os.Exit(reportMain(os.Args[2:]))
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: jvmtree sample -match KEY=value -out FILE [-hz 5] [-for D] [-- command...]\n       jvmtree report [-at D] [-json] FILE...")
	os.Exit(2)
}

func sampleMain(args []string) int {
	fs := flag.NewFlagSet("sample", flag.ExitOnError)
	var match multi
	fs.Var(&match, "match", "an environment entry KEY=value that puts a process in the tree (repeatable)")
	out := fs.String("out", "", "the sample file (JSON lines)")
	hz := fs.Float64("hz", 5, "samples a second")
	dur := fs.Duration("for", 0, "stop after this long (0: when the command exits, or on a signal)")
	after := fs.Duration("after", 0, "with a command: keep sampling this long after it exits")
	_ = fs.Parse(args)
	if len(match) == 0 || *out == "" {
		usage()
	}
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "jvmtree:", err)
		return 2
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	defer w.Flush()
	s := newSampler(match, w)

	var cmd *exec.Cmd
	done := make(chan int, 1)
	if rest := fs.Args(); len(rest) > 0 {
		cmd = exec.Command(rest[0], rest[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "jvmtree:", err)
			return 2
		}
		go func() {
			err := cmd.Wait()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				code = -1
			}
			done <- code
		}()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	var stopAt <-chan time.Time
	if *dur > 0 {
		stopAt = time.After(*dur)
	}
	tick := time.NewTicker(time.Duration(float64(time.Second) / *hz))
	defer tick.Stop()
	code := 0
	s.sample()
loop:
	for {
		select {
		case <-tick.C:
			s.sample()
		case code = <-done:
			if *after > 0 {
				stopAt = time.After(*after)
				done = nil
				continue
			}
			s.sample()
			break loop
		case <-stopAt:
			s.sample()
			break loop
		case <-sig:
			s.sample()
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			}
			break loop
		}
	}
	load, _ := os.ReadFile("/proc/loadavg")
	s.emit(event{Ev: "end", T: s.now(), Load: strings.TrimSpace(string(load)), Code: code})
	return code
}

// proc is what the sampler remembers of a process it has seen.
type proc struct {
	start     string // /proc/<pid>/stat starttime: a pid reused by another process is another process
	in        bool
	jvm       bool
	jvmSeen   bool
	perfTries int
}

type sampler struct {
	match []string
	w     io.Writer
	t0    time.Time
	known map[int]*proc
	live  map[int]bool
	self  int
}

func newSampler(match []string, w io.Writer) *sampler {
	return &sampler{match: match, w: w, t0: time.Now(), known: map[int]*proc{}, live: map[int]bool{}, self: os.Getpid()}
}

func (s *sampler) now() int64 { return time.Since(s.t0).Milliseconds() }

func (s *sampler) emit(e event) {
	b, _ := json.Marshal(e)
	_, _ = s.w.Write(append(b, '\n'))
}

// statFields is /proc/<pid>/stat after the command name: state is [0], ppid [1], starttime [19].
func statFields(pid int) []string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return nil
	}
	i := strings.LastIndexByte(string(b), ')')
	if i < 0 {
		return nil
	}
	return strings.Fields(string(b[i+1:]))
}

func (s *sampler) sample() {
	ents, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	t := s.now()
	parent := map[int]int{}
	var pids []int
	for _, d := range ents {
		pid, err := strconv.Atoi(d.Name())
		if err != nil || pid == s.self {
			continue
		}
		f := statFields(pid)
		if len(f) < 20 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		parent[pid] = ppid
		pids = append(pids, pid)
		if p, ok := s.known[pid]; !ok || p.start != f[19] {
			s.known[pid] = &proc{start: f[19], in: s.matches(pid)}
		}
	}
	// In the tree: a match, or a descendant of one (parents first: sort by pid is not enough, so
	// walk up).
	var inTree func(pid, depth int) bool
	inTree = func(pid, depth int) bool {
		p := s.known[pid]
		if p == nil || depth > 64 {
			return false
		}
		if p.in {
			return true
		}
		pp, ok := parent[pid]
		if !ok || pp <= 1 {
			return false
		}
		return inTree(pp, depth+1)
	}
	now := map[int]bool{}
	var rows [][5]int64
	sort.Ints(pids)
	for _, pid := range pids {
		if !inTree(pid, 0) {
			continue
		}
		p := s.known[pid]
		p.in = true // a descendant stays in after its parent exits
		st := readStatus(pid)
		if st.rss == 0 && st.name == "" {
			continue // exited between the listing and now, or a kernel thread
		}
		now[pid] = true
		if !s.live[pid] {
			argv := cmdline(pid)
			p.jvm = len(argv) > 0 && filepath.Base(argv[0]) == "java"
			s.emit(event{Ev: "start", T: t, PID: pid, PPID: parent[pid], Argv: argv, Role: role(argv)})
		}
		var hc, hu int64
		if p.jvm {
			if pd, err := readPerf(pid); err == nil {
				hc, hu = pd.heapCommitted()>>10, pd.heapUsed()>>10
				// The strings are filled in while the JVM starts: wait for its command (a few tries).
				if cmd := pd.str("sun.rt.javaCommand"); !p.jvmSeen && (cmd != "" || p.perfTries >= 25) {
					p.jvmSeen = true
					s.emit(event{Ev: "jvm", T: t, PID: pid, VMArgs: pd.str("java.rt.vmArgs"),
						Command: pd.str("sun.rt.javaCommand"), GC: pd.gcName(), HeapMax: pd.heapMax() >> 10})
				}
				p.perfTries++
			}
		}
		rows = append(rows, [5]int64{int64(pid), st.rss, st.anon, hc, hu})
	}
	for pid := range s.live {
		if !now[pid] {
			s.emit(event{Ev: "exit", T: t, PID: pid})
		}
	}
	s.live = now
	s.emit(event{Ev: "s", T: t, P: rows})
}

// matches says whether a process's environment holds one of the match entries.
func (s *sampler) matches(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/environ")
	if err != nil {
		return false
	}
	for _, kv := range strings.Split(string(b), "\x00") {
		for _, m := range s.match {
			if kv == m {
				return true
			}
		}
	}
	return false
}

func cmdline(pid int) []string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(b), "\x00"), "\x00")
}

type status struct {
	name      string
	rss, anon int64 // KiB
}

func readStatus(pid int) status {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return status{}
	}
	var st status
	for _, line := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB"))
		switch k {
		case "Name":
			st.name = v
		case "VmRSS":
			st.rss, _ = strconv.ParseInt(v, 10, 64)
		case "RssAnon":
			st.anon, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	return st
}

// role names a process for a reader: a JVM by its main class (the pack's workers by their pool,
// the Java-only jk's plugin JVMs by what they serve), any other process by its executable.
func role(argv []string) string {
	if len(argv) == 0 {
		return "?"
	}
	exe := filepath.Base(argv[0])
	if len(argv) >= 3 && argv[1] == "daemon" && argv[2] == "run" {
		return "jkd" // jk's daemon role
	}
	if exe != "java" {
		return exe
	}
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case strings.HasPrefix(a, "@"):
			b, err := os.ReadFile(a[1:])
			if err != nil {
				return "java @argfile"
			}
			args = append(append(append([]string{}, args[:i+1]...), argfileArgs(string(b))...), args[i+1:]...)
		case a == "-cp" || a == "-classpath" || a == "--class-path" || a == "-p" || a == "--module-path" ||
			a == "--add-opens" || a == "--add-exports" || a == "--add-modules" || a == "--add-reads" ||
			a == "--patch-module" || a == "--limit-modules":
			i++
		case a == "-jar":
			if i+1 < len(args) {
				return "java -jar " + filepath.Base(args[i+1])
			}
		case a == "-m" || a == "--module":
			if i+1 < len(args) {
				return "java -m " + args[i+1]
			}
		case strings.HasPrefix(a, "-"):
		default:
			return mainRole(a, args[i+1:])
		}
	}
	return "java"
}

// argfileArgs splits a java @argfile as the launcher does: on white space, a quoted run ("..." or
// '...') kept whole without its quotes, # starting a comment line.
func argfileArgs(s string) []string {
	var out []string
	var cur strings.Builder
	in, quote, comment := false, byte(0), false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case comment:
			if c == '\n' || c == '\r' {
				comment = false
			}
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote, in = c, true
		case c == '#' && !in:
			comment = true
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if in {
				out = append(out, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if in {
		out = append(out, cur.String())
	}
	return out
}

func mainRole(main string, rest []string) string {
	n := main[strings.LastIndexByte(main, '.')+1:]
	switch {
	case n == "PackWorkerMain" && len(rest) > 0:
		return "worker " + rest[0]
	case n == "PackHostMain":
		return "jk-java (pack host)"
	case n == "EngineMain":
		return "engine"
	case n == "PluginMain": // the Java-only jk's plugin JVMs: what they serve is in their arguments
		for _, r := range rest {
			if strings.HasPrefix(r, "--worker=") {
				return "test JVM (pull)"
			}
		}
		if len(rest) > 0 && rest[0] == "--pull" {
			return "compiler (pull)"
		}
		if len(rest) > 0 && rest[0] == "--serve" {
			return "warm plugin (serve)"
		}
		return "test JVM or plugin"
	}
	return n
}

// perf is a JVM's performance counters (the hsperfdata file HotSpot maps under the system's
// temporary directory, /tmp/hsperfdata_<user>/<pid>).
type perf struct {
	longs map[string]int64
	strs  map[string]string
}

func (p perf) str(k string) string { return p.strs[k] }

func (p perf) sum(prefix, suffix string) int64 {
	var n int64
	for k, v := range p.longs {
		if strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) {
			n += v
		}
	}
	return n
}

// heapCommitted is the generations' capacity (young and old; the class space is not heap).
func (p perf) heapCommitted() int64 {
	return p.longs["sun.gc.generation.0.capacity"] + p.longs["sun.gc.generation.1.capacity"]
}

func (p perf) heapUsed() int64 {
	var n int64
	for k, v := range p.longs {
		if (strings.HasPrefix(k, "sun.gc.generation.0.space.") || strings.HasPrefix(k, "sun.gc.generation.1.space.")) &&
			strings.HasSuffix(k, ".used") {
			n += v
		}
	}
	return n
}

// heapMax is the heap's maximum: the generations' maxima added up, except under G1, whose young
// and old generation may each grow to the whole heap.
func (p perf) heapMax() int64 {
	y, o := p.longs["sun.gc.generation.0.maxCapacity"], p.longs["sun.gc.generation.1.maxCapacity"]
	if p.gcName() == "G1" {
		return max(y, o)
	}
	return y + o
}

func (p perf) gcName() string {
	if n := p.strs["sun.gc.policy.name"]; n != "" {
		switch {
		case strings.Contains(n, "GarbageFirst"):
			return "G1"
		case strings.HasPrefix(n, "Copy:MSC"):
			return "Serial"
		case strings.Contains(n, "ParScav"):
			return "Parallel"
		}
		return n
	}
	for _, k := range []string{"sun.gc.collector.0.name", "sun.gc.collector.2.name"} {
		if n := p.strs[k]; n != "" {
			return n
		}
	}
	return ""
}

// perfUser is the user name HotSpot names its directory for (the password database's, not
// $USER, which a bench's environment may not carry).
var perfUser = func() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return os.Getenv("USER")
}()

func perfPath(pid int) string {
	u := perfUser
	// HotSpot on Linux keeps the file in /tmp whatever java.io.tmpdir or TMPDIR say.
	return filepath.Join("/tmp", "hsperfdata_"+u, strconv.Itoa(pid))
}

func readPerf(pid int) (perf, error) {
	b, err := os.ReadFile(perfPath(pid))
	if err != nil {
		return perf{}, err
	}
	return parsePerf(b)
}

// parsePerf reads the counters: a 32-byte prologue (magic 0xcafec0c0, byte order, versions,
// accessible, used, overflow, modification time, entry offset, entry count), then entries of a
// 20-byte header (length, name offset, vector length, type, flags, units, variability, data
// offset) with the name and value inside the entry.
func parsePerf(b []byte) (perf, error) {
	if len(b) < 32 || binary.BigEndian.Uint32(b) != 0xcafec0c0 {
		return perf{}, errors.New("not a perf data file")
	}
	var bo binary.ByteOrder = binary.BigEndian
	if b[4] == 1 {
		bo = binary.LittleEndian
	}
	if b[7] == 0 {
		return perf{}, errors.New("perf data not accessible yet")
	}
	off := int(bo.Uint32(b[24:]))
	n := int(bo.Uint32(b[28:]))
	p := perf{longs: map[string]int64{}, strs: map[string]string{}}
	for i := 0; i < n && off+20 <= len(b); i++ {
		elen := int(bo.Uint32(b[off:]))
		if elen <= 0 || off+elen > len(b) {
			break
		}
		e := b[off : off+elen]
		noff := int(bo.Uint32(e[4:]))
		vlen := int(bo.Uint32(e[8:]))
		typ := e[12]
		doff := int(bo.Uint32(e[16:]))
		if noff < elen && doff <= elen {
			name := e[noff:]
			if z := indexByte(name, 0); z >= 0 {
				name = name[:z]
			}
			switch {
			case typ == 'J' && vlen == 0 && doff+8 <= elen:
				p.longs[string(name)] = int64(bo.Uint64(e[doff:]))
			case typ == 'B' && vlen > 0 && doff+vlen <= elen:
				v := e[doff : doff+vlen]
				if z := indexByte(v, 0); z >= 0 {
					v = v[:z]
				}
				p.strs[string(name)] = string(v)
			}
		}
		off += elen
	}
	return p, nil
}

func indexByte(b []byte, c byte) int {
	for i, x := range b {
		if x == c {
			return i
		}
	}
	return -1
}
