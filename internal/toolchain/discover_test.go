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
	s, err := New(Config{Root: filepath.Join(root, "store"), Platform: linuxAMD, Now: c.now, Sleep: c.sleep,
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
// are the probe's.
func probeDescriptor(argv0 string, extract Extract, stream string, timeoutMs int64) Descriptor {
	return Descriptor{
		Kind:     "rt",
		Discover: Discovery{Env: []string{"RT_HOME"}},
		Inspect: Inspection{Probe: &Probe{Argv: []string{argv0, "--version"}, Stream: stream,
			Env: map[string]string{"JK_TC_PROBE": "1"}, TimeoutMs: timeoutMs,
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
	s2, _ := New(Config{Root: s.Root(), Platform: hostOS, Getenv: func(k string) string { return map[string]string{"RT_HOME": home}[k] }})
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
