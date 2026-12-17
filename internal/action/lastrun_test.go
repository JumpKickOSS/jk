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
// A last run, red or green, lives as long as the age policy keeps records, whether or not a
// record remains: a red one forgotten sooner would let an older green answer.
func TestPruneSweepsLastRunsByAge(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		age    time.Duration
		window time.Duration
		swept  bool
	}{
		{"red, no record, two days old", 48 * time.Hour, 30 * 24 * time.Hour, false},
		{"past the window", 31 * 24 * time.Hour, 30 * 24 * time.Hour, true},
		{"no window", 400 * 24 * time.Hour, 0, false},
		{"inside the grace", 2 * time.Hour, time.Minute, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newLastRunCache(t)
			var k Key
			k[0] = 9
			if err := c.SetLastRun(k, LastRun{Red: true}); err != nil {
				t.Fatal(err)
			}
			if err := c.SetSuite("s", SuiteRun{Key: k}); err != nil {
				t.Fatal(err)
			}
			old := time.Now().Add(-tc.age)
			for _, p := range []string{c.local.lastRunPath(k), c.local.suitePath("s")} {
				if err := os.Chtimes(p, old, old); err != nil {
					t.Fatal(err)
				}
			}
			rep, err := c.Prune(ctx, Policy{Grace: 3 * time.Hour, ActionWindow: tc.window})
			if err != nil {
				t.Fatal(err)
			}
			_, kept := c.LastRun(k)
			_, suite := c.Suite("s")
			if kept == tc.swept || suite == tc.swept {
				t.Errorf("last run kept %v, suite kept %v (%d swept); want swept %v", kept, suite, rep.LastRuns, tc.swept)
			}
		})
	}
}

// A last run that answers is kept by its use, not its writing.
func TestUsedLastRunKeepsIt(t *testing.T) {
	c := newLastRunCache(t)
	var k Key
	k[0] = 7
	if err := c.SetLastRun(k, LastRun{Kept: true}); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(c.local.lastRunPath(k), old, old); err != nil {
		t.Fatal(err)
	}
	c.UsedLastRun(k)
	if _, err := c.Prune(context.Background(), Policy{Grace: time.Hour, ActionWindow: 30 * 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.LastRun(k); !ok {
		t.Error("a last run used now was swept")
	}
}
