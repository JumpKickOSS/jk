package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The exact graph pass runs in the asker's environment, as a build does in its client's: jk code
// with a GOFLAGS the go command refuses gets a failed pass that says so, the same question
// without it an exact answer again; and nothing is ever fetched into the private home (the pass
// sees the harness's GOPROXY=off and GOMODCACHE, which jkd's own minimal environment lacks).
// Before, the pass ran in jkd's environment whatever the asker's was.
func TestGraphPassRunsInTheAskersEnvironment(t *testing.T) {
	if testing.Short() {
		t.Skip("-short")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	jk := filepath.Join(bin, exe("jk"))
	r := e.run(dir, []string{"GOFLAGS=-e2e-no-such-flag"}, jk, "code", "status", "--refresh")
	t.Logf("with a bad GOFLAGS: %s", r.stdout)
	if r.code != 0 || !strings.Contains(r.stdout, "exact pass failed") || !strings.Contains(r.stdout, "e2e-no-such-flag") {
		t.Errorf("the asker's GOFLAGS did not reach the exact pass: %s", r)
	}
	r = e.jk(dir, "code", "status", "--refresh")
	t.Logf("without: %s", r.stdout)
	if r.code != 0 || strings.Contains(r.stdout, "failed") || !strings.Contains(r.stdout, "Tier      exact") {
		t.Errorf("a question without the bad GOFLAGS still has the failed pass: %s", r)
	}
	if _, err := os.Stat(filepath.Join(e.user, "go")); !os.IsNotExist(err) {
		t.Errorf("the graph pass wrote under the private home's go directory: %v", err)
	}
}
