package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	toml "github.com/pelletier/go-toml/v2"
)

// jkd's memory with a graph loaded (JK-GAK9C): idle under 150 MiB; a burst above 200 MiB lasts
// under 15 s and stays under 350 MiB (400 MiB while test files turn exact under questions). The graph benches (TestJavaTestsExactCost,
// TestJavaRenameOnTree, TestSelfHostJavaTree with JK_E2E_SELFHOST_GRAPH) sample jkd's own
// process with jkdMemSampler and record <prefix>.jkd-peak, <prefix>.jkd-over-200 (the seconds
// above 200 MiB in the measured window, which holds one burst: a refresh's peaks a moment apart
// count as one, as the owner's 11-14 s of 2026-12-08 did) and <prefix>.jkd-idle; e2e/perf-budgets.toml holds them, and graphMemGate fails the
// bench itself when one is over its max.

// burstLine is the resident size above which jkd is in a burst.
const burstLine = 200 << 20

// burstJoin is the longest dip under burstLine that still counts as the same burst: one sample
// under the line between two above it does not end it.
const burstJoin = time.Second

// bursts follows a series of resident sizes: the peak, the longest burst above burstLine and the
// time above it in all. A burst runs from its first sample above the line to its last plus one
// sampling interval.
type bursts struct {
	every      time.Duration // the sampling interval
	peak       int64
	longest    time.Duration
	total      time.Duration
	start, end time.Time // the current burst (end: its last sample above the line)
	seen       bool
}

func (b *bursts) add(at time.Time, rss int64) {
	b.peak = max(b.peak, rss)
	if rss <= burstLine {
		return
	}
	b.total += b.every
	if !b.seen || at.Sub(b.end) > burstJoin {
		b.start, b.seen = at, true
	}
	b.end = at
	b.longest = max(b.longest, b.end.Sub(b.start)+b.every)
}

// jkdMemSampler reads jkd's own resident size (VmRSS; not its children's) five times a second
// from /proc until done; elsewhere it reads nothing.
type jkdMemSampler struct {
	stop, stopped chan struct{}
	b             bursts
	anonAtPeak    int64
}

func sampleJkdMem(root func() int) *jkdMemSampler {
	s := &jkdMemSampler{stop: make(chan struct{}), stopped: make(chan struct{}), b: bursts{every: 200 * time.Millisecond}}
	go func() {
		defer close(s.stopped)
		tick := time.NewTicker(s.b.every)
		defer tick.Stop()
		for {
			if pid := root(); pid > 0 {
				if rss := rssOf(pid); rss > 0 {
					if rss > s.b.peak {
						s.anonAtPeak, _ = rssSplit(pid)
					}
					s.b.add(time.Now(), rss)
				}
			}
			select {
			case <-s.stop:
				return
			case <-tick.C:
			}
		}
	}()
	return s
}

// done stops the sampler, records <prefix>.jkd-peak and <prefix>.jkd-over-200 (the time above
// the line in all) and returns them with the longest stretch above it, as a log line.
func (s *jkdMemSampler) done(t *testing.T, prefix string, recorded map[string]float64) string {
	t.Helper()
	close(s.stop)
	<-s.stopped
	if s.b.peak == 0 {
		return "jkd: no samples"
	}
	peak, over := float64(s.b.peak>>20), s.b.total.Seconds()
	metric(t, prefix+".jkd-peak", peak, "MiB")
	metric(t, prefix+".jkd-over-200", over, "s")
	recorded[prefix+".jkd-peak"], recorded[prefix+".jkd-over-200"] = peak, over
	return fmt.Sprintf("jkd peak %.0f MiB (anon %d), %.1f s over 200 MiB in all, the longest stretch %.1f s", peak, s.anonAtPeak>>20, over, s.b.longest.Seconds())
}

// abandon stops the sampler and records nothing.
func (s *jkdMemSampler) abandon() {
	close(s.stop)
	<-s.stopped
}

// jkdIdle waits until settle has passed since since (past the graph's quiet drop of its mapped
// pages, 15 s), then reads jkd's resident size for window and records the most as
// <prefix>.jkd-idle (MiB): jkd idle with its graph loaded. It returns the most, the least and a
// reading every 10 s, as a log line.
func jkdIdle(t *testing.T, root func() int, prefix string, since time.Time, settle, window time.Duration, recorded map[string]float64) string {
	t.Helper()
	time.Sleep(time.Until(since.Add(settle)))
	var most, least int64
	var every []string
	start := time.Now()
	next := start
	for end := start.Add(window); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		rss := rssOf(root())
		if rss == 0 {
			continue
		}
		most = max(most, rss)
		if least == 0 || rss < least {
			least = rss
		}
		if now := time.Now(); !now.Before(next) {
			anon, file := rssSplit(root())
			every = append(every, fmt.Sprintf("%.0f s %d (anon %d, file %d)", now.Sub(since).Seconds(), rss>>20, anon>>20, file>>20))
			next = next.Add(10 * time.Second)
		}
	}
	if most == 0 {
		return "jkd: no samples"
	}
	v := float64(most >> 20)
	metric(t, prefix+".jkd-idle", v, "MiB")
	recorded[prefix+".jkd-idle"] = v
	return fmt.Sprintf("jkd idle %.0f-%.0f s after: most %d MiB, least %d; %s MiB", settle.Seconds(), (settle + window).Seconds(), most>>20, least>>20, strings.Join(every, ", "))
}

// graphMemGate fails the test when a metric it recorded is over its budget's max in
// e2e/perf-budgets.toml: the graph benches hold jkd's bursts (and the tree's peak while test
// sources turn exact) themselves, not only in the perf job.
func graphMemGate(t *testing.T, recorded map[string]float64) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "e2e", "perf-budgets.toml"))
	if err != nil {
		t.Fatal(err)
	}
	over, err := overBudget(b, recorded)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range over {
		t.Error(o)
	}
}

// overBudget is a line for each recorded metric over its budget's max in budgets (the file's TOML).
func overBudget(budgets []byte, recorded map[string]float64) ([]string, error) {
	var f struct {
		Budget []struct {
			Metric string  `toml:"metric"`
			Max    float64 `toml:"max"`
			Unit   string  `toml:"unit"`
		} `toml:"budget"`
	}
	if err := toml.Unmarshal(budgets, &f); err != nil {
		return nil, err
	}
	var over []string
	for _, bu := range f.Budget {
		if v, ok := recorded[bu.Metric]; ok && v > bu.Max {
			over = append(over, fmt.Sprintf("%s = %.1f %s, over its budget %.1f (e2e/perf-budgets.toml)", bu.Metric, v, bu.Unit, bu.Max))
		}
	}
	return over, nil
}

// rssOf is a process's resident size in bytes (from /proc; 0 elsewhere or when gone).
func rssOf(pid int) int64 {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			var kb int64
			fmt.Sscan(strings.TrimSpace(strings.TrimPrefix(l, "VmRSS:")), &kb)
			return kb << 10
		}
	}
	return 0
}

// rssSplit is a process's anonymous and file-backed resident sizes in bytes (from /proc).
func rssSplit(pid int) (anon, file int64) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		var kb int64
		switch {
		case strings.HasPrefix(l, "RssAnon:"):
			fmt.Sscan(strings.TrimSpace(strings.TrimPrefix(l, "RssAnon:")), &kb)
			anon = kb << 10
		case strings.HasPrefix(l, "RssFile:"):
			fmt.Sscan(strings.TrimSpace(strings.TrimPrefix(l, "RssFile:")), &kb)
			file = kb << 10
		}
	}
	return anon, file
}

// TestBursts: the longest burst above the line, with a short dip joined and a long one splitting.
func TestBursts(t *testing.T) {
	const hi, lo = 250 << 20, 150 << 20
	for _, c := range []struct {
		name          string
		series        []int64 // one sample every 200 ms
		longest, peak int64   // longest in ms, peak in MiB
		total         int64   // ms
	}{
		{"never over", []int64{lo, lo, lo}, 0, 150, 0},
		{"one sample", []int64{lo, hi, lo}, 200, 250, 200},
		{"one burst", []int64{lo, hi, hi, hi, lo}, 600, 250, 600},
		{"a dip of one sample joins", []int64{hi, hi, lo, hi, hi}, 1000, 250, 800},
		{"a dip of 1.2 s splits", []int64{hi, hi, lo, lo, lo, lo, lo, hi, 300 << 20, hi}, 600, 300, 1000},
		{"exactly the line is not over", []int64{burstLine, burstLine}, 0, 200, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := bursts{every: 200 * time.Millisecond}
			at := time.Unix(0, 0)
			for _, v := range c.series {
				b.add(at, v)
				at = at.Add(b.every)
			}
			if b.longest.Milliseconds() != c.longest || b.peak>>20 != c.peak || b.total.Milliseconds() != c.total {
				t.Errorf("longest %v, peak %d MiB, total %v; want %d ms, %d MiB, %d ms", b.longest, b.peak>>20, b.total, c.longest, c.peak, c.total)
			}
		})
	}
}

// TestGraphMemGate: the graph benches fail over every budget of a metric they recorded, jkd's
// own and the tree's peak while test sources turn exact alike, and over nothing at or under it.
func TestGraphMemGate(t *testing.T) {
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "e2e", "perf-budgets.toml"))
	if err != nil {
		t.Fatal(err)
	}
	limits := map[string]float64{}
	var f struct {
		Budget []struct {
			Metric string  `toml:"metric"`
			Max    float64 `toml:"max"`
		} `toml:"budget"`
	}
	if err := toml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for _, bu := range f.Budget {
		limits[bu.Metric] = bu.Max
	}
	for _, m := range []string{"graph.tests-exact.tree-peak", "graph.tests-exact.jkd-peak"} {
		if _, ok := limits[m]; !ok {
			t.Fatalf("e2e/perf-budgets.toml holds no budget for %s", m)
		}
	}
	tree, jkd := limits["graph.tests-exact.tree-peak"], limits["graph.tests-exact.jkd-peak"]
	for _, c := range []struct {
		name     string
		recorded map[string]float64
		over     []string // the metrics it fails over
	}{
		{"at the limits", map[string]float64{"graph.tests-exact.tree-peak": tree, "graph.tests-exact.jkd-peak": jkd}, nil},
		{"the tree over", map[string]float64{"graph.tests-exact.tree-peak": tree + 1, "graph.tests-exact.jkd-peak": jkd}, []string{"graph.tests-exact.tree-peak"}},
		{"jkd over", map[string]float64{"graph.tests-exact.jkd-peak": jkd + 1}, []string{"graph.tests-exact.jkd-peak"}},
		{"both over", map[string]float64{"graph.tests-exact.tree-peak": tree + 1, "graph.tests-exact.jkd-peak": jkd + 1},
			[]string{"graph.tests-exact.jkd-peak", "graph.tests-exact.tree-peak"}},
		{"a metric without a budget", map[string]float64{"graph.tests-exact.no-such": 1e9}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			over, err := overBudget(b, c.recorded)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, o := range over {
				got = append(got, strings.Fields(o)[0])
			}
			slices.Sort(got)
			if !slices.Equal(got, c.over) {
				t.Errorf("over %q, want %q", got, c.over)
			}
		})
	}
}
