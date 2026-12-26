package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// loadFixture reads a descriptor from testdata, filling {{base}} (the catalog server) and {{root}}
// (a fake file-system root).
func loadFixture(t *testing.T, name, base, root string) Descriptor {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer("{{base}}", base, "{{root}}", filepath.ToSlash(root)).Replace(string(b))
	d, err := ParseDescriptor([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func fakeJDK(t *testing.T, home, version, implementor string) {
	t.Helper()
	writeFile(t, filepath.Join(home, "bin", exeName("java{exe}", linuxAMD.OS)), "") // never run: named for the tests' platform
	writeFile(t, filepath.Join(home, "release"), "IMPLEMENTOR=\""+implementor+"\"\nJAVA_RUNTIME_VERSION=\""+version+"\"\n")
}

func fakeGo(t *testing.T, home, version string) {
	t.Helper()
	writeFile(t, filepath.Join(home, "bin", exeName("go{exe}", linuxAMD.OS)), "")
	writeFile(t, filepath.Join(home, "VERSION"), "go"+version+"\ntime 2026-11-01T00:00:00Z\n")
}

func identities(xs []Installed) []string {
	var out []string
	for _, x := range xs {
		out = append(out, x.Identity+"@"+x.Source)
	}
	slices.Sort(out)
	return out
}

func TestDiscoverJDKLike(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	sdkman := filepath.Join(root, "sdkman")
	pathDir := filepath.Join(root, "pathbin")
	fakeJDK(t, filepath.Join(home, ".jdks", "temurin-25.0.4.1"), "25.0.4.1", "Eclipse Adoptium")
	fakeJDK(t, filepath.Join(sdkman, "candidates", "java", "21.0.5-amzn", "Contents", "Home"), "21.0.5", "Amazon.com Inc.")
	writeFile(t, filepath.Join(home, ".jdks", "junk", "README"), "not a JDK")
	env := map[string]string{
		"JAVA_HOME":  filepath.Join(home, ".jdks", "temurin-25.0.4.1"), // also matched by the glob: listed once
		"SDKMAN_DIR": sdkman,
		"PATH":       "relative/bin" + string(os.PathListSeparator) + pathDir,
	}
	if runtime.GOOS != "windows" {
		other := filepath.Join(root, "opt", "jdk-26")
		fakeJDK(t, other, "26.0.1", "Oracle Corporation")
		os.MkdirAll(pathDir, 0o755)
		os.Chmod(filepath.Join(other, "bin", "java"), 0o755)
		if err := os.Symlink(filepath.Join(other, "bin", "java"), filepath.Join(pathDir, "java")); err != nil {
			t.Fatal(err)
		}
	}
	c := newClock()
	s, err := New(Config{Sync: noSync, Root: filepath.Join(root, "store"), Platform: linuxAMD, Now: c.now, Sleep: c.sleep,
		Getenv: func(k string) string { return env[k] }, HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Register(loadFixture(t, "jdk-like.json", "http://unused", root)); err != nil {
		t.Fatal(err)
	}
	found, err := s.Discover(context.Background(), "jdk")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"corretto-21.0.5@dir:$SDKMAN_DIR/candidates/java/*", "temurin-25.0.4.1@env:JAVA_HOME"}
	if runtime.GOOS != "windows" {
		want = append(want, "oracle-corporation-26.0.1@path:java")
	}
	slices.Sort(want)
	if got := identities(found); !slices.Equal(got, want) {
		t.Fatalf("found %v\nwant  %v", got, want)
	}
	for _, f := range found {
		if f.Identity == "corretto-21.0.5" && !strings.HasSuffix(filepath.ToSlash(f.Home), "Contents/Home") {
			t.Errorf("home subdir not used: %s", f.Home)
		}
	}
	// The cache was written and is used: a second run finds the same without change.
	if _, err := os.Stat(s.discoveryCachePath("jdk")); err != nil {
		t.Fatal(err)
	}
	again, _ := s.Discover(context.Background(), "jdk")
	if !slices.Equal(identities(again), want) {
		t.Fatalf("second run %v", identities(again))
	}
	// A changed release file is re-read.
	rel := filepath.Join(home, ".jdks", "temurin-25.0.4.1", "release")
	writeFile(t, rel, "IMPLEMENTOR=\"Eclipse Adoptium\"\nJAVA_RUNTIME_VERSION=\"25.0.5\"\n")
	later := time.Now().Add(time.Minute)
	os.Chtimes(rel, later, later)
	again, _ = s.Discover(context.Background(), "jdk")
	if !slices.Contains(identities(again), "temurin-25.0.5@env:JAVA_HOME") {
		t.Fatalf("stale cache: %v", identities(again))
	}
	// Inspect one home directly.
	inst, err := s.Inspect(context.Background(), "jdk", filepath.Join(home, ".jdks", "temurin-25.0.4.1"))
	if err != nil || inst.Token() != "toolchain:jdk:temurin-25.0.5" || inst.Vendor != "temurin" {
		t.Fatalf("inspect %+v %v", inst, err)
	}
	if _, err := s.Inspect(context.Background(), "jdk", filepath.Join(home, ".jdks", "junk")); err == nil {
		t.Fatal("junk inspected as a JDK")
	}
}

// probeDescriptor is a kind identified by running argv0; extract's expressions (its path unused)
// are the probe's. The probe's environment is only its Env, so GORACE is set here: a race-built
// helper otherwise sleeps a second at exit.
func probeDescriptor(argv0 string, extract Extract, stream string, timeoutMs int64) Descriptor {
	return Descriptor{
		Kind:     "rt",
		Discover: Discovery{Env: []string{"RT_HOME"}},
		Inspect: Inspection{Probe: &Probe{Argv: []string{argv0, "--version"}, Stream: stream,
			Env: map[string]string{"JK_TC_PROBE": "1", "GORACE": "atexit_sleep_ms=0"}, TimeoutMs: timeoutMs,
			Version: extract.Version, Vendor: extract.Vendor, JSON: extract.JSON}},
	}
}

func TestDiscoverProbe(t *testing.T) {
	home := filepath.Join(t.TempDir(), "rt")
	exe := installProbe(t, home, "bin/rt{exe}", "rt version 3.4.5 (Acme Labs)\n", "")
	s, _ := newSvc(t, hostOS, map[string]string{"RT_HOME": home})
	d := probeDescriptor("bin/rt{exe}", Extract{Version: `version (\S+)`, Vendor: `\((.+)\)`}, "", 0)
	d.Vendors.Aliases = map[string]string{"Acme Labs": "acme"}
	if err := s.Register(d); err != nil {
		t.Fatal(err)
	}
	found, err := s.Discover(context.Background(), "rt")
	if err != nil || len(found) != 1 || found[0].Identity != "acme-3.4.5" {
		t.Fatalf("found %+v %v", found, err)
	}
	if n := probeRuns(t, exe); n != 1 {
		t.Fatalf("probe ran %d times", n)
	}
	// Cached: no second run, also from a fresh service reading the disk cache.
	s.Discover(context.Background(), "rt")
	s2, _ := New(Config{Sync: noSync, Root: s.Root(), Platform: hostOS, Getenv: func(k string) string { return map[string]string{"RT_HOME": home}[k] }})
	s2.Register(d)
	if found, _ := s2.Discover(context.Background(), "rt"); len(found) != 1 {
		t.Fatalf("fresh service: %v", found)
	}
	if n := probeRuns(t, exe); n != 1 {
		t.Fatalf("probe ran %d times despite the cache", n)
	}
	// A changed executable invalidates.
	later := time.Now().Add(time.Hour)
	os.Chtimes(exe, later, later)
	s.Discover(context.Background(), "rt")
	if n := probeRuns(t, exe); n != 2 {
		t.Fatalf("probe ran %d times after a change", n)
	}
	// A changed descriptor invalidates too.
	d.Inspect.Probe.Version = `version (\d+\.\d+)`
	s.Register(d)
	found, _ = s.Discover(context.Background(), "rt")
	if n := probeRuns(t, exe); n != 3 || found[0].Version.String() != "3.4" {
		t.Fatalf("runs %d, version %s", n, found[0].Version)
	}
}

func TestDiscoverProbeVariants(t *testing.T) {
	cases := []struct {
		name    string
		output  string
		stream  string
		extract Extract
		want    string
	}{
		{"stderr", "openjdk version \"25.0.1\"\n", "stderr", Extract{Version: `version "([^"]+)"`}, "25.0.1"},
		{"json", `{"runtime":{"version":"7.0.1","vendor":"ACME"}}`, "", Extract{JSON: &JSONPaths{Version: "runtime.version", Vendor: "runtime.vendor"}}, "acme-7.0.1"},
		{"no-match", "garbage\n", "", Extract{Version: `version (\S+)`}, ""},
		{"not-a-version", "version lts\n", "", Extract{Version: `version (\S+)`}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "rt")
			installProbe(t, home, "bin/rt{exe}", c.output, c.stream)
			s, _ := newSvc(t, hostOS, map[string]string{"RT_HOME": home})
			if err := s.Register(probeDescriptor("bin/rt{exe}", c.extract, c.stream, 0)); err != nil {
				t.Fatal(err)
			}
			found, _ := s.Discover(context.Background(), "rt")
			got := ""
			if len(found) == 1 {
				got = found[0].Identity
			}
			if got != c.want {
				t.Fatalf("identity %q, want %q", got, c.want)
			}
		})
	}
}

func TestDiscoverProbeTimeout(t *testing.T) {
	home := filepath.Join(t.TempDir(), "rt")
	exe := installProbe(t, home, "bin/rt{exe}", "version 1.0\n", "")
	writeFile(t, exe+".sleep", "")
	s, _ := newSvc(t, hostOS, map[string]string{"RT_HOME": home})
	s.Register(probeDescriptor("bin/rt{exe}", Extract{Version: `version (\S+)`}, "", 300))
	start := time.Now()
	found, err := s.Discover(context.Background(), "rt")
	if err != nil || len(found) != 0 {
		t.Fatalf("found %v %v", found, err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("probe ran %s past its timeout", d)
	}
}

// A probe that ran out of time says nothing of the home: it is not asked again for a moment, never
// written down as no install, and asked again after it.
func TestDiscoverProbeSilenceIsForgotten(t *testing.T) {
	home := filepath.Join(t.TempDir(), "rt")
	exe := installProbe(t, home, "bin/rt{exe}", "version 1.0\n", "")
	s, clock := newSvc(t, hostOS, map[string]string{"RT_HOME": home})
	s.Register(probeDescriptor("bin/rt{exe}", Extract{Version: `version (\S+)`}, "", 60_000))
	real, err := realPath(home)
	if err != nil {
		t.Fatal(err)
	}
	d, err := s.descriptor("rt")
	if err != nil {
		t.Fatal(err)
	}
	s.unanswered(real, s.stamp(d, real), &noAnswer{exe, context.DeadlineExceeded}, s.cacheFor("rt"))
	find := func(s *Service) int {
		t.Helper()
		found, err := s.Discover(context.Background(), "rt")
		if err != nil {
			t.Fatal(err)
		}
		return len(found)
	}
	if n := find(s); n != 0 {
		t.Fatalf("asked again at once: %d found", n)
	}
	if r := s.RefusedHomes(context.Background(), "rt", nil); len(r) != 1 || !strings.Contains(r[0].Reason, "probe") {
		t.Errorf("the refusal does not say the probe did not answer: %+v", r)
	}
	clock.advance(silentFor + time.Second)
	if n := find(s); n != 1 {
		t.Fatalf("not asked again once the minute is over: %d found", n)
	}
}

// A probe that hangs, or does not start, leaves nothing on disk that calls the home no install.
func TestDiscoverProbeNoAnswerIsNotWrittenDown(t *testing.T) {
	for _, tt := range []struct {
		name  string
		spoil func(t *testing.T, exe string)
	}{
		{"it hangs", func(t *testing.T, exe string) { writeFile(t, exe+".sleep", "") }},
		{"it does not start", func(t *testing.T, exe string) {
			// Another file: this one may be a link to a program that runs.
			if err := os.Remove(exe); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(exe, []byte("\x00no program"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "rt")
			tt.spoil(t, installProbe(t, home, "bin/rt{exe}", "version 1.0\n", ""))
			s, _ := newSvc(t, hostOS, map[string]string{"RT_HOME": home})
			s.Register(probeDescriptor("bin/rt{exe}", Extract{Version: `version (\S+)`}, "", 300))
			found, err := s.Discover(context.Background(), "rt")
			if err != nil || len(found) != 0 {
				t.Fatalf("found %v %v", found, err)
			}
			if c := s.cacheFor("rt"); len(c.entries) != 0 || len(c.silent) != 1 {
				t.Errorf("remembered %v, silent %v", c.entries, c.silent)
			}
		})
	}
}

func TestDescriptorValidation(t *testing.T) {
	bad := []string{
		`{"kind":"Bad"}`,
		`{"kind":"x","level":{"compat":"loose"}}`,
		`{"kind":"x","inspect":{"probe":{"argv":["/usr/bin/x"]}}}`,
		`{"kind":"x","inspect":{"probe":{"argv":["../x"]}}}`,
		`{"kind":"x","inspect":{"probe":{"argv":[]}}}`,
		`{"kind":"x","inspect":{"versionFile":{"path":"../release"}}}`,
		`{"kind":"x","inspect":{"versionFile":{"path":"release","version":"("}}}`,
		`{"kind":"x","inspect":{"markers":["C:/x"]}}`,
		`{"kind":"x","activate":{"path":["../bin"]}}`,
		`{"kind":"x","catalog":{"entries":[{"version":"1","url":"u","archive":"rar"}]}}`,
		`{"kind":"x","catalog":{"entries":[{"version":"1","url":"u","archive":"zip","sha256":"XYZ"}]}}`,
		`{"kind":"x","unknown":1}`,
	}
	for _, b := range bad {
		if _, err := ParseDescriptor([]byte(b)); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
}

// A home the asker's environment names (the client that submitted a job) is found though jkd's
// own environment, minimal, names none: only the descriptor's home variables are read from the
// hints, and a hint comes before jkd's own value of the same home.
func TestDiscoverHints(t *testing.T) {
	root := t.TempDir()
	odd := filepath.Join(root, "work", "tools", "my-jdk") // no pattern matches it, not on PATH
	other := filepath.Join(root, "elsewhere", "jdk-21")
	fakeJDK(t, odd, "25.0.2", "Eclipse Adoptium")
	fakeJDK(t, other, "21.0.5", "Amazon.com Inc.")
	minimal := filepath.Join(root, "bin") // jkd's PATH: no JDK on it
	pathOnly := filepath.Join(root, "pathjdk")
	fakeJDK(t, pathOnly, "26.0.1", "BellSoft")
	cases := []struct {
		name   string
		daemon map[string]string
		hints  Hints
		want   []string
	}{
		{"no hints, a minimal environment", map[string]string{"PATH": minimal}, nil, nil},
		{"the client's JAVA_HOME", map[string]string{"PATH": minimal}, Hints{"JAVA_HOME": odd}, []string{"temurin-25.0.2@hint:JAVA_HOME"}},
		{"a relative hint is no home", nil, Hints{"JAVA_HOME": "work/tools/my-jdk"}, nil},
		{"the client's PATH is not read", nil, Hints{"PATH": filepath.Join(pathOnly, "bin")}, nil},
		{"hint and jkd's own name one home: listed once, as the hint", map[string]string{"JAVA_HOME": odd}, Hints{"JAVA_HOME": odd}, []string{"temurin-25.0.2@hint:JAVA_HOME"}},
		{"hint and jkd's own differ: both", map[string]string{"JAVA_HOME": other}, Hints{"JAVA_HOME": odd}, []string{"corretto-21.0.5@env:JAVA_HOME", "temurin-25.0.2@hint:JAVA_HOME"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newSvc(t, linuxAMD, tc.daemon)
			if err := s.Register(loadFixture(t, "jdk-like.json", "http://unused", root)); err != nil {
				t.Fatal(err)
			}
			found, err := s.DiscoverFor(context.Background(), "jdk", tc.hints)
			if err != nil {
				t.Fatal(err)
			}
			if got := identities(found); !slices.Equal(got, tc.want) {
				t.Fatalf("found %v\nwant  %v", got, tc.want)
			}
			// Select binds the hinted install; without the hints nothing installed satisfies 25.
			sel, err := s.Select(context.Background(), Request{Kind: "jdk", Requirement: "25", Offline: true, Hints: tc.hints})
			hinted := slices.Contains(tc.want, "temurin-25.0.2@hint:JAVA_HOME")
			switch {
			case hinted && (err != nil || sel.Installed == nil || sel.Installed.Home != odd):
				t.Fatalf("select with hints: %+v %v", sel, err)
			case !hinted && err == nil:
				t.Fatalf("select found a 25 with no hint naming one: %+v", sel.Installed)
			}
		})
	}
}

// HintKey is what of the hints discovery reads: the kind's home variables only.
func TestHintKey(t *testing.T) {
	s, _ := newSvc(t, linuxAMD, nil)
	if err := s.Register(loadFixture(t, "jdk-like.json", "http://unused", t.TempDir())); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		hints Hints
		want  string
	}{
		{nil, ""},
		{Hints{"PATH": "/bin", "HOME": "/home/u"}, ""},
		{Hints{"JAVA_HOME": "/opt/a", "PATH": "/bin"}, "JAVA_HOME=/opt/a\x00"},
		{Hints{"JAVA_HOME": "/opt/b"}, "JAVA_HOME=/opt/b\x00"},
	}
	for _, tc := range cases {
		if got := s.HintKey("jdk", tc.hints); got != tc.want {
			t.Errorf("HintKey(%v) = %q, want %q", tc.hints, got, tc.want)
		}
	}
	if got := s.HintKey("unknown", Hints{"JAVA_HOME": "/opt/a"}); got != "" {
		t.Errorf("HintKey of an unknown kind = %q", got)
	}
}

// On macOS a javac on PATH that is the system's shim (/usr/bin) gives no JDK: its home would be
// /usr, and the shim runs another JDK (or an install prompt). Elsewhere the same layout is found.
func TestDiscoverSkipsSystemShims(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake executable is named for a Unix platform")
	}
	root, err := filepath.EvalSymlinks(t.TempDir()) // macOS's temp directory is under the /var link
	if err != nil {
		t.Fatal(err)
	}
	usr := filepath.Join(root, "usr")
	fakeJDK(t, usr, "27.0.1", "Eclipse Adoptium") // markers and a release file, as a shim's /usr would pass
	writeFile(t, filepath.Join(usr, "bin", "javac"), "")
	if err := os.Chmod(filepath.Join(usr, "bin", "javac"), 0o755); err != nil {
		t.Fatal(err)
	}
	saved := systemShimDirs
	t.Cleanup(func() { systemShimDirs = saved })
	systemShimDirs = map[string][]string{"darwin": {filepath.Join(usr, "bin")}}
	env := map[string]string{"PATH": filepath.Join(usr, "bin")}
	for _, tc := range []struct {
		p    Platform
		want int
	}{{Platform{OS: "darwin", Arch: "arm64"}, 0}, {linuxAMD, 1}} {
		c := newClock()
		s, err := New(Config{Sync: noSync, Root: filepath.Join(root, "store-"+tc.p.OS), Platform: tc.p, Now: c.now, Sleep: c.sleep,
			Getenv: func(k string) string { return env[k] }, HomeDir: filepath.Join(root, "home")})
		if err != nil {
			t.Fatal(err)
		}
		d := loadFixture(t, "jdk-like.json", "http://unused", root)
		d.Discover.Dirs, d.Discover.Env = nil, nil
		d.Discover.OnPath = []PathProbe{{Name: "javac", Up: 1}}
		if err := s.Register(d); err != nil {
			t.Fatal(err)
		}
		found, err := s.Discover(context.Background(), "jdk")
		if err != nil {
			t.Fatal(err)
		}
		if len(found) != tc.want {
			t.Errorf("%s: found %v, want %d", tc.p.OS, identities(found), tc.want)
		}
	}
}

// A program on PATH names its home by where it lies: in <home>/bin, or, as Windows' Node does, in
// the home itself.
func TestDiscoverOnPathByDepth(t *testing.T) {
	for _, tc := range []struct {
		name, exe string
		up        int
	}{{"in bin", "bin/rt", 1}, {"in the home itself", "rt", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "elsewhere", "rt-24")
			plat := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
			exe := filepath.Join(home, filepath.FromSlash(exeName(tc.exe+"{exe}", plat.OS)))
			writeFile(t, exe, "")
			if err := os.Chmod(exe, 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(home, "VERSION"), "v24.24.0\n")
			env := map[string]string{"PATH": filepath.Dir(exe)}
			c := newClock()
			s, err := New(Config{Sync: noSync, Root: filepath.Join(root, "store"), Platform: plat, Now: c.now, Sleep: c.sleep,
				Getenv: func(k string) string { return env[k] }, HomeDir: filepath.Join(root, "home")})
			if err != nil {
				t.Fatal(err)
			}
			d := Descriptor{Kind: "rt", Identity: "{version}", Discover: Discovery{OnPath: []PathProbe{{Name: "rt", Up: tc.up}}},
				Inspect: Inspection{Markers: []string{tc.exe + "{exe}"}, VersionFile: &Extract{Path: "VERSION", Version: `^v(\d\S*)`}}}
			if err := s.Register(d); err != nil {
				t.Fatal(err)
			}
			found, err := s.Discover(context.Background(), "rt")
			if err != nil {
				t.Fatal(err)
			}
			if got := identities(found); !slices.Equal(got, []string{"24.24.0@path:rt"}) {
				t.Errorf("found %v", got)
			}
		})
	}
}

// A home a variable names that is no install of the kind is passed over, and said: RefusedHomes
// names the variable, the home and what it lacks, and so does the error of a Select that finds
// nothing. A home that is one (or whose subdirectory is) is not refused.
func TestRefusedHomes(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "good")
	fakeJDK(t, good, "25.0.2", "Eclipse Adoptium")
	nested := filepath.Join(root, "nested")
	fakeJDK(t, filepath.Join(nested, "Contents", "Home"), "25.0.2", "Eclipse Adoptium")
	part := filepath.Join(root, "part") // a version file and no program
	writeFile(t, filepath.Join(part, "release"), "JAVA_RUNTIME_VERSION=\"25.0.2\"\n")
	gone := filepath.Join(root, "gone")
	lacks := "no " + exeName("bin/java{exe}", linuxAMD.OS)
	cases := []struct {
		name   string
		daemon map[string]string
		hints  Hints
		want   []string // home: reason
	}{
		{"none named", nil, nil, nil},
		{"an install", nil, Hints{"JAVA_HOME": good}, nil},
		{"an install in a home subdirectory", nil, Hints{"JAVA_HOME": nested}, nil},
		{"the asker's lacks a marker", nil, Hints{"JAVA_HOME": part}, []string{part + ": " + lacks}},
		{"jkd's own lacks a marker", map[string]string{"JAVA_HOME": part}, nil, []string{part + ": " + lacks}},
		{"both name it: said once", map[string]string{"JAVA_HOME": part}, Hints{"JAVA_HOME": part}, []string{part + ": " + lacks}},
		{"no such directory", nil, Hints{"JAVA_HOME": gone}, []string{gone + ": no such directory"}},
		{"relative", nil, Hints{"JAVA_HOME": "jdk"}, []string{"jdk: not an absolute path"}},
		{"discovery off", map[string]string{DiscoverEnv: "off"}, Hints{"JAVA_HOME": part}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newSvc(t, linuxAMD, tc.daemon)
			if err := s.Register(loadFixture(t, "jdk-like.json", "http://unused", root)); err != nil {
				t.Fatal(err)
			}
			for _, round := range []string{"inspected", "cached"} {
				var got []string
				for _, r := range s.RefusedHomes(context.Background(), "jdk", tc.hints) {
					if r.Kind != "jdk" || r.Variable != "JAVA_HOME" {
						t.Errorf("%+v", r)
					}
					got = append(got, r.Home+": "+r.Reason)
				}
				if !slices.Equal(got, tc.want) {
					t.Fatalf("%s: refused %v\nwant %v", round, got, tc.want)
				}
			}
			_, err := s.Select(context.Background(), Request{Kind: "jdk", Requirement: "21", Exact: true, Offline: true, Hints: tc.hints})
			if err == nil {
				t.Fatal("a 21 was found")
			}
			if said := strings.Contains(err.Error(), "JAVA_HOME is "); said != (len(tc.want) > 0) {
				t.Errorf("select's error: %v", err)
			}
		})
	}
	// Repaired, the home is taken: a refusal is not remembered past the files it was read from.
	s, _ := newSvc(t, linuxAMD, nil)
	if err := s.Register(loadFixture(t, "jdk-like.json", "http://unused", root)); err != nil {
		t.Fatal(err)
	}
	if got := s.RefusedHomes(context.Background(), "jdk", Hints{"JAVA_HOME": part}); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	fakeJDK(t, part, "25.0.2", "Eclipse Adoptium")
	if got := s.RefusedHomes(context.Background(), "jdk", Hints{"JAVA_HOME": part}); len(got) != 0 {
		t.Fatalf("still refused once repaired: %v", got)
	}
}
