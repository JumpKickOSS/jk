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
		{"over several lines", "KEY=\"-----BEGIN KEY-----\nMIIabc==\n  B=2 # no comment\n\n-----END KEY-----\"  # prod\nS='one\\n\ntwo \"x\"'\nT=`a\r\n'b' `\nAFTER=1", map[string]string{
			"KEY": "-----BEGIN KEY-----\nMIIabc==\n  B=2 # no comment\n\n-----END KEY-----", "S": "one\\n\ntwo \"x\"", "T": "a\n'b' ", "AFTER": "1"}},
		{"escapes over several lines", "A=\"one\\ntwo \\\"\nthree\\t\\\\\"\nB=1", map[string]string{"A": "one\ntwo \"\nthree\t\\", "B": "1"}},
		{"a value of a name that is none is passed over whole", "9BAD='x\nA=1\n'\nB=2", map[string]string{"B": "2"}},
		{"backticks", "A=`it's \\n \"so\"` # c\nB=`open\nC=1", map[string]string{"A": `it's \n "so"`, "B": "`open", "C": "1"}},
		{"a quote that is not closed ends with its line", "A='open # c\nB=1\nC=\"open\nD=\"x\"\nE=\"a\nb\" c\nF=2",
			map[string]string{"A": "'open", "B": "1", "C": `"open`, "D": "x", "E": `"a`, "F": "2"}},
		{"a byte order mark", "\ufeffA=1\nB=2", map[string]string{"A": "1", "B": "2"}},
		{"a long line", "CERT=" + long + "\nAFTER=1\n", map[string]string{"CERT": long, "AFTER": "1"}},
	} {
		if got := ParseDotEnv(c.text); !maps.Equal(got, c.want) {
			t.Errorf("%s: %.200v", c.name, got)
		}
	}
}
