package pipeline

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// A fake runtime build: one top directory (stripped on install) holding the kind's marker and
// version file, as a tar.gz or a zip; extra entries are added as given (an escaping one).
type fakeEntry struct {
	name, body, link string
}

func fakeRuntime(t *testing.T, format, version string, extra ...fakeEntry) []byte {
	t.Helper()
	top := "acme-" + version + "/"
	files := append([]fakeEntry{{name: top + "bin/acme", body: "#!/bin/sh\n"}, {name: top + "VERSION", body: version + "\n"}}, extra...)
	var buf bytes.Buffer
	switch format {
	case "tar.gz":
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		for _, f := range files {
			h := &tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}
			if f.link != "" {
				h = &tar.Header{Name: f.name, Mode: 0o777, Typeflag: tar.TypeSymlink, Linkname: f.link}
			}
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			if f.link == "" {
				_, _ = tw.Write([]byte(f.body))
			}
		}
		_ = tw.Close()
		_ = gz.Close()
	case "zip":
		zw := zip.NewWriter(&buf)
		for _, f := range files {
			w, err := zw.Create(f.name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(f.body))
		}
		_ = zw.Close()
	}
	return buf.Bytes()
}

func sha(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// bootFixture is a pipeline whose one pack's host runs on kind acmert 3, nothing of which is
// installed, and whose host.toolchainDownloads lists the given entries under the server's base
// (the mirror variable points there; baseUrl is a host that does not answer).
type bootFixture struct {
	p     *Pipeline
	root  string
	gets  atomic.Int32
	mu    sync.Mutex
	files map[string][]byte                                      // path -> bytes
	serve func(w http.ResponseWriter, r *http.Request, b []byte) // default http.ServeContent
	srv   *httptest.Server
}

func newBootFixture(t *testing.T, entries []protocol.ToolchainCatalogEntry, files map[string][]byte) *bootFixture {
	t.Helper()
	f := &bootFixture{root: t.TempDir(), files: files}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.gets.Add(1)
		f.mu.Lock()
		b, ok := f.files[strings.TrimPrefix(r.URL.Path, "/mirror/")]
		serve := f.serve
		f.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if serve != nil {
			serve(w, r, b)
			return
		}
		http.ServeContent(w, r, "a", time.Unix(0, 0), bytes.NewReader(b))
	}))
	t.Cleanup(f.srv.Close)
	t.Setenv("JK_TEST_ACME_MIRROR", f.srv.URL+"/mirror/")
	for _, k := range []string{"JK_OFFLINE", "JK_TOOLCHAIN_DOWNLOAD", toolchain.DiscoverEnv} {
		t.Setenv(k, "")
	}
	d := staticDescriptor(t, filepath.Join(f.root, "no-runtimes"))
	desc, _ := json.Marshal(d)
	hd, _ := json.Marshal(pack.HostDownloads{Source: "Acme Builds", BaseURL: "https://acme.invalid/dl/", BaseURLEnv: "JK_TEST_ACME_MIRROR", Entries: entries})
	packs := filepath.Join(f.root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","toolchainDownloads":"runtime.json","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
		"runtime.json":  string(hd),
	})
	p, err := New(Config{Home: filepath.Join(f.root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close(context.Background()) })
	// The same store with quick retries and a short stall, so the failure cases end in
	// milliseconds.
	if p.tools, err = toolchain.New(toolchain.Config{Root: p.tools.Root(), Retry: toolchain.RetryPolicy{Attempts: 3, Base: time.Millisecond},
		StallTimeout: 300 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	p.registerToolchains()
	f.p = p
	return f
}

func entryFor(format, version, rel string, b []byte) protocol.ToolchainCatalogEntry {
	plat := toolchain.HostPlatform()
	plat.Libc = ""
	return protocol.ToolchainCatalogEntry{Vendor: "acme", Version: version, Platform: plat, URL: rel, SHA256: sha(b),
		SizeBytes: int64(len(b)), Archive: format, StripComponents: 1}
}

// storeEmpty reports what the store holds besides its bookkeeping: nothing after a failure.
func (f *bootFixture) leftovers(t *testing.T) []string {
	t.Helper()
	var out []string
	root := f.p.tools.Root()
	for _, dir := range []string{"acmert", ".stage", ".downloads"} {
		es, _ := os.ReadDir(filepath.Join(root, dir))
		for _, e := range es {
			out = append(out, dir+"/"+e.Name())
		}
	}
	return out
}

type jobCapture struct {
	mu     sync.Mutex
	notes  []string
	events []protocol.JobEvent
}

func (c *jobCapture) ctx(base context.Context) context.Context {
	ctx := pack.WithNotes(base, func(s string) { c.mu.Lock(); c.notes = append(c.notes, s); c.mu.Unlock() })
	return pack.WithEvents(ctx, func(e protocol.JobEvent) { c.mu.Lock(); c.events = append(c.events, e); c.mu.Unlock() })
}

// The host's runtime is downloaded once from the pack's pinned list (through the mirror
// variable), verified, installed into the store where `jk toolchain install` puts it, and the
// job is told what, from where, how large, with live progress; a tar.gz and a zip alike.
func TestHostToolchainBootstrap(t *testing.T) {
	for _, format := range []string{"tar.gz", "zip"} {
		t.Run(format, func(t *testing.T) {
			b := fakeRuntime(t, format, "3.4.1")
			f := newBootFixture(t, []protocol.ToolchainCatalogEntry{entryFor(format, "3.4.1", "v3.4.1/acme."+format, b)},
				map[string][]byte{"v3.4.1/acme." + format: b})
			var job jobCapture
			home, err := resolver{f.p}.ResolveHost(job.ctx(context.Background()), "acmert", "3")
			if err != nil {
				t.Fatal(err)
			}
			want := filepath.Join(f.p.tools.Root(), "acmert", "3.4.1")
			if home != want {
				t.Errorf("home %s, want the store's %s", home, want)
			}
			if _, err := os.Stat(filepath.Join(home, "bin", "acme")); err != nil {
				t.Errorf("the runtime is not unpacked: %v", err)
			}
			if inst, ok := f.p.tools.Lookup("acmert", "3.4.1"); !ok || inst.SHA256 != sha(b) || !inst.Managed {
				t.Errorf("store install %+v %v", inst, ok)
			}
			all := strings.Join(job.notes, "\n")
			for _, w := range []string{"downloading acmert 3.4.1", "Acme Builds, 127.0.0.1", "toolchain-download=false refuses", "is installed in " + home} {
				if !strings.Contains(all, w) {
					t.Errorf("notes %q lack %q", all, w)
				}
			}
			var settled bool
			for _, e := range job.events {
				if d, ok := e.(*protocol.Downloads); ok && d.Settled == 1 {
					settled = true
				}
			}
			if !settled {
				t.Errorf("no settled Downloads event among %d", len(job.events))
			}
			if n := f.gets.Load(); n != 1 {
				t.Errorf("%d requests, want 1", n)
			}
			// Again (another job, the memo forgotten): installed, nothing fetched.
			f.p.forgetHome(home)
			if h2, err := (resolver{f.p}).ResolveHost(context.Background(), "acmert", "3"); err != nil || h2 != home {
				t.Errorf("second resolve %s %v", h2, err)
			}
			if n := f.gets.Load(); n != 1 {
				t.Errorf("%d requests after a second resolve, want 1", n)
			}
		})
	}
}

// Every way the download can go wrong leaves nothing in the store and says what to run.
func TestHostToolchainBootstrapRefusals(t *testing.T) {
	good := fakeRuntime(t, "tar.gz", "3.4.1")
	escaping := fakeRuntime(t, "tar.gz", "3.4.1", fakeEntry{name: "acme-3.4.1/../../evil", body: "x"})
	linkOut := fakeRuntime(t, "tar.gz", "3.4.1", fakeEntry{name: "acme-3.4.1/lib/out", link: "../../../../outside"})
	tests := []struct {
		name    string
		entry   protocol.ToolchainCatalogEntry
		body    []byte
		serve   func(w http.ResponseWriter, r *http.Request, b []byte)
		ctx     func(context.Context) context.Context
		home    map[string]string // files under the jk home
		want    []string
		fetches bool
	}{
		{name: "bad digest", entry: func() protocol.ToolchainCatalogEntry {
			e := entryFor("tar.gz", "3.4.1", "a.tar.gz", good)
			e.SHA256 = sha([]byte("other bytes"))
			return e
		}(), body: good, want: []string{"digest mismatch", "nothing was installed", "jk toolchain install acmert 3"}, fetches: true},
		{name: "truncated", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", good), body: good,
			serve: func(w http.ResponseWriter, r *http.Request, b []byte) {
				w.Header().Set("Content-Length", fmt.Sprint(len(b)))
				_, _ = w.Write(b[:len(b)/2])
				w.(http.Flusher).Flush()
				panic(http.ErrAbortHandler)
			}, want: []string{"could not download", "nothing was installed"}, fetches: true},
		{name: "stalled", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", good), body: good,
			serve: func(w http.ResponseWriter, r *http.Request, b []byte) {
				w.Header().Set("Content-Length", fmt.Sprint(len(b)))
				w.WriteHeader(http.StatusOK)
				w.(http.Flusher).Flush()
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
			}, want: []string{"nothing received for", "nothing was installed"}, fetches: true},
		{name: "escaping entry", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", escaping), body: escaping,
			want: []string{"unsafe archive"}, fetches: true},
		{name: "link out of the tree", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", linkOut), body: linkOut,
			want: []string{"unsafe archive"}, fetches: true},
		{name: "offline job", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", good), body: good,
			ctx: pack.WithOffline, want: []string{"the build is offline", "jk toolchain install acmert 3"}},
		{name: "downloads off in the job's environment", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", good), body: good,
			ctx: func(c context.Context) context.Context {
				return pack.WithJobEnv(c, map[string]string{"JK_TOOLCHAIN_DOWNLOAD": "0"})
			}, want: []string{"automatic toolchain downloads are off", "JK_TOOLCHAIN_DOWNLOAD", "jk toolchain install acmert 3"}},
		{name: "downloads off in config.toml", entry: entryFor("tar.gz", "3.4.1", "a.tar.gz", good), body: good,
			home: map[string]string{"config.toml": "[config]\ntoolchain-download = false\n"},
			want: []string{"automatic toolchain downloads are off", "config.toml"}},
		{name: "no platform build", entry: func() protocol.ToolchainCatalogEntry {
			e := entryFor("tar.gz", "3.4.1", "a.tar.gz", good)
			e.Platform = protocol.Platform{OS: "plan9", Arch: "mips"}
			return e
		}(), body: good, want: []string{"no acmert satisfies 3", "pins no build for", "install one yourself"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newBootFixture(t, []protocol.ToolchainCatalogEntry{tt.entry}, map[string][]byte{"a.tar.gz": tt.body})
			f.serve = tt.serve
			writeFiles(t, f.p.cfg.Home, tt.home)
			ctx := context.Background()
			if tt.ctx != nil {
				ctx = tt.ctx(ctx)
			}
			start := time.Now()
			_, err := resolver{f.p}.ResolveHost(ctx, "acmert", "3")
			if err == nil {
				t.Fatal("resolved")
			}
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("took %s", took)
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
			if got := f.gets.Load() > 0; got != tt.fetches {
				t.Errorf("fetched %v, want %v", got, tt.fetches)
			}
			if l := f.leftovers(t); len(l) > 0 && tt.name != "truncated" && tt.name != "stalled" {
				t.Errorf("left in the store: %v", l)
			} else if len(l) > 0 && strings.HasPrefix(l[0], "acmert/") {
				t.Errorf("a half install is visible: %v", l)
			}
			if _, err := os.Stat(filepath.Join(f.p.tools.Root(), "..", "evil")); err == nil {
				t.Error("an entry escaped the tree")
			}
		})
	}
}

// A host that does not answer fails at once, with nothing left behind.
func TestHostToolchainBootstrapUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now: connection refused
	good := fakeRuntime(t, "tar.gz", "3.4.1")
	e := entryFor("tar.gz", "3.4.1", "http://"+addr+"/a.tar.gz", good)
	f := newBootFixture(t, []protocol.ToolchainCatalogEntry{e}, nil)
	start := time.Now()
	_, err = resolver{f.p}.ResolveHost(context.Background(), "acmert", "3")
	if err == nil || !strings.Contains(err.Error(), "nothing was installed") {
		t.Fatalf("error %v", err)
	}
	if took := time.Since(start); took > 10*time.Second { // Windows takes about 2 s to refuse a loopback connection
		t.Errorf("took %s to give up on a refused connection", took)
	}
	if l := f.leftovers(t); len(l) > 0 {
		t.Errorf("left in the store: %v", l)
	}
}

// A download cut short resumes where it stopped (Range) and installs.
func TestHostToolchainBootstrapResumes(t *testing.T) {
	good := fakeRuntime(t, "tar.gz", "3.4.1")
	f := newBootFixture(t, []protocol.ToolchainCatalogEntry{entryFor("tar.gz", "3.4.1", "a.tar.gz", good)}, map[string][]byte{"a.tar.gz": good})
	var ranged atomic.Bool
	f.serve = func(w http.ResponseWriter, r *http.Request, b []byte) {
		if f.gets.Load() == 1 {
			w.Header().Set("Content-Length", fmt.Sprint(len(b)))
			w.Header().Set("ETag", `"x"`)
			_, _ = w.Write(b[:len(b)/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		}
		if r.Header.Get("Range") != "" {
			ranged.Store(true)
		}
		w.Header().Set("ETag", `"x"`)
		http.ServeContent(w, r, "a", time.Unix(0, 0), bytes.NewReader(b))
	}
	if _, err := (resolver{f.p}).ResolveHost(context.Background(), "acmert", "3"); err != nil {
		t.Fatal(err)
	}
	if !ranged.Load() || f.gets.Load() != 2 {
		t.Errorf("requests %d, resumed with Range %v", f.gets.Load(), ranged.Load())
	}
}

// Jobs that need the host at once download it once, and only the one that downloads says so, on
// its job and in jkd's log; the others wait on the install lock and say nothing (JK-71W0D: 43
// "host toolchain download" lines and 43 jobs told "downloading" for one request).
func TestHostToolchainBootstrapConcurrent(t *testing.T) {
	good := fakeRuntime(t, "tar.gz", "3.4.1")
	f := newBootFixture(t, []protocol.ToolchainCatalogEntry{entryFor("tar.gz", "3.4.1", "a.tar.gz", good)}, map[string][]byte{"a.tar.gz": good})
	f.serve = func(w http.ResponseWriter, r *http.Request, b []byte) {
		time.Sleep(200 * time.Millisecond) // the others arrive while this one downloads
		http.ServeContent(w, r, "a", time.Unix(0, 0), bytes.NewReader(b))
	}
	var logged syncBuffer
	f.p.log = slog.New(slog.NewTextHandler(&logged, nil))
	const n = 8
	homes := make([]string, n)
	errs := make([]error, n)
	jobs := make([]jobCapture, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			homes[i], errs[i] = resolver{f.p}.ResolveHost(jobs[i].ctx(context.Background()), "acmert", "3")
		}()
	}
	wg.Wait()
	for i := range n {
		if errs[i] != nil || homes[i] != homes[0] {
			t.Errorf("caller %d: %s %v", i, homes[i], errs[i])
		}
	}
	if g := f.gets.Load(); g != 1 {
		t.Errorf("%d downloads, want 1", g)
	}
	log := logged.String()
	for _, w := range []string{`msg="host toolchain download"`, `msg="host toolchain installed"`} {
		if c := strings.Count(log, w); c != 1 {
			t.Errorf("%d log lines %s, want 1:\n%s", c, w, log)
		}
	}
	told, quiet := 0, 0
	for i := range jobs {
		all := strings.Join(jobs[i].notes, "\n")
		switch {
		case strings.Contains(all, "downloading acmert 3.4.1") && strings.Contains(all, "is installed in "+homes[0]):
			told++
		case all == "" && len(jobs[i].events) == 0:
			quiet++
		default:
			t.Errorf("job %d: notes %q, %d events", i, all, len(jobs[i].events))
		}
	}
	if told != 1 || quiet != n-1 {
		t.Errorf("%d jobs told of the download and %d quiet, want 1 and %d", told, quiet, n-1)
	}
}

// syncBuffer is a bytes.Buffer safe for concurrent writers (a logger's handler).
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// `jk toolchain install` of the host's line works with nothing installed and no host (the pinned
// list is the kind's inline catalog), and is not refused by the automatic downloads setting: the
// user asked for it.
func TestToolchainInstallFromHostDownloads(t *testing.T) {
	good := fakeRuntime(t, "zip", "3.4.1")
	f := newBootFixture(t, []protocol.ToolchainCatalogEntry{entryFor("zip", "3.4.1", "a.zip", good)}, map[string][]byte{"a.zip": good})
	t.Setenv("JK_TOOLCHAIN_DOWNLOAD", "false")
	res, err := f.p.toolchainInstall(context.Background(), protocol.ToolchainsParams{Kind: "acmert", Request: "3"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Installs) != 1 || res.Installs[0].Identity != "3.4.1" || !res.Changed {
		t.Errorf("installs %+v changed %v notes %v", res.Installs, res.Changed, res.Notes)
	}
	if _, err := (resolver{f.p}).ResolveHost(context.Background(), "acmert", "3"); err != nil {
		t.Errorf("the host does not find the install: %v", err)
	}
	if g := f.gets.Load(); g != 1 {
		t.Errorf("%d downloads, want 1", g)
	}
	_, err = f.p.toolchainInstall(context.Background(), protocol.ToolchainsParams{Kind: "acmert", Request: "4"})
	if err == nil || !strings.Contains(err.Error(), "no acmert satisfies 4") {
		t.Errorf("a line nothing lists: %v", err)
	}
}

// Outside a job (jk new, jk toolchain install) the host's runtime download is the request's
// progress: from the URL and size to done with the install's home, and no note anywhere.
func TestHostToolchainBootstrapProgress(t *testing.T) {
	b := fakeRuntime(t, "tar.gz", "3.4.1")
	f := newBootFixture(t, []protocol.ToolchainCatalogEntry{entryFor("tar.gz", "3.4.1", "v3.4.1/acme.tar.gz", b)},
		map[string][]byte{"v3.4.1/acme.tar.gz": b})
	var mu sync.Mutex
	var sent []protocol.ProgressParams
	ctx := pack.WithProgress(context.Background(), func(p protocol.ProgressParams) { mu.Lock(); sent = append(sent, p); mu.Unlock() })
	home, err := resolver{f.p}.ResolveHost(ctx, "acmert", "3")
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) < 2 {
		t.Fatalf("progress %+v", sent)
	}
	first, last := sent[0], sent[len(sent)-1]
	if first.Phase != protocol.PhaseDownload || !strings.HasSuffix(first.Detail, "v3.4.1/acme.tar.gz") || first.Total != int64(len(b)) ||
		first.Title != "acmert 3.4.1" || first.ID == "" {
		t.Errorf("first progress %+v", first)
	}
	if last.Phase != protocol.PhaseDone || last.Detail != home || last.ID != first.ID {
		t.Errorf("last progress %+v, want done in %s", last, home)
	}
}
