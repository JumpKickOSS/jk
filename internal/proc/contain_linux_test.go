package proc

import (
	"context"
	"os"
	"strconv"
	"strings"
	"testing"
)

// On the real host: a contained child gets the raised OOM score and this process does not.
func TestAContainedChildGetsTheRaisedOOMScoreAndThisProcessDoesNot(t *testing.T) {
	t.Parallel()
	read := func(pid int) string {
		b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/oom_score_adj")
		if err != nil {
			t.Skip("no oom_score_adj here:", err)
		}
		return strings.TrimSpace(string(b))
	}
	mine := read(os.Getpid())
	// Score only: nothing on the host's cgroup tree is touched.
	c := &Containment{root: "/", linux: true, mode: ContainScoreOnly, max: -1, alive: ProcessAlive, log: func(string) {}, children: map[int]*containChild{}}
	argv, env := helper("sleep")
	ready := make(chan struct{}, 1)
	p, err := Start(context.Background(), Spec{
		Argv: argv, Env: env,
		OnStart: func(pid int) { c.Contain(pid, GiB, "sleeper") },
		Stdout:  func(string) { ready <- struct{}{} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Kill()
	<-ready
	if got := read(p.PID()); got != "800" {
		t.Errorf("child oom_score_adj %q", got)
	}
	if got := read(os.Getpid()); got != mine {
		t.Errorf("this process's score changed to %q", got)
	}
}

func TestLiveRSSReadsAProcessTree(t *testing.T) {
	t.Parallel()
	rss, err := LiveRSS{}.TreeRSS(os.Getpid())
	if err != nil || rss <= 0 {
		t.Fatalf("rss %d, err %v", rss, err)
	}
	if _, err := (LiveRSS{}).TreeRSS(1 << 30); err == nil {
		t.Error("a missing pid read")
	}
	if m := ReadHostMemory(); m.Total <= 0 || m.Available <= 0 || m.Available > m.Total {
		t.Errorf("host memory %+v", m)
	}
	if _, ok := ProcessStart(os.Getpid()); !ok {
		t.Error("no start instant for this process")
	}
}
