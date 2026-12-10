package jvmtool

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"testing"

	"jumpkick.build/jk/protocol"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, text := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// realDir is a new temp directory by its real path: the temp directory may be a link (macOS) or a
// short name (Windows), and a tool is named by its real path.
func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

var (
	maven = Spec{Name: "maven", Exe: "mvn", Wrapper: "mvnw", WinExt: ".cmd", HomeVars: []string{"MAVEN_HOME", "M2_HOME"},
		VersionJar: regexp.MustCompile(`^maven-core-(\d[^/]*)\.jar$`), Distro: []string{"/usr/share/maven"}}
	gradle = Spec{Name: "gradle", Exe: "gradle", Wrapper: "gradlew", WinExt: ".bat", HomeVars: []string{"GRADLE_HOME"},
		VersionJar: regexp.MustCompile(`^gradle-launcher-(\d[^/]*)\.jar$`)}
	linux   = protocol.Platform{OS: "linux", Arch: "amd64"}
	windows = protocol.Platform{OS: "windows", Arch: "amd64"}
)

// install makes an install's shape of spec s under dir.
func install(t *testing.T, s Spec, dir, version string) string {
	jar := "lib/maven-core-" + version + ".jar"
	if s.Name == "gradle" {
		jar = "lib/gradle-launcher-" + version + ".jar"
	}
	write(t, dir, map[string]string{jar: "", "bin/" + s.Exe: "", "bin/" + s.Exe + s.WinExt: ""})
	return dir
}

func TestFind(t *testing.T) {
	cases := []struct {
		name  string
		spec  Spec
		setup func(t *testing.T, root, home string) map[string]string
		plat  protocol.Platform
		want  func(root, home string) Tool
		unix  bool // needs the executable bit
	}{
		{"the wrapper first", maven, func(t *testing.T, root, home string) map[string]string {
			write(t, root, map[string]string{"mvnw": ""})
			if err := os.Chmod(filepath.Join(root, "mvnw"), 0o755); err != nil {
				t.Fatal(err)
			}
			return map[string]string{"PATH": filepath.Join(install(t, maven, filepath.Join(home, "m"), "3.9.9"), "bin")}
		}, linux, func(root, _ string) Tool { return Tool{Name: "maven", Exe: filepath.Join(root, "mvnw"), Wrapper: true} }, true},
		{"a wrapper without its executable bit runs through sh", gradle, func(t *testing.T, root, _ string) map[string]string {
			write(t, root, map[string]string{"gradlew": ""})
			return nil
		}, linux, func(root, _ string) Tool {
			return Tool{Name: "gradle", Exe: filepath.Join(root, "gradlew"), Wrapper: true, Shell: true}
		}, true},
		{"Windows' Maven wrapper", maven, func(t *testing.T, root, _ string) map[string]string {
			write(t, root, map[string]string{"mvnw.cmd": "", "mvnw": ""})
			return nil
		}, windows, func(root, _ string) Tool {
			return Tool{Name: "maven", Exe: filepath.Join(root, "mvnw.cmd"), Wrapper: true}
		}, false},
		{"Windows' Gradle wrapper", gradle, func(t *testing.T, root, _ string) map[string]string {
			write(t, root, map[string]string{"gradlew.bat": "", "gradlew": ""})
			return nil
		}, windows, func(root, _ string) Tool {
			return Tool{Name: "gradle", Exe: filepath.Join(root, "gradlew.bat"), Wrapper: true}
		}, false},
		{"on Windows the Unix wrapper alone is no wrapper", gradle, func(t *testing.T, root, home string) map[string]string {
			write(t, root, map[string]string{"gradlew": ""})
			return map[string]string{"GRADLE_HOME": install(t, gradle, filepath.Join(home, "g"), "9.7.1")}
		}, windows, func(_, home string) Tool {
			return Tool{Name: "gradle", Exe: filepath.Join(home, "g", "bin", "gradle.bat"), Home: filepath.Join(home, "g"), Version: "9.7.1"}
		}, false},
		{"PATH before the home variable", maven, func(t *testing.T, _, home string) map[string]string {
			return map[string]string{"PATH": filepath.Join(install(t, maven, filepath.Join(home, "a"), "3.9.9"), "bin"), "MAVEN_HOME": install(t, maven, filepath.Join(home, "b"), "3.8.8")}
		}, linux, func(_, home string) Tool {
			return Tool{Name: "maven", Exe: filepath.Join(home, "a", "bin", "mvn"), Home: filepath.Join(home, "a"), Version: "3.9.9"}
		}, false},
		{"the home variable", gradle, func(t *testing.T, _, home string) map[string]string {
			return map[string]string{"GRADLE_HOME": install(t, gradle, filepath.Join(home, "b"), "8.14.3")}
		}, linux, func(_, home string) Tool {
			return Tool{Name: "gradle", Exe: filepath.Join(home, "b", "bin", "gradle"), Home: filepath.Join(home, "b"), Version: "8.14.3"}
		}, false},
		{"the second home variable", maven, func(t *testing.T, _, home string) map[string]string {
			return map[string]string{"M2_HOME": install(t, maven, filepath.Join(home, "b"), "3.8.8")}
		}, linux, func(_, home string) Tool {
			return Tool{Name: "maven", Exe: filepath.Join(home, "b", "bin", "mvn"), Home: filepath.Join(home, "b"), Version: "3.8.8"}
		}, false},
		{"SDKMAN's newest", gradle, func(t *testing.T, _, home string) map[string]string {
			install(t, gradle, filepath.Join(home, ".sdkman", "candidates", "gradle", "9.10.0"), "9.10.0")
			install(t, gradle, filepath.Join(home, ".sdkman", "candidates", "gradle", "9.7.1"), "9.7.1")
			return map[string]string{"HOME": home}
		}, linux, func(_, home string) Tool {
			h := filepath.Join(home, ".sdkman", "candidates", "gradle", "9.10.0")
			return Tool{Name: "gradle", Exe: filepath.Join(h, "bin", "gradle"), Home: h, Version: "9.10.0"}
		}, false},
		{"SDKMAN's current before its newest", maven, func(t *testing.T, _, home string) map[string]string {
			install(t, maven, filepath.Join(home, "sdk", "candidates", "maven", "current"), "3.9.1")
			install(t, maven, filepath.Join(home, "sdk", "candidates", "maven", "3.9.15"), "3.9.15")
			return map[string]string{"SDKMAN_DIR": filepath.Join(home, "sdk")}
		}, linux, func(_, home string) Tool {
			h := filepath.Join(home, "sdk", "candidates", "maven", "current")
			return Tool{Name: "maven", Exe: filepath.Join(h, "bin", "mvn"), Home: h, Version: "3.9.1"}
		}, false},
		{"mise", gradle, func(t *testing.T, _, home string) map[string]string {
			install(t, gradle, filepath.Join(home, ".local", "share", "mise", "installs", "gradle", "9.2"), "9.2")
			return map[string]string{"HOME": home}
		}, linux, func(_, home string) Tool {
			h := filepath.Join(home, ".local", "share", "mise", "installs", "gradle", "9.2")
			return Tool{Name: "gradle", Exe: filepath.Join(h, "bin", "gradle"), Home: h, Version: "9.2"}
		}, false},
		{"Windows' home is USERPROFILE", gradle, func(t *testing.T, _, home string) map[string]string {
			install(t, gradle, filepath.Join(home, ".sdkman", "candidates", "gradle", "9.7.1"), "9.7.1")
			return map[string]string{"USERPROFILE": home, "HOME": filepath.Join(home, "elsewhere")}
		}, windows, func(_, home string) Tool {
			h := filepath.Join(home, ".sdkman", "candidates", "gradle", "9.7.1")
			return Tool{Name: "gradle", Exe: filepath.Join(h, "bin", "gradle.bat"), Home: h, Version: "9.7.1"}
		}, false},
		{"a directory that is no install is passed over", gradle, func(t *testing.T, _, home string) map[string]string {
			write(t, home, map[string]string{"x/bin/gradle": ""})
			return map[string]string{"GRADLE_HOME": filepath.Join(home, "x"), "HOME": home}
		}, linux, nil, false},
		{"none", maven, func(t *testing.T, _, home string) map[string]string { return map[string]string{"HOME": home} }, linux, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && c.unix {
				t.Skip("no executable bit")
			}
			root, home := realDir(t), realDir(t)
			env := c.setup(t, root, home)
			got, ok := c.spec.Find(root, env, c.plat)
			if ok != (c.want != nil) {
				t.Fatalf("found %v (%+v), want %v", ok, got, c.want != nil)
			}
			if c.want != nil && !reflect.DeepEqual(got, c.want(root, home)) {
				t.Errorf("tool %+v, want %+v", got, c.want(root, home))
			}
		})
	}
}

func TestToolArgvAndIdentity(t *testing.T) {
	cases := []struct {
		tool     Tool
		argv     []string
		identity string
	}{
		{Tool{Name: "gradle", Exe: "/p/gradlew", Wrapper: true}, []string{"/p/gradlew"}, "wrapper"},
		{Tool{Name: "gradle", Exe: "/p/gradlew", Wrapper: true, Shell: true}, []string{"sh", "/p/gradlew"}, "wrapper"},
		{Tool{Name: "gradle", Exe: `C:\p\gradlew.bat`, Wrapper: true}, []string{`C:\p\gradlew.bat`}, "wrapper"},
		{Tool{Name: "maven", Exe: "/opt/m/bin/mvn", Home: "/opt/m", Version: "3.9.15"}, []string{"/opt/m/bin/mvn"}, "maven-3.9.15"},
	}
	for _, c := range cases {
		if got := c.tool.Argv(); !reflect.DeepEqual(got, c.argv) {
			t.Errorf("%+v: argv %v, want %v", c.tool, got, c.argv)
		}
		if got := c.tool.Identity(); got != c.identity {
			t.Errorf("%+v: identity %q, want %q", c.tool, got, c.identity)
		}
	}
}

func TestPinnedJDK(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"nothing", nil, ""},
		{".java-version", map[string]string{".java-version": "temurin-21.0.2\n"}, "21"},
		{".sdkmanrc", map[string]string{".sdkmanrc": "# pins\njava=25.0.1-tem\nmaven=3.9.9\n"}, "25"},
		{".tool-versions", map[string]string{".tool-versions": "nodejs 22.1.0\njava openjdk-23\n"}, "23"},
		{"a .java-version of 1.8", map[string]string{".java-version": "1.8"}, "8"},
		{".java-version before .sdkmanrc", map[string]string{".java-version": "17", ".sdkmanrc": "java=21-tem\n"}, "17"},
		{"a .sdkmanrc without java", map[string]string{".sdkmanrc": "gradle=9.7.1\n"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, c.files)
			if got := PinnedJDK(dir); got != c.want {
				t.Errorf("PinnedJDK %q, want %q", got, c.want)
			}
		})
	}
}

func TestMajor(t *testing.T) {
	for in, want := range map[string]int{"1.8": 8, "17": 17, "21.0.2": 21, " 25 ": 25, "17-ea": 17, "1.10": 10, "x": 0, "": 0, "0": 0} {
		if got := Major(in); got != want {
			t.Errorf("Major(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestFrameLocation(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"core/src/test/java/com/acme/GreeterTest.java": "",
		"app/src/test/kotlin/com/acme/AppTest.kt":      "",
	})
	stack := "org.opentest4j.AssertionFailedError: x\n\tat org.junit.jupiter.api.AssertionUtils.fail(AssertionUtils.java:42)\n\tat com.acme.GreeterTest$Nested.fails(GreeterTest.java:17)\n\tat com.acme.GreeterTest.other(GreeterTest.java:30)\n"
	cases := []struct {
		name  string
		roots []string
		class string
		stack string
		want  *protocol.Location
	}{
		{"the test class's first frame, a nested class's", []string{"core/src/test/java"}, "com.acme.GreeterTest", stack,
			&protocol.Location{File: filepath.Join(root, "core", "src", "test", "java", "com", "acme", "GreeterTest.java"), Line: 17}},
		{"a later source root", []string{"app/src/test/java", "app/src/test/kotlin"}, "com.acme.AppTest", "\tat com.acme.AppTest.fails(AppTest.kt:5)",
			&protocol.Location{File: filepath.Join(root, "app", "src", "test", "kotlin", "com", "acme", "AppTest.kt"), Line: 5}},
		{"a frame behind its class loader's name (Gradle's test workers)", []string{"core/src/test/java"}, "com.acme.GreeterTest", "\tat java.base/java.lang.Thread.run(Thread.java:1583)\n\tat app//com.acme.GreeterTest.fails(GreeterTest.java:9)",
			&protocol.Location{File: filepath.Join(root, "core", "src", "test", "java", "com", "acme", "GreeterTest.java"), Line: 9}},
		{"no frame of the class", []string{"core/src/test/java"}, "com.acme.Other", stack, nil},
		{"the file is not under the roots", []string{"app/src/test/java"}, "com.acme.GreeterTest", stack, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FrameLocation(root, c.roots, c.class, c.stack); !reflect.DeepEqual(got, c.want) {
				t.Errorf("location %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestDigest(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, map[string]string{"a": "x"})
	if got := Digest(filepath.Join(dir, "a")); got != "sha256:2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881" {
		t.Errorf("digest %q", got)
	}
	if got := Digest(filepath.Join(dir, "b")); got != "absent" {
		t.Errorf("a missing file's digest %q", got)
	}
}
