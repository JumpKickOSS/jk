package javatest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestMentions(t *testing.T) {
	for _, tc := range []struct {
		value, p string
		want     bool
	}{
		{"/home/u/.jk", "/home/u/.jk", true},
		{"/home/u/.jk/store/tools/node/bin", "/home/u/.jk", true},
		{"/home/u/.jdks/temurin-25", "/home/u/.jk", false},
		{"/a:/home/u/.jk/bin:/b", "/home/u/.jk", true},
		{"-Dx=\"/home/u/.jk\"", "/home/u/.jk", true},
		{"/home/u/.jkx /home/u/.jk", "/home/u/.jk", true},
		{"", "/home/u/.jk", false},
		{"/x", "", false},
	} {
		if got := Mentions(tc.value, tc.p); got != tc.want {
			t.Errorf("Mentions(%q, %q) = %v", tc.value, tc.p, got)
		}
	}
}

func TestEnvDropsTheRealStores(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	realHome := filepath.Join(u, ".jk")
	t.Setenv("JK_HOME", realHome)
	t.Setenv("JK_STORE_DIR", "")
	t.Setenv("JK_M2_LOCAL", "")
	s := Stores{Home: "/tmp/t/jkhome", Store: "/tmp/t/store", M2: "/tmp/t/m2"}
	base := []string{
		"PATH=" + strings.Join([]string{"/usr/bin", filepath.Join(realHome, "store", "tools", "node", "bin"), filepath.Join(realHome, "bin"), filepath.Join(u, ".jdks", "j", "bin")}, string(os.PathListSeparator)),
		"JK_HOME=" + realHome, "JK_STORE_DIR=" + filepath.Join(realHome, "store"), "JK_CACHE_DIR=/c", "GOFLAGS=",
		"__JK_EXE=" + filepath.Join(realHome, "bin", "jk"),
	}
	if Check(base) == nil {
		t.Fatal("Check passed an environment naming the real home")
	}
	if Check([]string{"PATH=/usr/bin"}) == nil {
		t.Fatal("Check passed an environment without JK_HOME (the child would default to the real home)")
	}
	// A caller's private JK_HOME stays when the stores set none (the e2e harness's).
	kept := Stores{Store: "/tmp/t/store", M2: "/tmp/t/m2"}.Env([]string{"JK_HOME=/tmp/t/home", "PATH=/usr/bin"})
	if !slices.Contains(kept, "JK_HOME=/tmp/t/home") || Check(kept) != nil {
		t.Errorf("a private JK_HOME was not kept: %v", kept)
	}
	got := s.Env(base)
	if err := Check(got); err != nil {
		t.Fatalf("%v\n%v", err, got)
	}
	for _, want := range []string{"JK_HOME=/tmp/t/jkhome", "JK_STORE_DIR=/tmp/t/store", "JK_M2_LOCAL=/tmp/t/m2", "GOFLAGS="} {
		if !slices.Contains(got, want) {
			t.Errorf("env lacks %s: %v", want, got)
		}
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, "PATH=") && !strings.Contains(kv, ".jdks") {
			t.Errorf("PATH lost an entry outside the real stores: %s", kv)
		}
		if strings.HasPrefix(kv, "JK_CACHE_DIR=") || strings.HasPrefix(kv, "__JK_EXE=") {
			t.Errorf("kept %s", kv)
		}
	}
}

// Seeding copies the named packages and skips, naming them, when some are missing.
func TestSeed(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	t.Setenv("JK_HOME", "")
	t.Setenv("JK_STORE_DIR", "")
	t.Setenv("JK_M2_LOCAL", "")
	t.Setenv("JK_E2E_NETWORK", "")
	t.Setenv("JK_PACK_JAVA_NETWORK", "")
	t.Setenv("CI", "")
	pkg := "org/example/lib/1.0"
	m2 := filepath.Join(u, ".m2", "repository", filepath.FromSlash(pkg))
	st := filepath.Join(u, ".jk", "store", "repos", "central", filepath.FromSlash(pkg))
	for p, text := range map[string]string{
		filepath.Join(m2, "lib-1.0.pom"): "<project/>", filepath.Join(m2, "lib-1.0.jar"): "jar", filepath.Join(m2, "x.lock"): "",
		filepath.Join(st, "lib-1.0.jk"): "rec", filepath.Join(u, ".jk", "store", "libs.global.toml"): "lib = \"org.example:lib\"\n",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := Seed(t, t.TempDir(), []string{pkg})
	for _, p := range []string{
		filepath.Join(s.M2, filepath.FromSlash(pkg), "lib-1.0.jar"), filepath.Join(s.Store, "repos", "central", filepath.FromSlash(pkg), "lib-1.0.jk"),
		filepath.Join(s.Store, "libs.global.toml"),
	} {
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s not copied as a file: %v", p, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.M2, filepath.FromSlash(pkg), "x.lock")); err == nil {
		t.Error("copied a lock file")
	}
	// The copy is not the original: writing it leaves the real file alone.
	if err := os.WriteFile(filepath.Join(s.M2, filepath.FromSlash(pkg), "lib-1.0.jar"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(m2, "lib-1.0.jar")); string(b) != "jar" {
		t.Error("the private copy shares the real file")
	}

	var skipped string
	ft := &fakeTB{TB: t, skip: func(s string) { skipped = s }}
	func() {
		defer func() { _ = recover() }()
		Seed(ft, t.TempDir(), []string{pkg, "org/example/absent/2.0"})
	}()
	if !strings.Contains(skipped, "org/example/absent/2.0") {
		t.Errorf("skip message %q does not name the missing package", skipped)
	}

	// Under CI a missing package fails the test: a job without its seed would skip and pass.
	t.Run("under CI", func(t *testing.T) {
		t.Setenv("CI", "true")
		skipped = ""
		var failed string
		ft := &fakeTB{TB: t, skip: ft.skip, fatal: func(s string) { failed = s }}
		func() {
			defer func() { _ = recover() }()
			Seed(ft, t.TempDir(), []string{pkg, "org/example/absent/2.0"})
		}()
		if skipped != "" || !strings.Contains(failed, "org/example/absent/2.0") {
			t.Errorf("failed with %q, skipped with %q; want a failure naming the missing package", failed, skipped)
		}
	})

	// An e2e run that may reach the network (a clean machine's CI) lets jkd fetch what is missing;
	// the pack's own tests resolve through local files only, so their network switch does not.
	for _, tc := range []struct {
		env  string
		skip bool
	}{{"JK_E2E_NETWORK", false}, {"JK_PACK_JAVA_NETWORK", true}} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv(tc.env, "1")
			skipped = ""
			func() {
				defer func() { _ = recover() }()
				Seed(ft, t.TempDir(), []string{pkg, "org/example/absent/2.0"})
			}()
			if (skipped != "") != tc.skip {
				t.Errorf("%s=1: skipped %v, want %v (%s)", tc.env, skipped != "", tc.skip, skipped)
			}
		})
	}
	// The pack's own tests the other way round: only their switch lets them go on.
	for _, tc := range []struct {
		env  string
		skip bool
	}{{"JK_E2E_NETWORK", true}, {"JK_PACK_JAVA_NETWORK", false}} {
		t.Run("local/"+tc.env, func(t *testing.T) {
			t.Setenv("JK_E2E_NETWORK", "")
			t.Setenv("JK_PACK_JAVA_NETWORK", "")
			t.Setenv(tc.env, "1")
			skipped = ""
			func() {
				defer func() { _ = recover() }()
				SeedLocal(ft, t.TempDir(), []string{pkg, "org/example/absent/2.0"})
			}()
			if (skipped != "") != tc.skip {
				t.Errorf("SeedLocal, %s=1: skipped %v, want %v (%s)", tc.env, skipped != "", tc.skip, skipped)
			}
		})
	}
}

// A package jk keeps only in its store (repos/<id>/, Maven's layout; jk writes no ~/.m2) is
// seeded from there.
func TestSeedFromTheStoresRepositories(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	t.Setenv("JK_HOME", filepath.Join(u, "jk"))
	t.Setenv("JK_STORE_DIR", filepath.Join(u, "jk", "store"))
	t.Setenv("JK_M2_LOCAL", filepath.Join(u, "m2"))
	t.Setenv("JK_E2E_NETWORK", "")
	pkg := "org/example/lib/1.0"
	repo := filepath.Join(u, "jk", "store", "repos", "repo1.maven.org-9d3d73bdd2c1", filepath.FromSlash(pkg))
	for name, text := range map[string]string{"lib-1.0.pom": "<project/>", "lib-1.0.jar": "jar", "lib-1.0.jar.lock": ""} {
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var skipped string
	ft := &fakeTB{TB: t, skip: func(s string) { skipped = s }}
	var s Stores
	func() {
		defer func() { _ = recover() }()
		s = Seed(ft, t.TempDir(), []string{pkg})
	}()
	if skipped != "" {
		t.Fatalf("skipped: %s", skipped)
	}
	for name, want := range map[string]bool{"lib-1.0.pom": true, "lib-1.0.jar": true, "lib-1.0.jar.lock": false} {
		_, err := os.Stat(filepath.Join(s.M2, filepath.FromSlash(pkg), name))
		if (err == nil) != want {
			t.Errorf("%s copied: %v, want %v", name, err == nil, want)
		}
	}
}

type fakeTB struct {
	testing.TB
	skip  func(string)
	fatal func(string)
}

func (f *fakeTB) Fatalf(format string, args ...any) {
	if f.fatal == nil {
		f.TB.Fatalf(format, args...)
	}
	f.fatal(sprintf(format, args...))
	panic("fatal")
}

func (f *fakeTB) Skipf(format string, args ...any) {
	f.skip(strings.TrimSpace(sprintf(format, args...)))
	panic("skipped")
}

func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }

// SeedLock copies each row of a jk workspace lock from the Maven repository when it is there,
// else its file from the home's fetched packages by checksum, and skips naming a row found in neither.
func TestSeedLock(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	t.Setenv("JK_HOME", "")
	t.Setenv("JK_STORE_DIR", "")
	t.Setenv("JK_M2_LOCAL", "")
	blob := strings.Repeat("ab", 32)
	m2 := filepath.Join(u, ".m2", "repository", "org", "example", "lib", "1.0")
	fetched := filepath.Join("cache", "packages", "ab", blob, "only-fetched-2.0.jar")
	for p, text := range map[string]string{
		filepath.Join(m2, "lib-1.0.pom"): "<project/>", filepath.Join(m2, "lib-1.0.jar"): "jar", filepath.Join(u, ".jk", fetched): "blob",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lock := filepath.Join(t.TempDir(), "jk-lock.toml")
	row := func(name, version, sum string) string {
		return "[[pack.java.artifact]]\nname = \"" + name + "\"\nversion = \"" + version + "\"\nchecksum = \"sha256:" + sum + "\"\n\n[pack.java.artifact.members]\napp = [\"main\"]\n\n"
	}
	lockOf := func(second string) string {
		return "form = 2\n\n[pack.java]\n\n" + row("org.example:lib:jar:", "1.0", strings.Repeat("cd", 32)) + second + "[pack.java.members.app]\n"
	}
	text := lockOf(row("com.google:only-fetched:jar:", "2.0", blob))
	if err := os.WriteFile(lock, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	rows, err := LockRows(lock)
	if err != nil || len(rows) != 2 || rows[0].MavenDir() != "org/example/lib/1.0" || rows[1].SHA256 != blob {
		t.Fatalf("rows %+v, %v", rows, err)
	}
	s, missing := SeedLock(t, t.TempDir(), lock)
	if len(missing) != 0 {
		t.Errorf("missing %v", missing)
	}
	for _, p := range []string{filepath.Join(s.M2, "org", "example", "lib", "1.0", "lib-1.0.jar"), filepath.Join(s.Home, fetched)} {
		if fi, err := os.Lstat(p); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("%s not copied as a file: %v", p, err)
		}
	}
	if err := os.WriteFile(lock, []byte(lockOf(row("org.example:absent:jar:", "3.0", strings.Repeat("ef", 32)))), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, missing := SeedLock(t, t.TempDir(), lock); len(missing) != 1 || missing[0] != "org.example:absent:jar:@3.0" {
		t.Errorf("missing %v, want the absent row", missing)
	}
}

// Windows and macOS file systems ignore case: the guard must too.
func TestMentionsFoldsCaseWhereTheFileSystemDoes(t *testing.T) {
	got := Mentions("/Users/U/.JK/store", "/users/u/.jk")
	if got != foldCase {
		t.Errorf("case-different path: Mentions = %v, want %v on this platform", got, foldCase)
	}
}

func TestMentionsTakesEitherSeparatorOnWindows(t *testing.T) {
	got := Mentions(`X=C:\Users\u/.m2/settings.xml`, `C:\Users\u\.m2`)
	if want := runtime.GOOS == "windows"; got != want {
		t.Errorf("mixed separators: Mentions = %v, want %v on this platform", got, want)
	}
}

// A seeded POM's parents and imported BOMs come along, transitively, from the real Maven
// repository or else the real store's Central tree; a POM neither holds is left out.
func TestSeedPOMChainsCopiesParentsAndBOMs(t *testing.T) {
	dir := t.TempDir()
	real := Real{M2: filepath.Join(dir, "real-m2"), Store: filepath.Join(dir, "real-store")}
	s := Stores{M2: filepath.Join(dir, "m2")}
	pom := func(root, g, a, v, body string) {
		p := filepath.Join(root, strings.ReplaceAll(g, ".", "/"), a, v, a+"-"+v+".pom")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<project>"+body+"</project>"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	parent := func(g, a, v string) string {
		return "<parent><groupId>" + g + "</groupId><artifactId>" + a + "</artifactId><version>" + v + "</version></parent>"
	}
	pom(s.M2, "org.x", "lib", "1", parent("org.x", "lib-parent", "1")+`<properties><bom.v>2</bom.v></properties>
<dependencyManagement><dependencies><dependency><groupId>org.y</groupId><artifactId>bom</artifactId>
<version>${bom.v}</version><type>pom</type><scope>import</scope></dependency></dependencies></dependencyManagement>`)
	pom(real.M2, "org.x", "lib-parent", "1", parent("org.x", "root", "7"))
	pom(filepath.Join(real.Store, "repos", "central"), "org.x", "root", "7", "")
	pom(real.M2, "org.y", "bom", "2", parent("org.y", "absent", "9"))
	seedPOMChains(real, s)
	for _, rel := range []string{"org/x/lib-parent/1/lib-parent-1.pom", "org/x/root/7/root-7.pom", "org/y/bom/2/bom-2.pom"} {
		if _, err := os.Stat(filepath.Join(s.M2, rel)); err != nil {
			t.Errorf("%s not seeded: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(s.M2, "org/y/absent")); err == nil {
		t.Error("a POM in neither store was made up")
	}
}

// SeedPackages copies a package from the Maven repository, else from the store's Central tree,
// and names the one whose jar is on neither (a POM alone does not count).
func TestSeedPackages(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	t.Setenv("JK_HOME", "")
	t.Setenv("JK_STORE_DIR", "")
	t.Setenv("JK_M2_LOCAL", "")
	m2 := filepath.Join(u, ".m2", "repository")
	st := filepath.Join(u, ".jk", "store", "repos", "central")
	for p, text := range map[string]string{
		filepath.Join(m2, "a/a/1/a-1.pom"): "<project/>", filepath.Join(m2, "a/a/1/a-1.jar"): "jar",
		filepath.Join(st, "b/b/2/b-2.jar"): "jar", filepath.Join(st, "b/b/2/b-2.jk"): "rec",
		filepath.Join(m2, "c/c/3/c-3.pom"): "<project/>",
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := t.TempDir()
	s := Stores{Home: filepath.Join(d, "h"), Store: filepath.Join(d, "s"), M2: filepath.Join(d, "m")}
	missing := SeedPackages(t, s, []string{"a/a/1", "b/b/2", "c/c/3"})
	if len(missing) != 1 || missing[0] != "c/c/3" {
		t.Errorf("missing %v, want [c/c/3]", missing)
	}
	for _, p := range []string{filepath.Join(s.M2, "a/a/1/a-1.jar"), filepath.Join(s.Store, "repos/central/b/b/2/b-2.jk")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("not seeded: %v", err)
		}
	}
}

// The JUnit launcher, which a fixture with no Jupiter resolves at latest, is missing when the
// store holds no record of it: offline a version listing is the store's records, and a launcher in
// the Maven repository alone failed ten e2e tests with a resolver error (JK-PJXMG). It skips
// naming the seed, unless jkd may fetch it.
func TestSeedNeedsTheLaunchersRecord(t *testing.T) {
	launcher := "org/junit/platform/junit-platform-launcher/6.1.3"
	for _, tc := range []struct {
		name            string
		record, network bool
		skip            bool
	}{
		{"recorded", true, false, false},
		{"no record", false, false, true},
		{"no record, network", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := t.TempDir()
			t.Setenv("HOME", u)
			t.Setenv("USERPROFILE", u)
			t.Setenv("JK_HOME", filepath.Join(u, "jk"))
			t.Setenv("JK_STORE_DIR", filepath.Join(u, "jk", "store"))
			t.Setenv("JK_M2_LOCAL", filepath.Join(u, "m2"))
			t.Setenv("JK_E2E_NETWORK", map[bool]string{true: "1"}[tc.network])
			t.Setenv("CI", "")
			files := map[string]string{filepath.Join(u, "m2", filepath.FromSlash(launcher), "junit-platform-launcher-6.1.3.pom"): "<project/>"}
			if tc.record {
				files[filepath.Join(u, "jk", "store", "repos", "central", filepath.FromSlash(launcher), "junit-platform-launcher-6.1.3.pom.jk")] = "rec"
			}
			for p, text := range files {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				write(t, p, text)
			}
			var skipped string
			ft := &fakeTB{TB: t, skip: func(s string) { skipped = s }}
			func() {
				defer func() { _ = recover() }()
				Seed(ft, t.TempDir(), []string{launcher})
			}()
			if (skipped != "") != tc.skip {
				t.Fatalf("skipped %v, want %v: %s", skipped != "", tc.skip, skipped)
			}
			if tc.skip && (!strings.Contains(skipped, "packs/java/test-seed.sh") || !strings.Contains(skipped, launcher+" (no record in ")) {
				t.Errorf("the skip names neither the seed nor the launcher's missing record: %s", skipped)
			}
		})
	}
}

// The seed's variables joined into one value (zsh's `env $seed`, unsplit) fail naming the cause,
// rather than let the store fall back to ~/.jk.
func TestSeedRefusesAJoinedSeed(t *testing.T) {
	u := t.TempDir()
	t.Setenv("HOME", u)
	t.Setenv("USERPROFILE", u)
	t.Setenv("JK_HOME", filepath.Join(u, "jk")+"\nJK_STORE_DIR="+filepath.Join(u, "jk", "store"))
	t.Setenv("JK_STORE_DIR", "")
	t.Setenv("JK_M2_LOCAL", "")
	var fatal string
	ft := &fakeTB{TB: t, skip: func(string) {}, fatal: func(s string) { fatal = s }}
	func() {
		defer func() { _ = recover() }()
		Seed(ft, t.TempDir(), []string{"org/example/lib/1.0"})
	}()
	if !strings.Contains(fatal, "JK_HOME holds a line break") || !strings.Contains(fatal, "zsh") {
		t.Errorf("fatal %q", fatal)
	}
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A home counts as a JDK by its release file and a compiler: a runtime that names its version as a
// JDK does is none.
func TestJDKMajorWantsACompiler(t *testing.T) {
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	for _, c := range []struct {
		name    string
		release string
		tools   []string
		want    int
	}{
		{"a JDK", "IMPLEMENTOR=\"x\"\nJAVA_VERSION=\"25.0.1\"\n", []string{"java", "javac"}, 25},
		{"a runtime", "JAVA_VERSION=\"25.0.1\"\n", []string{"java"}, 0},
		{"no release file", "", []string{"java", "javac"}, 0},
		{"no version", "IMPLEMENTOR=\"x\"\n", []string{"java", "javac"}, 0},
	} {
		home := t.TempDir()
		if err := os.Mkdir(filepath.Join(home, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		if c.release != "" {
			files["release"] = c.release
		}
		for _, tool := range c.tools {
			files["bin/"+tool+exe] = ""
		}
		for f, text := range files {
			if err := os.WriteFile(filepath.Join(home, filepath.FromSlash(f)), []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if got := JDKMajor(home); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
