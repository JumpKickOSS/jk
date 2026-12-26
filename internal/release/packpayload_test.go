package release

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// payloadSite is a release site serving one pack payload, and the stub that names it.
type payloadSite struct {
	stub    string
	payload *PackPayload
	archive []byte
	srv     *httptest.Server
	gets    atomic.Int32
	// cut, while set, ends the first response after half the archive.
	cut atomic.Bool
}

func newPayloadSite(t *testing.T) *payloadSite {
	t.Helper()
	big := make([]byte, 500000) // 500 kB that do not compress: a download long enough to cut
	_, _ = rand.Read(big)
	archive, err := pack("jk-pack-demo-1.2.3.tar.gz", []Entry{
		{Path: "lib/host.jar", Data: big, Mode: 0o644},
		{Path: "guards/starter/jk-guards.toml", Data: []byte("[guards]\n"), Mode: 0o644},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256(archive)
	s := &payloadSite{archive: archive, payload: &PackPayload{Pack: "demo", Version: "1.2.3", Archive: "jk-pack-demo-1.2.3.tar.gz",
		SHA256: hex.EncodeToString(h[:]), Size: int64(len(archive))}}
	s.stub = filepath.Join(t.TempDir(), "demo")
	for f, body := range map[string]string{"pack.json": `{"pack":"demo"}`, "describe.json": `{}`, "bin/helper": "#!/bin/sh\n"} {
		p := filepath.Join(s.stub, filepath.FromSlash(f))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := json.Marshal(s.payload)
	if err := os.WriteFile(filepath.Join(s.stub, PayloadFile), b, 0o644); err != nil {
		t.Fatal(err)
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/1.2.3/jk-pack-demo-1.2.3.tar.gz" {
			http.NotFound(w, r)
			return
		}
		s.gets.Add(1)
		if s.cut.CompareAndSwap(true, false) {
			w.Header().Set("Content-Length", itoa(len(s.archive)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(s.archive[:len(s.archive)/2])
			if hj, ok := w.(http.Hijacker); ok {
				c, _, _ := hj.Hijack()
				c.Close()
			}
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(s.archive))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

// roundTrip is an http.RoundTripper made of a function.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func itoa(n int) string    { return jsonNum(n) }
func jsonNum(n int) string { b, _ := json.Marshal(n); return string(b) }

func (s *payloadSite) fetch(home string) PackFetch {
	return PackFetch{Home: home, Stub: s.stub, Payload: s.payload, Base: s.srv.URL}
}

func TestPackPayloadFirstUse(t *testing.T) {
	s := newPayloadSite(t)
	home := t.TempDir()
	p, err := ReadPackPayload(s.stub)
	if err != nil || p == nil || *p != *s.payload {
		t.Fatalf("ReadPackPayload: %+v %v", p, err)
	}
	if _, ok := PackPayloadInstalled(home, p); ok {
		t.Fatal("installed before any install")
	}
	var steps []Step
	var last int64
	f := s.fetch(home)
	f.Progress = func(st Step) {
		steps = append(steps, st)
		if st.Phase == "download" {
			last = st.Done
		}
	}
	dir, err := InstallPackPayload(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	if dir != PackPayloadDir(home, p) {
		t.Errorf("dir %s", dir)
	}
	for _, f := range []string{"lib/host.jar", "guards/starter/jk-guards.toml", "pack.json", "describe.json", "bin/helper", PayloadFile} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil {
			t.Errorf("the installed pack has no %s", f)
		}
	}
	if fi, err := os.Stat(filepath.Join(dir, "bin", "helper")); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm()&0o100 == 0 { // Windows has no execute bit
		t.Errorf("the stub's helper lost its mode: %v", err)
	}
	if last != p.Size || len(steps) < 3 || steps[0].Phase != "download" || steps[0].Resumed || !strings.HasSuffix(steps[0].From, "/1.2.3/"+p.Archive) ||
		steps[len(steps)-2].Phase != "verify" || steps[len(steps)-1].Phase != "unpack" {
		t.Errorf("progress %d of %d, steps %+v", last, p.Size, steps)
	}
	// Installed: no second download.
	if _, err := InstallPackPayload(context.Background(), s.fetch(home)); err != nil || s.gets.Load() != 1 {
		t.Errorf("second install: %v, %d downloads", err, s.gets.Load())
	}
	left, _ := os.ReadDir(filepath.Dir(dir))
	for _, e := range left {
		if strings.Contains(e.Name(), ".download") || strings.Contains(e.Name(), ".part-") {
			t.Errorf("left behind: %s", e.Name())
		}
	}
	// An air-gapped install from a copy of the file, and an offline build that has none.
	other := t.TempDir()
	f = s.fetch(other)
	f.Offline = true
	if _, err := InstallPackPayload(context.Background(), f); err == nil || !strings.Contains(err.Error(), "offline") ||
		!strings.Contains(err.Error(), "jk pack install demo --from") {
		t.Errorf("offline: %v", err)
	}
	copyPath := filepath.Join(t.TempDir(), p.Archive)
	_ = os.WriteFile(copyPath, s.archive, 0o644)
	f.From = copyPath
	if _, err := InstallPackPayload(context.Background(), f); err != nil {
		t.Errorf("--from: %v", err)
	}
	if _, err := os.Stat(copyPath); err != nil {
		t.Error("the user's copy was removed")
	}
	// It goes with its version, and with no other.
	h, err := ownFS(own(t, home))
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	for _, v := range []string{"1.2.4", "1.2.3"} {
		h.removePayloads(v)
		if _, ok := PackPayloadInstalled(home, p); ok != (v != "1.2.3") {
			t.Errorf("removing %s's payloads: 1.2.3's there %v", v, ok)
		}
	}
}

// No network: the message names the pack, the URL, the command that fetches it and the offline
// overrides.
func TestPackPayloadNoNetwork(t *testing.T) {
	s := newPayloadSite(t)
	f := s.fetch(t.TempDir())
	s.srv.Close()
	_, err := InstallPackPayload(context.Background(), f)
	for _, want := range []string{"the demo pack 1.2.3 is not on this machine", "/1.2.3/jk-pack-demo-1.2.3.tar.gz", "jk pack install demo",
		"--from <file>", "JK_RELEASES_URL", "JK_PACKS"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("no network: want %q in %v", want, err)
		}
	}
	if _, ok := PackPayloadInstalled(f.Home, f.Payload); ok {
		t.Error("installed with no network")
	}
}

// With no site named by its caller, a payload comes from the site the home's config.toml names, as
// the home's jk does; one the caller names (JK_RELEASES_URL) goes over it; a config.toml that does
// not read stops the download, never asking the default site in its place, and so does a login in the
// site, which is never repeated. Every other refusal names the site asked.
func TestPackPayloadFromTheHomesSite(t *testing.T) {
	home := func(t *testing.T, config string) string {
		t.Helper()
		h := t.TempDir()
		if err := os.WriteFile(filepath.Join(h, "config.toml"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
		return h
	}
	site := func(s *payloadSite) string { return "[release]\nsite = \"" + s.srv.URL + "/\"\n" }

	s := newPayloadSite(t)
	f := s.fetch(home(t, site(s)))
	f.Base = ""
	if _, err := InstallPackPayload(context.Background(), f); err != nil || s.gets.Load() != 1 {
		t.Errorf("the home's site: %v, %d downloads", err, s.gets.Load())
	}
	o := own(t, home(t, site(s)))
	if _, err := InstallOwnedPackPayload(context.Background(), o, PackFetch{Stub: s.stub, Payload: s.payload}); err != nil || s.gets.Load() != 2 {
		t.Errorf("an update into the home: %v, %d downloads", err, s.gets.Load())
	}

	named := newPayloadSite(t)
	f = named.fetch(home(t, site(s)))
	if _, err := InstallPackPayload(context.Background(), f); err != nil || named.gets.Load() != 1 || s.gets.Load() != 2 {
		t.Errorf("a site named over the home's: %v, asked %d times, the home's %d more", err, named.gets.Load(), s.gets.Load()-2)
	}

	// The stub's digest is what a payload is checked against: a bad key stops no download.
	f = s.fetch(home(t, site(s)+"trusted-keys = [\"nope\"]\n"))
	f.Base = ""
	if _, err := InstallPackPayload(context.Background(), f); err != nil || s.gets.Load() != 3 {
		t.Errorf("a bad trusted key: %v, %d downloads", err, s.gets.Load())
	}

	for _, c := range []struct {
		name, want string
		config     func(t *testing.T, p string)
		base       string
	}{
		{"a config.toml that is not TOML", "config.toml", func(t *testing.T, p string) { _ = os.WriteFile(p, []byte("[release\n"), 0o644) }, ""},
		{"a config.toml that is a directory", "config.toml", func(t *testing.T, p string) { _ = os.Mkdir(p, 0o755) }, ""},
		{"a config.toml that cannot be read", "config.toml", unreadable, ""},
		{"a login in the home's site", "carries a login", func(t *testing.T, p string) {
			_ = os.WriteFile(p, []byte("[release]\nsite = \"http://bob:hunter2@127.0.0.1:9\"\n"), 0o644)
		}, ""},
		{"a login in the named site", "carries a login", func(*testing.T, string) {}, "http://bob:hunter2@127.0.0.1:9"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := s.fetch(t.TempDir())
			c.config(t, filepath.Join(f.Home, "config.toml"))
			f.Base = c.base
			asked := ""
			f.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				asked = r.URL.Host
				return nil, http.ErrHandlerTimeout
			})}
			_, err := InstallPackPayload(context.Background(), f)
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "hunter2") || asked != "" {
				t.Errorf("%v (asked %q), want a refusal saying %q that asks no site", err, asked, c.want)
			}
		})
	}

	for _, c := range []struct {
		name, want string
		breaks     func(*payloadSite)
	}{
		{"tampered", "refused, nothing unpacked", func(s *payloadSite) {
			s.archive = slices.Clone(s.archive)
			s.archive[len(s.archive)/2] ^= 1
		}},
		{"longer", "refused, nothing unpacked", func(s *payloadSite) { s.archive = append(slices.Clone(s.archive), 'x') }},
		{"unreachable", "could not be fetched", func(s *payloadSite) { s.srv.Close() }},
	} {
		s := newPayloadSite(t)
		f := s.fetch(home(t, site(s)))
		f.Base = ""
		c.breaks(s)
		_, err := InstallPackPayload(context.Background(), f)
		if url := s.srv.URL + "/1.2.3/" + s.payload.Archive; err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), url) {
			t.Errorf("%s: %v, want it to name %s", c.name, err, url)
		}
		if _, ok := PackPayloadInstalled(f.Home, s.payload); ok {
			t.Errorf("%s: installed", c.name)
		}
	}
}

// Bytes that are not the stub's: refused, and nothing is unpacked.
func TestPackPayloadDigestMismatch(t *testing.T) {
	s := newPayloadSite(t)
	s.archive = append([]byte{}, s.archive...)
	s.archive[len(s.archive)/2] ^= 1
	home := t.TempDir()
	_, err := InstallPackPayload(context.Background(), s.fetch(home))
	if err == nil || !strings.Contains(err.Error(), "refused, nothing unpacked") {
		t.Fatalf("tampered payload: %v", err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "pack-payloads", "demo"))
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".lock") {
			t.Errorf("a refused payload left %s", e.Name())
		}
	}
}

// A server that sends more than the pack's size: refused, the download deleted.
func TestPackPayloadTooLong(t *testing.T) {
	s := newPayloadSite(t)
	s.archive = append(append([]byte{}, s.archive...), 'x')
	home := t.TempDir()
	if _, err := InstallPackPayload(context.Background(), s.fetch(home)); err == nil || !strings.Contains(err.Error(), "refused, nothing unpacked") {
		t.Fatalf("a longer payload: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "pack-payloads", "demo", ".1.2.3.download")); err == nil {
		t.Error("the oversized download was kept")
	}
}

// A download cut half-way fails, leaves no pack, and the next attempt resumes it with a range
// request and installs.
func TestPackPayloadInterrupted(t *testing.T) {
	s := newPayloadSite(t)
	home := t.TempDir()
	s.cut.Store(true)
	_, err := InstallPackPayload(context.Background(), s.fetch(home))
	if err == nil || !strings.Contains(err.Error(), "the next attempt resumes it") {
		t.Fatalf("cut download: %v", err)
	}
	if _, ok := PackPayloadInstalled(home, s.payload); ok {
		t.Fatal("a cut download installed")
	}
	if _, err := os.Stat(PackPayloadDir(home, s.payload)); err == nil {
		t.Fatal("a cut download left the pack's directory")
	}
	var first *Step
	f := s.fetch(home)
	f.Progress = func(st Step) {
		if first == nil {
			first = &st
		}
	}
	if _, err := InstallPackPayload(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	if first == nil || first.Phase != "download" || !first.Resumed || first.Done == 0 {
		t.Errorf("not resumed: %+v", first)
	}
}

// What an interrupted download of another site left is not this site's fault: when the bytes do not
// add up, they are deleted and the site asked is asked for the whole file, once.
func TestPackPayloadLeftoverOfAnotherSite(t *testing.T) {
	for _, c := range []struct {
		name     string
		size     func(whole int) int // what the other site left
		tampered bool                // the site asked serves wrong bytes too
		gets     int32
	}{
		{"half a file", func(n int) int { return n / 2 }, false, 2},
		{"a whole file", func(n int) int { return n }, false, 1},
		{"half a file, and this site's is wrong too", func(n int) int { return n / 2 }, true, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newPayloadSite(t)
			home := t.TempDir()
			left := filepath.Join(home, "pack-payloads", "demo", ".1.2.3.download")
			if err := os.MkdirAll(filepath.Dir(left), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(left, make([]byte, c.size(len(s.archive))), 0o644); err != nil {
				t.Fatal(err)
			}
			if c.tampered {
				s.archive = slices.Clone(s.archive)
				s.archive[len(s.archive)-1] ^= 1
			}
			_, err := InstallPackPayload(context.Background(), s.fetch(home))
			if c.tampered != (err != nil) || (err != nil && !strings.Contains(err.Error(), "refused, nothing unpacked")) {
				t.Errorf("install: %v", err)
			}
			if n := s.gets.Load(); n != c.gets {
				t.Errorf("%d requests, want %d", n, c.gets)
			}
			if _, err := os.Stat(left); err == nil {
				t.Error("the download was kept")
			}
		})
	}
}

// Two installs at once (two daemons): one downloads, both get the pack.
func TestPackPayloadRace(t *testing.T) {
	s := newPayloadSite(t)
	home := t.TempDir()
	var wg sync.WaitGroup
	dirs := make([]string, 4)
	errs := make([]error, 4)
	for i := range dirs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i], errs[i] = InstallPackPayload(context.Background(), s.fetch(home))
		}()
	}
	wg.Wait()
	for i := range dirs {
		if errs[i] != nil || dirs[i] != PackPayloadDir(home, s.payload) {
			t.Errorf("install %d: %s %v", i, dirs[i], errs[i])
		}
	}
	if n := s.gets.Load(); n != 1 {
		t.Errorf("%d downloads, want 1", n)
	}
}

func TestReadPackPayloadRefusesNonsense(t *testing.T) {
	dir := t.TempDir()
	if p, err := ReadPackPayload(dir); p != nil || err != nil {
		t.Errorf("no payload.json: %v %v", p, err)
	}
	for _, body := range []string{`{}`, `{"pack":"demo","version":"1.2.3","archive":"../x.tar.gz","sha256":"` + strings.Repeat("a", 64) + `","size":1}`,
		`{"pack":"demo","version":"1.2.3","archive":"jk-pack-demo-1.2.4.tar.gz","sha256":"` + strings.Repeat("a", 64) + `","size":1}`} {
		_ = os.WriteFile(filepath.Join(dir, PayloadFile), []byte(body), 0o644)
		if _, err := ReadPackPayload(dir); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
