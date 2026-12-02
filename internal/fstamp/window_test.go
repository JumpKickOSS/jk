package fstamp

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// samples is a probe's writes every step for n writes, from start, on a file system whose clock
// reads tick-granular times offset by skew from this one's.
func samples(start time.Time, step, tick, skew time.Duration, n int) []sample {
	var out []sample
	for i := 0; i < n; i++ {
		b := start.Add(time.Duration(i) * step)
		m := b.Add(skew).Truncate(tick)
		out = append(out, sample{before: b, after: b.Add(step / 2), mtime: m})
	}
	return out
}

func TestWindowOfSamples(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)
	cases := []struct {
		name string
		s    []sample
		want time.Duration
	}{
		{"nanosecond times (multigrain): the floor", samples(start, 20*time.Microsecond, time.Nanosecond, 0, 500), minWindow},
		{"a 4 ms tick: the floor", samples(start, 100*time.Microsecond, 4*time.Millisecond, 0, 400), minWindow},
		{"a 20 ms tick: four ticks", samples(start, 100*time.Microsecond, 20*time.Millisecond, 0, 1000), 4 * 20 * time.Millisecond},
		{"1 s times (ext4 small inodes, HFS+)", samples(start, time.Millisecond, time.Second, 0, 40), DefaultRacyWindow},
		{"2 s times (FAT)", samples(start, time.Millisecond, 2*time.Second, 0, 40), DefaultRacyWindow},
		{"too few ticks seen: coarse", samples(start, time.Millisecond, 15*time.Millisecond, 0, 40), DefaultRacyWindow},
		{"a server 3 s behind", samples(start, 20*time.Microsecond, time.Nanosecond, -3*time.Second, 500), minWindow + 3*time.Second},
		{"a server 300 ms ahead", samples(start, 20*time.Microsecond, time.Nanosecond, 300*time.Millisecond, 500), minWindow + 300*time.Millisecond},
	}
	for _, c := range cases {
		got := windowOf(c.s)
		// The tick case measures a span a step short of the tick.
		if got < c.want-time.Millisecond || got > c.want+time.Millisecond {
			t.Errorf("%s: window %v, want %v", c.name, got, c.want)
		}
	}
}

// TestProbe: a probe of a real directory gives a window between the floor and the default, leaves
// no file behind, and is taken once per device; a stamp of a device never probed keeps the default.
func TestProbe(t *testing.T) {
	forgetWindows()
	t.Cleanup(forgetWindows)
	dir := t.TempDir()
	w := Probe(dir)
	if w < minWindow || w > DefaultRacyWindow+time.Second {
		t.Fatalf("probe of %s: window %v", dir, w)
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 0 {
		t.Errorf("the probe left %v", ents)
	}
	n := probes
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if Probe(sub) != w || probes != n {
		t.Errorf("a second directory of the same device was probed again")
	}
	p := filepath.Join(dir, "f")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, _, err := Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Dev != 0 && WindowFor(st) != w {
		t.Errorf("WindowFor = %v, want the probed %v", WindowFor(st), w)
	}
	st.Dev++
	if WindowFor(st) != DefaultRacyWindow {
		t.Errorf("a device never probed: %v, want %v", WindowFor(st), DefaultRacyWindow)
	}
	t.Logf("window of %s: %v", dir, w)
}

// TestProbeUnwritable: a directory the probe cannot write keeps the default and is not tried again.
func TestProbeUnwritable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if runtime.GOOS == "windows" {
		t.Skip("a directory's mode does not stop writes into it on Windows")
	}
	forgetWindows()
	t.Cleanup(forgetWindows)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	if w := Probe(dir); w != DefaultRacyWindow {
		t.Errorf("unwritable: %v", w)
	}
	st, _, _ := Stat(dir)
	if WindowFor(st) != DefaultRacyWindow {
		t.Errorf("an unwritable probe set a window")
	}
}
