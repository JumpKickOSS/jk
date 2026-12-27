package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// jk lock after a member left the workspace drops its lines and the packages it alone used, and
// moves nothing else; so when the member was renamed, whose rows are then the new name's. A lock of
// one member (-m) keeps what the others hold.
func TestJavaLockDropsAMemberThatLeft(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	root := func(members string) string {
		return "name = \"o\"\nversion = \"1.0.0\"\n\n[workspace]\nmembers = [" + members + "]\n"
	}
	const jspecify = "jspecify = { group = \"org.jspecify\", name = \"jspecify\", version = \"1.0.0\" }\n"
	const opentest = "opentest4j = { group = \"org.opentest4j\", name = \"opentest4j\", version = \"1.3.0\" }\n"
	member := func(name, deps string) {
		if err := os.MkdirAll(filepath.Join(dir, name, "src/main/java/x"), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[java.dependencies]\n"+deps)
		write(t, filepath.Join(dir, name, "src/main/java/x", strings.ToUpper(name)+".java"), "package x;\nclass "+strings.ToUpper(name)+" {}\n")
	}
	lock := filepath.Join(dir, "jk-lock.toml")
	relock := func(args ...string) string {
		t.Helper()
		if r := firstJavaBuild(t, e, dir, append([]string{"lock"}, args...)...); r.code != 0 {
			t.Fatalf("jk lock %v: %s", args, r)
		}
		return read(t, lock)
	}
	write(t, filepath.Join(dir, "jk.toml"), root(`"a"`))
	member("a", jspecify)
	alone := relock()

	write(t, filepath.Join(dir, "jk.toml"), root(`"a", "b"`))
	member("b", jspecify+opentest)
	both := relock()
	if lockSection(t, both, "b") == "" || !strings.Contains(both, "opentest4j") {
		t.Fatalf("b is not locked:\n%s", both)
	}
	if got := relock("-m", "a"); got != both {
		t.Errorf("jk lock -m a changed what b holds:\n%s", got)
	}

	write(t, filepath.Join(dir, "jk.toml"), root(`"a", "c"`))
	member("c", jspecify+opentest)
	if renamed := relock(); renamed != strings.NewReplacer("\nb = [", "\nc = [", "members.b]", "members.c]", inputsLine(t, both), inputsLine(t, renamed)).Replace(both) {
		t.Errorf("b renamed to c: the lock is\n%s\nit was\n%s", renamed, both)
	}

	write(t, filepath.Join(dir, "jk.toml"), root(`"a"`))
	if got := relock(); got != alone {
		t.Errorf("without the member the lock is\n%s\nbefore it came it was\n%s", got, alone)
	}
	if got := relock(); got != alone {
		t.Errorf("a second jk lock changed it:\n%s", got)
	}
}

// inputsLine is the lock's line of the Java section's recorded inputs.
func inputsLine(t *testing.T, text string) string {
	t.Helper()
	_, rest, ok := strings.Cut(text, "\n[inputs]\n")
	line, _, _ := strings.Cut(rest, "\n")
	if !ok || !strings.HasPrefix(line, "java = ") {
		t.Fatalf("no recorded inputs:\n%s", text)
	}
	return line
}
