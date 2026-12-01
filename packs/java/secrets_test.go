package javapack_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/secrets"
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
