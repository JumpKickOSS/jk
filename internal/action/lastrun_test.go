package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
)

func newLastRunCache(t *testing.T) *Cache {
	t.Helper()
	root := t.TempDir()
	store, err := cas.Open(filepath.Join(root, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(filepath.Join(root, "actions"), store)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestLastRunIsReplaced: a stable key holds one last run, the newest written; a suite one stable
// key; neither is there before it is written.
func TestLastRunIsReplaced(t *testing.T) {
	c := newLastRunCache(t)
	var k, rec Key
	k[0], rec[0] = 1, 2
	if _, ok := c.LastRun(k); ok {
		t.Fatal("a last run before any was written")
	}
	for _, lr := range []LastRun{
		{Kept: true, Key: rec, Reads: []byte(`{"env":["A"]}`), Values: map[string]string{"env:A": "x"}},
		{Red: true},
		{Why: "it was cancelled", OutReads: []string{"/o/a.txt"}},
	} {
		if err := c.SetLastRun(k, lr); err != nil {
			t.Fatal(err)
		}
		got, ok := c.LastRun(k)
		if !ok || got.Red != lr.Red || got.Kept != lr.Kept || got.Key != lr.Key || got.Why != lr.Why || len(got.OutReads) != len(lr.OutReads) {
			t.Errorf("last run %+v, want %+v", got, lr)
		}
	}
	if _, ok := c.Suite("ws\x00.\x00app:java:test"); ok {
		t.Fatal("a suite before any was written")
	}
	if err := c.SetSuite("ws\x00.\x00app:java:test", SuiteRun{Key: k, Rest: "r", Names: map[string]string{"names:.": "names:a"}}); err != nil {
		t.Fatal(err)
	}
	if got, ok := c.Suite("ws\x00.\x00app:java:test"); !ok || got.Key != k || got.Names["names:."] != "names:a" {
		t.Errorf("suite %+v", got)
	}
}

// TestPruneSweepsLastRunsNoRecordLeadsTo: past the grace, a last run whose stable key no record
// names goes, and a suite whose last run went goes with it; one a record names stays.
func TestPruneSweepsLastRunsNoRecordLeadsTo(t *testing.T) {
	ctx := context.Background()
	c := newLastRunCache(t)
	var orphan Key
	orphan[0] = 9
	if err := c.SetLastRun(orphan, LastRun{Red: true}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSuite("s", SuiteRun{Key: orphan}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{c.local.lastRunPath(orphan), c.local.suitePath("s")} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := c.Prune(ctx, Policy{Grace: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if rep.LastRuns != 2 {
		t.Errorf("swept %d last-run and suite files, want 2", rep.LastRuns)
	}
	if _, ok := c.LastRun(orphan); ok {
		t.Error("the orphan last run stayed")
	}
	if _, ok := c.Suite("s"); ok {
		t.Error("the orphan suite stayed")
	}
}
