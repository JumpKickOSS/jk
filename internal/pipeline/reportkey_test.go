package pipeline

import (
	"context"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/cas"
)

// A graph report's key is made of its action's, so a remote cache is asked for a missing report
// only when the action's record here says its key may leave this machine: not for one that holds a
// secret, nor for one whose record is gone.
func TestAReportOfAKeyThatStaysHomeIsNotAskedOfTheRemote(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	remote, err := httpcache.New(httpcache.Config{URL: srv.URL, Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	store, err := cas.Open(filepath.Join(t.TempDir(), "cas"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := action.New(filepath.Join(t.TempDir(), "actions"), store, action.WithRemote(remote))
	if err != nil {
		t.Fatal(err)
	}
	p, ctx := &Pipeline{cache: c}, context.Background()
	for _, tc := range []struct {
		task           string
		home, recorded bool
		asks           int
	}{{"m:shared", false, true, 1}, {"m:home", true, true, 0}, {"m:gone", false, false, 0}} {
		kb := action.NewKey("toy:compile").Task(tc.task).Producer("1")
		if tc.home {
			kb.HostOnly()
		}
		spec, err := kb.Build()
		if err != nil {
			t.Fatal(err)
		}
		if tc.recorded {
			if _, err := c.StoreVerdict(ctx, spec); err != nil {
				t.Fatal(err)
			}
		}
		e := &wsEntry{reportKeys: map[string]action.Key{tc.task: spec.Key}}
		before := srv.Count("records/lookup")
		if _, _, err := p.openReport(ctx, p.reportKey(e, tc.task, "graph", "1")); err == nil {
			t.Errorf("%s: a report nobody stored was opened", tc.task)
		}
		if n := srv.Count("records/lookup") - before; n != tc.asks {
			t.Errorf("%s: the service was asked %d times, want %d", tc.task, n, tc.asks)
		}
	}
}
