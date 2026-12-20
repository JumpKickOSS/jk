package release

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// twoVersions is a home on 1.0.0 with 1.0.1 installed beside it and staged, each with a binary and
// a pack saying its version.
func twoVersions(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	for _, v := range []string{"1.0.0", "1.0.1"} {
		dir := filepath.Join(home, "versions", v)
		for p, body := range map[string]string{"bin/" + exeName("jk"): "jk " + v, "packs/fake/pack.json": "pack " + v} {
			f := filepath.Join(dir, filepath.FromSlash(p))
			if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := SealInstalled(dir, "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(filepath.Dir(filepath.Dir(dir)), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
	}
	if err := Activate(own(t, home), "1.0.0", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeLine(own(t, home), stagedFile, "1.0.1"); err != nil {
		t.Fatal(err)
	}
	return home
}

// consistent fails unless bin/jk, packs and the pointers all say one version, with no journal
// left, and returns it.
func consistent(t *testing.T, home string) string {
	t.Helper()
	cur := State(home).Current
	bin, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
	pack, _ := os.ReadFile(filepath.Join(home, "packs", "fake", "pack.json"))
	if string(bin) != "jk "+cur || string(pack) != "pack "+cur {
		t.Errorf("current %q, bin/jk %q, packs %q", cur, bin, pack)
	}
	if _, err := os.Stat(filepath.Join(home, "versions", intentFile)); err == nil {
		t.Error("the journal is left")
	}
	tr, ok := ReadTrial(home)
	switch cur {
	case "1.0.1":
		if !ok || tr.Kind != "trial" || Staged(home) != "" {
			t.Errorf("swapped in with trial %+v (%v), staged %q", tr, ok, Staged(home))
		}
	case "1.0.0":
		if ok || Staged(home) != "1.0.1" {
			t.Errorf("not swapped, with trial %+v (%v), staged %q", tr, ok, Staged(home))
		}
	}
	return cur
}

// A swap killed before each of its steps is finished, or undone, by the next Recover; one that
// fails at each step is undone at once. Either way bin, packs and the pointers agree.
func TestActivationStopsAtEachStep(t *testing.T) {
	var steps []string
	first := twoVersions(t)
	stepHook = func(s string) error { steps = append(steps, s); return nil }
	if _, err := SwapStaged(own(t, first)); err != nil {
		t.Fatal(err)
	}
	stepHook = nil
	all := steps
	if len(all) < 6 {
		t.Fatalf("steps: %v", all)
	}
	for _, kill := range []bool{true, false} {
		for n, at := range all {
			home := twoVersions(t)
			seen := 0
			stepHook = func(s string) error {
				if seen++; seen == n+1 {
					if kill {
						return errKilled
					}
					return errors.New("no space left on device")
				}
				return nil
			}
			_, err := SwapStaged(own(t, home))
			stepHook = nil
			if err == nil {
				t.Fatalf("step %d (%s): no failure", n, at)
			}
			if kill {
				if _, err := Recover(own(t, home)); err != nil {
					t.Fatalf("killed at %s: recover: %v", at, err)
				}
				if got := consistent(t, home); at != "intent" && got != "1.0.1" {
					t.Errorf("killed at %s: the journaled swap was not finished: %s", at, got)
				}
				continue
			}
			if at == "clear" {
				// Done but for the journal's removal: the next Recover finds it whole.
				if _, err := Recover(own(t, home)); err != nil {
					t.Fatal(err)
				}
				if got := consistent(t, home); got != "1.0.1" {
					t.Errorf("failed at clear: %s", got)
				}
				continue
			}
			if got := consistent(t, home); got != "1.0.0" {
				t.Errorf("failed at %s: not undone: %s", at, got)
			}
		}
	}
}

// Recover with no journal is a stat; a journal cut short is dropped.
func TestRecoverNothing(t *testing.T) {
	home := twoVersions(t)
	if _, err := Recover(own(t, home)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "versions", intentFile), []byte("before current 1.0.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(own(t, home)); err != nil {
		t.Fatal(err)
	}
	consistent(t, home)
}

// A version whose files changed since it was installed is never activated.
func TestVerifyInstalled(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(dir string) error
		want   string
	}{
		{"as installed", func(string) error { return nil }, ""},
		{"a binary changed", func(d string) error { return os.WriteFile(filepath.Join(d, "bin", exeName("jk")), []byte("x"), 0o755) }, "changed since"},
		{"a pack file gone", func(d string) error { return os.Remove(filepath.Join(d, "packs", "fake", "pack.json")) }, "jk 1.0.1"},
		{"a file added", func(d string) error { return os.WriteFile(filepath.Join(d, "bin", "extra"), nil, 0o755) }, "not one of the files"},
	} {
		home := twoVersions(t)
		if err := tc.change(filepath.Join(home, "versions", "1.0.1")); err != nil {
			t.Fatal(err)
		}
		err := VerifyInstalled(home, "1.0.1", nil)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if tc.want != "" {
			if err := Activate(own(t, home), "1.0.1", nil, nil); err == nil || State(home).Current != "1.0.0" {
				t.Errorf("%s: activated: %v", tc.name, err)
			}
			if sw, err := SwapStaged(own(t, home)); err != nil || sw.To != "" || Staged(home) != "" {
				t.Errorf("%s: swapped: %+v, %v", tc.name, sw, err)
			}
		}
	}
}

// The home's installed jk reads its own version's packs, which no activation changes; any other jk
// has none of its own.
func TestOwnPacks(t *testing.T) {
	home := twoVersions(t)
	exe := filepath.Join(home, "bin", exeName("jk"))
	if got, want := OwnPacks(home, "1.0.0", exe), filepath.Join(home, "versions", "1.0.0", "packs"); got != want {
		t.Errorf("the home's jk: %q, want %q", got, want)
	}
	if got := OwnPacks(home, "1.0.0", filepath.Join(t.TempDir(), "bin", "jk")); got != "" {
		t.Errorf("another jk: %q", got)
	}
	if got := OwnPacks(home, "9.9.9", exe); got != "" {
		t.Errorf("a version not installed: %q", got)
	}
}

// The activation lock: tried (busy: a BusyError naming the holder, at once), or waited for by a
// person's verb, which says after lockNoticeAfter who holds it, goes on when it is free, and gives
// up after lockWaitLimit with the holder and the remedy.
func TestActivationLock(t *testing.T) {
	defer func(l, n, p time.Duration) { lockWaitLimit, lockNoticeAfter, lockPoll = l, n, p }(lockWaitLimit, lockNoticeAfter, lockPoll)
	lockWaitLimit, lockNoticeAfter, lockPoll = 600*time.Millisecond, 100*time.Millisecond, 10*time.Millisecond
	home := twoVersions(t)
	defer func(d string) { Doing = d }(Doing)
	Doing = "jk self update 9.9.9"
	_, unlock, err := lockHome(own(t, home), nil)
	if err != nil {
		t.Fatal(err)
	}
	Doing = "jk"
	t0 := time.Now()
	if _, err := SwapStaged(own(t, home)); !IsBusy(err) || !strings.Contains(err.Error(), "jk self update 9.9.9 (pid ") || time.Since(t0) > 100*time.Millisecond {
		t.Errorf("tried while held: %v after %v", err, time.Since(t0))
	}
	if r, err := Recover(own(t, home)); err != nil || r.Done {
		t.Errorf("Recover while held: %+v, %v", r, err)
	}
	var said []string
	w := &Wait{Say: func(s string) { said = append(said, s) }}
	err = Activate(own(t, home), "1.0.1", w, nil)
	if err == nil || !strings.Contains(err.Error(), "for more than") || !strings.Contains(err.Error(), "jk self update 9.9.9") {
		t.Errorf("waited past the limit: %v", err)
	}
	if len(said) != 1 || !strings.Contains(said[0], "waiting for jk self update 9.9.9 (pid ") {
		t.Errorf("said while waiting: %q", said)
	}
	// The limit is not what this part measures: a loaded machine may take longer than the short
	// one above to run the holder's unlock.
	lockWaitLimit = time.Minute
	go func() { time.Sleep(200 * time.Millisecond); unlock() }()
	if err := Activate(own(t, home), "1.0.1", w, nil); err != nil || State(home).Current != "1.0.1" {
		t.Errorf("after the holder let go: %v, %+v", err, State(home))
	}
	if _, err := os.Stat(filepath.Join(home, "versions", holderFile)); err == nil {
		t.Error("the holder file is left")
	}
}

// Records an interrupted activation left: one a broken jk wrote, or naming versions not installed,
// is cleared with one warning naming what it said; one a newer jk wrote (a pointer this jk does not
// know) is left alone, and an activation that is not a person's goes on as busy; a person's
// supersedes it. Recovery and the cleanup remove the temporaries a kill left.
func TestRecoverRecords(t *testing.T) {
	full := "before staged 1.0.1\nbefore notice \nbefore previous \nbefore current 1.0.0\nbefore trial \n" +
		"after staged \nafter notice 1.0.1 1.0.0\nafter previous 1.0.0\nafter current 1.0.1\nafter trial trial 1.0.1 1.0.0\n"
	for _, tc := range []struct {
		name, body string
		left       bool
		warn       string
		current    string
	}{
		{"whole", full, false, "", "1.0.1"},
		{"garbage", "garbage\n", false, "unreadable record", "1.0.0"},
		{"cut short", full[:len(full)/2], false, "unreadable record", "1.0.0"},
		{"after not installed", strings.ReplaceAll(full, "after current 1.0.1", "after current 9.9.9"), false, "to 9.9.9, which cannot be made current", "1.0.0"},
		// Neither verifies: a plain error naming the installer, the record removed, nothing placed.
		{"neither installed", strings.ReplaceAll(strings.ReplaceAll(full, "after current 1.0.1", "after current 9.9.9"), "before current 1.0.0", "before current 8.8.8"), false, "run the installer", "1.0.0"},
		{"a newer jk's", full + "before channel stable\nafter channel beta\n", true, "", "1.0.0"},
	} {
		home := twoVersions(t)
		for _, tmp := range []string{"bin/.jk.new-1", "packs.old-x/f", "versions/.current.tmp-2"} {
			p := filepath.Join(home, filepath.FromSlash(tmp))
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, nil, 0o644)
		}
		if err := os.WriteFile(filepath.Join(home, "versions", intentFile), []byte(tc.body), 0o644); err != nil {
			t.Fatal(err)
		}
		o := own(t, home)
		// The package names a home by its real path (Owned.Dir), whatever spelling it was given: on
		// Windows t.TempDir() may be an 8.3 short name (a runner's TEMP is C:\Users\RUNNER~1\…).
		record := filepath.Join(o.Dir(), "versions", intentFile)
		if !SameDir(o.Dir(), home) {
			t.Fatalf("%s: Own made %s of %s", tc.name, o.Dir(), home)
		}
		r, err := Recover(o)
		if tc.name == "neither installed" {
			if err == nil || !strings.Contains(err.Error(), tc.warn) || !strings.Contains(err.Error(), record) {
				t.Errorf("%s: %v", tc.name, err)
			}
			r, err = Recovery{Warning: err.Error()}, nil
		}
		_, statErr := os.Stat(filepath.Join(home, "versions", intentFile))
		if err != nil || (statErr == nil) != tc.left || tc.warn == "" && r.Warning != "" || tc.warn != "" && !strings.Contains(r.Warning, tc.warn) {
			t.Errorf("%s: %+v, %v; record left %v", tc.name, r, err, statErr == nil)
		}
		if tc.warn != "" && !strings.Contains(r.Warning, record) {
			t.Errorf("%s: the warning does not name the record: %q", tc.name, r.Warning)
		}
		if got := State(home).Current; got != tc.current {
			t.Errorf("%s: current %s, want %s", tc.name, got, tc.current)
		}
		if tc.left {
			if err := DropStaged(own(t, home)); !IsBusy(err) {
				t.Errorf("%s: an activation over a newer jk's record: %v", tc.name, err)
			}
			if err := Activate(own(t, home), "1.0.1", nil, nil); err != nil || State(home).Current != "1.0.1" {
				t.Errorf("%s: a person's activation does not supersede it: %v", tc.name, err)
			}
			continue
		}
		for _, tmp := range []string{"bin/.jk.new-1", "packs.old-x", "versions/.current.tmp-2"} {
			if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(tmp))); err == nil {
				t.Errorf("%s: %s left", tc.name, tmp)
			}
		}
	}
}

// A version with no record of its install is never made current.
func TestNoRecordNoActivation(t *testing.T) {
	home := twoVersions(t)
	if err := os.Remove(filepath.Join(home, "versions", "1.0.1", installedRecord)); err != nil {
		t.Fatal(err)
	}
	if err := Activate(own(t, home), "1.0.1", nil, nil); err == nil || !strings.Contains(err.Error(), "no record of what was installed") || State(home).Current != "1.0.0" {
		t.Errorf("activated with no record: %v, %+v", err, State(home))
	}
}
