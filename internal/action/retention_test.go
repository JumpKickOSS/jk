package action

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type tierFixture struct {
	t    *testing.T
	root string
	now  time.Time
}

func newTierFixture(t *testing.T) *tierFixture {
	return &tierFixture{t: t, root: t.TempDir(), now: time.Now().Truncate(time.Second)}
}

// file writes a file of size bytes aged by age; directories it creates are aged alike.
func (f *tierFixture) file(rel string, size int, age time.Duration) string {
	f.t.Helper()
	p := filepath.Join(f.root, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(strings.Repeat("x", size)), 0o644); err != nil {
		f.t.Fatal(err)
	}
	at := f.now.Add(-age)
	os.Chtimes(p, at, at)
	for d := filepath.Dir(p); d != f.root && strings.HasPrefix(d, f.root); d = filepath.Dir(d) {
		os.Chtimes(d, at, at)
	}
	return p
}

func (f *tierFixture) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(rel)))
	return err == nil
}

func (f *tierFixture) run(tiers Tiers) RetentionReport {
	f.t.Helper()
	rep, err := Retention{Root: f.root, Tiers: tiers, Now: func() time.Time { return f.now }}.Run(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return rep
}

func TestTiersValidate(t *testing.T) {
	bad := []Tiers{
		{"x": UnboundedBound("")},
		{"x": UnboundedBound("  ")},
		{"x": {Layout: Files, Reason: "why"}},
		{"x": {}},
		{"a/b": FilesBound(time.Hour, NoCap())},
		{"x": FilesBound(time.Hour, CountCap(0))},
		{"x": FilesBound(time.Hour, ResetOverBytes(-1))},
	}
	for i, tiers := range bad {
		if err := tiers.Validate(); err == nil {
			t.Errorf("case %d validated", i)
		}
	}
	good := Tiers{
		"actions":  DelegatedBound(),
		"memo":     FilesBound(0, ResetOverBytes(1<<20)),
		"links":    FilesBound(0, ResetAlways()),
		"images":   SubtreesBound(12*time.Hour, CountCap(2)),
		"git":      NestedSubtreesBound(30*24*time.Hour, CountCap(4)),
		"lock":     UnboundedBound("bookkeeping: the prune's own lock"),
		"projects": SubtreesBound(90*24*time.Hour, NoCap()),
	}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestFilesTierWindowThenCap(t *testing.T) {
	f := newTierFixture(t)
	f.file("stamps/aa/old", 10, 8*day)
	f.file("stamps/aa/young", 10, time.Minute)
	for i, age := range []time.Duration{6 * day, 5 * day, 4 * day, 3 * day} {
		f.file("stamps/bb/"+string(rune('a'+i)), 10, age)
	}
	rep := f.run(Tiers{"stamps": FilesBound(7*day, CountCap(3))})
	if f.exists("stamps/aa/old") {
		t.Fatal("the window kept a file past it")
	}
	// Five survive the window; the cap keeps three, the oldest out first.
	if f.exists("stamps/bb/a") || f.exists("stamps/bb/b") || !f.exists("stamps/bb/c") || !f.exists("stamps/aa/young") {
		t.Fatal("the cap took the wrong files")
	}
	if rep.Files != 3 || rep.Bytes != 30 {
		t.Fatalf("report %+v", rep)
	}
}

func TestACountCapNeverTakesAFileInsideTheGrace(t *testing.T) {
	f := newTierFixture(t)
	f.file("t/a", 1, time.Minute)
	f.file("t/b", 1, 2*time.Minute)
	f.run(Tiers{"t": FilesBound(0, CountCap(1))})
	if !f.exists("t/a") || !f.exists("t/b") {
		t.Fatal("a young file went")
	}
}

func TestResetCaps(t *testing.T) {
	f := newTierFixture(t)
	f.file("memo/one", 600, time.Minute)
	f.file("memo/two", 600, time.Minute)
	f.file("small/one", 10, time.Minute)
	f.file("links/x", 1, time.Minute)
	f.run(Tiers{
		"memo":  FilesBound(0, ResetOverBytes(1000)),
		"small": FilesBound(0, ResetOverBytes(1000)),
		"links": FilesBound(0, ResetAlways()),
	})
	if f.exists("memo") {
		t.Fatal("a tier over its byte budget was not reset (resets ignore the grace)")
	}
	if !f.exists("small/one") {
		t.Fatal("a tier under budget was reset")
	}
	if f.exists("links") {
		t.Fatal("a reset-always tier stayed")
	}
}

func TestSubtreeTiers(t *testing.T) {
	f := newTierFixture(t)
	f.file("images/a/layer", 1, 20*time.Hour)
	f.file("images/b/layer", 1, 5*time.Hour)
	f.file("images/c/layer", 1, 4*time.Hour)
	f.file("images/d/layer", 1, 3*time.Hour)
	f.file("images/e/old", 1, 30*time.Hour)
	f.file("images/e/used-now", 1, time.Minute) // the newest mtime anywhere in a tree is its last use
	f.file("images/stray.tar", 1, 2*time.Hour)
	f.run(Tiers{"images": SubtreesBound(12*time.Hour, CountCap(3))})
	got := []string{}
	for _, n := range []string{"a", "b", "c", "d", "e", "stray.tar"} {
		if f.exists("images/" + n) {
			got = append(got, n)
		}
	}
	if strings.Join(got, ",") != "c,d,e" {
		t.Fatalf("kept %v, want c,d,e", got)
	}
}

func TestNestedSubtreesCapPerParent(t *testing.T) {
	f := newTierFixture(t)
	for _, repo := range []string{"r1", "r2"} {
		f.file("git/"+repo+"/c1/x", 1, 5*time.Hour)
		f.file("git/"+repo+"/c2/x", 1, 4*time.Hour)
		f.file("git/"+repo+"/c3/x", 1, 3*time.Hour)
	}
	f.file("git/loose", 1, 2*time.Hour)
	f.run(Tiers{"git": NestedSubtreesBound(30*day, CountCap(2))})
	for _, repo := range []string{"r1", "r2"} {
		if f.exists("git/"+repo+"/c1") || !f.exists("git/"+repo+"/c2") || !f.exists("git/"+repo+"/c3") {
			t.Fatalf("%s: the cap did not apply per parent", repo)
		}
	}
	if f.exists("git/loose") {
		t.Fatal("a stray file in a tier of trees stayed")
	}
}

func TestResidueTheTableDoesNotNameIsReclaimed(t *testing.T) {
	f := newTierFixture(t)
	f.file("known/a", 1, 100*day)
	f.file("lock", 1, 100*day)
	f.file("forgotten-tier/a/b", 5, 2*time.Hour)
	f.file("fresh-unknown/a", 1, time.Minute)
	f.file("stray-file", 3, 2*time.Hour)
	var delegated []string
	rep, err := Retention{
		Root: f.root,
		Tiers: Tiers{
			"known":   DelegatedBound(),
			"lock":    UnboundedBound("bookkeeping"),
			"missing": FilesBound(day, NoCap()),
		},
		Delegate: func(_ context.Context, tier string) (Tally, error) {
			delegated = append(delegated, tier)
			return Tally{Files: 7, Bytes: 70}, nil
		},
		Now: func() time.Time { return f.now },
	}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(rep.Residue)
	if strings.Join(rep.Residue, ",") != "forgotten-tier,stray-file" {
		t.Fatalf("residue %v", rep.Residue)
	}
	if !f.exists("known/a") || !f.exists("lock") || !f.exists("fresh-unknown") {
		t.Fatal("a known, unbounded or young entry went")
	}
	if len(delegated) != 1 || delegated[0] != "known" {
		t.Fatalf("delegated %v", delegated)
	}
	if rep.Files != 7+2 || rep.Bytes != 70+5+3 {
		t.Fatalf("report %+v", rep)
	}
}

func TestADryRunOfTheTableDeletesNothing(t *testing.T) {
	f := newTierFixture(t)
	f.file("t/old", 4, 10*day)
	f.file("junk/x", 4, 10*day)
	rep, err := Retention{Root: f.root, Tiers: Tiers{"t": FilesBound(day, NoCap())}, DryRun: true, Now: func() time.Time { return f.now }}.Run(context.Background())
	if err != nil || rep.Files != 2 {
		t.Fatalf("report %+v %v", rep, err)
	}
	if !f.exists("t/old") || !f.exists("junk/x") {
		t.Fatal("a dry run deleted")
	}
}

func TestRetentionRemovesReadOnlyBlobs(t *testing.T) {
	f := newTierFixture(t)
	p := f.file("cas/sha256/aa/bb/blob", 3, 10*day)
	os.Chmod(p, 0o400)
	os.Chmod(filepath.Dir(p), 0o500)
	defer os.Chmod(filepath.Dir(p), 0o700)
	f.run(Tiers{})
	if _, err := os.Stat(filepath.Join(f.root, "cas")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("residue holding read-only entries stayed")
	}
}
