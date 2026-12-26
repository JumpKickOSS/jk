package httpcache_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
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
	if _, err := a.StoreFiles(action.Uploading(context.Background(), true), sp, out, filesAt(small, large)); err != nil {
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

func filesAt(paths ...string) []action.File {
	var out []action.File
	for _, p := range paths {
		out = append(out, action.File{Path: p})
	}
	return out
}

// tier is a service whose record lookups and store answer as the test says, with one large blob.
type tier struct {
	api, store *httptest.Server
	lookups    atomic.Int32
	large      []byte
}

func newTier(t *testing.T, lookup, store http.HandlerFunc) *tier {
	t.Helper()
	x := &tier{large: bytes.Repeat([]byte("y"), 64<<10)}
	x.store = httptest.NewServer(store)
	mux := http.NewServeMux()
	mux.HandleFunc("/v0/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"protocol_versions":[0],"scope":{"write":true},"limits":{"direct_transfer_min_bytes":1}}`)
	})
	mux.HandleFunc("/v0/records/lookup", func(w http.ResponseWriter, r *http.Request) {
		x.lookups.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		lookup(w, r)
	})
	urls := func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"requests":[{"hash":%q,"url":%q}]}`, cas.Sum(x.large), x.store.URL+"/blob?sig=made-up")
	}
	mux.HandleFunc("/v0/blobs/download-urls", urls)
	mux.HandleFunc("/v0/blobs/upload-urls", urls)
	mux.HandleFunc("/v0/blobs/commit", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) })
	x.api = httptest.NewServer(mux)
	t.Cleanup(func() {
		x.api.CloseClientConnections()
		x.api.Close()
		x.store.CloseClientConnections()
		x.store.Close()
	})
	return x
}

func (x *tier) backend(t *testing.T, stall, lookup time.Duration) *httpcache.Backend {
	t.Helper()
	b, err := httpcache.New(httpcache.Config{URL: x.api.URL, Write: true, Stall: stall, Lookup: lookup, Backoff: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func none(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"found":[]}`) }

// An upload states its size (an object store refuses one that does not); a transfer that keeps
// moving is let finish past the stall bound; one that stops ends at it, takes the tier down on a
// read, and names no signature.
func TestTransfersAreBoundByMovement(t *testing.T) {
	const stall = 300 * time.Millisecond
	drip := func(w http.ResponseWriter, x *tier, stopAt int) {
		w.Header().Set("Content-Length", fmt.Sprint(len(x.large)))
		for at := 0; at < len(x.large) && at < stopAt; at += len(x.large) / 8 {
			_, _ = w.Write(x.large[at : at+len(x.large)/8])
			w.(http.Flusher).Flush()
			time.Sleep(stall / 4)
		}
	}
	var x *tier
	var length atomic.Int64
	hold := make(chan struct{})
	defer close(hold)
	var stopAt atomic.Int64
	stopAt.Store(1 << 30)
	x = newTier(t, none, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			length.Store(r.ContentLength)
			_, _ = io.Copy(io.Discard, r.Body)
			return
		}
		at := int(stopAt.Load())
		drip(w, x, at)
		if at < len(x.large) {
			<-hold
		}
	})
	b := x.backend(t, stall, time.Minute)
	d := cas.Sum(x.large)
	file := filepath.Join(t.TempDir(), "large")
	if err := os.WriteFile(file, x.large, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := b.PutBlobs(context.Background(), map[cas.Digest]string{d: file}); err != nil || length.Load() != int64(len(x.large)) {
		t.Errorf("upload: %v, Content-Length %d, want %d", err, length.Load(), len(x.large))
	}
	read := func() (n int, err error) {
		err = b.Fetch(context.Background(), map[cas.Digest]int64{d: int64(len(x.large))}, func(_ cas.Digest, r io.Reader) error {
			got, err := io.ReadAll(r)
			n = len(got)
			return err
		})
		return n, err
	}
	t0 := time.Now()
	if n, err := read(); err != nil || n != len(x.large) || time.Since(t0) < stall {
		t.Errorf("a slow transfer that moves: %d bytes, %v, in %s", n, err, time.Since(t0))
	}
	stopAt.Store(int64(len(x.large) / 2))
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "nothing moved") || strings.Contains(err.Error(), "made-up") {
		t.Errorf("a transfer that stopped: %v", err)
	}
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "down after a failure") {
		t.Errorf("the tier after a stalled read: %v, want it down", err)
	}
}

// A lookup has a total bound, and a service that answers each one slowly is left alone after a few;
// a job that is cancelled says nothing about the service.
func TestLookupsAreBound(t *testing.T) {
	key := action.Lookup{Keys: []action.Key{spec(t, "k").Key}}
	hold := make(chan struct{})
	defer close(hold)
	hangs := newTier(t, func(http.ResponseWriter, *http.Request) { <-hold }, nil)

	b := hangs.backend(t, time.Minute, 5*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	for range 2 {
		if _, err := b.Records(ctx, key); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a cancelled job's lookup: %v", err)
		}
	}
	b = hangs.backend(t, time.Minute, 100*time.Millisecond)
	if _, err := b.Records(context.Background(), key); err == nil || !strings.Contains(err.Error(), "no answer") {
		t.Errorf("a lookup never answered: %v", err)
	}
	asked := hangs.lookups.Load()
	if _, err := b.Records(context.Background(), key); err == nil || hangs.lookups.Load() != asked {
		t.Errorf("the tier after it: %v, asked again: %v", err, hangs.lookups.Load() != asked)
	}

	slow := newTier(t, func(w http.ResponseWriter, r *http.Request) { time.Sleep(60 * time.Millisecond); none(w, r) }, nil)
	b = slow.backend(t, time.Minute, 250*time.Millisecond)
	for range 9 {
		_, _ = b.Records(context.Background(), key)
	}
	if n := slow.lookups.Load(); n != 5 {
		t.Errorf("a slow service was asked %d times, want 5", n)
	}
}

// An address the service hands out is used over https alone, and named without its signature.
func TestSignedAddressesAreHTTPS(t *testing.T) {
	x := newTier(t, none, nil)
	for _, to := range []string{"http://store.example", "ftp://store.example"} {
		real := x.store.URL
		x.store.URL = to
		err := x.backend(t, time.Second, time.Second).Fetch(context.Background(), map[cas.Digest]int64{cas.Sum(x.large): 9},
			func(cas.Digest, io.Reader) error { t.Error("read"); return nil })
		x.store.URL = real
		if err == nil || !strings.Contains(err.Error(), "https only") || !strings.Contains(err.Error(), to) || strings.Contains(err.Error(), "made-up") {
			t.Errorf("%s: %v", to, err)
		}
	}
}
