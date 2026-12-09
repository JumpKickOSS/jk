package toolchain

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestMain doubles as the fake probe executable: discovery tests copy the test binary into a fake
// home and the descriptor's probe runs it with JK_TC_PROBE=1. It prints the file <exe>.out to the
// stream named in <exe>.stream, counts its runs in <exe>.count, and sleeps when <exe>.sleep exists.
func TestMain(m *testing.M) {
	if os.Getenv("JK_TC_PROBE") == "1" {
		probeHelper()
		return
	}
	os.Exit(m.Run())
}

func probeHelper() {
	exe := os.Args[0]
	f, err := os.OpenFile(exe+".count", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		f.WriteString("x\n")
		f.Close()
	}
	if _, err := os.Stat(exe + ".sleep"); err == nil {
		time.Sleep(20 * time.Second)
	}
	out, _ := os.ReadFile(exe + ".out")
	stream, _ := os.ReadFile(exe + ".stream")
	if strings.TrimSpace(string(stream)) == "stderr" {
		os.Stderr.Write(out)
	} else {
		os.Stdout.Write(out)
	}
	os.Exit(0)
}

// installProbe places a copy of the test binary at home/rel as the fake probe executable.
func installProbe(t *testing.T, home, rel, output, stream string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(home, filepath.FromSlash(exeName(rel, runtime.GOOS)))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(self, dst); err != nil {
		in, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, in, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, dst+".out", output)
	if stream != "" {
		writeFile(t, dst+".stream", stream)
	}
	return dst
}

func probeRuns(t *testing.T, exe string) int {
	b, _ := os.ReadFile(exe + ".count")
	return strings.Count(string(b), "\n")
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// ent is one archive entry for the builders.
type ent struct {
	name string
	body string
	mode int64
	typ  byte // tar type; 0 = regular file
	link string
}

func file(name, body string) ent           { return ent{name: name, body: body, mode: 0o644} }
func exe(name, body string) ent            { return ent{name: name, body: body, mode: 0o755} }
func dir(name string) ent                  { return ent{name: name, typ: tar.TypeDir, mode: 0o755} }
func symlink(name, target string) ent      { return ent{name: name, typ: tar.TypeSymlink, link: target} }
func hardlink(name, target string) ent     { return ent{name: name, typ: tar.TypeLink, link: target} }
func device(name string) ent               { return ent{name: name, typ: tar.TypeChar} }
func withMode(e ent, m int64) ent          { e.mode = m; return e }
func tarGz(t *testing.T, es ...ent) []byte { return gz(t, tarOf(t, es...)) }

func tarOf(t *testing.T, es ...ent) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Mode: e.mode, Linkname: e.link, Typeflag: e.typ, ModTime: time.Unix(1e9, 0)}
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(b)
	zw.Close()
	return buf.Bytes()
}

func zipOf(t *testing.T, es ...ent) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range es {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		switch e.typ {
		case tar.TypeDir:
			h.SetMode(os.ModeDir | 0o755)
			if !strings.HasSuffix(h.Name, "/") {
				h.Name += "/"
			}
		case tar.TypeSymlink:
			h.SetMode(os.ModeSymlink | 0o777)
		default:
			h.SetMode(os.FileMode(e.mode))
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		switch e.typ {
		case tar.TypeSymlink:
			w.Write([]byte(e.link))
		case tar.TypeDir:
		default:
			w.Write([]byte(e.body))
		}
	}
	zw.Close()
	return buf.Bytes()
}

func sha(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// server serves named blobs with Range/If-Range support, counts requests per path, and can be
// told to fail the next requests of a path in several ways.
type server struct {
	*httptest.Server
	mu     sync.Mutex
	blobs  map[string][]byte
	hits   map[string]int
	faults map[string][]fault
	ranges atomic.Int64 // requests that carried a Range header
}

type fault struct {
	status     int    // reply with this status
	retryAfter string // and this Retry-After
	cutAfter   int    // or: send this many bytes of the body, then drop the connection
	ignoreRng  bool   // or: send the whole body with 200 even when a range was asked
}

func newServer(t *testing.T) *server {
	s := &server{blobs: map[string][]byte{}, hits: map[string]int{}, faults: map[string][]fault{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	return s
}

func (s *server) put(path string, b []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[path] = b
	return s.URL + path
}

func (s *server) fail(path string, f ...fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[path] = append(s.faults[path], f...)
}

func (s *server) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

type cutWriter struct {
	http.ResponseWriter
	left int
}

func (c *cutWriter) Write(p []byte) (int, error) {
	if len(p) > c.left {
		p = p[:c.left]
		c.ResponseWriter.Write(p)
		c.ResponseWriter.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}
	c.left -= len(p)
	return c.ResponseWriter.Write(p)
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits[r.URL.Path]++
	b, ok := s.blobs[r.URL.Path]
	var f *fault
	if q := s.faults[r.URL.Path]; len(q) > 0 {
		f = &q[0]
		s.faults[r.URL.Path] = q[1:]
	}
	s.mu.Unlock()
	if r.Header.Get("Range") != "" {
		s.ranges.Add(1)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	if f != nil && f.status != 0 {
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		w.WriteHeader(f.status)
		return
	}
	w.Header().Set("ETag", `"`+sha(b)[:16]+`"`)
	if f != nil && f.ignoreRng {
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		w.WriteHeader(http.StatusOK)
		w.Write(b)
		return
	}
	if f != nil && f.cutAfter > 0 {
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		w.WriteHeader(http.StatusOK)
		cw := &cutWriter{ResponseWriter: w, left: f.cutAfter}
		cw.Write(b)
		return
	}
	http.ServeContent(w, r, "", time.Unix(1e9, 0), bytes.NewReader(b))
}

// clock is a settable time with a sleep that records and returns at once.
type clock struct {
	mu    sync.Mutex
	t     time.Time
	slept []time.Duration
}

func newClock() *clock { return &clock{t: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)} }

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}
func (c *clock) sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.slept = append(c.slept, d)
	c.mu.Unlock()
	return ctx.Err()
}
func (c *clock) sleeps() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.slept...)
}

// noSync stands in for cas.SyncTree: a syncfs flushes the whole filesystem, which under a
// loaded test run costs seconds per install and proves nothing about the store.
func noSync(string) error { return nil }

var linuxAMD = Platform{OS: "linux", Arch: "amd64", Libc: "gnu"}

// newSvc makes a service over a temp store for platform p with a fake clock.
func newSvc(t *testing.T, p Platform, env map[string]string) (*Service, *clock) {
	t.Helper()
	c := newClock()
	s, err := New(Config{Sync: noSync,
		Root: filepath.Join(t.TempDir(), "toolchains"), Platform: p, Now: c.now, Sleep: c.sleep,
		Getenv: func(k string) string { return env[k] }, HomeDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func readAll(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// hostOS is linuxAMD on this machine's OS, for the tests that run what discovery finds (a probe):
// it is named as this OS names executables (bin/rt.exe on Windows).
var hostOS = func() Platform { p := linuxAMD; p.OS = runtime.GOOS; return p }()
