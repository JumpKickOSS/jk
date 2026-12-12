//go:build bench

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPortsBench is the scoreboard's core measurements in a form every platform runs, for
// scripts/remote-check.sh's bench stage on macOS and Windows hosts: jkd's resident set idle and at
// its peak, a cold build of a copy of this repository (fresh jk home, empty GOCACHE), a warm one
// (nothing changed) and one after a one-line edit, a graph question before and after the exact
// pass, and, with the Java pack assembled and a JDK 25+, a Java fixture's cold and warm builds.
// Each line it logs starts with "bench:"; e2e/BENCH.md records them per host.
//
//	JK_E2E_PORTSBENCH=1 go test -tags bench ./e2e -run TestPortsBench -v
func TestPortsBench(t *testing.T) {
	if os.Getenv("JK_E2E_PORTSBENCH") != "1" || os.Getenv(nestedEnv) != "" {
		t.Skip("set JK_E2E_PORTSBENCH=1")
	}
	alone(t) // one arm at a time: its peaks are the figures
	mib := func(b int64) string { return fmt.Sprintf("%d MiB", b>>20) }
	say := func(f string, a ...any) { t.Logf("bench: "+f, a...) }
	say("host %s/%s, %d CPUs, load %s", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), loadNow())

	t.Run("go", func(t *testing.T) {
		e := newEnv(t)
		e.vars = append(e.vars, nestedEnv+"=1") // as TestRepository: the copy's own e2e tests skip
		dir := copyRepo(t)
		build := func(what string) {
			t.Helper()
			s := sampleRSS(e.home)
			r := e.jk(dir, "build")
			peak := s.Peak()
			if r.code != 0 {
				t.Fatalf("%s: %s", what, r)
			}
			say("go %s build: %v, jkd peak %s, load %s", what, r.wall.Round(10*time.Millisecond), mib(peak), loadNow())
		}
		build("cold")
		time.Sleep(2 * time.Second)
		say("jkd idle after a build: %s", mib(daemonRSS(e.home)))
		build("warm")
		write(t, filepath.Join(dir, "internal", "cas", "ports_bench.go"), "package cas\n\nconst portsBench = 1\n")
		build("one-edit")

		const q = "Store.PutBytes"
		s := sampleRSS(e.home)
		r := e.jk(dir, "-O", "jsonl", "code", "usages", q)
		sum := summaryOf(t, r, "graph-usages")
		say("graph: first usages %s: %v, %d uses, tier %v", q, r.wall.Round(time.Millisecond), sitesOf(t, r.stdout, ""), sum["tier"])
		landed := waitExact(t, e, dir, 5*time.Minute)
		say("graph: exact pass landed %v after it; jkd peak %s", landed.Round(time.Millisecond), mib(s.Peak()))
		say("graph: usages after the pass, median of 7: %v", medianWall(t, e, dir, "code", "usages", q))
		time.Sleep(3 * time.Second)
		say("jkd settled with the graph: %s", mib(daemonRSS(e.home)))
	})

	t.Run("java", func(t *testing.T) {
		e := javaEnv(t)
		dir := fixture(t, "javatrio")
		s := sampleRSS(e.home)
		r := firstJavaBuild(t, e, dir, "build")
		if r.code != 0 {
			t.Fatalf("cold: %s", r)
		}
		say("java javatrio cold build (pack host and worker JVMs start): %v, jkd peak %s, load %s", r.wall.Round(10*time.Millisecond), mib(s.Peak()), loadNow())
		s = sampleRSS(e.home)
		r = e.jk(dir, "build")
		if r.code != 0 {
			t.Fatalf("warm: %s", r)
		}
		say("java javatrio warm build: %v, jkd peak %s", r.wall.Round(10*time.Millisecond), mib(s.Peak()))
		time.Sleep(2 * time.Second)
		say("jkd idle with the Java pack: %s", mib(daemonRSS(e.home)))
	})
}

// loadNow is the host's load as its OS says it: the 1-minute load average (Linux, macOS) or the
// processors' current load percentage (Windows).
func loadNow() string {
	switch runtime.GOOS {
	case "linux":
		if b, err := os.ReadFile("/proc/loadavg"); err == nil {
			return strings.Join(strings.Fields(string(b))[:3], " ")
		}
	case "darwin":
		if out, err := exec.Command("sysctl", "-n", "vm.loadavg").Output(); err == nil {
			return strings.Trim(strings.TrimSpace(string(out)), "{} ")
		}
	case "windows":
		if out, err := exec.Command("powershell", "-NoProfile", "-Command",
			"(Get-CimInstance Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average").Output(); err == nil {
			return "cpu " + strings.TrimSpace(string(out)) + "%"
		}
	}
	return "unknown"
}

// medianWall runs jk with args 7 times and returns the median client wall.
func medianWall(t *testing.T, e *env, dir string, args ...string) time.Duration {
	t.Helper()
	var walls []time.Duration
	for range 7 {
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		walls = append(walls, r.wall)
	}
	slices.Sort(walls)
	return walls[len(walls)/2].Round(100 * time.Microsecond)
}

// rssSampler records the daemon's resident set while it runs (Linux: /proc; elsewhere nothing).
type rssSampler struct {
	home string
	stop chan struct{}
	done sync.WaitGroup
	mu   sync.Mutex
	peak int64
}

func sampleRSS(home string) *rssSampler {
	s := &rssSampler{home: home, stop: make(chan struct{})}
	s.done.Add(1)
	go func() {
		defer s.done.Done()
		tk := time.NewTicker(50 * time.Millisecond)
		defer tk.Stop()
		for {
			if v := daemonRSS(home); v > 0 {
				s.mu.Lock()
				s.peak = max(s.peak, v)
				s.mu.Unlock()
			}
			select {
			case <-s.stop:
				return
			case <-tk.C:
			}
		}
	}()
	return s
}

// Peak stops the sampler and returns the largest resident set seen, in bytes.
func (s *rssSampler) Peak() int64 {
	close(s.stop)
	s.done.Wait()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.peak
}
