package secrets

import (
	"maps"
	"strings"
	"testing"
)

// The dialect, which the Java pack's DotEnv reads too (DotEnvTest has the same cases): the two
// must agree, since jkd masks what the pack's processes are given.
func TestParseDotEnv(t *testing.T) {
	long := strings.Repeat("x", 70_000)
	for _, c := range []struct {
		name, text string
		want       map[string]string
	}{
		{"plain", "FOO=bar\n  BAZ = qux  \nEMPTY=\n", map[string]string{"FOO": "bar", "BAZ": "qux", "EMPTY": ""}},
		{"comments", "# a\n\n  \nFOO=bar # note\nPASS=abc#123\n", map[string]string{"FOO": "bar", "PASS": "abc#123"}},
		{"export, the last wins, CRLF", "export FOO=a\r\nFOO=b\r\n", map[string]string{"FOO": "b"}},
		{"escapes in double quotes alone", `A="1\n2"` + "\n" + `B="say \"hi\""` + "\n" + `C='1\n2'` + "\n", map[string]string{"A": "1\n2", "B": `say "hi"`, "C": `1\n2`}},
		{"a comment after the closing quote", `A="made up" # prod` + "\n" + `B='made # up'  # prod` + "\n" + `C="say \"hi\"" # x "y"` + "\nD='it's'",
			map[string]string{"A": "made up", "B": "made # up", "C": `say "hi"`, "D": "it's"}},
		{"an unknown escape, blanks around the =", `export B = "x\ny\q"`, map[string]string{"B": "x\ny\\q"}},
		{"no quoted value", "A=\"open\nB=\"a\" b\nC=\"", map[string]string{"A": `"open`, "B": `"a" b`, "C": `"`}},
		{"no assignment", "nothing\n=x\n9BAD=x\nGOOD=yes", map[string]string{"GOOD": "yes"}},
		{"a long line", "CERT=" + long + "\nAFTER=1\n", map[string]string{"CERT": long, "AFTER": "1"}},
	} {
		if got := ParseDotEnv(strings.NewReader(c.text)); !maps.Equal(got, c.want) {
			t.Errorf("%s: %.200v", c.name, got)
		}
	}
}
