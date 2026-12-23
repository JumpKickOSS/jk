package e2e

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// TestJavaToolProgramsFollowCallersHome: jk gradle and jk mvn run Gradle and Maven under the
// caller's HOME (JK-BQD9D). A JVM takes user.home from the password database, not HOME, so with a
// private HOME Gradle wrote the account's ~/.gradle; now GRADLE_USER_HOME is $HOME/.gradle and
// Maven's user.home is $HOME unless the caller set them, and Gradle is told user.home on its command
// line (mavenLocal() is there). The distributions are fakes served on
// loopback whose launcher records the environment it got and writes nothing else, so a failure
// writes nothing under the real home either.
func TestJavaToolProgramsFollowCallersHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake launchers are shell scripts")
	}
	e := javaEnv(t)
	// The caller sets neither: what the tool gets is jk's default from HOME.
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool {
		return strings.HasPrefix(kv, "GRADLE_USER_HOME=") || strings.HasPrefix(kv, "MAVEN_OPTS=")
	})
	record := func(dir, name string, vars ...string) string {
		t.Helper()
		var b strings.Builder
		b.WriteString("#!/bin/sh\n: > \"$PWD/" + name + "-env.txt\"\n")
		for _, v := range vars {
			fmt.Fprintf(&b, "printf '%s=%%s\\n' \"${%s-<unset>}\" >> \"$PWD/%s-env.txt\"\n", v, v, name)
		}
		fmt.Fprintf(&b, "printf 'args=%%s\\n' \"$*\" >> \"$PWD/%s-env.txt\"\n", name)
		launcher := filepath.Join(dir, "bin", name)
		writeAll(t, launcher, b.String())
		if err := os.Chmod(launcher, 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	gradleDist := record(t.TempDir(), "gradle", "GRADLE_USER_HOME")
	writeAll(t, filepath.Join(gradleDist, "lib", "README"), "a fake Gradle\n")
	mavenDist := record(t.TempDir(), "mvn", "MAVEN_OPTS")
	writeAll(t, filepath.Join(mavenDist, "boot", "README"), "a fake Maven\n")

	const gradleVersion, mavenVersion = "8.14.3", "3.9.11"
	gradleZip := filepath.Join(t.TempDir(), "gradle-"+gradleVersion+"-bin.zip")
	zipTree(t, gradleDist, "gradle-"+gradleVersion, gradleZip)
	mavenZip := filepath.Join(t.TempDir(), "apache-maven-"+mavenVersion+"-bin.zip")
	zipTree(t, mavenDist, "apache-maven-"+mavenVersion, mavenZip)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, z := range []string{gradleZip, mavenZip} {
			switch r.URL.Path {
			case "/" + filepath.Base(z):
				http.ServeFile(w, r, z)
				return
			case "/" + filepath.Base(z) + ".sha256":
				fmt.Fprint(w, sha256File(t, z))
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	url := strings.ReplaceAll(srv.URL, ":", "\\:")

	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "gradle/wrapper/gradle-wrapper.properties"),
		"distributionUrl="+url+"/"+filepath.Base(gradleZip)+"\ndistributionSha256Sum="+sha256File(t, gradleZip)+"\n")
	writeAll(t, filepath.Join(dir, ".mvn/wrapper/maven-wrapper.properties"),
		"distributionUrl="+url+"/"+filepath.Base(mavenZip)+"\ndistributionSha256Sum="+sha256File(t, mavenZip)+"\n")

	got := func(name string) string {
		t.Helper()
		return read(t, filepath.Join(dir, name+"-env.txt"))
	}
	if r := e.jk(dir, "gradle", "-q", "help"); r.code != 0 {
		t.Fatalf("jk gradle: %s", r)
	}
	if want := "GRADLE_USER_HOME=" + filepath.Join(e.user, ".gradle") + "\nargs=-Duser.home=" + e.user + " -q help\n"; got("gradle") != want {
		t.Errorf("jk gradle under a private HOME: Gradle got %q, want %q", got("gradle"), want)
	}
	own := t.TempDir()
	if r := e.run(dir, []string{"GRADLE_USER_HOME=" + own}, filepath.Join(bin, exe("jk")), "gradle", "-q", "help"); r.code != 0 {
		t.Fatalf("jk gradle with GRADLE_USER_HOME set: %s", r)
	}
	if want := "GRADLE_USER_HOME=" + own + "\nargs=-Duser.home=" + e.user + " -q help\n"; got("gradle") != want {
		t.Errorf("jk gradle with the caller's GRADLE_USER_HOME: Gradle got %q, want %q", got("gradle"), want)
	}
	if r := e.jk(dir, "mvn", "-q", "validate"); r.code != 0 {
		t.Fatalf("jk mvn: %s", r)
	}
	if want := "MAVEN_OPTS=-Duser.home=" + e.user + "\nargs=-q validate\n"; got("mvn") != want {
		t.Errorf("jk mvn under a private HOME: Maven got %q, want %q", got("mvn"), want)
	}
	if r := e.run(dir, []string{"MAVEN_OPTS=-Xmx512m"}, filepath.Join(bin, exe("jk")), "mvn", "-q", "validate"); r.code != 0 {
		t.Fatalf("jk mvn with MAVEN_OPTS set: %s", r)
	}
	if want := "MAVEN_OPTS=-Xmx512m\nargs=-q validate\n"; got("mvn") != want {
		t.Errorf("jk mvn with the caller's MAVEN_OPTS: Maven got %q, want %q", got("mvn"), want)
	}
}
