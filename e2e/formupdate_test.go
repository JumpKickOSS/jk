package e2e

import (
	"context"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/internal/workspace"
)

// TestFormUpdatesThroughTheBackgroundUpdate: an installed jk (2.0.0, this form) in a project of
// the next form updates itself as the background update does, from the site and keys of the
// home's config alone: the update's check stages the newest release (2.1.0, built of the next
// form), the swap makes it current with its trial, and the command runs again as 2.1.0, which
// says once that jk was updated, builds once and passes its trial. Nothing runs a third time,
// and the next build is 2.1.0's alone.
func TestFormUpdatesThroughTheBackgroundUpdate(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	next := release.Form + 1
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	packs := filepath.Join(bin, "release", "packs")
	if _, err := dist.Build(context.Background(), dist.Options{Root: root, Version: "2.1.0", Out: h.site, Platforms: [][2]string{host},
		Packs: []string{filepath.Join(packs, "fake"), filepath.Join(packs, "fakep")}, AllowDirty: true, Epoch: time.Unix(1795000000, 0),
		Tags: []string{"jke2e"}, Overlay: formOverlay(t, next, release.ReadsSince), Form: next}); err != nil {
		t.Fatal(err)
	}
	if err := dist.Sign(h.site, "2.1.0", h.rel.priv, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err := dist.Sign(h.site, "2.1.0", h.rel.priv, true, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	// The index names both releases and the forms they read, as the release's signing leaves it.
	var ix *release.Index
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

	dir := fixture(t, "duo")
	lock := filepath.Join(dir, workspace.LockName)
	write(t, lock, "# jk-lock.toml\nform = "+strconv.Itoa(next)+"\n")
	// No JKD_UPDATE_EVERY: the daemon's own check is minutes away, so the update is the form's.
	r := h.e.run(dir, nil, h.jk, "-u", "build")
	all := r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("a build of form %d with jk 2.0.0: %s", next, r)
	}
	for _, said := range []string{"is at form " + strconv.Itoa(next) + ": updating jk", "jk 2.1.0 (was 2.0.0)"} {
		if n := strings.Count(all, said); n != 1 {
			t.Errorf("%q said %d times, want once: %s", said, n, r)
		}
	}
	if st := release.State(h.e.home); st.Current != "2.1.0" || st.Previous != "2.0.0" {
		t.Fatalf("the home is on %+v, want 2.1.0 after 2.0.0", st)
	}
	if tr, ok := release.ReadTrial(h.e.home); ok && tr.Kind != "warn" {
		t.Errorf("the trial of 2.1.0 is not over: %+v", tr)
	}
	builds := 0
	for _, ev := range events(t, h.e.run(dir, nil, h.jk, "-O", "jsonl", "history").stdout) {
		if ev["type"] == "history-entry" {
			builds++
		}
	}
	if builds != 1 {
		t.Errorf("%d builds ran, want 1", builds)
	}
	if form, _, _ := workspace.ReadForm(lock); form != next {
		t.Errorf("the lock is at form %d, want %d", form, next)
	}

	// The next build is 2.1.0's: no update, no notice.
	if r := h.e.run(dir, nil, h.jk, "-u", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "updating jk") || strings.Contains(r.stdout+r.stderr, "(was ") {
		t.Errorf("the next build: %s", r)
	}
	if r := h.e.run(dir, nil, h.jk, "--version"); strings.TrimSpace(r.stdout) != "jk 2.1.0" {
		t.Errorf("jk --version after the update: %s", r)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}
