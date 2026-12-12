package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// guardHelperEnv runs the helpers of TestParallelGuard (set in their child test binary only).
const guardHelperEnv = "JK_E2E_GUARD_HELPER"

// The guard in parallel fails a top-level test that runs alone while its subtests make envs (it
// holds back every other test), and lets one pass that calls parallel, or alone because it
// measures (the session series, the scoreboard). Each row runs a helper in a child test binary,
// whose failure is the guard's verdict.
func TestParallelGuard(t *testing.T) {
	if bin == "" {
		t.Skip("no go binary on PATH")
	}
	parallel(t, generalSlots)
	for _, c := range []struct {
		helper string
		fails  bool
	}{
		{"TestGuardHelperLeak", true},
		{"TestGuardHelperParallel", false},
		{"TestGuardHelperAlone", false},
	} {
		t.Run(c.helper, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run", "^"+c.helper+"$", "-test.v", "-test.count=1")
			// The last of a key wins: the guard is on in the child whatever this run set.
			cmd.Env = append(os.Environ(), guardHelperEnv+"=1", binEnv+"="+bin, "JK_E2E_SERIAL=", "JK_E2E_PERF=")
			b, err := cmd.CombinedOutput()
			out := string(b)
			if ran := strings.Contains(out, "--- "); !ran {
				t.Fatalf("the helper did not run (%v):\n%s", err, out)
			}
			failed := err != nil
			if failed != c.fails {
				t.Fatalf("helper failed: %v, want %v:\n%s", failed, c.fails, out)
			}
			if c.fails && !strings.Contains(out, c.helper+" runs alone, holding back every other test") {
				t.Fatalf("the helper failed, not on the guard:\n%s", out)
			}
		})
	}
}

// guardHelper skips outside TestParallelGuard's child.
func guardHelper(t *testing.T) {
	if os.Getenv(guardHelperEnv) == "" {
		t.Skip("a helper of TestParallelGuard")
	}
}

// A row's subtest goes parallel under a top-level test that runs alone: a leak.
func TestGuardHelperLeak(t *testing.T) {
	guardHelper(t)
	t.Run("row", func(t *testing.T) { parallel(t, generalSlots) })
}

func TestGuardHelperParallel(t *testing.T) {
	guardHelper(t)
	parallel(t, generalSlots)
	t.Run("row", func(t *testing.T) { parallel(t, generalSlots) })
}

func TestGuardHelperAlone(t *testing.T) {
	guardHelper(t)
	alone(t)
	t.Run("row", func(t *testing.T) { parallel(t, generalSlots) })
	t.Run("row2", func(t *testing.T) { parallel(t, generalSlots) })
}
