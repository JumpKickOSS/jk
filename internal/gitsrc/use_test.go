package gitsrc

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// A checkout stamps its tree and its mirror as used; an unused one can be evicted, record and
// stamp with it, and the next checkout lays the tree down again. One used since the cut, or whose
// repository a fetch or a checkout holds, stays.
func TestEvictByUse(t *testing.T) {
	dir, url, git := repo(t)
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	git("add", ".")
	git("commit", "-q", "-m", "one")
	commit := git("rev-parse", "HEAD")
	ctx := context.Background()
	s := &Store{Dir: t.TempDir()}
	f, err := s.Checkout(ctx, nil, url, commit, false)
	if err != nil {
		t.Fatal(err)
	}
	all := s.ByUse(ctx)
	if len(all) != 2 {
		t.Fatalf("the store holds %+v, want the mirror and the tree", all)
	}
	hour := time.Now().Add(-time.Hour)
	for _, k := range all {
		if _, err := os.Stat(k.Path + ".used"); err != nil || k.Bytes == 0 || time.Since(k.LastUsed) > time.Minute {
			t.Errorf("%+v: no stamp of this use (%v)", k, err)
		}
		if s.Evict(k, hour) {
			t.Errorf("%s used just now was removed", k.Path)
		}
	}
	old := time.Now().Add(-40 * 24 * time.Hour)
	age := func() {
		for _, k := range all {
			if err := os.Chtimes(k.Path+".used", old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	age()
	// Used again after the listing: a cached checkout stamps it.
	if _, err := s.Checkout(ctx, nil, url, commit, true); err != nil {
		t.Fatal(err)
	}
	for _, k := range all {
		if k.Path == f.Dir && s.Evict(k, hour) {
			t.Error("a tree used since it was listed was removed")
		}
	}
	age()
	unlock, err := s.lock(context.Background(), urlKey(url))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range all {
		if s.Evict(k, hour) {
			t.Errorf("%s was removed while its repository is in use", k.Path)
		}
	}
	unlock()
	for _, k := range all {
		if !s.Evict(k, hour) {
			t.Errorf("%s stayed", k.Path)
		}
	}
	for _, p := range []string{f.Dir, f.Dir + ".complete", f.Dir + ".used", filepath.Join(s.Dir, "db", urlKey(url)), filepath.Dir(f.Dir)} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s was left", p)
		}
	}
	again, err := s.Checkout(ctx, nil, url, commit, false)
	if err != nil || !reflect.DeepEqual(again, f) {
		t.Fatalf("the next checkout: %+v %v, want %+v", again, err, f)
	}
}
