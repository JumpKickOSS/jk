package httpcache_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/action/httpcache"
	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/internal/cas"
)

func newCache(t *testing.T, b *httpcache.Backend, opts ...action.Option) *action.Cache {
	t.Helper()
	dir := t.TempDir()
	st, err := cas.Open(filepath.Join(dir, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := action.New(filepath.Join(dir, "actions"), st, append([]action.Option{action.WithRemote(b)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func spec(t *testing.T, name string) action.Spec {
	t.Helper()
	s, err := action.NewKey("test:compile").Task("m:compile").Producer("1").Value("name", name).Build()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A record one cache stores reaches another through the service: its small blob inline, its large
// one through a signed URL the credential never goes to; then a lookup in the second cache
// restores both.
func TestRoundTrip(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "s3cret"
	srv.DirectMin = 1024
	mk := func(write bool) *httpcache.Backend {
		b, err := httpcache.New(httpcache.Config{URL: srv.URL, Write: write, Authorization: "Bearer s3cret", Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a := newCache(t, mk(true), action.WithUploads(action.Namespaces{"test": true}))
	out := t.TempDir()
	small, large := filepath.Join(out, "a.txt"), filepath.Join(out, "big.bin")
	if err := os.WriteFile(small, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, bytes.Repeat([]byte("x"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	sp := spec(t, "one")
	if _, err := a.StoreFiles(action.Uploading(context.Background(), true), sp, out, []string{small, large}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.FlushUploads(ctx); err != nil {
		t.Fatal(err)
	}
	if done, failed := a.UploadStats(); done != 1 || failed != 0 || srv.Records() != 1 || srv.Blobs() != 2 {
		t.Fatalf("uploads done %d failed %d; the service holds %d records, %d blobs", done, failed, srv.Records(), srv.Blobs())
	}
	if srv.Count("store PUT") != 1 {
		t.Fatalf("the large blob did not go through a signed URL: %v", srv.Calls)
	}

	b := newCache(t, mk(false))
	r, ok := b.Restorable(context.Background(), sp.Key, action.Want{})
	if !ok || r == nil {
		t.Fatalf("the second cache does not find the record")
	}
	dst := t.TempDir()
	if ok, err := b.RestoreMapped(context.Background(), r, func(rel string) string { return filepath.Join(dst, rel) }); !ok || err != nil {
		t.Fatalf("restore: %v %v", ok, err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "big.bin")); len(got) != 4096 {
		t.Fatalf("big.bin restored as %d bytes", len(got))
	}
	if srv.Count("store GET") != 1 {
		t.Fatalf("the large blob was not read through a signed URL: %v", srv.Calls)
	}
}

// A read-only service turns writes off for good; a wrong token is a miss, never an error that
// fails a build; plain http to another host is refused.
func TestRefusals(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.ReadOnly = true
	b, err := httpcache.New(httpcache.Config{URL: srv.URL, Write: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.PutRecord(context.Background(), spec(t, "x").Key, []byte("r")); !errors.Is(err, action.ErrWritesRefused) {
		t.Fatalf("read-only put: %v", err)
	}
	if b.Writable() {
		t.Fatal("still writable after a refusal")
	}

	srv.Token = "right"
	bad, _ := httpcache.New(httpcache.Config{URL: srv.URL, Authorization: "Bearer wrong", Backoff: time.Hour})
	c := newCache(t, bad)
	if _, ok := c.Restorable(context.Background(), spec(t, "y").Key, action.Want{}); ok {
		t.Fatal("a refused lookup was a hit")
	}
	if _, err := bad.Records(context.Background(), action.Lookup{Keys: []action.Key{spec(t, "y").Key}}); err == nil {
		t.Fatal("the tier is not down after a failure")
	}

	for _, u := range []string{"http://cache.example/jk", "https://user:pw@cache.example", "ftp://x"} {
		if _, err := httpcache.New(httpcache.Config{URL: u}); err == nil {
			t.Errorf("%s accepted", u)
		}
	}
	if _, err := httpcache.New(httpcache.Config{URL: "http://127.0.0.1:9/jk"}); err != nil {
		t.Errorf("loopback http refused: %v", err)
	}
}

// A service that gives this client no write scope is said once, at the first upload tried, and
// never on reads alone: a machine whose builds never upload (CI set by hand on a laptop) logs
// nothing of it.
func TestNoWriteScopeSaidOnlyWhenUploading(t *testing.T) {
	srv := cachetest.New()
	defer srv.Close()
	srv.ReadOnly = true
	var said []string
	b, err := httpcache.New(httpcache.Config{URL: srv.URL, Write: true, Version: "test", Log: func(m string) { said = append(said, m) }})
	if err != nil {
		t.Fatal(err)
	}
	k := spec(t, "x").Key
	if _, err := b.Records(context.Background(), action.Lookup{Keys: []action.Key{k}}); err != nil {
		t.Fatal(err)
	}
	if len(said) != 0 || !b.Writable() {
		t.Fatalf("a read alone said %q (writable %v)", said, b.Writable())
	}
	for range 2 {
		if err := b.PutRecord(context.Background(), k, []byte("r")); !errors.Is(err, action.ErrWritesRefused) {
			t.Fatalf("put without write scope: %v", err)
		}
	}
	if len(said) != 1 || !strings.Contains(said[0], "takes no writes from this client") || b.Writable() {
		t.Fatalf("an upload tried said %q (writable %v)", said, b.Writable())
	}
	if srv.Records() != 0 {
		t.Fatal("a record was stored")
	}
}

// A service that refuses the client's credential (401, 403) gives it no seed any more; one that is
// overloaded says nothing of the seed it gave before.
func TestKeySeedRefused(t *testing.T) {
	for status, refused := range map[int]bool{401: true, 403: true, 429: false, 503: false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		b, err := httpcache.New(httpcache.Config{URL: srv.URL, Version: "test"})
		if err != nil {
			t.Fatal(err)
		}
		if _, seed, err := b.KeySeed(context.Background()); err == nil || seed != nil || errors.Is(err, action.ErrSeedRefused) != refused {
			t.Errorf("%d: %v, want refused %v", status, err, refused)
		}
		srv.Close()
	}
}
