//go:build bench

package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTSAgentBenchSelfcheck runs the TypeScript agent bench's own check (agentbench/ts/tsbench
// selfcheck): no model; for every task, the grader must fail the untouched project and pass a
// reference solution made without a model (the language service's rename and file move, a codemod
// for the signature, hand-written fixture changes). It needs the bench's base prepared by `tsbench
// setup` (TSBENCH_BASE, e2e/BENCH.md "TypeScript agent bench").
//
//	JK_E2E_TSBENCH=1 TSBENCH_BASE=/var/tmp/<yours> go test -tags bench ./e2e -run TestTSAgentBenchSelfcheck -v
func TestTSAgentBenchSelfcheck(t *testing.T) {
	if os.Getenv("JK_E2E_TSBENCH") == "" {
		t.Skip("opt-in: JK_E2E_TSBENCH=1 with TSBENCH_BASE prepared by tsbench setup")
	}
	base := os.Getenv("TSBENCH_BASE")
	if base == "" {
		t.Fatal("TSBENCH_BASE names the bench's prepared base")
	}
	if _, err := os.Stat(filepath.Join(base, "projects", "typeorm", "node_modules")); err != nil {
		t.Skipf("the base is not prepared (tsbench setup): %v", err)
	}
	needNode(t)
	cmd := exec.Command(filepath.Join("agentbench", "ts", "tsbench"), "selfcheck")
	cmd.Env = append(os.Environ(), "TSBENCH_BASE="+base)
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatalf("selfcheck: %v", err)
	}
	for _, task := range []string{"ts1-usages", "ts1-rename", "ts1-signature", "ts1-move", "poly1-route", "poly1-env", "poly1-fix", "multi1-fix"} {
		for _, state := range []string{"baseline", "solution"} {
			if !strings.Contains(string(out), "OK  "+task+" "+state+":") {
				t.Errorf("%s %s: no OK line", task, state)
			}
		}
	}
}
