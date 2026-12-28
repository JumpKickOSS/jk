package pack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// extractDiag is the toy worker's answer line ("pid=… budget=…"), and what jkd said
// before it, a memory retry as info and a replay as a warning.
func extractDiag(t *testing.T, r protocol.ExtractResult) (info string, said []string) {
	t.Helper()
	for _, d := range r.Diagnostics {
		want := protocol.SeverityWarning
		switch d.Code {
		case CodeMemoryRetry:
			want = protocol.SeverityInfo
		case CodeWorkerReplay:
		default:
			info = d.Message
			continue
		}
		if d.Severity != want {
			t.Errorf("%s is a %s, want %s", d.Code, d.Severity, want)
		}
		said = append(said, d.Code+": "+d.Message)
	}
	return info, said
}

func field(line, key string) string {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			return v
		}
	}
	return ""
}

func (w *ws) extract(ctx context.Context, member string, files ...string) (protocol.ExtractResult, error) {
	return w.m.ExtractOnWorker(ctx, "toy", nil, protocol.ExtractParams{Root: w.cfg.WorkspaceRoot, Member: member, Files: files})
}

// A pack whose exact tier a pool answers (graph.worker) runs the pass on the pool's worker: the
// process the builds' executions use (one per workspace for a workspace-scoped pool), in the
// member's directory, warm for the next pass.
func TestExactPassRunsOnTheBuildsWorker(t *testing.T) {
	pools := NewPools()
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pools = pools }),
		withEnv("JK_TOY_GRAPH_WORKER=1", "JK_TOY_SCOPE=workspace"))
	if gw := w.m.GraphWorkerOf(context.Background(), "toy"); gw == nil || gw.Pool != "toyc" {
		t.Fatalf("graph worker: %+v", gw)
	}
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("build: %v", statuses(r))
	}
	if idle, busy := pools.Workers(); idle+busy != 1 {
		t.Fatalf("%d workers after the build, want 1", idle+busy)
	}
	var pids []string
	for i := range 2 {
		r, err := w.extract(context.Background(), "lib", "lib/src/a.txt")
		if err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
		info, warns := extractDiag(t, r)
		if len(warns) > 0 {
			t.Errorf("pass %d warned: %q", i, warns)
		}
		if got, want := field(info, "cwd"), filepath.Join(w.cfg.WorkspaceRoot, "lib"); got != want {
			t.Errorf("pass %d ran in %q, want the member's directory %q", i, got, want)
		}
		pids = append(pids, field(info, "pid"))
	}
	if idle, busy := pools.Workers(); idle+busy != 1 {
		t.Fatalf("%d workers after the passes, want the build's one", idle+busy)
	}
	if pids[0] == "" || pids[0] != pids[1] {
		t.Fatalf("passes ran in processes %q, want one warm process", pids)
	}
}

// A question asked of a workspace-scoped pool (a refactoring's proof) while the graph's pass holds
// the one slot its process was offered (a small machine's) waits for that slot: no second process
// starts, and the answer comes from the process that answered the pass, warm from it, as it would
// with the slot free (JK-F7AR6: a cold second TypeScript host said less than the warm one).
func TestExactAskDuringAPassWaitsForTheWorkspaceProcess(t *testing.T) {
	pools := NewPools()
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pools = pools }),
		withEnv("JK_TOY_GRAPH_WORKER=1", "JK_TOY_SCOPE=workspace", "JK_TOY_CONCURRENCY=1"))
	w.member("lib", "toy", `{}`, nil)
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	gate := filepath.Join(t.TempDir(), "gate")
	type answer struct {
		r   protocol.ExtractResult
		err error
	}
	pass, ask := make(chan answer, 1), make(chan answer, 1)
	go func() {
		r, err := w.extract(ctx, "lib", "hold:"+gate)
		pass <- answer{r, err}
	}()
	// The pass is running on the worker, holding its one slot.
	for !exists(gate + ".held") {
		select {
		case a := <-pass:
			t.Fatalf("the pass ended before its gate: %v", a.err)
		case <-ctx.Done():
			t.Fatal(hung("hold of the pass on its gate"))
		case <-time.After(time.Millisecond):
		}
	}
	go func() {
		r, err := w.extract(ctx, "lib", "lib/a")
		ask <- answer{r, err}
	}()
	// The question waits for the slot, then the pass goes on.
	for pools.Waiting() == 0 {
		select {
		case a := <-ask:
			info, _ := extractDiag(t, a.r)
			t.Fatalf("the question did not wait for the pass's process: answered %q (%v)", info, a.err)
		case <-ctx.Done():
			t.Fatal(hung("wait of the question for the pass's slot"))
		case <-time.After(time.Millisecond):
		}
	}
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	p, a := <-pass, <-ask
	if p.err != nil || a.err != nil {
		t.Fatalf("pass: %v; question: %v", p.err, a.err)
	}
	pi, _ := extractDiag(t, p.r)
	ai, _ := extractDiag(t, a.r)
	if field(pi, "pid") == "" || field(pi, "pid") != field(ai, "pid") || field(ai, "before") != "1" {
		t.Fatalf("pass answered %q, question %q: want the question from the pass's process, after it", pi, ai)
	}
	if idle, busy := pools.Workers(); idle+busy != 1 {
		t.Fatalf("%d workers, want the workspace's one", idle+busy)
	}
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// A worker the pass starts reserves the pack's estimate for the files asked (reserveBytes plus
// perFileBytes each) while nothing of the pool is remembered; its ceiling stays the pool's size.
func TestExactPassEstimateIsTheFirstReservation(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_GRAPH_WORKER=1"), withConfig(func(c *Config) {
		c.Logf = func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
		}
	}))
	w.member("lib", "toy", `{}`, nil)
	if _, err := w.extract(context.Background(), "lib", "lib/a", "lib/b", "lib/c"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	var started string
	for _, l := range lines {
		if strings.HasPrefix(l, "worker toy/toyc started") {
			started = l
		}
	}
	if want := "at 64 MiB, 20 MiB reserved"; !strings.Contains(started, want) {
		t.Fatalf("%q, want %q (8 MiB and 4 MiB for each of 3 files)", started, want)
	}
}

// A cancelled pass sends $/cancel and ends at once; the worker stays up for the next pass.
func TestCancelledExactPassKeepsTheWorker(t *testing.T) {
	pools := NewPools()
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pools = pools }), withEnv("JK_TOY_GRAPH_WORKER=1"))
	w.member("lib", "toy", `{}`, nil)
	first, err := w.extract(context.Background(), "lib", "lib/a")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	if _, err := w.extract(ctx, "lib", "sleep"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a cancelled pass: %v", err)
	}
	if d := time.Since(began); d > quick {
		t.Fatalf("the cancelled pass took %v", d)
	}
	again, err := w.extract(context.Background(), "lib", "lib/a")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := extractDiag(t, first)
	b, _ := extractDiag(t, again)
	if field(a, "pid") != field(b, "pid") {
		t.Fatalf("the worker was replaced after a cancel: %q then %q", a, b)
	}
}

// A pass that kills its worker by memory (as the pool declares) runs again on twice the ceiling,
// said in a warning, and the raised ceiling is remembered for the pool; any other death runs it
// once more on a fresh worker, said in a warning.
func TestExactPassDeathsAreRetried(t *testing.T) {
	t.Run("memory", func(t *testing.T) {
		book := &fakeBook{}
		w := newWS(t, []string{"toy"}, withEnv("JK_TOY_GRAPH_WORKER=1"), withConfig(func(c *Config) { c.Memory = book }))
		w.member("lib", "toy", `{}`, nil)
		r, err := w.extract(context.Background(), "lib", "needs:100")
		if err != nil {
			t.Fatal(err)
		}
		info, warns := extractDiag(t, r)
		want := "core:memory-retry: worker toy/toyc ran out of memory at 64 MiB running toy exact pass of lib; ran it again at 128 MiB (retry 1 of 3)"
		if len(warns) != 1 || warns[0] != want {
			t.Fatalf("warnings %q, want %q", warns, want)
		}
		if field(info, "budget") != "128" {
			t.Fatalf("answered by %q, want a 128 MiB worker", info)
		}
		if c := raisedCeiling(book.Recall("toy/toyc")); c != 128<<20 {
			t.Fatalf("remembered: %+v", book.Recall("toy/toyc"))
		}
	})
	t.Run("crash", func(t *testing.T) {
		w := newWS(t, nil, withEnv("JK_TOY_GRAPH_WORKER=1"))
		w.extra = append(w.extra, "JK_TOY_CRASH_ONCE="+filepath.Join(w.root, "crashed"))
		w.register("toy", 0)
		w.member("lib", "toy", `{}`, nil)
		r, err := w.extract(context.Background(), "lib", "crash-once")
		if err != nil {
			t.Fatal(err)
		}
		_, warns := extractDiag(t, r)
		if len(warns) != 1 || !strings.HasPrefix(warns[0], "core:worker-replay: worker toy/toyc ") || !strings.HasSuffix(warns[0], " while running the toy exact pass of lib; ran it again on a fresh worker") {
			t.Fatalf("warnings %q, want one replay", warns)
		}
	})
}

// A worker that cannot load the tool installed since it loaded its own answers so (retire): jkd ends
// it and a fresh one answers the pass, with nothing said of it.
func TestExactPassOnAReplacedTool(t *testing.T) {
	pools := NewPools()
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pools = pools }), withEnv("JK_TOY_GRAPH_WORKER=1"))
	w.member("lib", "toy", `{}`, nil)
	var pids []string
	for _, ask := range []string{"lib/a", "replaced", "lib/a"} {
		r, err := w.extract(context.Background(), "lib", ask)
		if err != nil {
			t.Fatalf("%s: %v", ask, err)
		}
		info, said := extractDiag(t, r)
		if len(said) > 0 {
			t.Errorf("%s: said %q", ask, said)
		}
		pids = append(pids, field(info, "pid"))
	}
	if pids[0] == "" || pids[1] == "" || pids[1] == pids[0] || pids[2] != pids[1] {
		t.Errorf("answered by processes %q: want another for the second, which stays", pids)
	}
	if idle, busy := pools.Workers(); idle+busy != 1 {
		t.Errorf("%d workers after the passes, want the fresh one alone", idle+busy)
	}
}

// An answer whose fragments together pass the framing's line bound (64 MiB; a project of about
// 6,500 files of ordinary density answers that, JK-1X0FS) arrives whole: the worker sends them in
// fragments events ahead of its result (packsdk), and jkd puts them first, in order.
func TestExactPassAnswerPastTheLineBound(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_GRAPH_WORKER=1"))
	w.member("lib", "toy", `{}`, nil)
	const n = 72 // fragments of 1 MiB: 72 MiB in all
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	r, err := w.extract(ctx, "lib", fmt.Sprintf("fragments:%d:1024", n))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Fragments) != n {
		t.Fatalf("%d fragments, want %d", len(r.Fragments), n)
	}
	for i, f := range r.Fragments {
		if want := fmt.Sprintf(`{"unit":"%d",`, i); !strings.HasPrefix(string(f), want) {
			t.Fatalf("fragment %d begins %.20q, want %q", i, f, want)
		}
	}
	if info, warns := extractDiag(t, r); info == "" || len(warns) > 0 {
		t.Errorf("the result's diagnostics: %q, warnings %q", info, warns)
	}
}

// A message longer than the framing's bound ends the pass at once with an error that says so, and
// is not run again on a fresh worker (it would write the same message). Before, the pieces the
// process reader cut it into were read as lines that are not JSON and the pass waited for ever.
func TestExactPassMessagePastTheLineBoundFails(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_GRAPH_WORKER=1"))
	w.member("lib", "toy", `{}`, nil)
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	_, err := w.extract(ctx, "lib", "fragments:1:66560") // one fragment of 65 MiB
	if err == nil || ctx.Err() != nil {
		t.Fatalf("a message past the bound: err %v, ctx %v", err, ctx.Err())
	}
	if msg := err.Error(); !strings.Contains(msg, "longer than the protocol's line bound (64 MiB)") || strings.Contains(msg, "fresh worker") {
		t.Fatalf("error %q", msg)
	}
}
