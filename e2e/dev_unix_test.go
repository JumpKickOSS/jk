//go:build unix

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// devSession is one `jk dev -O jsonl` under test: its events as they arrive.
type devSession struct {
	t    *testing.T
	cmd  *exec.Cmd
	mu   sync.Mutex
	evs  []map[string]any
	raw  strings.Builder
	done chan error
}

func startDev(t *testing.T, e *env, dir string, extraEnv ...string) *devSession {
	t.Helper()
	return startDevOf(t, e, dir, nil, extraEnv...)
}

func startDevOf(t *testing.T, e *env, dir string, args []string, extraEnv ...string) *devSession {
	t.Helper()
	cmd := exec.Command(filepath.Join(bin, exe("jk")), append([]string{"dev", "-O", "jsonl", "--debounce-ms", "100"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), extraEnv...)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	// A process group of its own, as a shell's background job: the interrupt below reaches jk only.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	s := &devSession{t: t, cmd: cmd, done: make(chan error, 1)}
	cmd.Stderr = &lockedWriter{mu: &s.mu, b: &s.raw}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	go func() {
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var m map[string]any
			s.mu.Lock()
			s.raw.WriteString(sc.Text() + "\n")
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				s.evs = append(s.evs, m)
			}
			s.mu.Unlock()
		}
		s.done <- cmd.Wait()
	}()
	return s
}

func (s *devSession) count(typ string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.evs {
		if e["type"] == typ {
			n++
		}
	}
	return n
}

func (s *devSession) waitFor(what string, cond func() bool) {
	s.t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.t.Fatalf("no %s:\n%s", what, s.raw.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pids are every pid the session named: app-started, sidecar-started, and the sidecar's child
// it printed ("child <pid>").
func (s *devSession) pids() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int
	for _, e := range s.evs {
		switch e["type"] {
		case "app-started", "sidecar-started":
			out = append(out, int(e["pid"].(float64)))
		case "sidecar-output":
			if l, _ := e["line"].(string); strings.HasPrefix(l, "child ") {
				n, _ := strconv.Atoi(strings.TrimPrefix(l, "child "))
				out = append(out, n)
			}
		}
	}
	return out
}

func (s *devSession) index(typ string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.evs {
		if e["type"] == typ {
			return i
		}
	}
	return -1
}

// nth is the index of the n-th event of typ (from 1), -1 when there are fewer.
func (s *devSession) nth(typ string, n int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.evs {
		if e["type"] == typ {
			if n--; n == 0 {
				return i
			}
		}
	}
	return -1
}

func (s *devSession) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.raw.String()
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// assertGone waits for every pid to be gone, logging when each went (counted from since, the
// moment the session was told to end), and fails naming the ones that are not, each with its
// state, parent and command line, and the tail of the daemon's log (then kills them, so nothing
// outlives the test).
func assertGone(t *testing.T, e *env, pids []int, since time.Time, log string) {
	t.Helper()
	// The session's own bound is the application's grace and then the sidecars' (3 s and 15 s)
	// before a kill; on a runner where a one-second link took twenty, five seconds was too few.
	deadline := time.Now().Add(time.Minute)
	gone := map[int]time.Duration{}
	for {
		var left []int
		for _, p := range pids {
			if _, ok := gone[p]; ok {
				continue
			}
			if alive(p) && !zombie(p) {
				left = append(left, p)
			} else {
				gone[p] = time.Since(since).Round(10 * time.Millisecond)
			}
		}
		if len(left) == 0 {
			t.Logf("every process gone: %v after the session was told to end", gone)
			return
		}
		if time.Now().After(deadline) {
			var b strings.Builder
			for _, p := range left {
				stat, _ := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p))
				cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", p))
				fmt.Fprintf(&b, "  pid %d alive %v after the end was asked: stat %q cmdline %q\n", p,
					time.Since(since).Round(time.Second), strings.TrimSpace(string(stat)), strings.ReplaceAll(string(cmdline), "\x00", " "))
			}
			diag := jkdDiagnostics(e.home) // before the kill: the sockets and goroutines as they are
			for _, p := range left {
				_ = syscall.Kill(p, syscall.SIGKILL)
			}
			jkd, _ := os.ReadFile(transport.Paths(e.home).Log)
			t.Fatalf("processes outlived the session: %v (gone: %v)\n%s%s\njkd log, last lines:\n%s\n%s", left, gone, b.String(), log, tail(string(jkd), 60), diag)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// zombie reports a process that has exited and waits for its parent (Linux /proc; elsewhere no).
func zombie(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	f := strings.Fields(string(b))
	return len(f) > 2 && f[2] == "Z"
}

func get(url string) string {
	c := &http.Client{Timeout: 2 * time.Second}
	r, err := c.Get(url)
	if err != nil {
		return "error: " + err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

// devFixture is the devapp fixture with its jk.toml naming port: a command sidecar (a shell that
// starts a child of its own and says so) held before the app by its readiness pattern, and the app
// ready when its URL answers.
func devFixture(t *testing.T, port int) string {
	dir := fixture(t, "devapp")
	write(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf(`name = "devapp"

[dev]
ready = "http://localhost:%d/"

[dev.sidecars]
db = { command = ["sh", "-c", "sleep 600 & echo child $!; sleep 0.3; echo db is listening; wait"], ready-pattern = "listening", run-before = true }
`, port))
	return dir
}

// TestDev: jk dev's sessions in one home and daemon, each subtest a session on a fresh copy of
// the devapp fixture with a port of its own. The daemon is spawned by the first with devDiagEnv,
// so a session that outlives its client is diagnosed (assertGone); the last stops the daemon.
func TestDev(t *testing.T) {
	e := newEnv(t)
	for _, c := range []struct {
		name string
		run  func(*testing.T, *env)
	}{
		{"restarts on edits and stops on Ctrl-C", devRestarts},
		{"port taken", devPortTaken},
		{"stops without its client", devStopsWithoutItsClient},
	} {
		t.Run(c.name, func(t *testing.T) { c.run(t, e.sub(t)) })
	}
}

// devRestarts runs jk dev on a Go program with a command sidecar: the sidecar is ready before the
// app starts, the app gets the caller's environment without jk's secrets, an edit is served after the
// rebuild, a broken edit leaves the app up, undoing the edits (a cache hit) serves the first
// version again, and Ctrl-C stops the app and the sidecar with its child (asserted by pid) and
// exits 130.
func devRestarts(t *testing.T, e *env) {
	port := freeTCPPort(t)
	dir := devFixture(t, port)
	url := fmt.Sprintf("http://127.0.0.1:%d/", port)
	s := startDev(t, e, dir, "PORT="+strconv.Itoa(port), "DEV_MARK=from-the-shell", "JK_REPO_CENTRAL_TOKEN=s3cret-value", devDiagEnv)
	s.waitFor("dev-ready", func() bool { return s.count("dev-ready") == 1 })
	if a, r := s.index("app-started"), s.index("sidecar-ready"); a < r || r < 0 {
		t.Fatalf("the app started (event %d) before the run-before sidecar was ready (event %d):\n%s", a, r, s.text())
	}
	if got := get(url); got != "hello v1 from-the-shell []\n" {
		t.Fatalf("GET %s = %q:\n%s", url, got, s.text())
	}
	main := filepath.Join(dir, "main.go")
	src := readFile(t, main)
	write(t, main, strings.Replace(src, "hello v1", "hello v2", 1))
	s.waitFor("the restart", func() bool { return s.count("dev-ready") == 2 })
	if got := get(url); got != "hello v2 from-the-shell []\n" {
		t.Fatalf("after the edit GET %s = %q:\n%s", url, got, s.text())
	}
	if s.count("app-exited") != 1 || s.count("app-started") != 2 || s.count("sidecar-started") != 1 {
		t.Fatalf("a restart restarts the app alone:\n%s", s.text())
	}
	write(t, main, strings.Replace(src, "const greeting = \"hello v1\"", "const greeting = \"hello v1\" +", 1))
	s.waitFor("the failed build", func() bool { return strings.Contains(s.text(), "the app keeps running") })
	if got := get(url); got != "hello v2 from-the-shell []\n" {
		t.Fatalf("after a broken edit GET %s = %q (the running app should stay up):\n%s", url, got, s.text())
	}
	// The edit undone: every step is a cache hit, and the outputs laid down are not the running
	// app's, so it restarts.
	write(t, main, src)
	s.waitFor("the restart after the undo", func() bool { return s.count("dev-ready") == 3 })
	if got := get(url); got != "hello v1 from-the-shell []\n" {
		t.Fatalf("after the undo GET %s = %q:\n%s", url, got, s.text())
	}
	pids := s.pids()
	if len(pids) != 5 { // the sidecar, its child, three apps
		t.Fatalf("pids %v:\n%s", pids, s.text())
	}
	asked := time.Now()
	if err := s.cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-s.done:
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 130 {
			t.Fatalf("jk dev ended with %v after Ctrl-C, want exit 130:\n%s", err, s.text())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("jk dev did not stop on Ctrl-C:\n%s", s.text())
	}
	assertGone(t, e, pids, asked, s.text())
	if strings.Contains(s.text(), "s3cret-value") {
		t.Fatal("jk's own secret reached the stream")
	}
}

// devStopsWithoutItsClient: a dev session ends with every process it started when its client goes
// away without a word (killed), and when jkd stops.
func devStopsWithoutItsClient(t *testing.T, e *env) {
	for _, how := range []string{"client killed", "jkd stopped"} {
		t.Run(how, func(t *testing.T) {
			e := e.sub(t)
			port := freeTCPPort(t)
			dir := devFixture(t, port)
			// devDiagEnv: jkd (spawned by TestDev's first session, or this one) serves its
			// goroutines, for assertGone's report.
			s := startDev(t, e, dir, "PORT="+strconv.Itoa(port), devDiagEnv)
			s.waitFor("dev-ready", func() bool { return s.count("dev-ready") == 1 })
			pids := s.pids()
			asked := time.Now()
			if how == "client killed" {
				_ = s.cmd.Process.Kill()
			} else {
				r := e.jk(dir, "daemon", "stop")
				if r.code != 0 {
					t.Fatalf("jk daemon stop: %s", r)
				}
			}
			select {
			case <-s.done:
			case <-time.After(30 * time.Second):
				t.Fatalf("jk dev did not end:\n%s", s.text())
			}
			t.Logf("jk dev ended %v after it was told to", time.Since(asked).Round(10*time.Millisecond))
			assertGone(t, e, pids, asked, s.text())
		})
	}
}

// TestDevRebuildsWhatTheProgramEmbeds: an edit to the page another member makes restarts the program
// that embeds it, selected by -m, with the new page; the session names that member as built into the
// program, and no member the program holds nothing of.
func TestDevRebuildsWhatTheProgramEmbeds(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := embedsWeb(t, "wait(time.Hour)")
	s := startDevOf(t, e, dir, []string{"-m", "cmd/show"})
	shown := func(page string) func() bool {
		return func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			for _, ev := range s.evs {
				if ev["type"] == "app-output" && ev["line"] == page {
					return true
				}
			}
			return false
		}
	}
	s.waitFor("first page", shown("<p>0</p>"))
	s.waitFor("ready", func() bool { return s.count("dev-ready") == 1 })
	writeFile(t, filepath.Join(dir, "web/index.html"), "<p>1</p>\n")
	s.waitFor("page after the edit", shown("<p>1</p>"))
	s.mu.Lock()
	raw := s.raw.String()
	s.mu.Unlock()
	if !strings.Contains(raw, "member web (the node pack) is served from the app's build") || strings.Contains(raw, "member other (") {
		t.Errorf("the session names the wrong members as the program's:\n%s", raw)
	}
	_ = s.cmd.Process.Signal(os.Interrupt)
	<-s.done
}

func init() {
	// jk dev of a Quarkus application: it answers, and an edit of the endpoint is served after a
	// restart.
	quarkusDev = func(t *testing.T, e *env, dir string) {
		port := freeTCPPort(t)
		url := fmt.Sprintf("http://127.0.0.1:%d/hello", port)
		s := startDev(t, e, dir, "QUARKUS_HTTP_PORT="+strconv.Itoa(port), "QUARKUS_HTTP_HOST=127.0.0.1")
		s.waitFor("dev-ready", func() bool { return s.count("dev-ready") == 1 })
		if got := get(url); got != "hello from jk" {
			t.Fatalf("GET %s = %q:\n%s", url, got, s.text())
		}
		src := filepath.Join(dir, "src/main/java/demo/HelloResource.java")
		write(t, src, strings.Replace(readFile(t, src), "hello from jk", "hello again", 1))
		s.waitFor("the restart", func() bool { return s.count("dev-ready") == 2 })
		if got := get(url); got != "hello again" {
			t.Fatalf("after the edit GET %s = %q:\n%s", url, got, s.text())
		}
		pids, asked := s.pids(), time.Now()
		if err := s.cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		<-s.done
		assertGone(t, e, pids, asked, s.text())
	}
}
