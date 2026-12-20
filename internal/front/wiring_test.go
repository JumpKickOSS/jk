package front

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// The regeneration locks of this package's tests are kept in a directory of their own, removed
// after them: never in the machine's temporary directory.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "jk-front-locks-")
	if err != nil {
		panic(err)
	}
	agents.SetLockDir(dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func wiringFront(t *testing.T) *Front {
	t.Helper()
	f := &Front{cfg: Config{Home: t.TempDir()}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	f.agents = &agentsService{f: f}
	f.agents.set = tools.New(f.mcpBackends())
	return f
}

// A root whose regeneration waits for another jk's stalls no other root's, and no jk agents: the
// record's lock is not held across the wait (Y5).
func TestRewireWaitsAloneForAContendedRoot(t *testing.T) {
	older := "# notes\n\n" + agents.BeginAt(0) + "\nold\n" + agents.End + "\n"
	busy, free, other := t.TempDir(), t.TempDir(), t.TempDir()
	for _, root := range []string{busy, free} {
		if err := os.WriteFile(filepath.Join(root, agents.GuideFile), []byte(older), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := wiringFront(t)
	unlock, ok := agents.LockRegeneration(busy)
	if !ok {
		t.Fatal("lock not taken")
	}
	defer unlock()
	waiting := make(chan struct{})
	go func() {
		defer close(waiting)
		f.agents.rewire(context.Background(), busy)
	}()
	time.Sleep(100 * time.Millisecond) // the contended root is waiting by now
	if rw, err := f.agents.rewire(context.Background(), free); err != nil || len(rw.Files) == 0 {
		t.Errorf("the other root: %v %v", rw.Files, err)
	}
	if _, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Dir: other, Mode: "detect"}); err != nil {
		t.Errorf("jk agents: %v", err)
	}
	select {
	case <-waiting:
		t.Fatal("the other root and jk agents waited for the contended root")
	default:
	}
	unlock()
	<-waiting
}

// The home record's form only rises, and rises to this jk's only where the user-level wiring is
// this jk's whole (Y2, Y1).
func TestRecordForm(t *testing.T) {
	home := agents.Record{}
	home.Note(true, "/u", agents.Detect, nil)
	homeAt := func(form int) agents.Record { r := home; r.Form = form; return r }
	for _, tc := range []struct {
		name      string
		rec       agents.Record
		wholeHome bool
		want      int
	}{
		{"a newer jk's record stays", agents.Record{Form: release.Form + 1}, true, release.Form + 1},
		{"a newer jk's record stays under a project's jk agents", homeAt(release.Form + 1), false, release.Form + 1},
		{"no home wiring: this jk's", agents.Record{}, false, release.Form},
		{"a home wiring written whole: this jk's", homeAt(0), true, release.Form},
		{"a home wiring left: the older form", homeAt(0), false, 0},
		{"this jk's stays", homeAt(release.Form), false, release.Form},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordForm(tc.rec, tc.wholeHome); got != tc.want {
				t.Errorf("form %d, want %d", got, tc.want)
			}
		})
	}
}

// jk agents of this jk in a project never stamps a newer record down; jk agents -g that leaves a
// file does not raise an older one, nor does a daemon start that leaves one (Y2, Y1).
func TestAgentsRecordFormThroughTheService(t *testing.T) {
	recPath := func(f *Front) string { return filepath.Join(f.cfg.Home, agents.RecordFile) }
	t.Run("a project's jk agents under a newer record", func(t *testing.T) {
		f := wiringFront(t)
		rec := agents.Record{Form: release.Form + 1}
		rec.Note(true, t.TempDir(), agents.Detect, nil)
		if err := rec.Save(recPath(f)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Dir: t.TempDir(), Mode: "detect"}); err != nil {
			t.Fatal(err)
		}
		if back, _ := agents.LoadRecord(recPath(f)); back.Form != release.Form+1 {
			t.Errorf("record form %d", back.Form)
		}
	})
	for _, start := range []bool{false, true} {
		name := map[bool]string{false: "jk agents -g leaving a file", true: "a daemon start leaving a file"}[start]
		t.Run(name, func(t *testing.T) {
			f := wiringFront(t)
			user := t.TempDir()
			if err := os.MkdirAll(filepath.Join(user, ".codex"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(user, ".codex", "config.toml"), []byte("a = = 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rec := agents.Record{}
			rec.Note(true, user, agents.Detect, nil)
			if err := rec.Save(recPath(f)); err != nil {
				t.Fatal(err)
			}
			if start {
				f.agents.homeForm()
			} else if _, err := f.agents.AgentsSetup(context.Background(), protocol.AgentsSetupParams{Global: true, Home: user, Mode: "detect", Present: []string{agents.Codex}}); err != nil {
				t.Fatal(err)
			}
			if back, _ := agents.LoadRecord(recPath(f)); back.Form != 0 {
				t.Errorf("record form %d, want 0", back.Form)
			}
		})
	}
}

// A held notice no answer carried goes with its job's record (Y6).
func TestHeldNoticesExpire(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"type": "diagnostic", "diagnostic": map[string]any{"severity": "notice", "code": release.FormCode, "message": "rewrote AGENTS.md"}})
	now := time.Now()
	f := &Front{}
	f.formTold.now = func() time.Time { return now }
	f.heardForm(&daemon.Job{Origin: "mcp", Dir: "/w"}, protocol.EvDiagnostic, raw)
	now = now.Add(settledKept + time.Second)
	if got := f.formTold.postscript("/w", ""); got != "" {
		t.Errorf("an expired notice told: %q", got)
	}
	if len(f.formTold.byDir) != 0 {
		t.Errorf("held %v", f.formTold.byDir)
	}
}
