package javapack_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/packs/java/javatest"
)

// jk's own secrets have one definition (internal/secrets OwnPattern); the Java pack's ChildEnv,
// which keeps them out of every process the pack starts (compile workers, test JVMs, plugin and
// Quarkus forks, an import's Gradle or Maven), carries the same expression.
func TestJavaChildEnvWithholdsJksOwnSecrets(t *testing.T) {
	b, err := os.ReadFile("jvm/shared/host/src/main/java/cc/jumpkick/host/ChildEnv.java")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "static final String OWN_PATTERN =")
	if i < 0 {
		t.Fatal("ChildEnv.java declares no OWN_PATTERN")
	}
	decl := src[i:]
	decl = decl[:strings.Index(decl, ";")]
	var pattern strings.Builder
	for _, m := range regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(decl, -1) {
		pattern.WriteString(m[1])
	}
	if pattern.String() != secrets.OwnPattern {
		t.Fatalf("ChildEnv.OWN_PATTERN is\n%s\ninternal/secrets.OwnPattern is\n%s", pattern.String(), secrets.OwnPattern)
	}
	for _, d := range []string{"JK_CACHE_REMOTE_TOKEN", "JK_RELEASE_SIGNING_KEY"} {
		if !strings.Contains(src[strings.Index(src, "DAEMON_ONLY ="):], `"`+d+`"`) {
			t.Errorf("ChildEnv's DAEMON_ONLY lacks %s, which secrets.DaemonOnly holds", d)
		}
	}
}

// The mark at a place where the Java side shortened a text is the one jkd looks beside for a part of a secret.
func TestJavaMarksACutAsJkdReadsIt(t *testing.T) {
	b, err := os.ReadFile("jvm/shared/host/src/main/java/cc/jumpkick/host/Cuts.java")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "String MARK = "+strconv.Quote(secrets.Cut)+";") {
		t.Errorf("Cuts.MARK is not secrets.Cut (%q)", secrets.Cut)
	}
}

// TestJavaStepSecretReachesTheToolAlone proves a secret a plugin's table names (secret-env,
// env:NAME) is in the environment of the tool the step runs, and its value nowhere else: not in the
// plan, a key, an event, jkd's log, the cache or the outputs, even when the tool prints it and
// fails. It was dropped in silence: a jOOQ build logged in without its password.
func TestJavaStepSecretReachesTheToolAlone(t *testing.T) {
	const value = "fake-db-pw-7c41e9b2"
	f := setup(t)
	f.stores = javatest.SeedLocal(t, t.TempDir(), append(slices.Clone(javatest.FixturePackages), "org/apache/groovy/groovy/6.0.0", "org/apache/groovy/groovy-bom/6.0.0"))
	dir := fixture(t)
	table := func(script string) string {
		return fixtureToml + "\n[java.generate.gen]\ntool = \"org.apache.groovy:groovy:6.0.0\"\nmain = \"groovy.ui.GroovyMain\"\ninputs = [\"gen.txt\"]\n" +
			"args = [\"-e\", " + strconv.Quote(script) + ", \"${out}\"]\nsecret-env = { DB_PASSWORD = \"env:APP_DB\" }\n"
	}
	write(t, filepath.Join(dir, "gen.txt"), "1\n")
	var kept []string
	var log strings.Builder
	var mu sync.Mutex
	b := newBuilder(t, f, dir, func(c *pack.Config) {
		kept = append(kept, filepath.Dir(c.OutputRoot))
		c.Logf = func(f string, a ...any) { mu.Lock(); defer mu.Unlock(); fmt.Fprintf(&log, f+"\n", a...) }
	})
	b.verb = "compile"
	b.jobEnv = []string{"APP_DB=" + value, "PATH=" + os.Getenv("PATH")}
	nowhere := func(when string) {
		t.Helper()
		held := map[string]string{}
		plan, err := json.Marshal(b.plan)
		if err != nil {
			t.Fatal(err)
		}
		held["the plan"] = string(plan)
		b.mu.Lock()
		events, err := json.Marshal(b.events)
		b.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		held["the events"] = string(events)
		mu.Lock()
		held["jkd's log"] = log.String()
		mu.Unlock()
		for _, root := range append(kept, dir) {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err == nil && d.Type().IsRegular() {
					if body, err := os.ReadFile(p); err == nil {
						held[p] = string(body)
					}
				}
				return nil
			})
		}
		for what, text := range held {
			if strings.Contains(text, value) {
				t.Errorf("%s: %s holds the secret", when, what)
			}
		}
	}
	const step = "plugin:generate-gen"
	write(t, filepath.Join(dir, "jk.toml"), table(`def s = System.getenv("DB_PASSWORD"); println s; new File(args[0], "Gen.java").text = "class Gen { static final int LENGTH = " + s.length() + "; }"`))
	did, _ := b.build()
	expect(t, "with the variable set", did, map[string]string{step: "ran", "compile": "ran"})
	nowhere("a step that succeeds")
	b.jobEnv[0] = "APP_DB=another-fake-value"
	did, _ = b.build()
	expect(t, "with another value", did, map[string]string{step: "cached"})
	b.jobEnv[0] = "APP_DB=" + value
	write(t, filepath.Join(dir, "jk.toml"), table(`throw new Exception("refused " + System.getenv("DB_PASSWORD"))`))
	did, _ = b.build()
	expect(t, "with a tool that fails", did, map[string]string{step: "failed"})
	if saying(b.diagnostics(), "refused ***") == nil {
		t.Errorf("the failure does not say what the tool said, masked: %v", b.diagnostics())
	}
	nowhere("a step that fails")
	b.jobEnv[0] = "OTHER=1"
	b.build()
	if saying(b.diagnostics(), "APP_DB") == nil {
		t.Errorf("an unset variable is not named: %v", b.diagnostics())
	}
}

// A JVM whose output is redirected writes the system's encoding where nothing says otherwise, on Windows a
// code page. jkd reads UTF-8, so there a letter outside ASCII was another and a secret with one was not
// found. (Elsewhere jkd starts the pack's processes in a UTF-8 locale; JavaArgsTest shows the C locale.)
func TestJavaStepOutputIsReadAsWritten(t *testing.T) {
	const value = "fake-\u00fcber-pw-7c41"
	f := setup(t)
	f.stores = javatest.SeedLocal(t, t.TempDir(), append(slices.Clone(javatest.FixturePackages), "org/apache/groovy/groovy/6.0.0", "org/apache/groovy/groovy-bom/6.0.0"))
	dir := fixture(t)
	// The script spells the letters as escapes: not every command line carries them.
	script := `throw new Exception("caf\u00e9 refused fake-\u00fcber-pw-7c41")`
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.generate.gen]\ntool = \"org.apache.groovy:groovy:6.0.0\"\nmain = \"groovy.ui.GroovyMain\"\ninputs = [\"gen.txt\"]\n"+
		"args = [\"-e\", "+strconv.Quote(script)+", \"${out}\"]\nsecret-env = { DB_PASSWORD = \"env:APP_DB\" }\n")
	write(t, filepath.Join(dir, "gen.txt"), "1\n")
	b := newBuilder(t, f, dir, func(*pack.Config) {})
	b.verb = "compile"
	b.jobEnv = []string{"APP_DB=" + value, "PATH=" + os.Getenv("PATH")}
	did, _ := b.build()
	expect(t, "with a tool that fails", did, map[string]string{"plugin:generate-gen": "failed"})
	if saying(b.diagnostics(), "caf\u00e9 refused ***") == nil {
		t.Errorf("the failure does not say what the tool said, masked: %v", b.diagnostics())
	}
}

// What names a credential has one rule (internal/secrets LooksSecret); SecretNames holds its words for
// what jkd never sees, the properties of the user's Gradle and Maven settings.
func TestSecretNamesAreJkds(t *testing.T) {
	list := func(file, start, end string) []string {
		t.Helper()
		b, err := os.ReadFile(filepath.FromSlash(file))
		if err != nil {
			t.Fatal(err)
		}
		_, rest, ok := strings.Cut(string(b), start)
		body, _, closed := strings.Cut(rest, end)
		words := regexp.MustCompile(`"([A-Z]+)"`).FindAllString(body, -1)
		if !ok || !closed || len(words) == 0 {
			t.Fatalf("%s has no list after %q", file, start)
		}
		return words
	}
	for java, name := range map[string]string{"SECRET_WORDS": "secretWords", "SHORT_WORDS": "shortWords", "LOOKUP_WORDS": "lookupWords"} {
		mine := list("jvm/shared/host/src/main/java/cc/jumpkick/host/SecretNames.java", "List<String> "+java+" =", ");")
		jkds := list("../../internal/secrets/secrets.go", "var "+name+" = []string{", "}")
		if !slices.Equal(mine, jkds) {
			t.Errorf("SecretNames.%s is\n%s\ninternal/secrets.%s is\n%s", java, mine, name, jkds)
		}
	}
}
