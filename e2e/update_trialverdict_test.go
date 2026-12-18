package e2e

// The trial's verdict when the machine, not the release, fails.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

// R3: a dial that fails for a reason of the machine, not of the new release (here a bad setting in
// the environment; equally a full disk, a slow first start, a locked socket directory), must not
// refuse a good release: the version before fails the same way, so nothing is refused; the version
// before the trial stays current and the new one waits a day (jk self update forces it). Also:
// -O jsonl leaves nothing on stderr on that path.
func TestTrialMachineFailureRefusesNothing(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	h.rel.latest(t, h.site, "2.0.1", 0)
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	h.waitCurrent(t, "2.0.1")
	bad := []string{"JKD_MAINTAIN_AFTER=never"}
	r := h.run(t, dir, bad, "build", "-S", "-O", "jsonl")
	t.Logf("first run of 2.0.1 under -O jsonl with the bad setting: code %d\nSTDOUT:\n%s\nSTDERR:\n%s", r.code, r.stdout, r.stderr)
	if r.code == 0 {
		t.Fatal("the bad setting did not fail the build: the reproduction does not hold")
	}
	if r.stderr != "" {
		t.Errorf("-O jsonl wrote to stderr on the rollback path: %q", r.stderr)
	}
	if !strings.Contains(r.stdout, "JKD_MAINTAIN_AFTER") {
		t.Errorf("the failure itself is not shown: %s", r.stdout)
	}
	if refused := release.Refused(h.e.home); slices.Contains(refused, "2.0.1") {
		t.Fatalf("a good 2.0.1 was refused because of the machine's environment: %v", refused)
	}
	if st := release.State(h.e.home); st.Current != "2.0.0" {
		t.Fatalf("the version before the trial is not current: %+v", st)
	}
	if !slices.Contains(release.Deferred(h.e.home, time.Now()), "2.0.1") || !strings.Contains(r.stdout, "jk self update 2.0.1") {
		t.Fatalf("2.0.1 is not deferred, or the way to force it is not named: %+v", release.Deferrals(h.e.home))
	}
	if r := h.run(t, dir, nil, "build", "-S"); r.code != 0 || strings.Contains(r.stderr, "could not reach") {
		t.Fatalf("2.0.0 without the setting: %s", r)
	}
	if v := strings.TrimSpace(h.run(t, dir, nil, "--version").stdout); v != "jk 2.0.0" {
		t.Errorf("after the machine's failure: %s", v)
	}
}
