package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/internal/workspace"
)

// An installed jk in a project of a newer form asks its daemon to update it as the background
// update does (docs/design/project-form.md, "The older jk"): the release staged, swapped in when
// no job runs, and the command run again as the new jk.

// formRelease is 2.1.0 of the shared release's packs, built of the next form, once per test binary.
var (
	formReleaseOnce sync.Once
	formReleaseDir  string
	formReleaseErr  error
)

// formUpdateHome is an installed 2.0.0 (this form) whose site serves 2.1.0 (the next form): LATEST
// names latest, and the index names both. Every request to the site is counted.
func formUpdateHome(t *testing.T, latest string) (*updateHome, *atomic.Int32) {
	t.Helper()
	h := newUpdateHome(t, "2.0.0")
	next := release.Form + 1
	formReleaseOnce.Do(func() {
		root, err := repoRoot()
		if err != nil {
			formReleaseErr = err
			return
		}
		formReleaseDir = filepath.Join(bin, "release", "form-site")
		packs := filepath.Join(bin, "release", "packs")
		if _, err := dist.Build(context.Background(), dist.Options{Root: root, Version: "2.1.0", Out: formReleaseDir,
			Platforms: [][2]string{{runtime.GOOS, runtime.GOARCH}}, Packs: []string{filepath.Join(packs, "fake"), filepath.Join(packs, "fakep")},
			AllowDirty: true, Epoch: time.Unix(1795000000, 0), Tags: []string{"jke2e"}, Overlay: formOverlay(t, next, release.ReadsSince), Form: next}); err != nil {
			formReleaseErr = err
			return
		}
		formReleaseErr = dist.Sign(formReleaseDir, "2.1.0", h.rel.priv, false, time.Time{})
	})
	if formReleaseErr != nil {
		t.Fatalf("the form release: %v", formReleaseErr)
	}
	// The release's jk must read the form it was built for: unpacked and asked.
	unpacked := t.TempDir()
	if out, err := combinedLimited(exec.Command("tar", "-xf", filepath.Join(formReleaseDir, "2.1.0", release.ArchiveName("2.1.0", runtime.GOOS, runtime.GOARCH)), "-C", unpacked), time.Minute); err != nil {
		t.Fatalf("unpacking the form release: %v\n%s", err, out)
	}
	if got := builtForm(t, filepath.Join(unpacked, "bin", exe("jk"))); got != next {
		t.Fatalf("the form release 2.1.0, built of form %d, reads form %d: its overlay replaced nothing", next, got)
	}
	copyTree(t, filepath.Join(formReleaseDir, "2.1.0"), filepath.Join(h.site, "2.1.0"))
	now := time.Now()
	if latest == "2.1.0" {
		if err := dist.Sign(h.site, "2.1.0", h.rel.priv, true, now.Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	var ix *release.Index
	var err error
	for i, r := range []release.Release{{Version: "2.0.0", Form: release.Form, ReadsSince: release.ReadsSince}, {Version: "2.1.0", Form: next, ReadsSince: release.ReadsSince}} {
		prev := ""
		if ix != nil {
			prev = release.IndexDigest(ix.Bytes())
		}
		if ix, err = dist.UpdateIndex(ix, prev, dist.IndexChange{Version: r.Version, Form: r.Form, ReadsSince: r.ReadsSince}, now.Add(time.Duration(i-3)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := dist.WriteIndex(h.site, ix, h.rel.priv); err != nil {
		t.Fatal(err)
	}
	var asked atomic.Int32
	files := http.FileServer(http.Dir(h.site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1); files.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	h.setSite(t, srv.URL)
	return h, &asked
}

// formProjectAt is the duo fixture with its lock at form.
func formProjectAt(t *testing.T, form int) string {
	t.Helper()
	dir := fixture(t, "duo")
	write(t, filepath.Join(dir, workspace.LockName), "# jk-lock.toml\nform = "+strconv.Itoa(form)+"\n")
	return dir
}

// formRun runs the home's jk; no JKD_UPDATE_EVERY, so the daemon's own check is minutes away and the
// update is the form's.
func (h *updateHome) formRun(dir string, args ...string) result {
	return h.e.run(dir, nil, h.jk, args...)
}

// builds is how many jobs the home's journal holds for dir.
func (h *updateHome) builds(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	for _, ev := range events(t, h.formRun(dir, "-O", "jsonl", "history").stdout) {
		if ev["type"] == "history-entry" {
			n++
		}
	}
	return n
}

// TestFormUpdatesThroughTheBackgroundUpdate: 2.0.0 in a project of the next form updates from the
// home's site and keys alone: the daemon's update stages 2.1.0 and swaps it in, and the command runs
// again as 2.1.0, which says once that jk was updated, builds once and passes its trial. Nothing
// of it reaches stdout; nothing runs a third time, and the next build is 2.1.0's alone.
func TestFormUpdatesThroughTheBackgroundUpdate(t *testing.T) {
	h, _ := formUpdateHome(t, "2.1.0")
	next := release.Form + 1
	dir := formProjectAt(t, next)
	r := h.formRun(dir, "-u", "build")
	if r.code != 0 {
		t.Fatalf("a build of form %d with jk 2.0.0: %s", next, r)
	}
	for _, said := range []string{"is at form " + strconv.Itoa(next) + ": updating jk", "jk 2.1.0 (was 2.0.0)"} {
		if n := strings.Count(r.stderr, said); n != 1 {
			t.Errorf("%q said %d times on stderr, want once: %s", said, n, r)
		}
	}
	if strings.Contains(r.stdout, "updating jk") {
		t.Errorf("the update reached stdout: %s", r)
	}
	if st := release.State(h.e.home); st.Current != "2.1.0" || st.Previous != "2.0.0" {
		t.Fatalf("the home is on %+v, want 2.1.0 after 2.0.0", st)
	}
	if tr, ok := release.ReadTrial(h.e.home); ok && tr.Kind != "warn" {
		t.Errorf("the trial of 2.1.0 is not over: %+v", tr)
	}
	if n := h.builds(t, dir); n != 1 {
		t.Errorf("%d builds ran, want 1", n)
	}
	if form, _, _ := workspace.ReadForm(filepath.Join(dir, workspace.LockName)); form != next {
		t.Errorf("the lock is at form %d, want %d", form, next)
	}
	if r := h.formRun(dir, "-u", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "updating jk") || strings.Contains(r.stdout+r.stderr, "(was ") {
		t.Errorf("the next build: %s", r)
	}
	if r := h.formRun(dir, "--version"); strings.TrimSpace(r.stdout) != "jk 2.1.0" {
		t.Errorf("jk --version after the update: %s", r)
	}
	h.formRun(dir, "daemon", "stop")
}

// TestFormUpdateKeepsStdoutClean: under -O jsonl the update says nothing of its own (stdout holds
// the new jk's records alone, stderr nothing), and a verb whose stdout is its payload keeps it.
func TestFormUpdateKeepsStdoutClean(t *testing.T) {
	h, _ := formUpdateHome(t, "2.1.0")
	dir := formProjectAt(t, release.Form+1)
	r := h.formRun(dir, "-O", "jsonl", "code", "usages", "Greet")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("jk -O jsonl code usages in a project of the next form: %s", r)
	}
	for _, l := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		if !strings.HasPrefix(l, "{") || strings.Contains(l, "updating jk") || strings.Contains(l, `"hint"`) {
			t.Errorf("stdout holds %q:\n%s", l, r.stdout)
		}
	}
	if release.State(h.e.home).Current != "2.1.0" {
		t.Fatalf("not updated: %+v", release.State(h.e.home))
	}
	// The payload of a verb run by the new jk (stdout is a pipe here) is the payload alone.
	if r := h.formRun(dir, "code", "usages", "Greet"); r.code != 0 || strings.Contains(r.stdout, "updating") || strings.Contains(r.stdout, "(was ") {
		t.Errorf("jk code usages after it: %s", r)
	}
	h.formRun(dir, "daemon", "stop")
}

// TestFormUpdateWaitsForRunningBuilds: a long build (a slow test) of another shell runs on the daemon when a
// command meets the next form: the job finishes untouched on the old jk, then the swap, then the
// command runs again; the wait is said once on stderr.
func TestFormUpdateWaitsForRunningBuilds(t *testing.T) {
	h, _ := formUpdateHome(t, "2.1.0")
	busy := fixture(t, "duo")
	started := filepath.Join(t.TempDir(), "started")
	write(t, filepath.Join(busy, "lib", "slow_test.go"), "package lib\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\n"+
		"func TestSlow(t *testing.T) {\n\t_ = os.WriteFile("+strconv.Quote(started)+", nil, 0o644)\n\ttime.Sleep(8 * time.Second)\n}\n")
	type done struct {
		r  result
		at time.Time
	}
	slow := make(chan done, 1)
	go func() {
		r := h.formRun(busy, "build") // its tests run too: TestSlow among them
		slow <- done{r, time.Now()}
	}()
	deadline := time.Now().Add(60 * time.Second)
	for !fileExists(started) {
		if time.Now().After(deadline) {
			t.Fatal("the slow test job never ran")
		}
		time.Sleep(200 * time.Millisecond)
	}
	dir := formProjectAt(t, release.Form+1)
	r := h.formRun(dir, "-u", "build")
	end := time.Now()
	s := <-slow
	if s.r.code != 0 {
		t.Fatalf("the job that ran during the update: %s", s.r)
	}
	if r.code != 0 || !strings.Contains(r.stderr, "waiting for 1 running build(s) to finish before jk updates") {
		log, _ := os.ReadFile(transport.Paths(h.e.home).Log)
		t.Fatalf("the command of the next form: %s\nthe daemon's log:\n%s", r, logTail(string(log), 40))
	}
	if !s.at.Before(end) {
		t.Errorf("the update ended before the job it waited for")
	}
	if release.State(h.e.home).Current != "2.1.0" {
		t.Fatalf("not updated: %+v", release.State(h.e.home))
	}
	h.formRun(dir, "daemon", "stop")
}

// TestFormUpdateAsksTheSiteOnce: a project of a form no release writes asks the site once, and the
// next command within release.FormCheckEvery answers from that check without a request; a release
// that writes the form but is refused on this machine is named, with no request either.
func TestFormUpdateAsksTheSiteOnce(t *testing.T) {
	h, asked := formUpdateHome(t, "2.0.0") // the index names 2.1.0; LATEST stays on 2.0.0
	far := formProjectAt(t, 999)
	r := h.formRun(far, "-u", "build")
	if r.code == 0 || !strings.Contains(r.stderr, "no release writes form 999 yet (last checked just now)") {
		t.Fatalf("form 999, first: %s", r)
	}
	n := asked.Load()
	if n == 0 {
		t.Fatal("the first command asked the site nothing")
	}
	r = h.formRun(far, "-u", "build")
	if r.code == 0 || !strings.Contains(r.stderr, "no release writes form 999 yet (last checked") || asked.Load() != n {
		t.Fatalf("form 999, again (%d requests): %s", asked.Load()-n, r)
	}

	// 2.1.0, which writes the next form, refused here (a failed trial, as a rollback leaves it).
	at := time.Now().Add(-2 * time.Hour)
	write(t, filepath.Join(h.e.home, "versions", "refused"), fmt.Sprintf("2.1.0 %d jk 2.1.0 could not reach its daemon\n", at.Unix()))
	_ = os.Remove(filepath.Join(h.e.home, "versions", "staged"))
	next := formProjectAt(t, release.Form+1)
	for range 2 {
		r = h.formRun(next, "-u", "build")
		if r.code == 0 || !strings.Contains(r.stderr, "jk 2.1.0, which writes it, is refused on this machine since 2 h ago (jk 2.1.0 could not reach its daemon): jk self update 2.1.0") || asked.Load() != n {
			t.Fatalf("a refused release (%d requests): %s", asked.Load()-n, r)
		}
	}
	if release.State(h.e.home).Current != "2.0.0" {
		t.Errorf("the home moved: %+v", release.State(h.e.home))
	}
	h.formRun(far, "daemon", "stop")
}
