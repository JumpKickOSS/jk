package daemon

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// A client that connects while the idle countdown's end asks what is held, or runs what runs at
// an idle boundary, keeps the daemon: it is not told that the daemon stops. So does a request
// that leaves no session behind (Touch).
func TestAClientThatComesAsTheIdleTimeEndsIsServed(t *testing.T) {
	for _, tc := range []struct {
		name string
		use  func(h *harness) *client // what comes meanwhile
	}{
		{"a session", func(h *harness) *client {
			c := h.dial()
			h.waitSessions(1)
			return c
		}},
		{"a request beside the socket", func(h *harness) *client { h.d.Touch(); return nil }},
	} {
		for _, at := range []string{"holds", "atIdle"} {
			t.Run(tc.name+" in "+at, func(t *testing.T) {
				clock := newFakeClock()
				var h *harness
				var c *client
				var once atomic.Bool
				come := func(where string) {
					if where == at && h != nil && once.CompareAndSwap(false, true) {
						c = tc.use(h)
					}
				}
				h = startDaemon(t, func(cfg *Config) {
					cfg.IdleTimeout = time.Hour
					cfg.afterFunc = clock.afterFunc
					cfg.Holds = func() []string { come("holds"); return nil }
					// It asks to stop, as after an update swapped in: only while nobody holds a session.
					cfg.AtIdle = func() bool { come("atIdle"); return c != nil }
				})
				// The first countdown's end.
				clock.nextArmed(t).fire()
				if h.d.Draining() {
					t.Fatal("the daemon stopped under a client that had just come")
				}
				if c != nil {
					call[protocol.StatusResult](t, c, "daemon/status", nil)
				}
			})
		}
	}
}

// stubborn answers no project/info until it is released, whatever its context says.
type stubborn struct{ asked, release chan struct{} }

func (s stubborn) ProjectInfo(context.Context, protocol.ProjectInfoParams) (protocol.ProjectInfo, error) {
	close(s.asked)
	<-s.release
	return protocol.ProjectInfo{}, errors.New("late")
}

// A handler that does not heed its context keeps a stopped daemon only for the graces.
func TestAStuckRequestDoesNotKeepAStoppedDaemon(t *testing.T) {
	clock := newFakeClock()
	s := stubborn{make(chan struct{}), make(chan struct{})}
	h := startDaemon(t, func(c *Config) { c.Project, c.afterFunc = s, clock.afterFunc })
	defer close(s.release)
	c := h.dial()
	go func() {
		_ = c.conn.Call(context.Background(), "project/info", protocol.ProjectInfoParams{Dir: t.TempDir()}, nil)
	}()
	recv(t, s.asked, "the request")
	h.d.Shutdown(ModeDrain, 0)
	closing, giveUp := clock.nextArmed(t), clock.nextArmed(t)
	if closing.d != sessionCloseGrace || giveUp.d != sessionCloseGrace+sessionEndGrace {
		t.Fatalf("graces %s and %s", closing.d, giveUp.d)
	}
	closing.fire()
	select {
	case <-h.d.Done():
		t.Fatal("the daemon did not wait for the request")
	default:
	}
	giveUp.fire()
	h.waitDone()
}

// askingFront asks the daemon for its status from the moment it serves, as a page left open
// does, which is before Main has it.
type askingFront struct{ asked chan struct{} }

func (askingFront) Status(r *protocol.StatusResult) { r.HTTP = &protocol.Endpoint{URL: "http://front"} }
func (askingFront) Holds() []string                 { return nil }
func (askingFront) Close(context.Context) error     { return nil }

func TestTheFrontIsAskedWhileItStarts(t *testing.T) { // for -race
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := askingFront{make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- Main(ctx, Options{Home: t.TempDir(), Version: testVersion, Front: func(d *Daemon, _ *slog.Logger) (Front, error) {
			go func() {
				defer close(f.asked)
				for d.status().HTTP == nil {
				}
			}()
			return f, nil
		}})
	}()
	recv(t, f.asked, "the front's own status")
	cancel()
	if err := recv(t, done, "end of Main"); err != nil {
		t.Fatal(err)
	}
}

// The log rolled at start takes the process's standard streams with it: a crash's trace, which
// the runtime writes to stderr, is in the current log.
func TestTheStandardStreamsFollowTheLogRolledAtStart(t *testing.T) {
	const env = "JK_TEST_LOG_CHILD"
	if path := os.Getenv(env); path != "" {
		if _, err := newRollingLog(path); err != nil {
			t.Fatal(err)
		}
		println("written to stderr") // the runtime's own print, as a crash's trace
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("this platform's standard streams stay where they were opened")
	}
	path := filepath.Join(t.TempDir(), "jkd.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", int(logRollBytes)+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd := proc.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), env+"="+path)
	cmd.Stdout, cmd.Stderr = f, f // as transport's spawn gives jkd
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "written to stderr") {
		t.Errorf("the current log (%d bytes) lacks what the process wrote to stderr", len(b))
	}
	if old, err := os.Stat(path + ".1"); err != nil || old.Size() != logRollBytes+1 {
		t.Errorf("the rolled log: %v, %v", old, err)
	}
}

// Without a journal, or with one that cannot number a job, the daemon numbers its jobs itself,
// never one twice.
func TestJobNumbers(t *testing.T) {
	h := startDaemon(t, nil)
	if a, b := h.d.jobID(), h.d.jobID(); a != 1 || b != 2 {
		t.Fatalf("no journal: %d, %d", a, b)
	}
	n := &numbers{next: 40}
	h2 := startDaemonOn(t, t.TempDir(), "", func(c *Config) { c.Journal = n })
	var got []int64
	for _, broken := range []bool{false, true, true, false} {
		n.broken = broken
		got = append(got, h2.d.jobID())
	}
	if got[0] != 40 || got[1] != 41 || got[2] != 42 || got[3] != 43 {
		t.Fatalf("a journal that fails between: %v", got)
	}
}

type numbers struct {
	next   int64
	broken bool
}

func (n *numbers) NextJob(after int64) (int64, error) {
	if n.broken {
		return 0, errors.New("read-only")
	}
	return max(n.next, after+1), nil
}
func (n *numbers) Begin(*Job) (Recording, error) { return nil, nil }
