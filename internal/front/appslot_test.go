package front

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// TestHelperApp is no test: it is the app the tests below start. It records its pid in its
// directory, then serves a port ("serve"), only says it does ("say") or ends at once ("end").
func TestHelperApp(t *testing.T) {
	args := flag.Args()
	if len(args) != 2 {
		t.Skip("run by the tests of run start")
	}
	if err := os.WriteFile("pid-"+strconv.Itoa(os.Getpid()), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	switch args[0] {
	case "serve":
		l, err := net.Listen("tcp", "127.0.0.1:"+args[1])
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				if c, err := l.Accept(); err == nil {
					c.Close()
				}
			}
		}()
	case "end":
		return
	}
	fmt.Println("listening on port " + args[1])
	time.Sleep(time.Hour)
}

// helperApps are apps whose build is build (nil: at once) and whose program is TestHelperApp
// doing what.
func helperApps(t *testing.T, what func() string, port int, build func()) *apps {
	t.Helper()
	s := &apps{by: map[string]*appSlot{}, build: func(context.Context, tools.AppRequest, map[string]string) (*protocol.RunCommand, string, error) {
		if build != nil {
			build()
		}
		return &protocol.RunCommand{Program: "helper", Argv: []string{os.Args[0], "-test.run=^TestHelperApp$", "--", what(), strconv.Itoa(port)}}, "", nil
	}}
	t.Cleanup(s.stopAll)
	return s
}

func does(what string) func() string { return func() string { return what } }

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startedPIDs are the pids of every helper app started in dir.
func startedPIDs(t *testing.T, dir string) []int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "pid-*"))
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, f := range files {
		n, err := strconv.Atoi(strings.TrimPrefix(filepath.Base(f), "pid-"))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n)
	}
	return out
}

func alive(pids []int) (n int) {
	for _, p := range pids {
		if proc.ProcessAlive(p) {
			n++
		}
	}
	return n
}

// Two starts of one directory at once follow each other: the second stops what the first
// started, and what runs in the end is what stop and jkd's own end reach.
func TestTwoStartsLeaveOneApp(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	port := freePort(t)
	s := helperApps(t, does("serve"), port, func() { entered <- struct{}{}; <-release })
	dir := t.TempDir()
	type answer struct {
		text string
		bad  bool
		err  error
	}
	answers := make(chan answer, 2)
	for range 2 {
		go func() {
			text, bad, err := s.Run(context.Background(), tools.AppRequest{Action: "start", Dir: dir, Port: port})
			answers <- answer{text, bad, err}
		}()
	}
	<-entered
	release <- struct{}{}
	<-entered // the second builds only now
	release <- struct{}{}
	ready := 0
	for range 2 {
		a := <-answers
		if a.err != nil {
			t.Fatal(a.err)
		}
		if !a.bad {
			ready++
		}
	}
	if ready == 0 {
		t.Error("neither start was ready")
	}
	pids := startedPIDs(t, dir)
	if len(pids) == 0 || alive(pids) != 1 {
		t.Fatalf("%d of the %d apps started run, want 1", alive(pids), len(pids))
	}
	if text, _, err := s.Run(context.Background(), tools.AppRequest{Action: "stop", Dir: dir}); err != nil || !strings.HasPrefix(text, "stopped") {
		t.Fatalf("stop: %q, %v", text, err)
	}
	if n := alive(pids); n != 0 {
		t.Errorf("%d apps outlived their stop", n)
	}
}

// Two starts at once never build side by side: the first holds the directory's turn.
func TestAStartWaitsForTheOneBeforeIt(t *testing.T) {
	entered, release := make(chan struct{}, 2), make(chan struct{})
	s := helperApps(t, does("end"), 1, func() { entered <- struct{}{}; <-release })
	dir := t.TempDir()
	first := make(chan struct{})
	go func() {
		defer close(first)
		_, _, _ = s.Run(context.Background(), tools.AppRequest{Action: "start", Dir: dir})
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := s.Run(ctx, tools.AppRequest{Action: "start", Dir: dir}); !errors.Is(err, context.Canceled) {
		t.Errorf("a start beside another: %v", err)
	}
	if len(entered) != 0 {
		t.Error("it built beside the first")
	}
	close(release)
	<-first
}

// A build that ends after jkd began to stop starts nothing.
func TestNoAppStartsOnceJkdStops(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	s := helperApps(t, does("serve"), freePort(t), func() { close(entered); <-release })
	dir := t.TempDir()
	done := make(chan error, 1)
	go func() {
		_, _, err := s.Run(context.Background(), tools.AppRequest{Action: "start", Dir: dir, TimeoutS: 1})
		done <- err
	}()
	<-entered
	s.stopAll()
	close(release)
	if err := <-done; !errors.Is(err, errAppsClosed) {
		t.Errorf("start after the stop: %v", err)
	}
	if n := len(startedPIDs(t, dir)); n != 0 {
		t.Errorf("%d apps started after jkd began to stop", n)
	}
}

// The daemon does not stop for idleness under an app the run tool started; one that ended does
// not hold it.
func TestARunningAppHoldsTheDaemon(t *testing.T) {
	port := freePort(t)
	s := helperApps(t, does("serve"), port, nil)
	f := &Front{apps: s}
	dir := t.TempDir()
	if text, bad, err := s.Run(context.Background(), tools.AppRequest{Action: "start", Dir: dir, Port: port}); err != nil || bad {
		t.Fatalf("start: %q, %v", text, err)
	}
	if held := f.Holds(); len(held) != 1 || !strings.Contains(held[0], dir) {
		t.Errorf("held %q while the app runs", held)
	}
	s.mu.Lock()
	a := s.by[dir].app
	s.mu.Unlock()
	a.p.Kill()
	_, _ = a.p.Wait()
	if held := f.Holds(); len(held) != 0 {
		t.Errorf("held %q after the app ended", held)
	}
}

// An answer on the app's port is not the app's while the program that had the port before it
// still has it, whether the port was asked for or is the one the last run was found on.
func TestAnotherProgramsPortIsNotReady(t *testing.T) {
	port := freePort(t)
	what := "serve"
	s := helperApps(t, func() string { return what }, port, nil)
	defer s.stopAll() // before the temporary directories go: Windows removes none an app runs in
	start := func(r tools.AppRequest) (string, bool) {
		t.Helper()
		r.Action = "start"
		text, bad, err := s.Run(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		return text, bad
	}
	dir := t.TempDir()
	if text, bad := start(tools.AppRequest{Dir: dir}); bad || !strings.HasPrefix(text, "READY") {
		t.Fatalf("the app's own port: %s", text)
	}
	if _, _, err := s.Run(context.Background(), tools.AppRequest{Action: "stop", Dir: dir}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	what = "say"
	for name, r := range map[string]tools.AppRequest{
		"the port the last run was found on": {Dir: dir, TimeoutS: 1},
		"the port asked for":                 {Dir: t.TempDir(), Port: port, TimeoutS: 1},
	} {
		text, bad := start(r)
		if !bad || !strings.Contains(text, fmt.Sprintf("port %d is still held by", port)) {
			t.Errorf("%s: %s", name, text)
		}
	}
}
