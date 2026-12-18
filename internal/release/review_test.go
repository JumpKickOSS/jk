package release

// Reproductions from the independent review of the background update.

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// bigInstalled is installed() with large, distinct binaries, so a copy takes long enough to race.
func bigInstalled(t *testing.T, home string, vs ...string) {
	t.Helper()
	for _, v := range vs {
		dir := filepath.Join(home, "versions", v, "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 64<<20)
		_, _ = rand.Read(b)
		if err := os.WriteFile(filepath.Join(dir, exeName("jk")), b, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
		if err := Activate(own(t, home), v, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// R1: two clients of a version on trial whose dial fails at the same moment (parallel commands of
// an agent) both roll back: both Activate the previous version at once, through the same
// <home>/bin/jk.new. The home is left with no bin/jk, or with one that is not the previous version.
func TestReviewConcurrentRollBack(t *testing.T) {
	bad := 0
	for round := 0; round < 10; round++ {
		home := t.TempDir()
		bigInstalled(t, home, "1.0.0", "1.0.1")
		if err := writeLine(own(t, home), trialFile, "trial 1.0.1 1.0.0"); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i := range errs {
			wg.Add(1)
			go func() { defer wg.Done(); _, errs[i] = RollBack(own(t, home), "1.0.1", "dial failed") }()
		}
		wg.Wait()
		want, _ := os.ReadFile(filepath.Join(home, "versions", "1.0.0", "bin", exeName("jk")))
		got, err := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
		switch {
		case err != nil:
			bad++
			t.Logf("round %d: bin/jk after concurrent rollbacks: %v (errors %v)", round, err, errs)
		case !bytes.Equal(got, want):
			bad++
			t.Logf("round %d: bin/jk is not 1.0.0's binary (%d bytes, want %d) (errors %v)", round, len(got), len(want), errs)
		}
	}
	if bad > 0 {
		t.Errorf("%d of 10 rounds left a home that cannot start", bad)
	}
}

// R1b: the daemon's swap and a person's `jk self update` (or rollback) at the same moment: two
// Activates of different versions through the same bin/jk.new.
func TestReviewSwapRacesSelfUpdate(t *testing.T) {
	bad := 0
	for round := 0; round < 10; round++ {
		home := t.TempDir()
		bigInstalled(t, home, "1.0.0", "1.0.2", "1.0.1") // current 1.0.1; 1.0.2 installed
		if err := writeLine(own(t, home), stagedFile, "1.0.2"); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var e1, e2 error
		wg.Add(2)
		go func() { defer wg.Done(); _, e1 = SwapStaged(own(t, home)) }()
		go func() { defer wg.Done(); e2 = Activate(own(t, home), "1.0.0", nil, nil) }() // jk self update 1.0.0 / rollback
		wg.Wait()
		got, err := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
		cur := State(home).Current
		want, _ := os.ReadFile(filepath.Join(home, "versions", cur, "bin", exeName("jk")))
		if err != nil || !bytes.Equal(got, want) {
			bad++
			t.Logf("round %d: current %s, bin/jk %d bytes err %v, matches current: %v (swap %v, activate %v)", round, cur, len(got), err, bytes.Equal(got, want), e1, e2)
		}
	}
	if bad > 0 {
		t.Errorf("%d of 10 rounds left bin/jk missing or not the current version", bad)
	}
}

// R2: a swap that fails part way (a full disk, an unreadable file, or a kill between its steps)
// leaves the new binary in bin while current still names the old version, no trial, and staged set:
// the new binary's daemon then finds itself ineligible for every later update, and nothing can roll
// it back.
func TestReviewSwapFailsHalfway(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	home := t.TempDir()
	installed(t, home, "1.0.0")
	v := filepath.Join(home, "versions", "1.0.1")
	for _, d := range []string{"bin", "packs/java"} {
		if err := os.MkdirAll(filepath.Join(v, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(v, "bin", exeName("jk")), []byte("jk 1.0.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Stands in for ENOSPC or a kill -9 in the middle of copyTree of the packs.
	if err := os.WriteFile(filepath.Join(v, "packs", "java", "pack.json"), []byte("{}"), 0o000); err != nil {
		t.Fatal(err)
	}
	if err := writeLine(own(t, home), stagedFile, "1.0.1"); err != nil {
		t.Fatal(err)
	}
	_, err := SwapStaged(own(t, home))
	bin, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
	_, trial := ReadTrial(home)
	t.Logf("swap error: %v", err)
	t.Logf("bin/jk says %q; current %q; staged %q; trial file %v", bin, State(home).Current, Staged(home), trial)
	if string(bin) == "jk 1.0.1" && State(home).Current == "1.0.0" && !trial {
		why := Eligible(home, "1.0.1", filepath.Join(home, "bin", exeName("jk")), Keys{make([]byte, 32)})
		t.Errorf("half-swapped home: bin/jk is 1.0.1, current is 1.0.0, no trial; 1.0.1's daemon: %q", why)
	}
}

// R4: a withdrawal moves a home down to a successor whatever its form: one the index names defunct.
func TestReviewWithdrawalOntoDefunctForm(t *testing.T) {
	ix, err := ParseIndex([]byte("issued 1\nform 1 0.74.3 defunct 2026-12-01\nform 2 0.75.0 live\nwithdrawn 0.75.0 0.74.3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := ChooseTarget("0.75.0", "0.75.0", ix, nil); got != "" {
		t.Errorf("running 0.75.0 (form 2), withdrawn for 0.74.3 (form 1, defunct): target %q", got)
	}
}
