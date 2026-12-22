package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/release"
)

// entrySite is a release site serving versions (LATEST the last), signed by a key of its own, with
// a count of the requests it answered; fail makes every request a 500, block holds each until the
// test ends.
type entrySite struct {
	url        string
	pub        ed25519.PublicKey
	hits       atomic.Int64
	fail       atomic.Bool
	block      chan struct{}
	blockAfter bool
}

func newEntrySite(t *testing.T, versions ...string) *entrySite {
	t.Helper()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	dir := t.TempDir()
	for i, v := range versions {
		name := release.ArchiveName(v, runtime.GOOS, runtime.GOARCH)
		es := []release.Entry{{Path: "bin/" + exeBase(), Data: []byte("jk " + v), Mode: 0o755}, {Path: release.FormFile, Data: []byte(strconv.Itoa(release.Form) + "\n"), Mode: 0o644}}
		if err := release.Layout(dir, v, priv, map[string][]release.Entry{name: es}, i == len(versions)-1, time.Unix(int64(1000+i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	s := &entrySite{pub: pub, block: make(chan struct{})}
	fsrv := http.FileServer(http.Dir(dir))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.hits.Add(1)
		if s.blockAfter {
			select {
			case <-s.block:
			case <-r.Context().Done():
			}
			return
		}
		if s.fail.Load() {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		fsrv.ServeHTTP(w, r)
	}))
	t.Cleanup(func() { close(s.block); srv.Close() })
	s.url = srv.URL
	return s
}

func (s *entrySite) key() string { return base64.StdEncoding.EncodeToString(s.pub) }

// entryRig is a client run as an entry point with nothing installed in its home, whose config.toml
// names site and trusts its key; it records the activation and the hand-over instead of running
// them (the activation is release.Activate, in process, with the keys of the environment it was
// given).
type entryRig struct {
	*harness
	home      string
	site      *entrySite
	activated [][]string
	handed    []string
	environ   []string
}

func newEntryRig(t *testing.T, env map[string]string, environ ...string) *entryRig {
	t.Helper()
	site := newEntrySite(t, "1.0.0", "1.1.0")
	home := filepath.Join(t.TempDir(), "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	cfg := "[release]\nsite = \"" + site.url + "\"\ntrusted-keys = [\"" + site.key() + "\"]\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	r := &entryRig{harness: newHarness(t, env), home: home, site: site, environ: environ}
	r.c.homeDir = home
	r.c.environ = func() []string { return r.environ }
	r.c.entry = &entryPoint{exe: "/prefix/libexec/bin/jk", home: home}
	r.c.activateEntry = func(_ context.Context, home, v string, env []string) error {
		r.activated = append(r.activated, env)
		o, err := release.Own(home, filepath.Join(home, "versions", v, "bin", exeBase()))
		if err != nil {
			return err
		}
		var extra release.Keys
		for _, kv := range env {
			if k, ok := strings.CutPrefix(kv, "JK_RELEASE_KEYS="); ok {
				extra, _ = release.ParseKeys(k)
			}
		}
		return release.Activate(o, v, nil, extra)
	}
	r.c.runHome = func(exe string, argv []string) (int, error) {
		r.handed = append(r.handed, exe)
		// The home's jk has the interrupt: this process never exits first (on Windows that would
		// end the child with it).
		r.c.mu.Lock()
		held := r.c.onSignal != nil
		r.c.mu.Unlock()
		if !held {
			t.Error("the hand-over ran with no interrupt handler: an interrupt would end the entry point first")
		}
		return 5, nil
	}
	return r
}

// check runs entryCheck for argv as the client's run does.
func (r *entryRig) check(argv ...string) (int, bool) {
	a := r.c.app()
	return r.c.entryCheck(context.Background(), a, argv, a.ScanGlobals(argv))
}

func (r *entryRig) versions(t *testing.T) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(r.home, "versions"))
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// A first run installs the latest release from the site and keys of the home's config.toml (the
// environment's JK_RELEASES_URL and JK_RELEASE_KEYS never), makes it current through the unpacked
// jk's activation (whose environment carries neither), says so once, and hands the command over
// with its exit code.
func TestEntryFirstRunInstalls(t *testing.T) {
	evil := newEntrySite(t, "9.9.9")
	r := newEntryRig(t, map[string]string{"JK_RELEASES_URL": evil.url, "JK_RELEASE_KEYS": evil.key()},
		"JK_RELEASES_URL="+evil.url, "JK_RELEASE_KEYS="+evil.key(), "JK_HOME=/elsewhere", "PATH=/bin")
	code := r.run("build")
	if code != 5 || len(r.handed) != 1 || r.handed[0] != filepath.Join(r.home, "bin", exeBase()) {
		t.Fatalf("exit %d, handed over to %v\nstderr %s", code, r.handed, r.err.String())
	}
	if st := release.State(r.home); st.Current != "1.1.0" {
		t.Errorf("current %+v", st)
	}
	if evil.hits.Load() != 0 || r.site.hits.Load() == 0 {
		t.Errorf("the environment's site was asked (%d), the home's %d times", evil.hits.Load(), r.site.hits.Load())
	}
	if len(r.activated) != 1 || !slices.Equal(r.activated[0], []string{"PATH=/bin", "JK_HOME=" + r.home}) {
		t.Errorf("the activation's environment: %v", r.activated)
	}
	if !strings.Contains(r.err.String(), "jk 1.1.0 installed in "+tildeHome(r.home)+"; it updates itself there") || r.out.String() != "" {
		t.Errorf("stdout (the command's) %q, stderr %q", r.out.String(), r.err.String())
	}
}

// Agents get the facts as records and nothing on stderr; jk mcp's stdout carries nothing of the
// install.
func TestEntryFirstRunOutputs(t *testing.T) {
	r := newEntryRig(t, nil)
	if code := r.run("-O", "jsonl", "build"); code != 5 {
		t.Fatalf("exit %d: %s %s", code, r.out.String(), r.err.String())
	}
	out := r.out.String()
	if !strings.Contains(out, `"download"`) || !strings.Contains(out, `"self-installed"`) || !strings.Contains(out, `"version":"1.1.0"`) || r.err.String() != "" {
		t.Errorf("-O jsonl:\nstdout %s\nstderr %q", out, r.err.String())
	}

	r = newEntryRig(t, nil)
	if code := r.run("mcp"); code != 5 {
		t.Fatalf("mcp: exit %d: %s", code, r.err.String())
	}
	if r.out.String() != "" || !strings.Contains(r.err.String(), "installed in") {
		t.Errorf("mcp:\nstdout %q\nstderr %q", r.out.String(), r.err.String())
	}
}

// Nothing is fetched or written, and the command runs as the entry point, on CI, with the off
// switch, offline, and for the verbs that answer as it (--version, --help, self status,
// completion, self).
func TestEntryRunsAsItself(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		cfg  string
		argv []string
	}{
		{"CI", map[string]string{"CI": "true"}, "", []string{"build"}},
		{"a CI's own variable", map[string]string{"GITHUB_ACTIONS": "true"}, "", []string{"build"}},
		{"the off switch", map[string]string{"JK_AUTO_UPDATE": "false"}, "", []string{"build"}},
		{"the off switch in config.toml", nil, "[config]\nauto-update = false\n", []string{"build"}},
		{"offline", map[string]string{"JK_OFFLINE": "1"}, "", []string{"build"}},
		{"--offline", nil, "", []string{"--offline", "build"}},
		{"--version", nil, "", []string{"--version"}},
		{"-V", nil, "", []string{"-V"}},
		{"--help", nil, "", []string{"build", "--help"}},
		{"version", nil, "", []string{"version"}},
		{"self status", nil, "", []string{"self", "status"}},
		{"self", nil, "", []string{"self"}},
		{"completion", nil, "", []string{"completion", "bash"}},
		{"no verb", nil, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newEntryRig(t, tc.env)
			if tc.cfg != "" {
				p := filepath.Join(r.home, "config.toml")
				b, _ := os.ReadFile(p)
				if err := os.WriteFile(p, append([]byte(tc.cfg), b...), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, done := r.check(tc.argv...); done {
				t.Fatalf("answered by the entry check")
			}
			if n := r.site.hits.Load(); n != 0 {
				t.Errorf("%d requests", n)
			}
			if vs := r.versions(t); len(vs) != 0 {
				t.Errorf("wrote %v", vs)
			}
			if r.out.String() != "" || r.err.String() != "" {
				t.Errorf("said %q %q", r.out.String(), r.err.String())
			}
		})
	}
}

// A failed install is one warning and runs the command as the entry point; for an hour after it
// nothing is tried, then a command tries again. A LATEST naming a version below the entry point's
// own is a failure, and installs nothing.
func TestEntryInstallFails(t *testing.T) {
	r := newEntryRig(t, nil)
	now := time.Now()
	r.c.now = func() time.Time { return now }
	r.site.fail.Store(true)
	if _, done := r.check("build"); done {
		t.Fatal("a failed install answered the command")
	}
	if !strings.Contains(r.err.String(), "jk could not install itself into "+tildeHome(r.home)) || !strings.Contains(r.err.String(), "a command after an hour tries again") {
		t.Errorf("stderr %q", r.err.String())
	}
	if c := release.LastCheck(r.home, now); c.OK || c.At.IsZero() {
		t.Errorf("last-check %+v", c)
	}
	hits, said := r.site.hits.Load(), r.err.String()
	r.site.fail.Store(false)
	if _, done := r.check("build"); done || r.site.hits.Load() != hits || r.err.String() != said {
		t.Errorf("tried again within the hour: %d requests, stderr %q", r.site.hits.Load()-hits, r.err.String())
	}
	now = now.Add(61 * time.Minute)
	if code, done := r.check("build"); !done || code != 5 || release.State(r.home).Current != "1.1.0" {
		t.Errorf("an hour later: %d %v, current %q, stderr %q", code, done, release.State(r.home).Current, r.err.String())
	}

	r = newEntryRig(t, nil)
	was := version
	version = "1.2.0"
	defer func() { version = was }()
	if _, done := r.check("build"); done {
		t.Fatal("a LATEST below the entry point's version was installed")
	}
	if !strings.Contains(r.err.String(), "the site's latest release (1.1.0) is older than this jk (1.2.0): nothing was installed") {
		t.Errorf("stderr %q", r.err.String())
	}
	if vs := r.versions(t); slices.ContainsFunc(vs, func(v string) bool { return strings.HasPrefix(v, "1.") }) {
		t.Errorf("unpacked %v", vs)
	}
}

// A config.toml that cannot be read, or whose site carries a login, fails the install as an
// unreachable site does (one warning, an hour's wait, the command run as the entry point), asking
// no site: not the default one in its place.
func TestEntryInstallNeedsTheSite(t *testing.T) {
	for _, c := range []struct {
		name, want string
		breaks     func(t *testing.T, r *entryRig, cfg string)
	}{
		{"unreadable", "config.toml", func(t *testing.T, r *entryRig, cfg string) {
			if runtime.GOOS == "windows" || os.Geteuid() == 0 {
				t.Skip("a file's mode does not stop this user's read")
			}
			if err := os.Chmod(cfg, 0); err != nil {
				t.Fatal(err)
			}
		}},
		{"a login in the site", "carries a login", func(t *testing.T, r *entryRig, cfg string) { withLogin(t, r, cfg) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newEntryRig(t, nil)
			c.breaks(t, r, filepath.Join(r.home, "config.toml"))
			if _, done := r.check("build"); done {
				t.Fatal("the install answered the command")
			}
			said := r.err.String()
			if !strings.Contains(said, "jk could not install itself into") || !strings.Contains(said, c.want) || strings.Contains(said, "hunter2") {
				t.Errorf("stderr %q", said)
			}
			if last := release.LastCheck(r.home, time.Now()); last.OK || last.At.IsZero() || r.site.hits.Load() != 0 {
				t.Errorf("last check %+v, %d requests", last, r.site.hits.Load())
			}
		})
	}
}

// withLogin puts a login in the site cfg, r's config.toml, names.
func withLogin(t *testing.T, r *entryRig, cfg string) {
	t.Helper()
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(b), "http://", "http://bob:hunter2@", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// jk self update refuses a site that carries a login, the home's or JK_RELEASES_URL's, without
// repeating it; jk self status says the updates are off for it.
func TestSelfUpdateRefusesALogin(t *testing.T) {
	r := newEntryRig(t, nil)
	withLogin(t, r, filepath.Join(r.home, "config.toml"))
	if code := r.run("self", "update", "--check"); code == 0 || !strings.Contains(r.err.String(), "[release] site: the release site's URL carries a login") {
		t.Errorf("the home's: exit %d, stderr %q", code, r.err.String())
	}
	if why := r.c.autoUpdateInForce(&args.Invocation{}, "jk"); !strings.HasPrefix(why, "off for this jk (") || !strings.Contains(why, "carries a login") {
		t.Errorf("status says the updates are %q", why)
	}
	said := r.out.String() + r.err.String()

	r2 := newEntryRig(t, nil)
	r2.environ = []string{"JK_RELEASES_URL=" + strings.Replace(r2.site.url, "http://", "http://bob:hunter2@", 1)}
	if code := r2.run("self", "update", "--check"); code == 0 || !strings.Contains(r2.err.String(), "JK_RELEASES_URL: the release site's URL carries a login") {
		t.Errorf("JK_RELEASES_URL's: exit %d, stderr %q", code, r2.err.String())
	}
	said += r2.out.String() + r2.err.String()
	if strings.Contains(said, "hunter2") || r.site.hits.Load()+r2.site.hits.Load() != 0 {
		t.Errorf("%d requests; said %q", r.site.hits.Load()+r2.site.hits.Load(), said)
	}
}

// A site that takes the connection and never answers holds a command for entryResolveCap at most:
// one warning naming the site, the command runs as the entry point, and the hour's wait begins.
func TestEntryResolveCap(t *testing.T) {
	was := entryResolveCap
	entryResolveCap = 100 * time.Millisecond
	defer func() { entryResolveCap = was }()
	r := newEntryRig(t, nil)
	r.site.blockAfter = true
	start := time.Now()
	if _, done := r.check("build"); done {
		t.Fatal("a site that never answers answered the command")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
	if !strings.Contains(r.err.String(), "did not answer in 100ms") {
		t.Errorf("stderr %q", r.err.String())
	}
	if c := release.LastCheck(r.home, time.Now()); c.OK || c.At.IsZero() {
		t.Errorf("last-check %+v", c)
	}
}

// Under jk mcp the install takes at most entryMCPCap; past it the relay runs as the entry point,
// nothing reached stdout, and nothing is recorded: the next start tries again.
func TestEntryMCPCap(t *testing.T) {
	was, wasResolve := entryMCPCap, entryResolveCap
	entryMCPCap, entryResolveCap = 100*time.Millisecond, 10*time.Millisecond // a command's limit is not jk mcp's
	defer func() { entryMCPCap, entryResolveCap = was, wasResolve }()
	r := newEntryRig(t, nil)
	r.site.blockAfter = true
	start := time.Now()
	if _, done := r.check("mcp"); done {
		t.Fatal("answered past the cap")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %s", took)
	}
	if r.out.String() != "" || !strings.Contains(r.err.String(), "took more than") {
		t.Errorf("stdout %q, stderr %q", r.out.String(), r.err.String())
	}
	if c := release.LastCheck(r.home, time.Now()); !c.At.IsZero() {
		t.Errorf("recorded %+v", c)
	}
}

// A home that fails a check before the install wrote anything fails the command with exit 2.
func TestEntryRefusesAHomeBeforeInstalling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes")
	}
	r := newEntryRig(t, nil)
	if err := os.Chmod(r.home, 0o777); err != nil {
		t.Fatal(err)
	}
	code, done := r.check("build")
	if !done || code != 2 || !strings.Contains(r.err.String(), "writable by its group or by others") || r.site.hits.Load() != 0 {
		t.Errorf("exit %d %v, %d requests, stderr %q", code, done, r.site.hits.Load(), r.err.String())
	}
}

// jk self update from an entry point with nothing installed installs, from the site and keys the
// person's environment names, on CI too, and hands nothing over; jk self status says what the
// entry point does and why.
func TestSelfUpdateAndStatusFromAnEntryPoint(t *testing.T) {
	other := newEntrySite(t, "2.0.0")
	r := newEntryRig(t, map[string]string{"CI": "true"}, "JK_RELEASES_URL="+other.url, "JK_RELEASE_KEYS="+other.key())
	if code := r.run("self", "status"); code != 0 {
		t.Fatalf("self status: exit %d %s", code, r.err.String())
	}
	if out := r.out.String(); !strings.Contains(out, "Installed") || !strings.Contains(out, "none") || !strings.Contains(out, "Entry point") || !strings.Contains(out, "CI=true") {
		t.Errorf("self status:\n%s", out)
	}
	if vs := r.versions(t); len(vs) != 0 || other.hits.Load() != 0 || r.site.hits.Load() != 0 {
		t.Errorf("self status wrote %v or fetched", vs)
	}

	if code := r.run("self", "update"); code != 0 {
		t.Fatalf("self update: exit %d %s", code, r.err.String())
	}
	if release.State(r.home).Current != "2.0.0" || other.hits.Load() == 0 || len(r.handed) != 0 {
		t.Errorf("self update: current %q, %d requests, handed %v", release.State(r.home).Current, other.hits.Load(), r.handed)
	}
	if !strings.Contains(r.out.String(), "jk 2.0.0 is installed in "+filepath.Join(r.home, "bin")) {
		t.Errorf("stdout %q", r.out.String())
	}
	if len(r.activated) != 1 || !slices.Contains(r.activated[0], "JK_RELEASE_KEYS="+other.key()) {
		t.Errorf("the explicit activation's environment: %v", r.activated)
	}
}

// The site and keys of an implicit install come from the home's config.toml only when it is the
// user's own file, writable by no one else: one another user could write is refused, naming it,
// before anything is fetched.
func TestEntryRefusesAConfigOthersCanWrite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes")
	}
	r := newEntryRig(t, nil)
	cfg := filepath.Join(r.home, "config.toml")
	if err := os.Chmod(cfg, 0o666); err != nil {
		t.Fatal(err)
	}
	code, done := r.check("build")
	if !done || code != 2 || !strings.Contains(r.err.String(), cfg) || !strings.Contains(r.err.String(), "writable by its group or by others") || r.site.hits.Load() != 0 {
		t.Errorf("exit %d %v, %d requests, stderr %q", code, done, r.site.hits.Load(), r.err.String())
	}
	if vs := r.versions(t); len(vs) != 0 {
		t.Errorf("wrote %v", vs)
	}
}

// With neither HOME nor JK_HOME an entry point has no home: it runs every command as itself and
// fetches nothing (CI or not); only jk self update fails, naming JK_HOME.
func TestEntryWithoutAHome(t *testing.T) {
	for _, env := range []map[string]string{{"CI": "true"}, nil} {
		r := newEntryRig(t, env)
		r.c.entry = &entryPoint{exe: "/prefix/libexec/bin/jk"}
		if code, done := r.check("status"); done {
			t.Errorf("%v: status: exit %d, stderr %q", env, code, r.err.String())
		}
		if code := r.run("self", "status"); code != 0 || !strings.Contains(r.out.String(), "runs as itself") {
			t.Errorf("%v: self status: exit %d\n%s%s", env, code, r.out.String(), r.err.String())
		}
		if code := r.run("self", "update"); code == 0 || !strings.Contains(r.err.String(), "set JK_HOME to an absolute path") {
			t.Errorf("%v: self update: exit %d, stderr %q", env, code, r.err.String())
		}
		if r.site.hits.Load() != 0 || len(r.handed) != 0 {
			t.Errorf("%v: %d requests, handed %v", env, r.site.hits.Load(), r.handed)
		}
	}
}

// jk self status of an entry point whose home is refused says why (and exits 0); jk self update
// fails with the same reason.
func TestSelfStatusOfARefusedHome(t *testing.T) {
	r := newEntryRig(t, nil)
	r.c.entry.refused = "the home is not right"
	if code := r.run("self", "status"); code != 0 || !strings.Contains(r.out.String(), "the home is not right") {
		t.Errorf("self status: exit %d\n%s%s", code, r.out.String(), r.err.String())
	}
	if code := r.run("-O", "jsonl", "self", "status"); code != 0 || !strings.Contains(r.out.String(), `"refused":"the home is not right"`) {
		t.Errorf("self status -O jsonl: exit %d\n%s", code, r.out.String())
	}
	if code := r.run("self", "update"); code != 2 || !strings.Contains(r.err.String(), "the home is not right") {
		t.Errorf("self update: exit %d, stderr %q", code, r.err.String())
	}
}

// A home that cannot be read or made (HOME a directory this user cannot write, as / is, an
// unreadable HOME, HOME a file) is no refusal: the entry point runs as itself. With CI (or
// the off switch) it tries nothing and says nothing; otherwise the install is tried and one
// warning names the home and the cause. jk self update, asked for, fails naming the path.
func TestEntryUnusableHome(t *testing.T) {
	ro := readOnlyDir(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	_ = os.WriteFile(file, nil, 0o644)
	locked := filepath.Join(dir, "locked")
	_ = os.Mkdir(locked, 0o755)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	l := layEntry(t, true)
	for _, tc := range []struct {
		name, user, cause string
	}{
		{"a HOME this user cannot write", ro, "permission denied"},
		{"an unreadable HOME", locked, "permission denied"},
		{"HOME a file", file, "not a directory"},
	} {
		for _, ci := range []bool{true, false} {
			env := map[string]string{"HOME": tc.user}
			if ci {
				env["CI"] = "true"
			}
			e := findEntry(l.prefixJk, lookupOf(env))
			if e == nil || e.refused != "" || e.run != "" || e.home != filepath.Join(tc.user, ".jk") {
				t.Fatalf("%s: findEntry = %+v", tc.name, e)
			}
			r := newEntryRig(t, env)
			r.c.entry, r.c.homeDir = e, e.home
			code, done := r.check("build")
			out, errs := r.out.String(), r.err.String()
			switch {
			case done || code != 0 || out != "":
				t.Errorf("%s (CI %v): exit %d %v, stdout %q", tc.name, ci, code, done, out)
			case ci && errs != "":
				t.Errorf("%s on CI said %q", tc.name, errs)
			case !ci && (strings.Count(errs, "could not install itself") != 1 || !strings.Contains(errs, e.home) || !strings.Contains(errs, tc.cause) || strings.Contains(errs, "an hour")):
				t.Errorf("%s: stderr %q", tc.name, errs)
			}
			if r.site.hits.Load() != 0 {
				t.Errorf("%s (CI %v): %d requests", tc.name, ci, r.site.hits.Load())
			}
			r = newEntryRig(t, env)
			r.c.entry, r.c.homeDir = e, e.home
			if code := r.run("self", "update"); code == 0 || code == 2 || !strings.Contains(r.err.String(), filepath.Join(tc.user, ".jk")) {
				t.Errorf("%s (CI %v): self update: exit %d, stderr %q", tc.name, ci, code, r.err.String())
			}
		}
	}
}

// jk self update from an entry point checks the home's config.toml before it reads its keys: one
// others can write is refused with exit 2, nothing fetched.
func TestSelfUpdateChecksTheConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes")
	}
	r := newEntryRig(t, nil)
	cfg := filepath.Join(r.home, "config.toml")
	if err := os.Chmod(cfg, 0o666); err != nil {
		t.Fatal(err)
	}
	if code := r.run("self", "update"); code != 2 || !strings.Contains(r.err.String(), cfg) || r.site.hits.Load() != 0 {
		t.Errorf("exit %d, %d requests, stderr %q", code, r.site.hits.Load(), r.err.String())
	}
	if code := r.run("self", "update", "--check"); code != 2 || r.site.hits.Load() != 0 {
		t.Errorf("--check: exit %d, %d requests", code, r.site.hits.Load())
	}
}

// readOnlyDir is a directory in the test's temporary directory that this user cannot write (mode
// 0555); the test is skipped where modes are not enforced (root, or a sandbox that lets a probe
// file be made there).
func readOnlyDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("Unix permissions, as a user")
	}
	ro := filepath.Join(t.TempDir(), "read-only")
	if err := os.Mkdir(ro, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if f, err := os.Create(filepath.Join(ro, "probe")); err == nil {
		f.Close()
		t.Skip("modes are not enforced here: a file was made in a directory of mode 0555")
	}
	return ro
}
