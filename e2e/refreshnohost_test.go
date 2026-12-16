package e2e

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// projectInfo is jkd's project/info for one member of the workspace at dir, as its JSON.
func (e *env) projectInfo(dir, member string) string {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, _, err := transport.Dial(ctx, transport.DialOptions{Home: e.home, Purpose: protocol.PurposeConnect, Version: "0.0.0-dev"})
	if err != nil {
		e.t.Fatal(err)
	}
	defer conn.Close()
	var info protocol.ProjectInfo
	if err := conn.Call(ctx, "project/info", protocol.ProjectInfoParams{Dir: dir, Member: member}, &info); err != nil {
		e.t.Fatal(err)
	}
	b, err := json.Marshal(info)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(b)
}

// hostWatch records every Java pack host pid jkd lists while it runs (a host idles out after
// 1.5 s here, so a 100 ms poll sees any that starts).
type hostWatch struct {
	stop chan struct{}
	done sync.WaitGroup
	mu   sync.Mutex
	pids []int
}

func watchHosts(e *env) *hostWatch {
	w := &hostWatch{stop: make(chan struct{})}
	w.done.Add(1)
	go func() {
		defer w.done.Done()
		for {
			if pid := javaHostQuiet(e); pid != 0 {
				w.mu.Lock()
				w.pids = append(w.pids, pid)
				w.mu.Unlock()
			}
			select {
			case <-w.stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	return w
}

func (w *hostWatch) end() []int {
	close(w.stop)
	w.done.Wait()
	return w.pids
}

// After a build, refreshing AGENTS.md and answering project/info start no Java pack host for
// what the workspace and the plan cache already know (JK-XHNTM: in a group root the refresh after
// every build job was 29-30 of the second build's 33-34 host starts): project/info answered from
// the plan cache is byte-identical to the live host's answer, and a no-op build after the host
// idled out, with its AGENTS.md refresh, starts none. Nor does the job's warm-up of the pack's
// JDK catalog, which offline here is never written, so it is stale at every build: it waits for
// a call the plan makes to the host, and a plan from the plan cache makes none (a JVM began to
// start for it and the job's end stopped it; under load it finished first and was seen).
func TestJavaRefreshAndInfoStartNoHost(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_HOST_IDLE_MS=1500", "JK_PLAN_CACHE_DEBUG=1")
	// Two homes of one JDK version (CI's runner: setup-java's, named by JAVA_HOME, and
	// /usr/lib/jvm's): the client's JAVA_HOME names one only that variable finds, the newest, beside
	// the one discovery finds. project/info and the refresh carry no job's environment, yet reach
	// the identity the builds' host ran on. (Linked files: not on Windows.)
	if runtime.GOOS != "windows" {
		clientJDK(t, e)
	}
	dir := fixture(t, "javatrio")
	guide := filepath.Join(dir, agents.GuideFile)
	write(t, guide, "# trio\n\n"+agents.Begin+"\n"+agents.End+"\n")
	build := []string{"-O", "jsonl", "build", "-S"}
	ended := len(refreshesEnded(t, e))
	if r := firstJavaBuild(t, e, dir, build...); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if r := e.jk(dir, build...); r.code != 0 { // the lock was written by the first: now frozen
		t.Fatalf("second build: %s", r)
	}
	// The refresh after the builds wrote the Java pack's lines into the section.
	if got := waitRefreshes(t, e, ended+2)[ended:]; strings.Join(got, ", ") != "updated, unchanged" {
		t.Fatalf("the refreshes after the two builds ended %q, want updated then unchanged", got)
	}
	if b, _ := os.ReadFile(guide); !strings.Contains(string(b), "## JumpKick") {
		t.Fatalf("AGENTS.md was not refreshed:\n%s", b)
	}

	waitHostGone(t, e)
	// The section emptied, so the refresh after the no-op build writes it again: its end shows.
	write(t, guide, "# trio\n\n"+agents.Begin+"\n"+agents.End+"\n")
	w := watchHosts(e)
	cached := e.projectInfo(dir, "lib")
	ended = len(refreshesEnded(t, e))
	if r := e.jk(dir, build...); r.code != 0 {
		t.Fatalf("no-op build: %s", r)
	}
	// The refresh runs after the job. A host it started outlives it (it idles out after 1.5 s), so
	// once its log line is written the host is still in jkd's status.
	if got := waitRefreshes(t, e, ended+1)[ended]; got != "updated" {
		t.Fatalf("the refresh after the no-op build ended %q, want updated", got)
	}
	pids := w.end()
	if pid := javaHostQuiet(e); pid != 0 {
		pids = append(pids, pid)
	}
	if len(pids) != 0 {
		t.Fatalf("project/info or the no-op build and its AGENTS.md refresh started a host (pids %v); jkd's plan cache said:\n%s", pids, planCacheLog(e))
	}

	// The live answer: a comment in lib's manifest moves its stamp, not its tables, so the cached
	// read is not reused and the host is started and asked.
	man := filepath.Join(dir, "lib", "jk.toml")
	m, _ := os.ReadFile(man)
	write(t, man, string(m)+"\n# a comment the parsed tables do not show\n")
	w = watchHosts(e)
	live := e.projectInfo(dir, "lib")
	if pids := w.end(); len(pids) == 0 && javaHost(e.daemonStatus()) == nil {
		t.Fatalf("project/info after a manifest edit did not ask the host; jkd's plan cache said:\n%s", planCacheLog(e))
	}
	if cached != live {
		t.Fatalf("project/info from the plan cache differs from the host's:\n%s\n%s", cached, live)
	}
}

// refreshesEnded is what each AGENTS.md refresh after a build job did, in order, as the lines
// that end them in jkd's log say (the message internal/front logs; named here so the suite does
// not link the dashboard for one string).
func refreshesEnded(t *testing.T, e *env) []string {
	t.Helper()
	b, err := os.ReadFile(transport.Paths(e.home).Log)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var out []string
	for l := range strings.Lines(string(b)) {
		var line struct{ Msg, Result string }
		if json.Unmarshal([]byte(l), &line) == nil && line.Msg == "AGENTS.md refresh ended" {
			out = append(out, line.Result)
		}
	}
	return out
}

// waitRefreshes waits until jkd's log has ended n AGENTS.md refreshes and returns what each did.
// Two minutes bound the wait, for a refresh that never ends.
func waitRefreshes(t *testing.T, e *env, n int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		got := refreshesEnded(t, e)
		if len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("jkd's log ended %d AGENTS.md refreshes (%q), want %d", len(got), got, n)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
