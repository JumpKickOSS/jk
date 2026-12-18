//go:build slow

package release

import (
	"crypto/ed25519"
	"errors"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The whole life cycle of a home, at random, with a kill (errKilled: the activation stops as a
// kill would, record and all) at a random step of most operations: stage, swap, the trial's
// verdicts, a rollback, an installer's activation, the cleanup. After each, the next jk's Recover
// leaves a home whose bin and packs are its current version's, that version verified, and no
// record. JK_LIFECYCLE_SEED replays a run; the seed is printed on failure.
func TestLifecycleKills(t *testing.T) {
	seed := uint64(time.Now().UnixNano())
	if s := os.Getenv("JK_LIFECYCLE_SEED"); s != "" {
		seed, _ = strconv.ParseUint(s, 10, 64)
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	home := t.TempDir()
	vs := []string{"1.0.0", "1.0.1", "1.0.2"}
	for _, v := range vs {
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
	}
	if err := TrustKey(home, testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	o := own(t, home)
	if err := Activate(o, "1.0.0", nil, nil); err != nil {
		t.Fatal(err)
	}
	defer func() { stepHook = nil }()
	pick := func() string { return vs[rng.IntN(len(vs))] }
	ops := []struct {
		name string
		run  func() error
	}{
		{"stage", func() error {
			v := pick()
			return activate(o, func(now pointers) (pointers, bool, error) {
				if now["current"] == v {
					return nil, false, nil
				}
				after := maps.Clone(now)
				after[stagedFile] = v
				return after, true, nil
			})
		}},
		{"swap", func() error { _, err := SwapStaged(o); return err }},
		{"trial passes", func() error { return PassTrial(o, State(home).Current) }},
		{"trial fails", func() error { _, err := RollBack(o, State(home).Current, "jkd: exit status 2"); return err }},
		{"probe passes", func() error {
			tr, _ := ReadTrial(home)
			return ProbePassed(o, tr.From, tr.To)
		}},
		{"probe fails", func() error {
			tr, _ := ReadTrial(home)
			_, err := ProbeFailed(o, tr.From, tr.To, "the machine")
			return err
		}},
		{"retry fails", func() error { _, err := Retried(o, State(home).Current, "again"); return err }},
		{"rollback", func() error { _, err := Rollback(o, nil, nil); return err }},
		{"installer", func() error { return Activate(o, pick(), nil, nil) }},
		{"cleanup", func() error {
			_, err := Retain(o, RetainOptions{Running: []string{State(home).Current}}, false)
			return err
		}},
	}
	kills, runs := 0, 0
	for kills < 320 {
		runs++
		op := ops[rng.IntN(len(ops))]
		killAt := -1
		if rng.IntN(10) < 7 {
			killAt = rng.IntN(12)
		}
		n, killed := 0, false
		stepHook = func(string) error {
			if n == killAt {
				killed = true
				return errKilled
			}
			n++
			return nil
		}
		err := op.run()
		stepHook = nil
		if killed {
			kills++
		} else if err != nil && !errors.Is(err, errKilled) && !strings.Contains(err.Error(), "no previous version") {
			t.Logf("seed %d, run %d (%s): %v", seed, runs, op.name, err)
		}
		// The next jk.
		if _, err := Recover(o); err != nil {
			t.Fatalf("seed %d, run %d (%s, killed %v): Recover: %v", seed, runs, op.name, killed, err)
		}
		cur := State(home).Current
		bin, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
		pack, _ := os.ReadFile(filepath.Join(home, "packs", "fake", "pack.json"))
		if string(bin) != "jk "+cur || string(pack) != "pack "+cur {
			t.Fatalf("seed %d, run %d (%s, killed %v): current %q, bin/jk %q, packs %q", seed, runs, op.name, killed, cur, bin, pack)
		}
		if err := VerifyInstalled(home, cur, nil); err != nil {
			t.Fatalf("seed %d, run %d (%s, killed %v): %v", seed, runs, op.name, killed, err)
		}
		if _, err := os.Stat(filepath.Join(home, "versions", intentFile)); err == nil {
			t.Fatalf("seed %d, run %d (%s, killed %v): a record is left", seed, runs, op.name, killed)
		}
	}
	t.Logf("seed %d: %d operations, %d killed", seed, runs, kills)
}
