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
// for the signature, hand-written fixture changes, gopls's rename for the Go renames, and for the
// Woodpecker tasks the upstream commit itself). It needs the bench's base prepared by `tsbench
// setup` (TSBENCH_BASE, e2e/BENCH.md "TypeScript agent bench"); the tasks of a project the base
// does not hold are left out (`setup --javago` adds the Java and Go tasks, `setup --project
// woodpecker` prepares the Woodpecker tasks alone).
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
	var tasks []string
	if _, err := os.Stat(filepath.Join(base, "projects", "typeorm", "node_modules")); err == nil {
		tasks = append(tasks, "ts1-usages", "ts1-rename", "ts1-signature", "ts1-move", "poly1-route", "poly1-env", "poly1-fix", "multi1-fix")
	}
	if _, err := os.Stat(filepath.Join(base, "projects", "commons-lang")); err == nil {
		// The earlier Java and Go tasks (javago.toml), on a base set up with --javago.
		tasks = append(tasks, "smoke-callers", "smoke-rename", "go0-callers", "go0-rename", "go1-impact-pflag",
			"go1-rename-total", "go1-edit-ask-bonus", "cl-impact-ispackage", "j1-edit-ask-containsonce", "smoke-rename-field")
	}
	if _, err := os.Stat(filepath.Join(base, "src", "woodpecker.git")); err == nil {
		tasks = append(tasks, "wp-cron-enabled", "wp-cli-auth", "wp-admin-revoke", "wp-forge-name", "wp-logstore-ctx",
			"wp-prerelease-env", "wp-workflow-order")
	}
	if len(tasks) == 0 {
		t.Skip("the base is not prepared (tsbench setup)")
	}
	needNode(t)
	args := []string{"selfcheck"}
	for _, task := range tasks {
		args = append(args, "--task", task)
	}
	cmd := exec.Command(filepath.Join("agentbench", "ts", "tsbench"), args...)
	cmd.Env = append(os.Environ(), "TSBENCH_BASE="+base)
	out, err := cmd.CombinedOutput()
	t.Log(string(out))
	if err != nil {
		t.Fatalf("selfcheck: %v", err)
	}
	for _, task := range tasks {
		for _, state := range []string{"baseline", "solution"} {
			if !strings.Contains(string(out), "OK  "+task+" "+state+":") {
				t.Errorf("%s %s: no OK line", task, state)
			}
		}
	}
}
