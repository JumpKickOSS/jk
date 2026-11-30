package pipeline

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// A plan's resolved packages not in the store are fetched in the background (the test
// dependencies of a build that skips the tests); offline, none is; a file the store holds is not
// fetched again.
func TestPrefetchPackagesFetchesWhatTheStoreLacks(t *testing.T) {
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	writeFiles(t, filepath.Join(root, "repo"), map[string]string{"t-1.0.jar": "test jar", "o-1.0.jar": "offline jar"})
	fileURL := func(name string) string {
		u := (&url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(root, "repo", name))}).String()
		if !strings.HasPrefix(u, "file:///") {
			u = "file:///" + strings.TrimPrefix(u, "file://")
		}
		return u
	}
	file := func(name, body string) protocol.PackageFile {
		return protocol.PackageFile{Name: name, URL: fileURL(name), Digest: digestOf([]byte(body))}
	}
	plan := func(f protocol.PackageFile) *pack.Plan {
		return &pack.Plan{Packages: map[string][]protocol.ResolvedPackage{
			"java": {{Package: "maven:x:" + f.Name, Version: "1.0", Files: []protocol.PackageFile{f}}}}}
	}
	t1, o1 := file("t-1.0.jar", "test jar"), file("o-1.0.jar", "offline jar")
	f := &packageFetcher{p: p}
	p.prefetchPackages(context.Background(), plan(t1), f)
	p.prefetchPackages(context.Background(), plan(o1), &packageFetcher{p: p, offline: true})
	deadline := time.Now().Add(10 * time.Second)
	for !f.inStore(t1) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !f.inStore(t1) {
		t.Fatal("the package the store lacked was not fetched in the background")
	}
	if f.inStore(o1) {
		t.Error("an offline job's plan fetched a package")
	}
	p.mu.Lock()
	n := len(p.prefetchedFiles)
	p.mu.Unlock()
	p.prefetchPackages(context.Background(), plan(t1), f)
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.prefetchedFiles) != n {
		t.Errorf("a file in the store was taken on again")
	}
}

// Two fetchers (a job's and a background prefetch's) asking for the same file at once share one
// download: they would otherwise write the same partial file, and one of them fail.
func TestTwoFetchersShareOneDownload(t *testing.T) {
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	body := []byte(strings.Repeat("jar bytes ", 1<<14))
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	pkg := protocol.ResolvedPackage{Package: "maven:x:a", Version: "1.0"}
	file := protocol.PackageFile{Name: "a-1.0.jar", URL: srv.URL + "/a-1.0.jar", Digest: digestOf(body)}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = (&packageFetcher{p: p}).Fetch(context.Background(), pkg, file)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("fetcher %d: %v", i, err)
		}
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("%d downloads of one file, want 1", n)
	}
}
