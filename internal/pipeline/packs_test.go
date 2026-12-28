package pipeline

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"jumpkick.build/jk/internal/creds"

	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

func TestPackDirs(t *testing.T) {
	sep := string(os.PathListSeparator)
	tests := []struct {
		env  string
		want []string
	}{
		{"", []string{"/h/local-packs", "/h/packs"}},
		{"/dev/packs", []string{"/dev/packs", "/h/local-packs", "/h/packs"}},
		{"/a" + sep + sep + "/b", []string{"/a", "/b", "/h/local-packs", "/h/packs"}},
	}
	for _, tt := range tests {
		got := PackDirs("/h", func(k string) string {
			if k == PacksEnv {
				return tt.env
			}
			return ""
		})
		for i := range tt.want {
			tt.want[i] = filepath.FromSlash(tt.want[i])
		}
		if !slices.Equal(got, tt.want) {
			t.Errorf("PackDirs with %q = %v, want %v", tt.env, got, tt.want)
		}
	}
}

// staticDescriptor is a pack's describe file: its table's toolchain kind, and a toolchain kind discovered by data.
func staticDescriptor(t *testing.T, kindHome string) protocol.Descriptor {
	t.Helper()
	return protocol.Descriptor{
		Contract: protocol.ContractVersion,
		Pack:     "acme", Version: "1.0.0", Depth: protocol.DepthOwn, Resolution: "own",
		Manifest: protocol.ManifestUse{Toolchain: "acmert", Keys: []string{"deps"}},
		Toolchains: []protocol.ToolchainKindDecl{{
			Kind: "acmert", Level: protocol.ToolchainLevel{Components: 1}, Identity: "{version}",
			Discover: protocol.ToolchainDiscovery{Dirs: []string{filepath.ToSlash(kindHome) + "/*"}},
			Inspect: protocol.ToolchainInspection{Markers: []string{"bin/acme"},
				VersionFile: &protocol.ToolchainVersionFile{Path: "VERSION", Version: `^([0-9.]+)`}},
		}},
		Methods: []string{"deps/resolve"},
	}
}

// A pack directory's descriptors become claims and toolchain kinds before any host runs; the host's
// own runtime is chosen by request from the kind's discovery.
func TestLoadPacksAndHostToolchain(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	for _, v := range []string{"2.1.0", "3.4.0", "3.9.1"} {
		writeFiles(t, filepath.Join(runtimes, "acme-"+v), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
	}
	packs := filepath.Join(root, "packs")
	d := staticDescriptor(t, runtimes)
	b, _ := json.Marshal(d)
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(b),
	})
	writeFiles(t, filepath.Join(packs, "nodesc"), map[string]string{
		"pack.json": `{"pack":"nodesc","host":{"argv":["x"],"memory":{"defaultBytes":1048576}}}`,
	})
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if got := p.Packs(); !slices.Equal(got, []string{"acme"}) {
		t.Errorf("packs with claims %v", got)
	}
	if len(p.disk) != 2 {
		t.Errorf("registered packs %d, want 2 (one without a describe file)", len(p.disk))
	}
	if !p.claims.IsPack("acme") {
		t.Errorf("[acme] is not the acme pack's table")
	}
	if _, ok := p.tools.Descriptor("acmert"); !ok {
		t.Fatal("the pack's toolchain kind is not registered")
	}
	home, err := resolver{p}.ResolveHost(context.Background(), "acmert", "3")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(home) != "acme-3.9.1" {
		t.Errorf("host runtime %s, want the newest on the requested level (acme-3.9.1)", home)
	}
	if _, err := (resolver{p}).ResolveHost(context.Background(), "acmert", "4"); err == nil || !strings.Contains(err.Error(), "acmert 4") {
		t.Errorf("no satisfying runtime: %v", err)
	}
}

func digestOf(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// Package files come from the CAS by digest, a file: URL, or an https download retried through a
// 429; a wrong digest and an offline download are refused.
func TestPackageFetcher(t *testing.T) {
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	p.tools, err = toolchain.New(toolchain.Config{Sync: noSync, Root: filepath.Join(root, "home", "toolchains"),
		Retry: toolchain.RetryPolicy{Attempts: 3, Base: 1}})
	if err != nil {
		t.Fatal(err)
	}

	local := filepath.Join(root, "repo", "a-1.0.jar")
	writeFiles(t, filepath.Join(root, "repo"), map[string]string{"a-1.0.jar": "jar a"})
	remote := []byte("jar b")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write(remote)
	}))
	defer srv.Close()

	ctx := context.Background()
	f := &packageFetcher{p: p}
	pkg := protocol.ResolvedPackage{Package: "maven:x:a", Version: "1.0"}
	fileURL := (&url.URL{Scheme: "file", Path: filepath.ToSlash(local)}).String()
	if !strings.HasPrefix(fileURL, "file:///") {
		fileURL = "file:///" + strings.TrimPrefix(fileURL, "file://")
	}
	got, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "a-1.0.jar", URL: fileURL, Digest: digestOf([]byte("jar a"))})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "a-1.0.jar" || readFile(t, got) != "jar a" {
		t.Errorf("file: fetch laid down %s", got)
	}
	// A package file torn by a crash keeps its name: the next daemon run checks it once and lays
	// it down again (review C11).
	_ = os.Chmod(got, 0o644)
	if err := os.WriteFile(got, []byte("ja"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.pkgChecked.Clear() // the next daemon run
	f2 := &packageFetcher{p: p}
	if got, err = f2.Fetch(ctx, pkg, protocol.PackageFile{Name: "a-1.0.jar", URL: fileURL, Digest: digestOf([]byte("jar a"))}); err != nil || readFile(t, got) != "jar a" {
		t.Fatalf("torn package file served: %q, %v", readFile(t, got), err)
	}
	// Now in the CAS: the URL is not needed again.
	os.Remove(local)
	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "a-1.0.jar", URL: fileURL, Digest: digestOf([]byte("jar a"))}); err != nil {
		t.Errorf("CAS hit: %v", err)
	}

	got, err = f.Fetch(ctx, pkg, protocol.PackageFile{Name: "b-1.0.jar", URL: srv.URL + "/b-1.0.jar", Digest: digestOf(remote), Realm: "corp"})
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, got) != "jar b" || hits.Load() != 2 {
		t.Errorf("https fetch: %q after %d requests", readFile(t, got), hits.Load())
	}

	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "c.jar", URL: srv.URL + "/c.jar", Digest: digestOf([]byte("other"))}); err == nil {
		t.Error("a download with the wrong digest was accepted")
	}
	off := &packageFetcher{p: p, offline: true}
	if _, err := off.Fetch(ctx, pkg, protocol.PackageFile{Name: "d.jar", URL: srv.URL + "/d.jar", Digest: digestOf([]byte("d"))}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("offline download: %v", err)
	}
	// A file the pack gives no URL for (it plans offline) fails the step naming it and the remedy;
	// no request is made.
	before := hits.Load()
	_, err = f.Fetch(ctx, pkg, protocol.PackageFile{Name: "f-1.0.jar", Digest: digestOf([]byte("f"))})
	if want := "maven:x:a 1.0 (f-1.0.jar) is not on this machine and its pack plans offline: build once with the network to fetch it"; err == nil || err.Error() != want {
		t.Errorf("no URL: %v, want %q", err, want)
	}
	_, err = f.Fetch(ctx, pkg, protocol.PackageFile{Name: "g-1.0.jar", Digest: digestOf([]byte("g")), Unavailable: "repository `corp` is blocked"})
	if want := "maven:x:a 1.0 (g-1.0.jar) is not on this machine: repository `corp` is blocked"; err == nil || err.Error() != want {
		t.Errorf("no URL for a reason: %v, want %q", err, want)
	}
	if hits.Load() != before {
		t.Errorf("a file with no URL made %d requests", hits.Load()-before)
	}
	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "e.jar", Digest: "md5:abc"}); err == nil {
		t.Error("a non-sha256 digest was accepted")
	}
}

// TestPackageFetcherMirrors: a file's mirrors are asked first, the digest vouching for their bytes
// (a mirror answering other bytes, or none, is passed over for the registry's URL), and the realm's
// login goes to the registry only.
func TestPackageFetcherMirrors(t *testing.T) {
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	p.tools, err = toolchain.New(toolchain.Config{Sync: noSync, Root: filepath.Join(root, "home", "toolchains"),
		Retry: toolchain.RetryPolicy{Attempts: 1, Base: 1}})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	asked := map[string][]string{} // server -> paths
	serve := func(name string, body func(path string) (int, string)) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			asked[name] = append(asked[name], r.URL.Path+" auth="+r.Header.Get("Authorization"))
			mu.Unlock()
			code, b := body(r.URL.Path)
			w.WriteHeader(code)
			_, _ = io.WriteString(w, b)
		}))
	}
	registry := serve("registry", func(path string) (int, string) { return 200, "jar " + path })
	defer registry.Close()
	mirror := serve("mirror", func(path string) (int, string) {
		switch path {
		case "/lagging.jar":
			return 404, ""
		case "/torn.jar":
			return 200, "other bytes"
		}
		return 200, "jar " + path
	})
	defer mirror.Close()
	credDir := filepath.Join(p.cfg.Home, "creds")
	if err := os.MkdirAll(filepath.Join(credDir, "repo"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeLogin(t, filepath.Join(credDir, "repo", "corp"), "basic "+registry.URL+"\nalice\nsecret-pw\n")
	f := &packageFetcher{p: p, logins: logins{store: creds.Store{Dir: credDir}, log: p.log}}
	pkg := protocol.ResolvedPackage{Package: "maven:x:a", Version: "1.0"}
	for _, name := range []string{"good.jar", "lagging.jar", "torn.jar"} {
		got, err := f.Fetch(context.Background(), pkg, protocol.PackageFile{Name: name, URL: registry.URL + "/" + name,
			Digest: digestOf([]byte("jar /" + name)), Realm: "corp", Mirrors: []string{mirror.URL + "/" + name}})
		if err != nil || readFile(t, got) != "jar /"+name {
			t.Fatalf("%s: %v", name, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"/good.jar auth=", "/lagging.jar auth=", "/torn.jar auth="}; !slices.Equal(asked["mirror"], want) {
		t.Errorf("mirror asked %v, want %v (and no login)", asked["mirror"], want)
	}
	if len(asked["registry"]) != 2 || !strings.HasPrefix(asked["registry"][0], "/lagging.jar auth=Basic ") || !strings.HasPrefix(asked["registry"][1], "/torn.jar auth=Basic ") {
		t.Errorf("registry asked %v, want the lagging and the torn file, with the realm's login", asked["registry"])
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The lock decides each pack's resolve mode, and a plan's sections are written back only when they
// changed.
func TestLockState(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"go.mod": "module example.com/x\n\ngo 1.25\n", "x.go": "package x\n"})
	claims, err := workspace.ClaimsFromDescriptors(nil, gopack.New(gopack.Options{}).Descriptor())
	if err != nil {
		t.Fatal(err)
	}
	load := func() *workspace.Workspace {
		w, err := workspace.Load(root, workspace.LoadOptions{Claims: claims})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := load()
	ls, locks, modes := readLockState("", w, false, "")
	if modes["go"] != protocol.ResolveLock || len(locks) != 0 {
		t.Fatalf("no lock: modes %v locks %v", modes, locks)
	}
	planned := map[string]pack.PlannedMember{".": {}}
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"go": json.RawMessage(`{"members":{".":{}}}`)}, Members: planned}
	if wrote, err := ls.write(plan, true); err != nil || !wrote {
		t.Fatalf("first write: %v %v", wrote, err)
	}
	ls, locks, modes = readLockState("", load(), false, "")
	if modes["go"] != protocol.ResolveFrozen || string(locks["go"]) == "" {
		t.Fatalf("fresh lock: modes %v locks %s", modes, locks["go"])
	}
	same := &pack.Plan{Locks: map[string]json.RawMessage{"go": json.RawMessage(`{ "members" : { ".": {} } }`)}, Members: planned}
	if wrote, err := ls.write(same, ls.needsForm()); err != nil || wrote {
		t.Errorf("an unchanged section was rewritten: %v %v", wrote, err)
	}
	// A lock that names no form (a jk before forms) and parses is in this form's layout: it is read
	// frozen, nothing resolves, and the job writes it back at this form with its sections as they
	// were (an offline machine builds at its first command).
	file := filepath.Join(root, workspace.LockName)
	formed := readFile(t, file)
	unformed := strings.Replace(formed, "form = "+strconv.Itoa(release.Form)+"\n", "", 1)
	if unformed == formed {
		t.Fatalf("the lock names no form:\n%s", formed)
	}
	writeFiles(t, root, map[string]string{workspace.LockName: unformed})
	ls, locks, modes = readLockState("", load(), false, "")
	if modes["go"] != protocol.ResolveFrozen || string(locks["go"]) == "" {
		t.Fatalf("a lock without a form: modes %v locks %s", modes, locks["go"])
	}
	if wrote, err := ls.write(same, ls.needsForm()); err != nil || !wrote {
		t.Fatalf("a lock without a form was not stamped: %v %v", wrote, err)
	}
	if got := readFile(t, file); got != formed {
		t.Errorf("stamped lock:\n%s\nwant:\n%s", got, formed)
	}
	// jk lock never takes a fresh lock as the truth: a row a build demands may be missing from it
	// (JK-XQ25N), so it resolves in lock mode, keeping what the lock holds.
	_, locks, modes = readLockState("", load(), false, "")
	relock(modes)
	if modes["go"] != protocol.ResolveLock || string(locks["go"]) == "" {
		t.Errorf("jk lock over a fresh lock: modes %v locks %s", modes, locks["go"])
	}
	_, _, modes = readLockState("", load(), true, "")
	if relock(modes); modes["go"] != protocol.ResolveUpdate {
		t.Errorf("freshen: %v", modes)
	}
	writeFiles(t, root, map[string]string{"go.mod": "module example.com/x\n\ngo 1.26\n"})
	if _, _, modes = readLockState("", load(), false, ""); modes["go"] != protocol.ResolveLock {
		t.Errorf("moved inputs: %v", modes)
	}
}

// fakeInProcess is an in-process pack that serves nothing (the pipeline only registers it).
func fakeInProcess(name string) InProcessPack {
	return InProcessPack{
		Descriptor: protocol.Descriptor{Pack: name, Version: "1", Depth: protocol.DepthIntercept, Resolution: "none"},
		New:        func() InProcessHost { return serveNothing{} },
	}
}

type serveNothing struct{}

func (serveNothing) Serve(ctx context.Context, rwc io.ReadWriteCloser) error {
	<-ctx.Done()
	return nil
}

// A pack on disk with the id of a pack hosted in jkd is refused, naming both; two on-disk packs
// with one id are the earlier directory's (review N1).
func TestPackIDCollisions(t *testing.T) {
	root := t.TempDir()
	first, second := filepath.Join(root, "first"), filepath.Join(root, "second")
	for _, d := range []string{first, second} {
		writeFiles(t, filepath.Join(d, "acme"), map[string]string{
			"pack.json": `{"pack":"acme","host":{"argv":["x"],"memory":{"defaultBytes":1048576}}}`,
		})
	}
	_, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{first}, InProcess: []InProcessPack{fakeInProcess("acme")}})
	if err == nil || !strings.Contains(err.Error(), `named "acme"`) || !strings.Contains(err.Error(), filepath.Join(first, "acme")) {
		t.Fatalf("an on-disk pack named as a built-in one: %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(root, "home", "state", "tmp", "*")); len(left) > 0 {
		t.Errorf("a pipeline that did not open left %v", left)
	}
	p, err := New(Config{Home: filepath.Join(root, "home2"), Packs: []string{first, second}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	if len(p.disk) != 1 || p.disk[0].Dir != filepath.Join(first, "acme") {
		t.Fatalf("two on-disk packs named acme: registered %+v", p.disk)
	}
}

// The error for a directory in no workspace names the files the loaded packs recognise, not a
// file the core knows of (N6).
func TestRecognisedNamesThePacksFiles(t *testing.T) {
	p := &Pipeline{descs: []protocol.Descriptor{
		{Pack: "b", NativeFiles: []protocol.NativeFile{{Pattern: "b.lock", Role: "lock"}, {Pattern: "b.json", Role: "truth"}}},
		{Pack: "a", NativeFiles: []protocol.NativeFile{{Pattern: "a.mod", Role: "marker"}}},
	}}
	if got := p.recognised(); got != ", such as a.mod, b.json" {
		t.Errorf("recognised() = %q", got)
	}
	if got := (&Pipeline{}).recognised(); got != "" {
		t.Errorf("no packs: %q", got)
	}
}

// Review K6: a package file may name a sha512, sha1 or npm integrity digest, which the download
// is verified against (and a second build finds by its sha256 without fetching); a download from
// a feed that needs a login gets the one jkd's store holds for its realm or origin, sent to that
// origin only, and the secret appears in no error and no log line.
func TestPackageFetcherDigestsAndCredentials(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	var logs bytes.Buffer
	p, err := New(Config{Home: home, Packs: []string{}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	p.tools, err = toolchain.New(toolchain.Config{Sync: noSync, Root: filepath.Join(home, "toolchains"), Retry: toolchain.RetryPolicy{Attempts: 1, Base: 1}})
	if err != nil {
		t.Fatal(err)
	}
	const secret = "tok-s3cr3t-value"
	body := []byte("tarball bytes")
	var hits atomic.Int32
	var mu sync.Mutex
	seen := map[string]string{} // path -> Authorization
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("Authorization")
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/private/") && r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		b := body
		mu.Unlock()
		_, _ = w.Write(b)
	}))
	defer srv.Close()
	setBody := func(b []byte) {
		mu.Lock()
		body = b
		mu.Unlock()
	}
	ctx := context.Background()
	pkg := protocol.ResolvedPackage{Package: "npm:left-pad", Version: "1.3.0"}
	s512 := sha512.Sum512(body)
	s1 := sha1.Sum(body)
	f := &packageFetcher{p: p, logins: logins{store: creds.Store{Dir: filepath.Join(home, "creds")}, log: p.log}}

	for _, c := range []struct{ name, digest string }{
		{"hex512.tgz", "sha512:" + hex.EncodeToString(s512[:])},
		{"sri.tgz", "sha512-" + base64.StdEncoding.EncodeToString(s512[:])},
		{"sha1.tgz", "sha1:" + hex.EncodeToString(s1[:])},
	} {
		got, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: c.name, URL: srv.URL + "/pub/" + c.name, Digest: c.digest})
		if err != nil {
			t.Fatalf("%s: %v", c.digest, err)
		}
		if readFile(t, got) != string(body) {
			t.Fatalf("%s: laid down %q", c.digest, readFile(t, got))
		}
		before := hits.Load()
		p.pkgChecked.Clear() // another daemon run
		if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: c.name, URL: srv.URL + "/gone", Digest: c.digest}); err != nil || hits.Load() != before {
			t.Fatalf("%s: second fetch: %v after %d more requests (want the CAS)", c.digest, err, hits.Load()-before)
		}
	}
	bad := sha512.Sum512([]byte("other"))
	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "x.tgz", URL: srv.URL + "/pub/x.tgz", Digest: "sha512-" + base64.StdEncoding.EncodeToString(bad[:])}); err == nil || !strings.Contains(err.Error(), "does not have the digest") {
		t.Errorf("a sha512 mismatch: %v", err)
	}

	// Authenticated: no login first (401, naming the realm), then a host login bound to the
	// test server's origin.
	pbody := []byte("private tarball") // not in the CAS yet
	ps := sha512.Sum512(pbody)
	file := protocol.PackageFile{Name: "p.tgz", URL: srv.URL + "/private/p.tgz", Digest: "sha512-" + base64.StdEncoding.EncodeToString(ps[:]), Realm: "corp"}
	setBody(pbody)
	if _, err := f.Fetch(ctx, pkg, file); err == nil || !strings.Contains(err.Error(), "realm corp") {
		t.Fatalf("no login: %v", err)
	}
	u, _ := url.Parse(srv.URL)
	hostFile := filepath.Join(home, "creds", "host", strings.ReplaceAll(u.Host, ":", "_"))
	writeFiles(t, filepath.Dir(hostFile), map[string]string{filepath.Base(hostFile): "bearer " + srv.URL + "\n" + secret + "\n"})
	if err := os.Chmod(hostFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if _, err := f.Fetch(ctx, pkg, file); err == nil {
			t.Fatal("a login other users can read was used")
		}
		if !strings.Contains(logs.String(), "readable by other users") {
			t.Errorf("the refused login was not logged: %s", logs.String())
		}
	}
	writeLogin(t, hostFile, "bearer "+srv.URL+"\n"+secret+"\n") // as jk writes one: owner-only
	got, err := f.Fetch(ctx, pkg, file)
	if err != nil {
		t.Fatalf("with a login: %v", err)
	}
	if readFile(t, got) != string(pbody) {
		t.Fatalf("laid down %q", readFile(t, got))
	}
	mu.Lock()
	if seen["/pub/hex512.tgz"] != "" || seen["/private/p.tgz"] != "Bearer "+secret {
		t.Errorf("Authorization sent: public %q, private %q", seen["/pub/hex512.tgz"], seen["/private/p.tgz"])
	}
	mu.Unlock()
	// A login bound to another origin is not sent there.
	writeFiles(t, filepath.Dir(hostFile), map[string]string{filepath.Base(hostFile): "bearer https://elsewhere.example\n" + secret + "\n"})
	_ = os.Chmod(hostFile, 0o600)
	other := sha512.Sum512([]byte("third"))
	setBody([]byte("third"))
	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "q.tgz", URL: srv.URL + "/private/q.tgz", Digest: "sha512-" + base64.StdEncoding.EncodeToString(other[:])}); err == nil {
		t.Error("a login bound to another origin was sent")
	}
	if strings.Contains(logs.String(), secret) {
		t.Errorf("the secret reached the log:\n%s", logs.String())
	}
}

// A pack host's runtime named only by the job's environment (the client's, carried on the
// context as planning carries it) is found though jkd's own environment names none; a job with
// no such hint then takes the install an earlier job's hint found, and a different hint is
// answered on its own.
func TestHostToolchainFromJobHints(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "client-a", "rt")
	b := filepath.Join(root, "client-b", "rt")
	writeFiles(t, a, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.2.0\n"})
	writeFiles(t, b, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.3.0\n"})
	d := staticDescriptor(t, filepath.Join(root, "none"))
	d.Toolchains[0].Discover.Env = []string{"ACME_HOME"}
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	bg := context.Background()
	steps := []struct {
		name string
		env  map[string]string
		want string // "" an error
	}{
		{"no job, nothing found", nil, ""},
		{"the client's ACME_HOME", map[string]string{"ACME_HOME": a, "PATH": "/bin"}, a},
		{"a job without the hint takes what a hint found", map[string]string{"PATH": "/bin"}, a},
		{"no job either", nil, a},
		{"another client's ACME_HOME", map[string]string{"ACME_HOME": b}, b},
		{"the first client again", map[string]string{"ACME_HOME": a}, a},
	}
	for _, s := range steps {
		ctx := bg
		if s.env != nil {
			ctx = pack.WithJobEnv(bg, s.env)
		}
		home, err := resolver{p}.ResolveHost(ctx, "acmert", "3")
		switch {
		case s.want == "" && err == nil:
			t.Errorf("%s: found %s", s.name, home)
		case s.want != "" && (err != nil || home != s.want):
			t.Errorf("%s: %s %v, want %s", s.name, home, err, s.want)
		}
	}
}

// An install an earlier daemon's job chose for a host is taken by the next one while it is there and
// satisfies the request, whatever that daemon's own discovery finds, and its token then resolves.
func TestHoldsHostTakesOnlyAnInstallThatFits(t *testing.T) {
	root := t.TempDir()
	hinted, found, old := filepath.Join(root, "client", "rt"), filepath.Join(root, "found", "rt"), filepath.Join(root, "old", "rt")
	for home, version := range map[string]string{hinted: "3.2.0", found: "3.2.0", old: "2.9.0"} {
		writeFiles(t, home, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": version + "\n"})
	}
	d := staticDescriptor(t, found)
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	defer p.Close(bg)
	for _, c := range []struct {
		name, kind, home string
		want             bool
	}{
		{"the install the job named", "acmert", hinted, true},
		{"one that no longer satisfies the request", "acmert", old, false},
		{"one that is gone", "acmert", filepath.Join(root, "gone"), false},
		{"a kind no pack describes", "other", hinted, false},
	} {
		if got := (resolver{p}).HoldsHost(bg, c.kind, "3", c.home); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	tok, err := resolver{p}.Identify(bg, "acmert", hinted)
	if err != nil {
		t.Fatal(err)
	}
	if home, err := (resolver{p}).Resolve(bg, tok); err != nil || home != hinted {
		t.Errorf("%s resolves to %s %v, want the held install %s", tok, home, err, hinted)
	}
}

// An install the job's environment alone names, which a pack host runs on and then names as an
// action's toolchain (the Java pack's own JDK for a javadoc or a jk run, ticket JK-R6VBD: JDK 25
// only as JAVA_HOME, "toolchain:jdk:temurin-25.0.4.1 is not bound to an install"), resolves at
// execution as it did for the host: from the job's hints, and in a job without them from what the
// host's resolution found; another daemon run (a plan cache hit starts no host) finds it from the
// job's hints alone. Nothing names it without hints in a fresh daemon.
func TestHintedHostToolchainResolvesForActions(t *testing.T) {
	root := t.TempDir()
	rt := filepath.Join(root, "client", "rt")
	writeFiles(t, rt, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.2.0\n"})
	d := staticDescriptor(t, filepath.Join(root, "none"))
	d.Toolchains[0].Discover.Env = []string{"ACME_HOME"}
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	bg := context.Background()
	hinted := pack.WithJobEnv(bg, map[string]string{"ACME_HOME": rt, "PATH": "/bin"})
	open := func() *Pipeline {
		t.Helper()
		p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close(bg) })
		return p
	}
	p := open()
	tok, err := resolver{p}.Identify(bg, "acmert", rt)
	if err != nil {
		t.Fatal(err)
	}
	if home, err := (resolver{p}).ResolveHost(hinted, "acmert", "3"); err != nil || home != rt {
		t.Fatalf("host: %s %v", home, err)
	}
	steps := []struct {
		name string
		p    *Pipeline
		ctx  context.Context
		want string // "" an error
	}{
		{"the job whose hint started the host", p, hinted, rt},
		{"a job without the hint", p, bg, rt},
		{"another daemon run, the job's hint", open(), hinted, rt},
		{"another daemon run, no hint", open(), bg, ""},
	}
	for _, s := range steps {
		home, err := resolver{s.p}.Resolve(s.ctx, tok)
		switch {
		case s.want == "" && err == nil:
			t.Errorf("%s: resolved %s to %s", s.name, tok, home)
		case s.want != "" && (err != nil || home != s.want):
			t.Errorf("%s: %s %v, want %s", s.name, home, err, s.want)
		}
	}
}

// The toolchains/* calls read the caller's home variables as a build does (ticket JK-EW7EM): on a
// Mac whose only JDK was the one JAVA_HOME named, the build ran on it and `jk jdk` then said no
// toolchain was found, `jk jdk home` could not name it and `jk jdk pin` could not pin it.
func TestToolchainVerbsReadTheCallersHomeVariables(t *testing.T) {
	t.Setenv("JK_TOOLCHAIN_DISCOVER", "") // discovery is what this tests, whatever the caller's shell says
	root := t.TempDir()
	rt := filepath.Join(root, "client", "rt")
	writeFiles(t, rt, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": "3.2.0\n"})
	d := staticDescriptor(t, filepath.Join(root, "none"))
	d.Toolchains[0].Discover.Env = []string{"ACME_HOME"}
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","toolchainRequest":"3","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	ctx := context.Background()
	env := map[string]string{"ACME_HOME": rt, "PATH": "/bin"}

	list := func(env map[string]string) []string {
		t.Helper()
		r, err := p.ToolchainOp(ctx, "toolchains/list", protocol.ToolchainsParams{Kind: "acmert", Discover: true, Env: env})
		if err != nil {
			t.Fatal(err)
		}
		var homes []string
		for _, i := range r.Installs {
			homes = append(homes, i.Home)
		}
		return homes
	}
	if got := list(nil); len(got) != 0 {
		t.Errorf("list with no caller's environment found %v", got)
	}
	if got := list(env); len(got) != 1 || got[0] != rt {
		t.Errorf("list with the caller's ACME_HOME: %v, want [%s]", got, rt)
	}
	// install answers "installed already" from the caller's home, offline, with no catalog.
	r, err := p.ToolchainOp(ctx, "toolchains/install", protocol.ToolchainsParams{Kind: "acmert", Request: "3", Offline: true, Env: env})
	if err != nil || len(r.Installs) != 1 || r.Installs[0].Home != rt {
		t.Errorf("install 3 with the caller's ACME_HOME: %+v %v", r, err)
	}
	if _, err := p.ToolchainOp(ctx, "toolchains/install", protocol.ToolchainsParams{Kind: "acmert", Request: "3", Offline: true}); err == nil {
		t.Error("install 3 offline with nothing installed and no caller's environment succeeded")
	}

	// A home the caller names that is no install is answered with what it lacks, and the error of
	// a pack host nothing can run on names it too.
	part := filepath.Join(root, "client", "part")
	writeFiles(t, part, map[string]string{"VERSION": "3.2.0\n"})
	env["ACME_HOME"] = part
	r, err = p.ToolchainOp(ctx, "toolchains/list", protocol.ToolchainsParams{Kind: "acmert", Discover: true, Env: env})
	if err != nil || len(r.Installs) != 0 || len(r.Refused) != 1 || r.Refused[0].Home != part || r.Refused[0].Variable != "ACME_HOME" || !strings.Contains(r.Refused[0].Reason, "bin/acme") {
		t.Errorf("list with a refused ACME_HOME: %+v %v", r, err)
	}
	_, err = resolver{p}.ResolveHost(pack.WithJobEnv(ctx, env), "acmert", "3")
	if err == nil || strings.Count(err.Error(), "ACME_HOME is "+part) != 1 || !strings.Contains(err.Error(), "bin/acme") {
		t.Errorf("a host with a refused ACME_HOME: %v", err)
	}

	// The binder says it once a job, naming what serves instead.
	var said []string
	b := &binder{p: p, on: func(s string) { said = append(said, s) }}
	for range 2 {
		b.sayRefused(pack.WithJobEnv(ctx, env), protocol.BoundToolchain{Toolchain: "toolchain:acmert:acme-3.1.0"})
	}
	if len(said) != 1 || !strings.Contains(said[0], "ACME_HOME is "+part) || !strings.HasSuffix(said[0], "; acme-3.1.0 serves") {
		t.Errorf("the binder said %q", said)
	}
}

// A jar a resolution read through fetch/get (to record its sha256 in the lock) is not downloaded
// again when the build fetches it as a package file with that digest: the fetch kept its bytes in
// the CAS (petclinic's first build downloaded its 160 jars twice, 94 MiB, JK-1EZZN). Bytes that do
// not hash to the package's digest are still downloaded.
func TestFetchedBodyServesPackage(t *testing.T) {
	root := t.TempDir()
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	p.tools, err = toolchain.New(toolchain.Config{Sync: noSync, Root: filepath.Join(root, "home", "toolchains"),
		Retry: toolchain.RetryPolicy{Attempts: 1, Base: 1}})
	if err != nil {
		t.Fatal(err)
	}
	jar := []byte("the jar's bytes")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write(jar)
	}))
	defer srv.Close()
	ctx := context.Background()
	reg := newRegistryFetch(creds.Store{Dir: filepath.Join(root, "creds")}, nil, p.net)
	reg.keep = p.store
	dir := t.TempDir()
	r, err := reg.fetch(ctx, dir, protocol.FetchParams{URL: srv.URL + "/a-1.0.jar"})
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, r.Path) != string(jar) {
		t.Fatalf("fetch/get wrote %q", readFile(t, r.Path))
	}
	_ = os.Remove(r.Path) // the pack reads the body and removes it
	pkg := protocol.ResolvedPackage{Package: "g:a", Version: "1.0"}
	f := &packageFetcher{p: p}
	got, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "a-1.0.jar", URL: srv.URL + "/a-1.0.jar", Digest: digestOf(jar)})
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, got) != string(jar) || hits.Load() != 1 {
		t.Errorf("package fetch after fetch/get: %q after %d requests, want the kept bytes and no second request", readFile(t, got), hits.Load())
	}
	if _, err := f.Fetch(ctx, pkg, protocol.PackageFile{Name: "b-1.0.jar", URL: srv.URL + "/b-1.0.jar", Digest: digestOf([]byte("other"))}); err == nil {
		t.Error("a package of another digest was answered from bytes that do not hash to it")
	}
	if hits.Load() != 2 {
		t.Errorf("%d requests, want the other digest downloaded (and refused)", hits.Load())
	}
}

// absentPack says why a table names no pack this daemon loaded: one put in its pack directories
// since it started (a restart loads it), one it refused (why, which no restart changes), one this jk's release ships that the home lacks (the
// command that installs it), nothing for a pack it loaded or a name it does not know.
func TestAbsentPack(t *testing.T) {
	home, dirs := t.TempDir(), t.TempDir()
	was := release.Packs
	release.Packs = "sql,java"
	t.Cleanup(func() { release.Packs = was })
	writeFiles(t, dirs, map[string]string{
		"late/pack.json": `{"pack":"late","host":{"argv":["x"]}}`,
		"old/pack.json":  `{"pack":"old","describe":"d.json","host":{"argv":["x"]}}`,
		"old/d.json":     `{"contract":"pack/3","pack":"old","version":"1","depth":"own","resolution":"none"}`,
	})
	p := &Pipeline{cfg: Config{Home: home, Version: "9.9.9", Packs: []string{dirs}},
		disk: []pack.Descriptor{{Pack: "java"}}}
	for _, c := range []struct{ id, want string }{
		{"sql", "the sql pack is not installed (" + home + " has no " + filepath.Join("packs", "sql") + "); `jk self update 9.9.9` installs this jk's release, its packs with it (the installer, for a jk outside a home)"},
		{"late", "the late pack in " + filepath.Join(dirs, "late") + " came after this daemon started; `jk daemon restart` loads it"},
		{"old", "the old pack in " + filepath.Join(dirs, "old") + " is not loaded: it speaks contract pack/3; this jkd speaks " + protocol.ContractVersion + "; its author must rebuild it for " + protocol.ContractVersion},
		{"java", ""}, // loaded (without a describe file, which its own warning says)
		{"shiny", ""},
	} {
		if got := p.absentPack(c.id); got != c.want {
			t.Errorf("absentPack(%q)\n got %q\nwant %q", c.id, got, c.want)
		}
	}
}

// A bare kind no plan of this daemon bound (a worker pool's toolchain for a graph question before
// any build) resolves to the install a build would choose without downloading: the newest on this
// machine; with none installed, the error says so and what installs one, and an install made
// after it is found by the next call. The kind then keeps the install it was given, as a bound
// one does (JK-7Y9NK).
func TestBareKindResolvesWithoutABinding(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	d := staticDescriptor(t, runtimes)
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	ctx := context.Background()
	install := func(v string) string {
		dir := filepath.Join(runtimes, "acme-"+v)
		writeFiles(t, dir, map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
		return dir
	}
	for _, c := range []struct {
		name    string
		install []string // installed before the call
		token   string
		want    string // the home's base name; "" an error naming the kind and the remedy
	}{
		{"nothing installed", nil, "acmert", ""},
		{"two installed since: the newest", []string{"3.1.0", "3.9.1"}, "acmert", "acme-3.9.1"},
		{"a kind no pack declares", nil, "nokind", ""},
		{"the chosen install's token, after it", nil, "toolchain:acmert:3.9.1", "acme-3.9.1"},
		{"the same kind again", []string{"4.0.0"}, "acmert", "acme-3.9.1"},
	} {
		for _, v := range c.install {
			install(v)
		}
		home, err := p.resolveToolchain(ctx, c.token)
		switch {
		case c.want == "" && err == nil:
			t.Errorf("%s: resolved %s to %s", c.name, c.token, home)
		case c.want == "":
			if c.token == "acmert" && (!strings.Contains(err.Error(), "no acmert is installed") || !strings.Contains(err.Error(), "jk toolchain install acmert")) {
				t.Errorf("%s: the error names no remedy: %v", c.name, err)
			}
		case err != nil || filepath.Base(home) != c.want:
			t.Errorf("%s: %s resolved to %q (%v), want %s", c.name, c.token, home, err, c.want)
		}
	}
}

// The toolchain of a worker pool's exact pass of a member no plan of this daemon bound is the
// install a build would bind for the member's request in its manifest, chosen among those
// installed; a member that asks for none, or one nothing installed satisfies, leaves it to the
// resolver's any install of the kind (JK-7Y9NK).
func TestGraphToolchainFollowsTheMemberRequest(t *testing.T) {
	root := t.TempDir()
	runtimes := filepath.Join(root, "runtimes")
	for _, v := range []string{"3.1.0", "3.9.1", "4.2.0"} {
		writeFiles(t, filepath.Join(runtimes, "acme-"+v), map[string]string{"bin/acme": "#!/bin/sh\n", "VERSION": v + "\n"})
	}
	d := staticDescriptor(t, runtimes)
	desc, _ := json.Marshal(d)
	packs := filepath.Join(root, "packs")
	writeFiles(t, filepath.Join(packs, "acme"), map[string]string{
		"pack.json":     `{"pack":"acme","describe":"describe.json","host":{"argv":["${toolchain}/bin/acme"],"toolchain":"acmert","memory":{"defaultBytes":1048576}}}`,
		"describe.json": string(desc),
	})
	t.Setenv("JK_CEILING_DIRECTORIES", root)
	p, err := New(Config{Home: filepath.Join(root, "home"), Packs: []string{packs}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())
	for _, c := range []struct {
		name, manifest, want string
	}{
		{"a request", "[acme]\nversion = \"3\"\n", "toolchain:acmert:3.9.1"},
		{"no request", "[acme]\n", ""},
		{"a request nothing installed satisfies", "[acme]\nversion = \"7\"\n", ""},
	} {
		ws := filepath.Join(root, strings.ReplaceAll(c.name, " ", "-"))
		writeFiles(t, ws, map[string]string{"jk.toml": "name = \"w\"\n" + c.manifest})
		e, _, err := p.workspace(ws)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := p.graphToolchain(context.Background(), e, ws, ".", "acmert"); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
