package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
)

// Every placement verifies, under the lock, what it copies: a version whose file changes between
// the check and the copy is not placed (the activation is undone), and a recovery whose recorded
// target is a directory planted by hand puts the version before back instead.
func TestPlacementVerifies(t *testing.T) {
	t.Run("changed between the check and the copy", func(t *testing.T) {
		home := twoVersions(t)
		defer func() { stepHook = nil }()
		stepHook = func(s string) error {
			if s == "bin "+exeName("jk") {
				return os.WriteFile(filepath.Join(home, "versions", "1.0.1", "bin", exeName("jk")), []byte("planted"), 0o755)
			}
			return nil
		}
		err := Activate(own(t, home), "1.0.1", nil, nil)
		stepHook = nil
		if err == nil || !strings.Contains(err.Error(), "changed since it was verified") {
			t.Fatalf("Activate: %v", err)
		}
		if b, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk"))); string(b) != "jk 1.0.0" {
			t.Errorf("bin/jk is %q", b)
		}
	})
	t.Run("a recovery whose target was planted by hand", func(t *testing.T) {
		home := twoVersions(t)
		planted := filepath.Join(home, "versions", "9.9.9", "bin", exeName("jk"))
		if err := os.MkdirAll(filepath.Dir(planted), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(planted, []byte("planted"), 0o755); err != nil {
			t.Fatal(err)
		}
		rec := "before staged \nbefore notice \nbefore previous \nbefore current 1.0.0\nbefore trial \n" +
			"after staged \nafter notice \nafter previous 1.0.0\nafter current 9.9.9\nafter trial \n"
		if err := os.WriteFile(filepath.Join(home, "versions", intentFile), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := Recover(own(t, home))
		if err != nil || !strings.Contains(r.Warning, "cannot be made current") {
			t.Errorf("Recover: %+v, %v", r, err)
		}
		if b, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk"))); string(b) != "jk 1.0.0" || State(home).Current != "1.0.0" {
			t.Errorf("bin/jk %q, current %q", b, State(home).Current)
		}
	})
}

// An Owned is made only by Own, and a zero one changes nothing.
func TestOwnedZero(t *testing.T) {
	home := twoVersions(t)
	var o Owned
	if err := Activate(o, "1.0.1", nil, nil); err == nil {
		t.Error("a zero Owned activated")
	}
	if r, err := Recover(o); err != nil || r.Done {
		t.Errorf("a zero Owned recovered: %+v, %v", r, err)
	}
	if err := Refuse(o, "1.0.1", "x", time.Now()); err == nil {
		t.Error("a zero Owned refused")
	}
	if State(home).Current != "1.0.0" {
		t.Error("the home changed")
	}
	if _, err := Own(home, filepath.Join(t.TempDir(), "bin", exeName("jk"))); err == nil {
		t.Error("a binary of another home owns it")
	}
}

// The cleanup under the lock removes a line file's temporary its writer left when killed, and
// keeps one a running process may still be writing.
func TestSweepDeadTemps(t *testing.T) {
	home := twoVersions(t)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	dead := filepath.Join(home, "versions", ".refused.tmp-"+proc.Owner{PID: cmd.Process.Pid}.FileName()+"-x")
	live := filepath.Join(home, "versions", ".refused.tmp-"+proc.CurrentOwner().FileName()+"-x")
	for _, p := range []string{dead, live} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Activate(own(t, home), "1.0.1", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dead); err == nil {
		t.Error("a dead writer's temporary is left")
	}
	if _, err := os.Stat(live); err != nil {
		t.Error("a live writer's temporary was removed")
	}
}

// The notice is only tried for: while another holds the lock it is not said, and stays, so the
// next invocation says it, once.
func TestTakeNoticeTriesTheLock(t *testing.T) {
	home := twoVersions(t)
	o := own(t, home)
	if _, err := SwapStaged(o); err != nil {
		t.Fatal(err)
	}
	_, unlock, err := lockHome(o, nil)
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if _, ok := TakeNotice(o, "1.0.1"); ok || time.Since(t0) > time.Second {
		t.Errorf("taken while the lock was held (ok %v, after %v)", ok, time.Since(t0))
	}
	unlock()
	for i, want := range []bool{true, false} {
		if from, ok := TakeNotice(o, "1.0.1"); ok != want || (ok && from != "1.0.0") {
			t.Errorf("take %d: %q %v, want %v", i, from, ok, want)
		}
	}
}

// The daemon's cleanup takes the lock only when it has something to do: with nothing, a held lock
// is no matter (it never tried it); with something to remove, it tries and finds it busy.
func TestRetainLocksOnlyForWork(t *testing.T) {
	for _, tc := range []struct {
		name string
		work bool
	}{
		{"nothing to remove", false},
		{"an in-use mark of a dead process", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := twoVersions(t)
			o := own(t, home)
			if tc.work {
				cmd := exec.Command(os.Args[0], "-test.run=^$")
				if err := cmd.Run(); err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(home, "versions", inUseDir)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, proc.Owner{PID: cmd.Process.Pid}.FileName()), []byte("1.0.0\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, unlock, err := lockHome(o, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			opts := RetainOptions{Running: []string{"1.0.0"}}
			_, err = Retain(o, opts, false)
			if IsBusy(err) != tc.work {
				t.Errorf("Retain with the lock held: %v, want busy %v", err, tc.work)
			}
		})
	}
}
