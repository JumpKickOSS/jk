package release

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
)

func TestRetain(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	type ver struct {
		v       string
		form    int // 0: no FORM file
		used    time.Duration
		neverAt time.Duration // installed this long ago when never used
	}
	for _, x := range []ver{
		{"0.73.1", 0, 0, 20 * 24 * time.Hour},  // no form, never used, installed 20 days ago
		{"0.73.2", 0, 2 * 24 * time.Hour, 0},   // no form, used 2 days ago
		{"0.74.0", 1, 3 * 24 * time.Hour, 0},   // superseded: 0.74.2 has run
		{"0.74.1", 1, 0, 1 * time.Hour},        // the rollback target
		{"0.74.2", 1, 1 * time.Hour, 0},        // current
		{"0.74.3", 1, 0, time.Minute},          // staged
		{"0.75.0", 2, 0, time.Hour},            // newest of form 2, never used
		{"0.76.0", 3, time.Hour, 0},            // running (the daemon of another home's jk, say)
		{"0.77.0", 4, time.Hour, 0},            // withdrawn
		{"0.78.0", 5, time.Hour, 0},            // its form is defunct
		{"0.79.0", 6, -30 * 24 * time.Hour, 0}, // used "30 days from now": a clock that ran ahead
	} {
		dir := filepath.Join(home, "versions", x.v)
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if x.form > 0 {
			_ = os.WriteFile(filepath.Join(dir, FormFile), []byte(strconv.Itoa(x.form)+"\n"), 0o644)
		}
		if x.used != 0 {
			TouchUsed(own(t, home), x.v, now.Add(-x.used))
		} else {
			at := now.Add(-x.neverAt)
			_ = os.Chtimes(filepath.Join(dir, "bin"), at, at)
		}
		pay := filepath.Join(home, "pack-payloads", "java", x.v)
		_ = os.MkdirAll(pay, 0o755)
	}
	_ = os.MkdirAll(filepath.Join(home, "versions", "0.74.4.part-x"), 0o755)
	for f, s := range map[string]string{"current": "0.74.2", "previous": "0.74.1", "staged": "0.74.3"} {
		_ = os.WriteFile(filepath.Join(home, "versions", f), []byte(s+"\n"), 0o644)
	}
	ix, err := ParseIndex([]byte("issued 1\nform 5 0.78.0 defunct 2027-01-01\nwithdrawn 0.77.0 0.74.2\n"))
	if err != nil {
		t.Fatal(err)
	}
	o := RetainOptions{Now: now, Running: []string{"0.76.0"}, Index: ix}
	want := map[string]string{
		"0.73.1": "not managed",
		"0.73.2": "not managed",
		"0.74.0": "-superseded by 0.74.2",
		"0.74.1": "rollback target",
		"0.74.2": "current",
		"0.74.3": "staged",
		"0.75.0": "newest of form 2",
		"0.76.0": "running",
		"0.77.0": "-withdrawn for 0.74.2",
		"0.78.0": "-form 5 is defunct",
		"0.79.0": "newest of form 6",
	}
	vs := Versions(home, o)
	if len(vs) != len(want) {
		t.Fatalf("%d versions listed, want %d: %+v", len(vs), len(want), vs)
	}
	for _, v := range vs {
		w := want[v.Version]
		got := v.Keep
		if strings.HasPrefix(w, "-") {
			got = "-" + v.Gone
		}
		if !strings.HasPrefix(got, w) {
			t.Errorf("%s: keep %q gone %q, want %q", v.Version, v.Keep, v.Gone, w)
		}
	}
	gone, err := Retain(own(t, home), o, true)
	if err != nil || len(gone) != 3 || !dirExists(filepath.Join(home, "versions", "0.74.0")) {
		t.Fatalf("dry run: %d gone, %v; nothing deleted", len(gone), err)
	}
	if !LastUsed(home, "0.79.0").After(now) {
		t.Error("a dry run set a last use back")
	}
	if gone, err = Retain(own(t, home), o, false); err != nil || len(gone) != 3 {
		t.Fatalf("Retain: %+v, %v", gone, err)
	}
	for _, v := range []string{"0.74.0", "0.77.0", "0.78.0"} {
		if dirExists(filepath.Join(home, "versions", v)) || dirExists(filepath.Join(home, "pack-payloads", "java", v)) {
			t.Errorf("%s or its pack payload is still there", v)
		}
	}
	for _, v := range []string{"0.73.1", "0.73.2", "0.74.1", "0.74.2", "0.74.3", "0.75.0", "0.76.0", "0.79.0"} {
		if !dirExists(filepath.Join(home, "versions", v)) || !dirExists(filepath.Join(home, "pack-payloads", "java", v)) {
			t.Errorf("%s or its pack payload was deleted", v)
		}
	}
	// A last use from the future was set back to now: the version goes UnusedFor later, not never.
	if !LastUsed(home, "0.79.0").Equal(now) {
		t.Errorf("0.79.0's last use: %v, want %v", LastUsed(home, "0.79.0"), now)
	}
	later := o
	later.Now = now.Add(UnusedFor + time.Hour)
	later.Unmanaged = true
	if gone, err = Retain(own(t, home), later, false); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, v := range gone {
		names = append(names, v.Version)
	}
	if strings.Join(names, " ") != "0.73.1 0.73.2 0.75.0 0.79.0" {
		t.Errorf("a fortnight later, with the unmanaged: %v", names)
	}
}

// A version a live daemon of the home runs is kept, whichever process asks; a mark whose process
// is gone counts for nothing, and the cleanup removes it.
func TestInUse(t *testing.T) {
	home := t.TempDir()
	done := MarkInUse(own(t, home), "1.0.0")
	dead := filepath.Join(home, "versions", inUseDir, proc.Owner{PID: 999999999}.FileName())
	if err := os.WriteFile(dead, []byte("1.0.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := InUse(home); len(got) != 1 || got[0] != "1.0.0" {
		t.Errorf("InUse: %v", got)
	}
	if _, err := Retain(own(t, home), RetainOptions{}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dead); err == nil {
		t.Error("a dead process's mark stayed after the cleanup")
	}
	done()
	if got := InUse(home); len(got) != 0 {
		t.Errorf("after the mark went: %v", got)
	}
	if MarkInUse(own(t, home), "../x")(); len(InUse(home)) != 0 {
		t.Error("a path was marked in use")
	}
}

// A fetch's or an installer's aside (unpacked beside its place, or moved aside) a day old goes at
// the next cleanup; a younger one may still be written, and stays.
func TestRetainSweepsStaleAsides(t *testing.T) {
	home := t.TempDir()
	installed(t, home, "1.0.0")
	old := time.Now().Add(-25 * time.Hour)
	for _, c := range []struct {
		name string
		old  bool
	}{
		{"1.2.0.part-123", true}, {"1.2.0.part-456", false}, {"1.2.0.old-9", true}, {"1.3.0.part", true}, {"1.3.0.old-77", false},
	} {
		p := filepath.Join(home, "versions", c.name)
		if err := os.MkdirAll(filepath.Join(p, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if c.old {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := Retain(own(t, home), RetainOptions{Now: time.Now()}, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		kept bool
	}{{"1.2.0.part-123", false}, {"1.2.0.part-456", true}, {"1.2.0.old-9", false}, {"1.3.0.part", false}, {"1.3.0.old-77", true}, {"1.0.0", true}} {
		if got := dirExists(filepath.Join(home, "versions", c.name)); got != c.kept {
			t.Errorf("%s kept %v, want %v", c.name, got, c.kept)
		}
	}
}
