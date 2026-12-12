//go:build bench

package e2e

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// TestNodeTSGraphBench measures the graph's exact tier for a TypeScript project (the TypeScript
// host's facts) against tsserver on the same project and the same Node, the arms alternated in
// each round:
//
//   - jk: a fresh daemon builds (the host's cold check), then the first question's wall to an
//     answer every site of which is bound with no pass pending (the first round with no graph on
//     disk, the others with the one the last daemon kept); a body edit, the build, and the
//     wall from the build's end to the exact answer again; a rename and its reverse (jk code
//     rename, each proven by the host's check); the host's resident size; jkd's own peak and time
//     over 200 MiB across the round, and its idle with the graph loaded (held to the graph budgets
//     of e2e/perf-budgets.toml under the metric prefix ts-graph, which has no budgets of its own:
//     the bench reports the figures beside the Java graph's); the host's resident size then, at
//     rest.
//   - tsserver: the project's own tsserver.js, its first references (the project's load
//     included), references again, a rename, and references after the same body edit (reload).
//
// Opt-in: JK_E2E_TSGRAPHBENCH names a project prepared as TestNodeTSHostBench's (package.json's
// only script `typecheck: tsc --noEmit`, its lock installing offline from
// JK_E2E_TSGRAPHBENCH_NPMCACHE; e2e/BENCH.md says how ky and typeorm were prepared).
// JK_E2E_TSGRAPHBENCH_SYMBOL is the address asked and renamed, JK_E2E_TSGRAPHBENCH_TO its new
// name, JK_E2E_TSGRAPHBENCH_AT its declaration's file:line:column for tsserver,
// JK_E2E_TSGRAPHBENCH_EDIT a file:line after which a statement is inserted (a line in a function
// body); JK_E2E_TSGRAPHBENCH_ROUNDS (default 3). Linux only: resident sizes are /proc's.
func TestNodeTSGraphBench(t *testing.T) {
	src := os.Getenv("JK_E2E_TSGRAPHBENCH")
	if src == "" {
		t.Skip("opt-in: JK_E2E_TSGRAPHBENCH names a prepared project (e2e/BENCH.md)")
	}
	needNode(t)
	symbol, to := os.Getenv("JK_E2E_TSGRAPHBENCH_SYMBOL"), os.Getenv("JK_E2E_TSGRAPHBENCH_TO")
	at, editAt := os.Getenv("JK_E2E_TSGRAPHBENCH_AT"), os.Getenv("JK_E2E_TSGRAPHBENCH_EDIT")
	if symbol == "" || to == "" || at == "" || editAt == "" {
		t.Fatal("JK_E2E_TSGRAPHBENCH_SYMBOL, _TO, _AT and _EDIT are all needed")
	}
	rounds, _ := strconv.Atoi(cmp.Or(os.Getenv("JK_E2E_TSGRAPHBENCH_ROUNDS"), "3"))

	e := newEnv(t)
	cache := filepath.Join(t.TempDir(), "npm-cache")
	copyTree(t, os.Getenv("JK_E2E_TSGRAPHBENCH_NPMCACHE"), cache)
	e.vars = append(e.vars, "npm_config_cache="+cache, "npm_config_offline=true")
	dir := filepath.Join(t.TempDir(), filepath.Base(src))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range topNames(t, src) {
		if name != "node_modules" && name != ".git" {
			copyTree(t, filepath.Join(src, name), filepath.Join(dir, name))
		}
	}
	if r := e.jk(dir, "build"); r.code != 0 { // installs node_modules
		t.Fatalf("the first build: %s", r)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	atFile, atLine, atCol := splitAt(t, at)
	editFile, editLine, _ := splitAt(t, editAt+":0")
	n := 0
	bodyEdit := func() {
		n++
		insertAfter(t, filepath.Join(dir, filepath.FromSlash(editFile)), editLine, fmt.Sprintf("\tvoid %d;", n))
	}
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }

	var s benchSamples
	recorded := map[string]float64{}
	for round := range rounds {
		// jk: a fresh daemon, so a fresh host and a graph read from its cache on disk.
		e.stopDaemon()
		bodyEdit()
		r := e.jk(dir, "build")
		if r.code != 0 {
			t.Fatalf("cold build: %s", r)
		}
		s.add("jk cold: build wall", r.wall.Seconds())
		mem := sampleJkdMem(root)
		// Round 1 has no graph on disk; later rounds' new daemon reads the syntactic fragments it
		// kept, and its fresh host runs the exact pass again.
		how := "a new daemon, the graph on disk"
		if round == 0 {
			how = "no graph on disk"
		}
		first, exact := e.tsGraphExactAnswer(t, dir, symbol)
		s.add("jk: first answer, any tier ("+how+")", first)
		s.add("jk: first exact answer ("+how+")", exact)
		hostPID := e.tsBenchHostPID(t)
		s.add("jk: host RSS after the facts (MiB)", procMiB(t, hostPID, "VmRSS"))

		bodyEdit()
		if r = e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build after a body edit: %s", r)
		}
		s.add("jk warm: build wall after a body edit", r.wall.Seconds())
		_, exact = e.tsGraphExactAnswer(t, dir, symbol)
		s.add("jk: exact answer after the build", exact)

		for _, step := range [][2]string{{symbol, to}, {renamed(symbol, to), lastName(symbol)}} {
			r = e.jk(dir, "code", "rename", step[0], step[1], "--no-check")
			if r.code != 0 || !strings.Contains(r.stdout, "Checked by JumpKick") {
				t.Fatalf("rename %s to %s: %s", step[0], step[1], r)
			}
			s.add("jk: rename wall (proven)", r.wall.Seconds())
		}
		s.add("jk: host peak RSS (MiB)", procMiB(t, hostPID, "VmHWM"))
		t.Log(mem.done(t, "ts-graph", recorded))
		s.add("jkd: peak (MiB)", recorded["ts-graph.jkd-peak"])
		s.add("jkd: over 200 MiB (s)", recorded["ts-graph.jkd-over-200"])
		t.Log(jkdIdle(t, root, "ts-graph", time.Now(), 20*time.Second, 20*time.Second, recorded))
		s.add("jkd: idle with the graph loaded (MiB)", recorded["ts-graph.jkd-idle"])
		s.add("jk: host RSS at rest, 20-40 s after the round (MiB)", procMiB(t, hostPID, "VmRSS"))

		// tsserver on the same Node and project.
		ts := startTSServer(t, dir, node)
		file := filepath.Join(dir, filepath.FromSlash(atFile))
		ts.request(t, "open", map[string]any{"file": file})
		pos := map[string]any{"file": file, "line": atLine, "offset": atCol}
		w, refs := ts.timed(t, "references", pos)
		s.add("tsserver: first references (project load)", w)
		w, _ = ts.timed(t, "references", pos)
		s.add("tsserver: references, warm", w)
		w, ren := ts.timed(t, "rename", pos)
		s.add("tsserver: rename locations, warm", w)
		bodyEdit()
		ef := filepath.Join(dir, filepath.FromSlash(editFile))
		ts.request(t, "reload", map[string]any{"file": ef, "tmpfile": ef})
		w, _ = ts.timed(t, "references", pos)
		s.add("tsserver: references after a body edit", w)
		s.add("tsserver: RSS (MiB)", procMiB(t, ts.cmd.Process.Pid, "VmRSS"))
		s.add("tsserver: peak RSS (MiB)", procMiB(t, ts.cmd.Process.Pid, "VmHWM"))
		ts.stop()
		t.Logf("round %d done: tsserver found %d references, %d rename locations", round+1, countRefs(refs), countLocs(ren))
	}
	s.log(t)
	b, _ := os.ReadFile(transport.Paths(e.home).Log)
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.Index(line, "tshost: "); i >= 0 && (strings.Contains(line, "extract") || strings.Contains(line, "check ")) {
			t.Log(line[i : i+strings.Index(line[i:], `"`)])
		}
		if strings.Contains(line, `"graph: exact pass"`) {
			t.Log(line)
		}
	}
}

// tsGraphExactAnswer asks usages of symbol until every site is bound and no pass is pending: the
// first answer's wall and the wall to the exact one, in seconds.
func (e *env) tsGraphExactAnswer(t *testing.T, dir, symbol string) (first, exact float64) {
	t.Helper()
	t0 := time.Now()
	for deadline := t0.Add(5 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		r := e.jk(dir, "-O", "jsonl", "code", "usages", symbol)
		if first == 0 {
			first = r.wall.Seconds()
		}
		recs := events(t, r.stdout)
		sites, bound := 0, 0
		var sum map[string]any
		for _, rec := range recs {
			switch rec["type"] {
			case "graph-site":
				sites++
				if rec["grade"] == "bound" {
					bound++
				}
			case "graph-usages":
				sum = rec
			}
		}
		if sum != nil && sum["passes"] == nil && sites > 0 && bound == sites {
			return first, time.Since(t0).Seconds()
		}
		if time.Now().After(deadline) {
			t.Fatalf("no exact answer for %s in 5 minutes: %v\n%s", symbol, sum, e.jkdLogTail())
		}
	}
}

func splitAt(t *testing.T, s string) (string, int, int) {
	t.Helper()
	parts := strings.Split(s, ":")
	if len(parts) < 3 {
		t.Fatalf("%q is not file:line:column", s)
	}
	line, err1 := strconv.Atoi(parts[len(parts)-2])
	col, err2 := strconv.Atoi(parts[len(parts)-1])
	if err1 != nil || err2 != nil {
		t.Fatalf("%q is not file:line:column", s)
	}
	return strings.Join(parts[:len(parts)-2], ":"), line, col
}

// insertAfter inserts text as a line after line n of file fn.
func insertAfter(t *testing.T, fn string, n int, text string) {
	t.Helper()
	b, err := os.ReadFile(fn)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(b), "\n")
	if n > len(lines) {
		t.Fatalf("%s has %d lines", fn, len(lines))
	}
	out := strings.Join(lines[:n], "") + text + "\n" + strings.Join(lines[n:], "")
	if err := os.WriteFile(fn, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
}

// lastName is an address's last name; renamed is the address with it replaced by to.
func lastName(address string) string {
	return address[strings.LastIndexAny(address, ".#")+1:]
}

func renamed(address, to string) string {
	return address[:strings.LastIndexAny(address, ".#")+1] + to
}

// tsServer is a tsserver process spoken to over its stdio protocol.
type tsServer struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	seq   int
	mu    sync.Mutex
	resps map[int]chan map[string]any
}

func startTSServer(t *testing.T, dir, node string) *tsServer {
	t.Helper()
	cmd := exec.Command(node, filepath.Join(dir, "node_modules", "typescript", "lib", "tsserver.js"),
		"--disableAutomaticTypingAcquisition", "--suppressDiagnosticEvents")
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &tsServer{cmd: cmd, in: in, resps: map[int]chan map[string]any{}}
	go s.read(bufio.NewReader(out))
	return s
}

// read takes the server's Content-Length frames and hands each response to its request.
func (s *tsServer) read(r *bufio.Reader) {
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "Content-Length: ")
		if !ok {
			continue
		}
		size, _ := strconv.Atoi(v)
		if _, err := r.ReadString('\n'); err != nil { // the blank line
			return
		}
		body := make([]byte, size)
		if _, err := io.ReadFull(r, body); err != nil {
			return
		}
		var m map[string]any
		if json.Unmarshal(body, &m) != nil || m["type"] != "response" {
			continue
		}
		seq := int(m["request_seq"].(float64))
		s.mu.Lock()
		ch := s.resps[seq]
		s.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

// request sends a command and waits for its response (none for open and reload's notices).
func (s *tsServer) request(t *testing.T, command string, args map[string]any) map[string]any {
	t.Helper()
	s.seq++
	ch := make(chan map[string]any, 1)
	s.mu.Lock()
	s.resps[s.seq] = ch
	s.mu.Unlock()
	b, _ := json.Marshal(map[string]any{"seq": s.seq, "type": "request", "command": command, "arguments": args})
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		t.Fatal(err)
	}
	if command == "open" {
		return nil // open answers nothing
	}
	select {
	case m := <-ch:
		if m["success"] != true {
			t.Fatalf("tsserver %s: %v", command, m["message"])
		}
		return m
	case <-time.After(5 * time.Minute):
		t.Fatalf("tsserver %s: no response in 5 minutes", command)
		return nil
	}
}

func (s *tsServer) timed(t *testing.T, command string, args map[string]any) (float64, map[string]any) {
	t.Helper()
	t0 := time.Now()
	m := s.request(t, command, args)
	return time.Since(t0).Seconds(), m
}

func (s *tsServer) stop() {
	_ = s.in.Close()
	_ = s.cmd.Process.Kill()
	_ = s.cmd.Wait()
}

func countRefs(m map[string]any) int {
	body, _ := m["body"].(map[string]any)
	refs, _ := body["refs"].([]any)
	return len(refs)
}

func countLocs(m map[string]any) int {
	body, _ := m["body"].(map[string]any)
	locs, _ := body["locs"].([]any)
	n := 0
	for _, l := range locs {
		if lm, ok := l.(map[string]any); ok {
			spans, _ := lm["locs"].([]any)
			n += len(spans)
		}
	}
	return n
}
