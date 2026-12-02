package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A test's temporary directory below the real home (a GitHub runner's TMPDIR is
// /home/runner/work/_temp) is the test's, not the real home: the daily e2e jobs failed every
// test on XDG_CONFIG_HOME=<tmp>/user/.config until the check took the test's directory out.
func TestUserHomeCheckUnderTheRealHome(t *testing.T) {
	real := t.TempDir()
	t.Setenv("HOME", real)
	t.Setenv("USERPROFILE", real)
	user := filepath.Join(real, "work", "_temp", "e1", "user")
	vars := []string{"HOME=" + user, "USERPROFILE=" + user, "JAVA_TOOL_OPTIONS=-Duser.home=" + user}
	if err := checkUserHome(append(vars, "XDG_CONFIG_HOME="+filepath.Join(user, ".config")), user); err != nil {
		t.Errorf("the test's own directory refused: %v", err)
	}
	for _, bad := range []string{
		"XDG_CONFIG_HOME=" + filepath.Join(real, ".config"),
		"MAVEN_OPTS=-Dx=" + user + " -Dmaven.repo.local=" + filepath.Join(real, ".m2"),
	} {
		if err := checkUserHome(append(vars, bad), user); err == nil {
			t.Errorf("checkUserHome passed %s", bad)
		}
	}
}

// No child of a test sees the real user's home (review: the e2e guard kept HOME, so anything
// derived from it, a Maven settings file, user.home, a toolchain glob under ~, passed the check).
func TestChildrenGetAPrivateUserHome(t *testing.T) {
	e := newEnv(t)
	if err := checkUserHome(e.vars, e.user); err != nil {
		t.Fatal(err)
	}
	real, _ := os.UserHomeDir()
	for _, bad := range [][]string{
		{"HOME=" + real},
		{"USERPROFILE=" + real},
		{"JAVA_TOOL_OPTIONS="},
		{"XDG_CONFIG_HOME=" + real + "/.config"},
		{"MAVEN_OPTS=-Dmaven.repo.local=" + real + "/.m2/repository"},
	} {
		if err := e.checkEnv(append(append([]string{}, e.vars...), bad...)); err == nil {
			t.Errorf("checkEnv passed %v", bad)
		}
	}
	if err := e.checkEnv(append(append([]string{}, e.vars...), "X="+real+"/.m2/settings.xml")); err == nil {
		t.Error("checkEnv passed a variable naming ~/.m2/settings.xml")
	}

	// The JVM takes user.home from the password database unless told: every JVM a test starts
	// (the pack host, its workers, test JVMs) reads ~/.m2/settings.xml from the private one.
	java, err := exec.LookPath("java")
	if err != nil {
		t.Skip("no java on PATH")
	}
	cmd := exec.Command(java, "-XshowSettings:properties", "-version")
	cmd.Env = e.vars
	out, _ := cmd.CombinedOutput()
	var home string
	for _, line := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "user.home = "); ok {
			home = v
		}
	}
	if home != e.user {
		t.Fatalf("a child JVM's user.home is %q, not the test's %s", home, e.user)
	}
}
