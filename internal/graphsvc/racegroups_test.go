package graphsvc

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The groups scripts/ci/graphsvc-race.sh runs under the race detector hold every test of the package:
// one test there is, and all but that one.
func TestRaceGroupsHoldEveryTest(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "scripts", "ci", "graphsvc-race.sh"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^long='(Test\w+)'$`).FindSubmatch(b)
	if m == nil {
		t.Fatal("the script names no test")
	}
	runs := regexp.MustCompile(`-test\.(run|skip) (\S+)`).FindAllStringSubmatch(string(b), -1)
	if len(runs) != 2 || runs[0][1] == runs[1][1] || runs[0][2] != runs[1][2] || runs[0][2] != `"^$long\$"` {
		t.Fatalf("the groups are %q, want one -test.run and one -test.skip of the same whole name", runs)
	}
	files, err := filepath.Glob("*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if src, err := os.ReadFile(f); err == nil && strings.Contains(string(src), "\nfunc "+string(m[1])+"(t *testing.T)") {
			return
		}
	}
	t.Errorf("no %s here: its group runs nothing, and the other runs whatever it became", m[1])
}
