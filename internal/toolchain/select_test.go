package toolchain

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol/validate"
)

// world is a machine with discovered installs of two kinds, a catalog server, and a service.
type world struct {
	t    *testing.T
	srv  *server
	svc  *Service
	clk  *clock
	root string
	home string
	sums map[string]string // url path → sha256
}

var darwinARM = Platform{OS: "darwin", Arch: "arm64"}

func newWorld(t *testing.T) *world {
	w := &world{t: t, srv: newServer(t), root: t.TempDir(), sums: map[string]string{}}
	w.home = filepath.Join(w.root, "home")

	// JDK-like installs already on the machine.
	fakeJDK(t, filepath.Join(w.home, ".jdks", "temurin-25.0.4.1"), "25.0.4.1", "Eclipse Adoptium")
	fakeJDK(t, filepath.Join(w.home, ".jdks", "corretto-21.0.5"), "21.0.5", "Amazon.com Inc.")
	fakeJDK(t, filepath.Join(w.home, ".jdks", "oracle-26.0.1"), "26.0.1", "Oracle Corporation")
	// Go-like installs.
	fakeGo(t, filepath.Join(w.root, "goroot"), "1.26.2")
	fakeGo(t, filepath.Join(w.root, "usr", "local", "go"), "1.27.3")
	fakeGo(t, filepath.Join(w.home, "sdk", "go1.25.0"), "1.25.0")

	// Catalogs: archives built here, digests computed here; everything else is data.
	jdkArc := func(name, version string) string {
		top := name + "/"
		data := tarGz(t, dir(top), exe(top+"bin/java", "java"), file(top+"release", "JAVA_RUNTIME_VERSION=\""+version+"\"\n"))
		return w.blob("/jdk/"+name+".tar.gz", data)
	}
	jdkIndex := map[string]any{"kind": "jdk", "entries": []map[string]any{
		{"vendor": "temurin", "version": "25.0.5", "channels": []string{"lts"}, "platform": linuxAMD, "url": jdkArc("temurin-25.0.5", "25.0.5"), "sha256": w.sums["/jdk/temurin-25.0.5.tar.gz"], "archive": "tar.gz", "stripComponents": 1},
		{"vendor": "temurin", "version": "25.0.5", "channels": []string{"lts"}, "platform": darwinARM, "url": w.srv.URL + "/jdk/mac.tar.gz", "sha256": strings.Repeat("d", 64), "archive": "tar.gz", "stripComponents": 1, "homeSubdir": "Contents/Home"},
		{"vendor": "temurin", "version": "27.0.1", "platform": linuxAMD, "url": jdkArc("temurin-27.0.1", "27.0.1"), "sha256": w.sums["/jdk/temurin-27.0.1.tar.gz"], "archive": "tar.gz", "stripComponents": 1},
		{"vendor": "corretto", "version": "25.0.4", "platform": linuxAMD, "url": jdkArc("corretto-25.0.4", "25.0.4"), "sha256": w.sums["/jdk/corretto-25.0.4.tar.gz"], "archive": "tar.gz", "stripComponents": 1},
		{"vendor": "corretto", "version": "25.0.4", "platform": darwinARM, "url": w.srv.URL + "/jdk/c-mac.tar.gz", "sha256": strings.Repeat("c", 64), "archive": "tar.gz"},
		{"vendor": "temurin", "version": "28-ea", "platform": linuxAMD, "url": w.srv.URL + "/jdk/ea.tar.gz", "sha256": strings.Repeat("e", 64), "archive": "tar.gz"},
	}}
	goArc := func(version string) string {
		data := zipOf(t, dir("go/"), exe("go/bin/go", "go"), file("go/VERSION", "go"+version+"\n"))
		return w.blob("/go/go"+version+".zip", data)
	}
	goIndex := map[string]any{"kind": "go", "entries": []map[string]any{
		{"version": "1.27.5", "platform": linuxAMD, "url": goArc("1.27.5"), "sha256": w.sums["/go/go1.27.5.zip"], "archive": "zip", "stripComponents": 1},
		{"version": "1.28.0", "platform": linuxAMD, "url": goArc("1.28.0"), "sha256": w.sums["/go/go1.28.0.zip"], "archive": "zip", "stripComponents": 1},
		{"version": "1.29rc1", "platform": linuxAMD, "url": w.srv.URL + "/go/rc.zip", "sha256": strings.Repeat("f", 64), "archive": "zip"},
	}}
	for path, v := range map[string]any{"/jdk-index.json": jdkIndex, "/go-index.json": goIndex} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		w.srv.put(path, b)
	}

	env := map[string]string{"GOROOT": filepath.Join(w.root, "goroot"), "PATH": ""}
	w.clk = newClock()
	svc, err := New(Config{Sync: noSync, Root: filepath.Join(w.root, "store"), Platform: linuxAMD, Now: w.clk.now, Sleep: w.clk.sleep,
		Getenv: func(k string) string { return env[k] }, HomeDir: w.home})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"jdk-like.json", "go-like.json"} {
		if err := svc.Register(loadFixture(t, f, w.srv.URL, w.root)); err != nil {
			t.Fatal(err)
		}
	}
	w.svc = svc
	return w
}

func (w *world) blob(path string, data []byte) string {
	w.sums[path] = sha(data)
	return w.srv.put(path, data)
}

func (w *world) sel(r Request) Selection {
	w.t.Helper()
	s, err := w.svc.Select(context.Background(), r)
	if err != nil {
		w.t.Fatalf("select %+v: %v", r, err)
	}
	return s
}

func chosen(s Selection) string {
	if s.Installed != nil {
		return "installed:" + s.Installed.Identity
	}
	return "download:" + s.Pin.Identity
}

// TestTwoKindsAsData drives the service with a JDK-like and a Go-like descriptor, both pure data
// in testdata/, through the same code paths: nothing in the service knows either kind.
func TestTwoKindsAsData(t *testing.T) {
	w := newWorld(t)
	cases := []struct {
		name string
		r    Request
		want string
	}{
		// JDK-like: level floor on the first number; vendors rank.
		{"jdk line", Request{Kind: "jdk", Requirement: "25"}, "installed:temurin-25.0.4.1"},
		{"jdk older line", Request{Kind: "jdk", Requirement: "21"}, "installed:corretto-21.0.5"},
		{"jdk nearest level above", Request{Kind: "jdk", Requirement: "24"}, "installed:temurin-25.0.4.1"},
		{"jdk soft vendor ranks only", Request{Kind: "jdk", Requirement: "corretto-25"}, "installed:temurin-25.0.4.1"},
		{"jdk soft exact build ranks only", Request{Kind: "jdk", Requirement: "temurin-25.0.5"}, "installed:temurin-25.0.4.1"},
		{"jdk vendor on a newer line", Request{Kind: "jdk", Requirement: "oracle-corporation-25"}, "installed:oracle-corporation-26.0.1"},
		{"jdk exact downloads", Request{Kind: "jdk", Requirement: "=corretto-25"}, "download:corretto-25.0.4"},
		{"jdk exact opt-in", Request{Kind: "jdk", Requirement: "temurin-25.0.5", Exact: true}, "download:temurin-25.0.5"},
		{"jdk nothing installed is new enough", Request{Kind: "jdk", Requirement: "27"}, "download:temurin-27.0.1"},
		{"jdk range binds", Request{Kind: "jdk", Requirement: ">=25.0.5 <26"}, "download:temurin-25.0.5"},
		{"jdk channel", Request{Kind: "jdk", Requirement: "lts"}, "installed:temurin-25.0.4.1"},
		{"jdk default takes newest", Request{Kind: "jdk"}, "installed:oracle-corporation-26.0.1"},
		{"jdk no pre-release unless asked", Request{Kind: "jdk", Requirement: "28"}, ""},
		{"jdk pre-release asked", Request{Kind: "jdk", Requirement: "28-ea"}, "download:temurin-28-ea"},
		// Go-like: level is two numbers; identity is the bare version.
		{"go line", Request{Kind: "go", Requirement: "1.27"}, "installed:1.27.3"},
		{"go nearest level", Request{Kind: "go", Requirement: "1.26"}, "installed:1.26.2"},
		{"go soft patch", Request{Kind: "go", Requirement: "1.27.5"}, "installed:1.27.3"},
		{"go exact patch", Request{Kind: "go", Requirement: "=1.27.5"}, "download:1.27.5"},
		{"go latest stable", Request{Kind: "go", Requirement: "latest"}, "download:1.28.0"},
		{"go store only", Request{Kind: "go", Requirement: "1.25", NoDiscover: true}, "download:1.27.5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, err := w.svc.Select(context.Background(), c.r)
			if c.want == "" {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("got %v, %v; want ErrNotFound", s, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := chosen(s); got != c.want {
				t.Fatalf("chose %s, want %s (%s)", got, c.want, s.Reason)
			}
			if s.Pin.Kind != c.r.Kind || s.Pin.Request != c.r.Requirement {
				t.Errorf("pin %+v", s.Pin)
			}
		})
	}

	// Ensure downloads, installs, and the next selection finds the install.
	inst, pin, err := w.svc.Ensure(context.Background(), Request{Kind: "jdk", Requirement: "=corretto-25"}, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if inst.Token() != "toolchain:jdk:corretto-25.0.4" || !pin.Exact {
		t.Fatalf("ensure %+v %+v", inst, pin)
	}
	if pin.SHA256["linux-amd64-gnu"] != w.sums["/jdk/corretto-25.0.4.tar.gz"] || pin.SHA256["darwin-arm64"] != strings.Repeat("c", 64) {
		t.Fatalf("pin digests %v", pin.SHA256)
	}
	if got := chosen(w.sel(Request{Kind: "jdk", Requirement: "=corretto-25"})); got != "installed:corretto-25.0.4" {
		t.Fatal(got)
	}
	if _, err := w.svc.VerifyPin(context.Background(), pin); err != nil {
		t.Fatal(err)
	}
	goInst, goPin, err := w.svc.Ensure(context.Background(), Request{Kind: "go", Requirement: "=1.27.5"}, InstallOptions{})
	if err != nil || goInst.Token() != "toolchain:go:1.27.5" || goPin.Version != "1.27.5" {
		t.Fatalf("go ensure %+v %+v %v", goInst, goPin, err)
	}
	if readAll(t, filepath.Join(goInst.Home, "VERSION")) != "go1.27.5\n" {
		t.Fatal("go tree")
	}
	// The store's install is now preferred for the soft request too (same line, newest).
	if got := chosen(w.sel(Request{Kind: "go", Requirement: "1.27"})); got != "installed:1.27.5" {
		t.Fatal(got)
	}

	// Activation, from each descriptor's data.
	env := MergeEnv(w.svc.Activation(inst), w.svc.Activation(goInst))
	got := env.Apply([]string{"PATH=/usr/bin", "GOTOOLCHAIN=auto", "HOME=/h"}, "linux")
	want := []string{
		"HOME=/h",
		"GOROOT=" + goInst.Home,
		"JAVA_HOME=" + inst.Home,
		"PATH=" + filepath.Join(inst.Home, "bin") + ":" + filepath.Join(goInst.Home, "bin") + ":/usr/bin",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("env\n%v\nwant\n%v", got, want)
	}

	// The protocol shapes validate against the schemas.
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Validate("pack-toolchain.schema.json#/$defs/Install", inst.Protocol()); err != nil {
		t.Errorf("Install: %v", err)
	}
	e, _ := findEntry(Catalog{Entries: w.svc.descriptorCatalog(t, "go")}, Descriptor{Kind: "go", Identity: "{version}"}, "1.28.0", linuxAMD)
	if err := v.Validate("pack-toolchain.schema.json#/$defs/Download", e.Download()); err != nil {
		t.Errorf("Download: %v", err)
	}
	back, err := EntryFromDownload("1.28.0", "", "1.28.0", linuxAMD, e.Download())
	if err != nil || back.SHA256 != e.SHA256 || back.URL != e.URL {
		t.Errorf("round trip %+v %v", back, err)
	}
}

// descriptorCatalog loads a kind's catalog through the service (from its on-disk cache).
func (s *Service) descriptorCatalog(t *testing.T, kind string) []Entry {
	d, _ := s.Descriptor(kind)
	c, err := s.loadCatalog(context.Background(), d, true)
	if err != nil {
		t.Fatal(err)
	}
	return c.Entries
}

func TestPins(t *testing.T) {
	w := newWorld(t)
	pinOf := func(r Request) Pin { return w.sel(r).Pin }

	// A soft pin wins among installs that satisfy the request.
	oracle := pinOf(Request{Kind: "jdk", Requirement: "26"})
	s := w.sel(Request{Kind: "jdk", Requirement: "25", Pin: &oracle})
	if chosen(s) != "installed:oracle-corporation-26.0.1" || s.Reason != "pinned" {
		t.Fatalf("%s %s", chosen(s), s.Reason)
	}
	// A pin that no longer satisfies is dropped, and says so.
	corretto := pinOf(Request{Kind: "jdk", Requirement: "21"})
	s = w.sel(Request{Kind: "jdk", Requirement: "25", Pin: &corretto})
	if chosen(s) != "installed:temurin-25.0.4.1" || !strings.Contains(s.Reason, "no longer satisfies") {
		t.Fatalf("%s %q", chosen(s), s.Reason)
	}
	// An exact pin of something not installed downloads exactly that, verified against the lock.
	exact := Pin{Kind: "jdk", Identity: "temurin-25.0.5", Vendor: "temurin", Version: "25.0.5", Exact: true,
		SHA256: map[string]string{"linux-amd64-gnu": w.sums["/jdk/temurin-25.0.5.tar.gz"]}}
	s = w.sel(Request{Kind: "jdk", Requirement: "25", Pin: &exact})
	if chosen(s) != "download:temurin-25.0.5" {
		t.Fatal(chosen(s))
	}
	if s.Pin.SHA256["darwin-arm64"] != strings.Repeat("d", 64) {
		t.Errorf("pin lost the other platform: %v", s.Pin.SHA256)
	}
	// The lock is law: a catalog digest that differs from the pin's refuses.
	bad := exact
	bad.SHA256 = map[string]string{"linux-amd64": strings.Repeat("0", 64)}
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Requirement: "25", Pin: &bad}); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("err %v", err)
	}
	// An old pin's other-platform digests are kept, never overwritten.
	old := exact
	old.SHA256 = map[string]string{"linux-amd64-gnu": w.sums["/jdk/temurin-25.0.5.tar.gz"], "windows-amd64": strings.Repeat("9", 64), "darwin-arm64": strings.Repeat("8", 64)}
	s = w.sel(Request{Kind: "jdk", Requirement: "25", Pin: &old})
	if s.Pin.SHA256["windows-amd64"] != strings.Repeat("9", 64) || s.Pin.SHA256["darwin-arm64"] != strings.Repeat("8", 64) {
		t.Errorf("pin digests %v", s.Pin.SHA256)
	}
	// Offline: an exact pin not installed fails, naming offline.
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Pin: &exact, Offline: true}); !errors.Is(err, ErrOffline) {
		t.Fatalf("offline: %v", err)
	}
	// A pin of an identity the catalog does not have.
	ghost := Pin{Kind: "jdk", Identity: "nosuchvendor-99", Version: "99", Vendor: "nosuchvendor", Exact: true}
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Pin: &ghost}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ghost: %v", err)
	}
	// VerifyPin of a discovered install verifies by identity.
	if inst, err := w.svc.VerifyPin(context.Background(), oracle); err != nil || inst.Managed {
		t.Fatalf("verify discovered: %+v %v", inst, err)
	}
	if _, err := w.svc.VerifyPin(context.Background(), ghost); !errors.Is(err, ErrNotFound) {
		t.Fatalf("verify ghost: %v", err)
	}
}

func TestOfflineAndCatalogCache(t *testing.T) {
	w := newWorld(t)
	// Offline with nothing cached: installed toolchains still serve.
	if got := chosen(w.sel(Request{Kind: "jdk", Requirement: "25", Offline: true})); got != "installed:temurin-25.0.4.1" {
		t.Fatal(got)
	}
	if n := w.srv.count("/jdk-index.json"); n != 0 {
		t.Fatalf("offline fetched the index %d times", n)
	}
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Requirement: "27", Offline: true}); !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrOffline) {
		t.Fatalf("offline 27: %v", err)
	}
	// Online: fetched once, then served from the cache within the TTL.
	w.sel(Request{Kind: "jdk", Requirement: "27"})
	w.sel(Request{Kind: "jdk", Requirement: "27"})
	if n := w.srv.count("/jdk-index.json"); n != 1 {
		t.Fatalf("index fetched %d times", n)
	}
	// Offline with a cache: the download is known, and refused.
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Requirement: "27", Offline: true}); !errors.Is(err, ErrOffline) {
		t.Fatalf("offline with cache: %v", err)
	}
	// Past the TTL a refresh revalidates with the ETag; ServeContent answers 304.
	w.clk.advance(13 * time.Hour)
	w.sel(Request{Kind: "jdk", Requirement: "27"})
	if n := w.srv.count("/jdk-index.json"); n != 2 {
		t.Fatalf("index fetched %d times", n)
	}
	// A failed refresh falls back to the stale copy.
	w.clk.advance(13 * time.Hour)
	w.srv.fail("/jdk-index.json", fault{status: 500}, fault{status: 500}, fault{status: 500}, fault{status: 500}, fault{status: 500})
	if got := chosen(w.sel(Request{Kind: "jdk", Requirement: "27"})); got != "download:temurin-27.0.1" {
		t.Fatal(got)
	}
	// With no cache and no server, a request nothing installed meets fails, naming the catalog.
	os.Remove(filepath.Join(w.svc.store.stateDir(), "catalog-jdk.json"))
	w.srv.fail("/jdk-index.json", fault{status: 500}, fault{status: 500}, fault{status: 500}, fault{status: 500}, fault{status: 500})
	if _, err := w.svc.Select(context.Background(), Request{Kind: "jdk", Requirement: "27"}); err == nil || !strings.Contains(err.Error(), "catalog") {
		t.Fatalf("no catalog: %v", err)
	}
	if _, err := w.svc.Select(context.Background(), Request{Kind: "nope"}); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestEnvApply(t *testing.T) {
	e := Env{PathPrepend: []string{`C:\jdk\bin`}, Set: map[string]string{"JAVA_HOME": `C:\jdk`}, Unset: []string{"GOTOOLCHAIN"}}
	got := e.Apply([]string{`Path=C:\Windows;c:\JDK\BIN`, "java_home=old", "GoToolchain=x", "A=1"}, "windows")
	want := []string{"A=1", `JAVA_HOME=C:\jdk`, `Path=C:\jdk\bin;C:\Windows`}
	if !slices.Equal(got, want) {
		t.Fatalf("%v\nwant %v", got, want)
	}
	got = Env{PathPrepend: []string{"/a"}}.Apply(nil, "linux")
	if !slices.Equal(got, []string{"PATH=/a"}) {
		t.Fatal(got)
	}
	m := MergeEnv(Env{Set: map[string]string{"X": "1"}, Unset: []string{"Y"}}, Env{Set: map[string]string{"X": "2", "Y": "3"}, Unset: []string{"X"}})
	if m.Set["X"] != "1" || m.Set["Y"] != "3" || slices.Contains(m.Unset, "X") {
		t.Fatalf("merge %+v", m)
	}
	_ = runtime.GOOS
}
