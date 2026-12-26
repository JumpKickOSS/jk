package proc

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// A process its parent reaps between ProcessAlive's two probes (the signal answers, then the stat
// is gone) is gone, not alive; one that still answers stays alive, and a zombie is gone.
func TestProcessAliveWhenReapedBetweenProbes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		signals []error // what each signal probe answers, in order
		stat    string  // "" for none
		want    bool
	}{
		{"running", []error{nil}, "S", true},
		{"a zombie", []error{nil}, "Z", false},
		{"reaped between the probes", []error{nil, syscall.ESRCH}, "", false},
		{"no stat but still answers", []error{nil, nil}, "", true},
		{"gone", []error{syscall.ESRCH}, "S", false},
		{"another user's", []error{syscall.EPERM}, "S", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := 0
			signal := func(int) error {
				err := tt.signals[min(n, len(tt.signals)-1)]
				n++
				return err
			}
			stat := func(int) ([]string, string, bool) {
				if tt.stat == "" {
					return nil, "", false
				}
				return []string{tt.stat}, tt.stat, true
			}
			if got := processAlive(4242, signal, stat); got != tt.want {
				t.Errorf("alive %v, want %v", got, tt.want)
			}
		})
	}
}

// A process's recorded start does not move with the system clock: a step of it (a VM's resume)
// moves the boot time /proc/stat names, and a daemon's Owner must still read as alive. Another
// boot, or another process under the pid, is another start.
func TestAProcessStartDoesNotMoveWithTheClock(t *testing.T) {
	t.Parallel()
	write := func(dir, boot, btime, ticks string) string {
		for name, text := range map[string]string{
			"stat":                      "cpu 1 2 3\nbtime " + btime + "\n",
			"sys/kernel/random/boot_id": boot + "\n",
			"42/stat":                   "42 (a (b) c) S 1 42 42 0 -1 4194304 1 2 3 4 5 6 7 8 20 0 1 0 " + ticks + " 1 2\n",
		} {
			p := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return startWordIn(dir, spaceIn(dir), 42)
	}
	const boot = "0c5bd5fc-5c52-4d4e-8a53-2f1f7e9c3c11"
	dir := t.TempDir()
	was := write(dir, boot, "1700000000", "777")
	if want := "0c5bd5fc5c524d4e8a532f1f7e9c3c11..0.777"; was != want {
		t.Fatalf("start %q, want %q", was, want)
	}
	for _, tt := range []struct {
		name, boot, btime, ticks string
		same                     bool
	}{
		{"the clock stepped an hour", boot, "1700003600", "777", true},
		{"a later process under the pid", boot, "1700000000", "778", false},
		{"another boot", "1" + boot[1:], "1700000000", "777", false},
	} {
		if got := write(dir, tt.boot, tt.btime, tt.ticks); (got == was) != tt.same {
			t.Errorf("%s: start %q after %q", tt.name, got, was)
		}
	}
	if got := startWordIn(dir, spaceIn(dir), 43); got != "" {
		t.Errorf("a pid without a process started at %q", got)
	}
	o := CurrentOwner()
	if back, ok := ParseOwner(o.String()); o.Start == "" || !ok || back != o || !back.Alive() {
		t.Errorf("%q read back as %+v, %v", o, back, ok)
	}
}
