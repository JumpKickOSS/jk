//go:build !windows

package proc

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// collector gathers lines from several goroutines.
type collector struct {
	mu    sync.Mutex
	lines []string
	seen  chan string
}

func newCollector() *collector { return &collector{seen: make(chan string, 64)} }

func (c *collector) add(line string) {
	c.mu.Lock()
	c.lines = append(c.lines, line)
	c.mu.Unlock()
	select {
	case c.seen <- line:
	default:
	}
}

func (c *collector) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.lines)
}

func (c *collector) await(t *testing.T, want string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case l := <-c.seen:
			if l == want {
				return
			}
		case <-deadline:
			t.Fatalf("never saw %q; saw %q", want, c.all())
		}
	}
}

func TestRunCapturesLinesAndExit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		helper     string
		args       []string
		exit       string
		merge      bool
		wantOut    []string
		wantErr    []string
		wantCode   int
		wantSucces bool
	}{
		{name: "stdout and stderr apart", helper: "echo", args: []string{"a", "b", "--", "e"},
			wantOut: []string{"a", "b"}, wantErr: []string{"e"}, wantSucces: true},
		{name: "merged", helper: "echo", args: []string{"a", "--", "e"}, merge: true,
			wantOut: []string{"a", "e"}, wantSucces: true},
		{name: "non-zero exit", helper: "echo", args: []string{"x"}, exit: "7",
			wantOut: []string{"x"}, wantCode: 7},
		{name: "crlf and an unterminated last line", helper: "partial",
			wantOut: []string{"first", "no newline at end"}, wantSucces: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argv, env := helper(tt.helper, tt.args...)
			if tt.exit != "" {
				env = append(env, "HELPER_EXIT="+tt.exit)
			}
			out, errs := newCollector(), newCollector()
			spec := Spec{Argv: argv, Env: env, Stdout: out.add, Label: "helper", MergeOutput: tt.merge}
			if !tt.merge {
				spec.Stderr = errs.add
			}
			e, err := Run(context.Background(), spec)
			if err != nil {
				t.Fatal(err)
			}
			got := out.all()
			if tt.merge {
				slices.Sort(got)
			}
			if !slices.Equal(got, tt.wantOut) {
				t.Errorf("stdout %q, want %q", got, tt.wantOut)
			}
			if !tt.merge && !slices.Equal(errs.all(), tt.wantErr) {
				t.Errorf("stderr %q, want %q", errs.all(), tt.wantErr)
			}
			if e.Code != tt.wantCode || e.Success() != tt.wantSucces {
				t.Errorf("exit %+v, want code %d success %v", e, tt.wantCode, tt.wantSucces)
			}
			if e.PID <= 0 || e.Wall <= 0 {
				t.Errorf("exit lacks pid or wall: %+v", e)
			}
		})
	}
}

func TestLongLineArrivesInPieces(t *testing.T) {
	t.Parallel()
	argv, env := helper("longline", "2500")
	out := newCollector()
	if _, err := Run(context.Background(), Spec{Argv: argv, Env: env, Stdout: out.add, MaxLine: 1000}); err != nil {
		t.Fatal(err)
	}
	got := out.all()
	if len(got) != 4 || len(got[0]) != 1000 || len(got[1]) != 1000 || len(got[2]) != 500 || got[3] != "after" {
		lens := []int{}
		for _, l := range got {
			lens = append(lens, len(l))
		}
		t.Fatalf("pieces %v", lens)
	}
}

func TestStdinIsClosedUnlessGiven(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stdin string
		want  []string
	}{
		{name: "closed", want: []string{"eof after 0"}},
		{name: "given", stdin: "one\ntwo\n", want: []string{"got one", "got two", "eof after 2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argv, env := helper("stdin")
			out := newCollector()
			spec := Spec{Argv: argv, Env: env, Stdout: out.add}
			if tt.stdin != "" {
				spec.Stdin = strings.NewReader(tt.stdin)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if _, err := Run(ctx, spec); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(out.all(), tt.want) {
				t.Fatalf("got %q, want %q", out.all(), tt.want)
			}
		})
	}
}

func TestCancelStopsSoftlyThenKills(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		helper     string
		wantCode   int
		wantSignal string
		wantOut    []string
		grace      time.Duration // room to answer for the one that does, the wait for the one that does not
	}{
		{name: "a child that answers the soft signal exits on its own terms", helper: "trap",
			wantCode: 3, wantOut: []string{"ready", "bye"}, grace: 200 * time.Millisecond},
		{name: "a child that ignores it is killed after the grace", helper: "deaf",
			wantCode: -1, wantSignal: "killed", wantOut: []string{"ready"}, grace: 50 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			argv, env := helper(tt.helper)
			out := newCollector()
			ctx, cancel := context.WithCancel(context.Background())
			p, err := Start(ctx, Spec{Argv: argv, Env: env, Stdout: out.add, StopGrace: tt.grace})
			if err != nil {
				t.Fatal(err)
			}
			out.await(t, "ready")
			cancel()
			e, err := p.Wait()
			if err != nil {
				t.Fatal(err)
			}
			if e.Code != tt.wantCode || e.Signal != tt.wantSignal || e.Reason != StopCancelled {
				t.Errorf("exit %+v", e)
			}
			if !slices.Equal(out.all(), tt.wantOut) {
				t.Errorf("out %q, want %q", out.all(), tt.wantOut)
			}
		})
	}
}

func TestIdleTimeoutKillsASilentChild(t *testing.T) {
	t.Parallel()
	argv, env := helper("quiet")
	e, err := Run(context.Background(), Spec{Argv: argv, Env: env, Stdout: func(string) {}, IdleTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if e.Reason != StopIdle || e.Signal != "killed" {
		t.Fatalf("exit %+v", e)
	}
	if !strings.Contains(e.String(), "writing nothing") {
		t.Errorf("message %q", e.String())
	}
}

// A grandchild that holds the output open after its parent exits is stopped, and the wait does
// not last as long as the grandchild would.
func TestStragglersAreStoppedWhenTheChildExits(t *testing.T) {
	t.Parallel()
	argv, env := helper("orphan")
	out := newCollector()
	start := time.Now()
	e, err := Run(context.Background(), Spec{Argv: argv, Env: env, Stdout: out.add, DrainGrace: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if e.Code != 0 {
		t.Fatalf("exit %+v", e)
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("waited %v for an orphan", time.Since(start))
	}
	var grandchild int
	for _, l := range out.all() {
		if m := regexp.MustCompile(`^grandchild (\d+)$`).FindStringSubmatch(l); m != nil {
			grandchild, _ = strconv.Atoi(m[1])
		}
	}
	if grandchild == 0 {
		t.Fatalf("no grandchild line in %q", out.all())
	}
	deadline := time.Now().Add(5 * time.Second)
	for ProcessAlive(grandchild) {
		if time.Now().After(deadline) {
			t.Fatalf("grandchild %d still runs", grandchild)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKeepDescendantsLeavesThemRunning(t *testing.T) {
	t.Parallel()
	argv, env := helper("orphan")
	out := newCollector()
	e, err := Run(context.Background(), Spec{Argv: argv, Env: env, Stdout: out.add, KeepDescendants: true, DrainGrace: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if !e.OutputAbandoned {
		t.Errorf("the grandchild holds stdout open, so the output should be abandoned: %+v", e)
	}
	var grandchild int
	for _, l := range out.all() {
		if rest, ok := strings.CutPrefix(l, "grandchild "); ok {
			grandchild, _ = strconv.Atoi(rest)
		}
	}
	if grandchild == 0 || !ProcessAlive(grandchild) {
		t.Fatalf("grandchild %d should still run", grandchild)
	}
	_ = killTree(grandchild)
}

func TestStopAndKill(t *testing.T) {
	t.Parallel()
	for _, hard := range []bool{false, true} {
		t.Run(map[bool]string{false: "stop", true: "kill"}[hard], func(t *testing.T) {
			argv, env := helper("sleep")
			out := newCollector()
			p, err := Start(context.Background(), Spec{Argv: argv, Env: env, Stdout: out.add})
			if err != nil {
				t.Fatal(err)
			}
			out.await(t, "ready")
			if hard {
				p.Kill()
			} else {
				p.Stop(time.Second)
			}
			e, _ := p.Wait()
			if e.Reason != StopRequested || e.Signal == "" {
				t.Fatalf("exit %+v", e)
			}
			if ProcessAlive(p.PID()) {
				t.Fatalf("pid %d still alive", p.PID())
			}
		})
	}
}

func TestPeakRSSAndOnStart(t *testing.T) {
	t.Parallel()
	argv, env := helper("alloc", "64")
	var started int
	e, err := Run(context.Background(), Spec{Argv: argv, Env: env, Stdout: func(string) {}, OnStart: func(pid int) { started = pid }})
	if err != nil {
		t.Fatal(err)
	}
	if started != e.PID {
		t.Errorf("OnStart saw pid %d, exit says %d", started, e.PID)
	}
	if e.PeakRSS < 64*MiB {
		t.Errorf("peak %d below the 64 MiB the child touched", e.PeakRSS)
	}
	if e.UserCPU+e.SysCPU <= 0 {
		t.Errorf("no CPU time recorded: %+v", e)
	}
}

func TestStartErrors(t *testing.T) {
	t.Parallel()
	if _, err := Start(context.Background(), Spec{}); err == nil {
		t.Error("empty argv started")
	}
	if _, err := Start(context.Background(), Spec{Argv: []string{"/nonexistent/program"}, Label: "ghost"}); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Errorf("missing program: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	argv, env := helper("sleep")
	if _, err := Start(ctx, Spec{Argv: argv, Env: env}); err == nil {
		t.Error("started under a cancelled context")
	}
}
