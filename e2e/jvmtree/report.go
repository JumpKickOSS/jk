package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// pinfo is one process over a run.
type pinfo struct {
	pid                  int
	ppid                 int
	role                 string
	argv                 []string
	vmArgs, command, gc  string
	heapMax              int64
	start, end           int64 // ms; end -1 while alive at the last sample
	peak, last           int64 // RSS KiB
	peakHeapC, peakHeapU int64
	jvm                  bool
}

// run is one sample file read back.
type run struct {
	name    string
	procs   map[int]*pinfo
	order   []*pinfo
	samples []event
	endT    int64
	load    string
	code    int
}

func readRun(path string) (*run, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return parseRun(path, f)
}

func parseRun(name string, r io.Reader) (*run, error) {
	ru := &run{name: name, procs: map[int]*pinfo{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%s: %v", name, err)
		}
		switch e.Ev {
		case "start":
			p := &pinfo{pid: e.PID, ppid: e.PPID, role: e.Role, argv: e.Argv, start: e.T, end: -1,
				jvm: len(e.Argv) > 0 && filepath.Base(e.Argv[0]) == "java"}
			// A pid seen again is a new process: the map holds the live one, order every one.
			ru.procs[e.PID] = p
			ru.order = append(ru.order, p)
		case "jvm":
			if p := ru.procs[e.PID]; p != nil {
				p.vmArgs, p.command, p.gc, p.heapMax = e.VMArgs, e.Command, e.GC, e.HeapMax
				if f := strings.Fields(e.Command); (p.role == "java" || strings.HasPrefix(p.role, "java @")) && len(f) > 0 {
					p.role = mainRole(f[0], f[1:])
				}
			}
		case "exit":
			if p := ru.procs[e.PID]; p != nil {
				p.end = e.T
			}
		case "s":
			ru.samples = append(ru.samples, e)
			for _, row := range e.P {
				if p := ru.procs[int(row[0])]; p != nil {
					p.peak = max(p.peak, row[1])
					p.last = row[1]
					p.peakHeapC = max(p.peakHeapC, row[3])
					p.peakHeapU = max(p.peakHeapU, row[4])
				}
			}
			ru.endT = e.T
		case "end":
			ru.endT, ru.load, ru.code = e.T, e.Load, e.Code
		}
	}
	return ru, sc.Err()
}

// totals is a sample's sum over every process and over the JVMs.
func (ru *run) totals(e event) (tree, jvms int64) {
	for _, row := range e.P {
		tree += row[1]
		if p := ru.procs[int(row[0])]; p != nil && p.jvm {
			jvms += row[1]
		}
	}
	return tree, jvms
}

// summary is what a gate reads of a run.
type summary struct {
	File        string  `json:"file"`
	WallS       float64 `json:"wallS"`
	TreePeakMiB int64   `json:"treePeakMiB"`
	JVMPeakMiB  int64   `json:"jvmPeakMiB"`
	TreePeakAtS float64 `json:"treePeakAtS"`
	JVMPeakAtS  float64 `json:"jvmPeakAtS"`
	TreeAtMiB   int64   `json:"treeAtMiB"`
	JVMAtMiB    int64   `json:"jvmAtMiB"`
	AtS         float64 `json:"atS"`
	JVMs        int     `json:"jvms"`
	MostJVMs    int     `json:"mostJVMsAtOnce"`
	Load        string  `json:"load"`
}

func (ru *run) summarize(at time.Duration) (summary, int, int) {
	s := summary{File: ru.name, WallS: float64(ru.endT) / 1000, Load: ru.load}
	treeAt, jvmAt := -1, -1
	var bestTree, bestJVM int64 = -1, -1
	for i, e := range ru.samples {
		tr, jv := ru.totals(e)
		if tr > bestTree {
			bestTree, treeAt = tr, i
		}
		if jv > bestJVM {
			bestJVM, jvmAt = jv, i
		}
		n := 0
		for _, row := range e.P {
			if p := ru.procs[int(row[0])]; p != nil && p.jvm {
				n++
			}
		}
		s.MostJVMs = max(s.MostJVMs, n)
	}
	if treeAt >= 0 {
		s.TreePeakMiB, s.TreePeakAtS = bestTree>>10, float64(ru.samples[treeAt].T)/1000
		s.JVMPeakMiB, s.JVMPeakAtS = bestJVM>>10, float64(ru.samples[jvmAt].T)/1000
	}
	// -at: the first sample at or after it; 0 means the last sample (the run's end).
	idx := len(ru.samples) - 1
	if at > 0 {
		for i, e := range ru.samples {
			if e.T >= at.Milliseconds() {
				idx = i
				break
			}
		}
	}
	if idx >= 0 {
		tr, jv := ru.totals(ru.samples[idx])
		s.TreeAtMiB, s.JVMAtMiB, s.AtS = tr>>10, jv>>10, float64(ru.samples[idx].T)/1000
	}
	for _, p := range ru.order {
		if p.jvm {
			s.JVMs++
		}
	}
	return s, jvmAt, idx
}

func reportMain(args []string) int {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	at := fs.Duration("at", 0, "also give the tree as it stood this long after the start (0: at the end)")
	asJSON := fs.Bool("json", false, "one summary line per file, JSON")
	_ = fs.Parse(args)
	for _, path := range fs.Args() {
		ru, err := readRun(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "jvmtree:", err)
			return 2
		}
		s, peakIdx, atIdx := ru.summarize(*at)
		if *asJSON {
			b, _ := json.Marshal(s)
			fmt.Println(string(b))
			continue
		}
		ru.render(os.Stdout, s, peakIdx, atIdx)
	}
	return 0
}

func mib(kib int64) string { return fmt.Sprintf("%d", (kib+512)>>10) }

func (ru *run) render(w io.Writer, s summary, peakIdx, atIdx int) {
	fmt.Fprintf(w, "### %s\n\nwall %.1f s (exit %d; load at the end %s). Tree peak %d MiB at %.1f s; JVMs' peak %d MiB at %.1f s, at most %d JVMs at once, %d in all. At %.1f s: tree %d MiB, JVMs %d MiB.\n\n",
		ru.name, s.WallS, ru.code, ru.load, s.TreePeakMiB, s.TreePeakAtS, s.JVMPeakMiB, s.JVMPeakAtS, s.MostJVMs, s.JVMs, s.AtS, s.TreeAtMiB, s.JVMAtMiB)
	if peakIdx >= 0 {
		fmt.Fprintf(w, "At the JVMs' peak (%.1f s):\n\n", float64(ru.samples[peakIdx].T)/1000)
		ru.renderSample(w, ru.samples[peakIdx])
	}
	if atIdx >= 0 && atIdx != peakIdx {
		fmt.Fprintf(w, "At %.1f s:\n\n", float64(ru.samples[atIdx].T)/1000)
		ru.renderSample(w, ru.samples[atIdx])
	}
	fmt.Fprintln(w, "Every process (alike ones grouped: same role and flags):")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| role | n | alive (s) | peak RSS MiB (largest) | heap max / peak committed / peak used MiB | GC | flags |")
	fmt.Fprintln(w, "|---|---|---|---|---|---|---|")
	type group struct {
		role, flags, gc string
		n               int
		first, last     int64
		peak            int64
		hmax, hc, hu    int64
	}
	groups := map[string]*group{}
	var keys []string
	for _, p := range ru.order {
		fl := flagSummary(p)
		k := p.role + "\x00" + fl
		g := groups[k]
		if g == nil {
			g = &group{role: p.role, flags: fl, gc: p.gc, first: p.start, last: -2}
			groups[k] = g
			keys = append(keys, k)
		}
		g.n++
		end := p.end
		if end < 0 {
			end = ru.endT
		}
		g.last = max(g.last, end)
		g.first = min(g.first, p.start)
		g.peak = max(g.peak, p.peak)
		g.hmax, g.hc, g.hu = max(g.hmax, p.heapMax), max(g.hc, p.peakHeapC), max(g.hu, p.peakHeapU)
	}
	sort.SliceStable(keys, func(i, j int) bool { return groups[keys[i]].peak > groups[keys[j]].peak })
	for _, k := range keys {
		g := groups[k]
		heap := "—"
		if g.hmax > 0 || g.hc > 0 {
			heap = fmt.Sprintf("%s / %s / %s", mib(g.hmax), mib(g.hc), mib(g.hu))
		}
		fmt.Fprintf(w, "| %s | %d | %.1f–%.1f | %s | %s | %s | `%s` |\n", g.role, g.n, float64(g.first)/1000, float64(g.last)/1000,
			mib(g.peak), heap, dash(g.gc), g.flags)
	}
	fmt.Fprintln(w)
}

func (ru *run) renderSample(w io.Writer, e event) {
	fmt.Fprintln(w, "| pid | role | RSS MiB | anon MiB | heap committed / used MiB |")
	fmt.Fprintln(w, "|---|---|---|---|---|")
	rows := append([][5]int64(nil), e.P...)
	sort.Slice(rows, func(i, j int) bool { return rows[i][1] > rows[j][1] })
	var tr, an int64
	for _, r := range rows {
		p := ru.procs[int(r[0])]
		ro := "?"
		if p != nil {
			ro = p.role
		}
		heap := "—"
		if r[3] > 0 {
			heap = mib(r[3]) + " / " + mib(r[4])
		}
		tr += r[1]
		an += r[2]
		fmt.Fprintf(w, "| %d | %s | %s | %s | %s |\n", r[0], ro, mib(r[1]), mib(r[2]), heap)
	}
	fmt.Fprintf(w, "| | **all %d** | **%s** | %s | |\n\n", len(rows), mib(tr), mib(an))
}

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// flagSummary is a JVM's memory- and start-up-relevant flags (heap and stack sizes, every -XX
// flag, agents), from what the JVM reported of itself, else from its argv.
func flagSummary(p *pinfo) string {
	if !p.jvm {
		return ""
	}
	// The command line (its argument files read, while they exist), then what the JVM said of
	// itself, which also has the argument files' flags but is cut at HotSpot's buffer length.
	var toks []string
	for _, a := range p.argv {
		if strings.HasPrefix(a, "@") {
			if b, err := os.ReadFile(a[1:]); err == nil {
				toks = append(toks, strings.Fields(strings.ReplaceAll(string(b), "\"", ""))...)
			}
			continue
		}
		toks = append(toks, a)
	}
	vm := strings.Fields(p.vmArgs)
	if len(p.vmArgs) >= 1023 && len(vm) > 0 { // PerfMaxStringConstLength: the last flag is cut
		vm = vm[:len(vm)-1]
	}
	toks = append(toks, vm...)
	var out []string
	seen := map[string]bool{}
	for _, t := range toks {
		keep := strings.HasPrefix(t, "-XX:") || strings.HasPrefix(t, "-javaagent") ||
			(strings.HasPrefix(t, "-X") && !strings.HasPrefix(t, "-Xlog") && !strings.HasPrefix(t, "-XX"))
		if !keep || seen[t] {
			continue
		}
		seen[t] = true
		if strings.HasPrefix(t, "-javaagent") {
			t = "-javaagent:…"
		}
		if strings.HasPrefix(t, "-XX:HeapDumpPath=") || strings.HasPrefix(t, "-XX:FlightRecorderOptions") || strings.HasPrefix(t, "-XX:StartFlightRecording") {
			k, _, _ := strings.Cut(t, "=")
			t = k + "=…"
		}
		if i := strings.Index(t, "File="); i >= 0 && strings.Contains(t, "/") { // archives: keep the kind, not the path
			t = t[:i+5] + "…"
		}
		if strings.HasPrefix(t, "-XX:AOTCache=") {
			t = "-XX:AOTCache=…"
		}
		out = append(out, t)
	}
	return strings.Join(out, " ")
}
