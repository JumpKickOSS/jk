//go:build bench && linux

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// TestBenchGraphWorkspaces measures jkd's graphs across workspaces (BENCH.md, "Graphs across
// workspaces"): N copies of this repository, each indexed in turn by a first question and
// settled; then agents asking in turn (a question every few hundred milliseconds, round-robin
// over the workspaces) for a while; then a quiet period past the graphs' TTL; then every
// workspace edited at once (hundreds of files: a heavy refresh each) and asked at once. jkd's
// own resident size is sampled at 5 Hz throughout. Per phase it logs the peak, the steady size
// (the median of the round-robin's samples) and the size after the TTL; the answers' latency (p50,
// p95, max); and the graphs loaded and unloaded (jkd's log).
//
//	JK_E2E_GRAPHWS=2,5,10 [JK_E2E_GRAPHWS_ARMS=count2,budget] [JK_E2E_GRAPHWS_RR=60s] \
//	  go test -tags bench ./e2e -run TestBenchGraphWorkspaces -v -timeout 3h
//
// An arm is a set of the daemon's graph settings: count2 is the count of two graphs and no
// memory budget (what jkd did before the budget), budget the defaults, budget:<v> a budget of v
// (JK_GRAPH_MEMORY: a size or a share of the daemon's memory limit), count:<n> a count of n with
// the default budget. JK_E2E_GRAPHWS_PHASES (index,rr,ttl,burst) runs fewer phases.
func TestBenchGraphWorkspaces(t *testing.T) {
	spec := os.Getenv("JK_E2E_GRAPHWS")
	if spec == "" {
		t.Skip("opt-in: JK_E2E_GRAPHWS=2,5,10")
	}
	arms := strings.Split(cmpOr(os.Getenv("JK_E2E_GRAPHWS_ARMS"), "count2,budget"), ",")
	rr := 60 * time.Second
	if v := os.Getenv("JK_E2E_GRAPHWS_RR"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatal(err)
		}
		rr = d
	}
	phases := strings.Split(cmpOr(os.Getenv("JK_E2E_GRAPHWS_PHASES"), "index,rr,ttl,burst"), ",")
	parallel(t, generalSlots)
	template := copyRepo(t)
	for _, f := range strings.Split(spec, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 {
			t.Fatalf("JK_E2E_GRAPHWS: %q is not a count", f)
		}
		for _, arm := range arms {
			t.Run(fmt.Sprintf("n%d-%s", n, strings.ReplaceAll(arm, ":", "=")), func(t *testing.T) {
				graphWorkspaces(t, template, n, arm, rr, phases)
			})
		}
	}
}

// armVars are the daemon's environment for an arm of TestBenchGraphWorkspaces.
func armVars(t *testing.T, arm string) []string {
	k, v, _ := strings.Cut(arm, ":")
	switch k {
	case "count2":
		return []string{"JK_GRAPH_MAX_LOADED=2", "JK_GRAPH_MEMORY=off"}
	case "budget":
		if v != "" {
			return []string{"JK_GRAPH_MEMORY=" + v}
		}
		return nil
	case "count":
		return []string{"JK_GRAPH_MAX_LOADED=" + v}
	}
	t.Fatalf("unknown arm %q", arm)
	return nil
}

func graphWorkspaces(t *testing.T, template string, n int, arm string, rr time.Duration, phases []string) {
	e := newEnv(t)
	e.vars = append(e.vars, armVars(t, arm)...)
	root := t.TempDir()
	dirs := make([]string, n)
	for i := range dirs {
		dirs[i] = filepath.Join(root, fmt.Sprintf("ws%02d", i))
		copySource(t, template, dirs[i])
	}
	defer stopAndWait(t, e)
	if r := e.jk(dirs[0], "code", "status"); r.code != 0 { // starts the daemon; indexes nothing
		t.Fatalf("code status: %s", r)
	}
	pid := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	log := transport.Paths(e.home).Log
	questions := []string{"Store.PutBytes", "Service.Answer", "Linker.Graph", "Pipeline.Status", "wsState.refresh"}
	ask := func(dir string, i int) (time.Duration, bool) {
		r := e.jk(dir, "-O", "jsonl", "code", "usages", questions[i%len(questions)])
		return r.wall, r.code == 0
	}
	has := func(p string) bool { return slices.Contains(phases, p) }
	t.Logf("arm %s, %d workspaces, load %s", arm, n, loadAvg())

	if has("index") {
		mem := newSeriesSampler(pid)
		var walls []time.Duration
		for i, d := range dirs {
			w, ok := ask(d, i)
			if !ok {
				t.Fatalf("first question in %s failed", d)
			}
			walls = append(walls, w)
			waitBackground(t, e, dirs[0], 10*time.Minute)
		}
		s := mem.done()
		t.Logf("index: first answers %s; jkd peak %d MiB, at the end %d MiB; %s", latencies(walls), s.peak>>20, s.last>>20, graphLog(t, log))
	}
	if has("rr") {
		mem := newSeriesSampler(pid)
		var walls []time.Duration
		failed := 0
		start := time.Now()
		for i := 0; time.Since(start) < rr; i++ {
			w, ok := ask(dirs[i%n], i/n)
			if !ok {
				failed++
			}
			walls = append(walls, w)
			time.Sleep(300 * time.Millisecond)
		}
		s := mem.done()
		t.Logf("round-robin %v: %d answers (%d failed) %s; jkd peak %d MiB, steady %d MiB; %s; load %s",
			rr, len(walls), failed, latencies(walls), s.peak>>20, s.median()>>20, graphLog(t, log), strings.Fields(loadAvg())[0])
		graphStatus(t, e, dirs[0])
	}
	if has("ttl") {
		mem := newSeriesSampler(pid)
		time.Sleep(2*time.Minute + 30*time.Second)
		s := mem.done()
		t.Logf("quiet 2m30s: jkd at the end %d MiB (peak %d); %s", s.last>>20, s.peak>>20, graphLog(t, log))
		graphStatus(t, e, dirs[0])
	}
	if has("burst") {
		for _, d := range dirs {
			touchGoFiles(t, d, 300)
		}
		mem := newSeriesSampler(pid)
		var mu sync.Mutex
		var walls []time.Duration
		var wg sync.WaitGroup
		t0 := time.Now()
		for i, d := range dirs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				w, _ := ask(d, i)
				mu.Lock()
				walls = append(walls, w)
				mu.Unlock()
			}()
		}
		wg.Wait()
		answered := time.Since(t0)
		waitBackground(t, e, dirs[0], 15*time.Minute)
		settled := time.Since(t0)
		s := mem.done()
		t.Logf("burst (300 files edited in each, asked at once): answers %s, all answered %.1f s, settled %.1f s; jkd peak %d MiB; %s",
			latencies(walls), answered.Seconds(), settled.Seconds(), s.peak>>20, graphLog(t, log))
	}
}

// touchGoFiles appends a comment to the first n Go files under dir/internal (path order): a
// refresh that reads them all, and an exact pass over their packages.
func touchGoFiles(t *testing.T, dir string, n int) {
	var files []string
	_ = filepath.WalkDir(filepath.Join(dir, "internal"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && len(files) < n {
			files = append(files, p)
		}
		return nil
	})
	for _, p := range files {
		f, err := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(f, "\n// touched %d\n", time.Now().UnixNano())
		f.Close()
	}
}

// waitBackground waits until jkd lists no background work (graph passes and refreshes).
func waitBackground(t *testing.T, e *env, dir string, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		r := e.jk(dir, "-O", "jsonl", "daemon", "status")
		var row struct {
			Background []json.RawMessage `json:"background"`
		}
		for _, l := range strings.Split(r.stdout, "\n") {
			if strings.Contains(l, `"daemon-status"`) {
				_ = json.Unmarshal([]byte(l), &row)
			}
		}
		if r.code == 0 && len(row.Background) == 0 {
			return
		}
		time.Sleep(time.Second)
	}
	t.Logf("background work still listed after %v", limit)
}

// graphStatus logs what jkd says of its graphs' memory (daemon status, graphs).
func graphStatus(t *testing.T, e *env, dir string) {
	r := e.jk(dir, "-O", "jsonl", "daemon", "status")
	for _, l := range strings.Split(r.stdout, "\n") {
		if strings.Contains(l, `"daemon-status"`) {
			var row struct {
				Graphs json.RawMessage `json:"graphs"`
			}
			_ = json.Unmarshal([]byte(l), &row)
			t.Logf("daemon status graphs: %s", row.Graphs)
		}
	}
}

// graphLog counts jkd's log lines about graphs loaded and unloaded so far.
func graphLog(t *testing.T, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "no log"
	}
	counts := map[string]int{}
	for _, l := range strings.Split(string(b), "\n") {
		var rec struct {
			Msg    string `json:"msg"`
			Reason string `json:"reason"`
		}
		if json.Unmarshal([]byte(l), &rec) != nil || !strings.HasPrefix(rec.Msg, "graph: ") {
			continue
		}
		switch {
		case strings.HasPrefix(rec.Msg, "graph: loaded"):
			counts["loads"]++
		case strings.HasPrefix(rec.Msg, "graph: unloaded"):
			counts["unloads "+cmpOr(rec.Reason, "?")]++
		case strings.HasPrefix(rec.Msg, "graph: a heavy refresh waits"):
			counts["waits"]++
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s %d", k, counts[k]))
	}
	if len(out) == 0 {
		return "graph log: none"
	}
	return "graph log: " + strings.Join(out, ", ")
}

// latencies is p50, p95 and max of walls.
func latencies(walls []time.Duration) string {
	if len(walls) == 0 {
		return "no answers"
	}
	s := slices.Clone(walls)
	slices.Sort(s)
	q := func(p float64) time.Duration { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return fmt.Sprintf("p50 %v p95 %v max %v", q(0.5).Round(time.Millisecond), q(0.95).Round(time.Millisecond), s[len(s)-1].Round(time.Millisecond))
}

// seriesSampler reads jkd's resident size at 5 Hz and keeps every sample.
type seriesSampler struct {
	stop, stopped chan struct{}
	samples       []int64
	peak, last    int64
}

func newSeriesSampler(pid func() int) *seriesSampler {
	s := &seriesSampler{stop: make(chan struct{}), stopped: make(chan struct{})}
	go func() {
		defer close(s.stopped)
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			if p := pid(); p > 0 {
				if rss := rssOf(p); rss > 0 {
					s.samples = append(s.samples, rss)
					s.peak, s.last = max(s.peak, rss), rss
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

func (s *seriesSampler) done() *seriesSampler {
	close(s.stop)
	<-s.stopped
	return s
}

func (s *seriesSampler) median() int64 {
	if len(s.samples) == 0 {
		return 0
	}
	c := slices.Clone(s.samples)
	slices.Sort(c)
	return c[len(c)/2]
}
