//go:build unix

package e2e

// A jk whose JK_HOME names a home it is not installed in acts on nothing of that home's versions; a full disk while staging
// and while activating; a home installed read-only.

import (
	"crypto/ed25519"
	crand "crypto/rand"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/releasetest"
)

// A home B the installer's jk does not belong to, holding a probe for the running version, a
// record of an interrupted change to a version planted there (signed by a key only B's config
// trusts) and a planted bin/jk: the installer's jk run with JK_HOME=B neither recovers, nor reads
// the trial, nor activates, nor runs anything of B's.
func TestForeignHomeActsOnNothing(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	b := filepath.Join(filepath.Dir(h.e.home), "other")
	marker := filepath.Join(filepath.Dir(h.e.home), "planted-ran")
	script := "#!/bin/sh\necho ran > " + marker + "\n"
	planted := filepath.Join(b, "versions", "9.9.9")
	for _, p := range []string{filepath.Join(planted, "bin", "jk"), filepath.Join(b, "bin", "jk")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pub, priv, _ := ed25519.GenerateKey(crand.Reader)
	if err := releasetest.SealInstalled(planted, "jk-9.9.9.tar.gz", strings.Repeat("0", 64), priv); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(b, "config.toml"), "[release]\ntrusted-keys = [\""+base64.StdEncoding.EncodeToString(pub)+"\"]\n")
	write(t, filepath.Join(b, "versions", "current"), "2.0.0\n")
	trial := "probe 9.9.9 2.0.0 " + strconv.FormatInt(time.Now().Unix(), 10) + " jkd: exit status 2\n"
	write(t, filepath.Join(b, "versions", "trial"), trial)
	rec := "before staged \nbefore notice \nbefore previous \nbefore current 2.0.0\nbefore trial \n" +
		"after staged \nafter notice \nafter previous 2.0.0\nafter current 9.9.9\nafter trial \n"
	write(t, filepath.Join(b, "versions", "activating"), rec)
	run := func(args ...string) string {
		var env []string
		for _, kv := range append(slices.Clone(h.e.vars), h.vars...) {
			if !strings.HasPrefix(kv, "JK_HOME=") {
				env = append(env, kv)
			}
		}
		cmd := exec.Command(h.jk, args...)
		cmd.Dir = dir
		cmd.Env = append(env, "JK_HOME="+b, "JK_AUTO_UPDATE=1")
		out, err := combinedWithin(cmd, 5*time.Minute)
		if err != nil {
			return string(out) + "\n(" + err.Error() + ")"
		}
		return string(out)
	}
	out := run("build", "-S")
	t.Logf("build with JK_HOME=%s:\n%s", b, out)
	out2 := run("self", "status")
	t.Logf("self status with JK_HOME=%s:\n%s", b, out2)
	defer run("daemon", "stop")
	if fileExists(marker) {
		t.Error("a binary planted in the other home ran")
	}
	if got, _ := os.ReadFile(filepath.Join(b, "versions", "trial")); string(got) != trial {
		t.Errorf("the other home's trial changed: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "versions", "activating")); string(got) != rec {
		t.Errorf("the other home's record was acted on: %q", got)
	}
	if st := release.State(b); st.Current != "2.0.0" {
		t.Errorf("the other home's current is %q", st.Current)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "bin", "jk")); string(got) != script {
		t.Error("the other home's bin/jk was replaced")
	}
	for _, verb := range [][]string{{"self", "update", "2.0.1"}, {"self", "rollback"}, {"self", "activate", "9.9.9"}} {
		if out := run(verb...); !strings.Contains(out, "not the one this jk is installed in") {
			t.Errorf("jk %s with JK_HOME=%s: %s", strings.Join(verb, " "), b, out)
		}
	}
	if st := release.State(b); st.Current != "2.0.0" || fileExists(marker) {
		t.Errorf("after the person's verbs: %+v, planted ran %v", st, fileExists(marker))
	}
}

// diskFull runs jk args under a file size limit (RLIMIT_FSIZE, with SIGXFSZ ignored, so a write
// past it fails as on a full disk).
func (h *updateHome) diskFull(t *testing.T, dir string, kib int, args ...string) result {
	t.Helper()
	script := "trap '' XFSZ; ulimit -f " + strconv.Itoa(kib*2) + `; exec "$0" "$@"`
	return h.e.run(dir, append(slices.Clone(h.vars), "JK_AUTO_UPDATE=0"), "sh", append([]string{"-c", script, h.jk}, args...)...)
}

// A full disk while a release is staged (unpacked) and while it is made current: the command
// fails plainly, the home stays on the version it was on, coherent, and the next jk runs.
func TestDiskFullWhileStagingAndActivating(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ulimit -f in 512-byte blocks: Linux's sh")
	}
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	// coherent runs the next jk (which finishes or undoes what the failure left), then checks the
	// home is on one of vs, bin/jk that version's, with no record and no unpack left.
	coherent := func(vs ...string) {
		t.Helper()
		r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "--version")
		v := release.State(h.e.home).Current
		if !slices.Contains(vs, v) || strings.TrimSpace(r.stdout) != "jk "+v {
			t.Fatalf("the next jk: %s; current %q, want one of %v", r, v, vs)
		}
		if fileExists(filepath.Join(h.e.home, "versions", "activating")) {
			t.Error("a record is left")
		}
		got, _ := os.ReadFile(h.jk)
		want, _ := os.ReadFile(filepath.Join(h.e.home, "versions", v, "bin", "jk"))
		if len(want) == 0 || string(got) != string(want) {
			t.Errorf("bin/jk is not %s's", v)
		}
		parts, _ := filepath.Glob(filepath.Join(h.e.home, "versions", "*.part-*"))
		if len(parts) > 0 {
			t.Errorf("unpacks left: %v", parts)
		}
	}
	// Staging: the archive is unpacked under the limit, which its binary is larger than.
	r := h.diskFull(t, dir, 1024, "self", "update", "2.0.1")
	t.Logf("self update under a 1 MiB file limit: %s", r)
	if r.code == 0 {
		t.Fatal("the update went through a full disk")
	}
	coherent("2.0.0")
	// Activation: 2.0.1 unpacked whole, then made current under the limit.
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "self", "update", "2.0.1"); r.code != 0 {
		t.Fatal(r)
	}
	r = h.diskFull(t, dir, 1024, "self", "activate", "2.0.0")
	t.Logf("self activate under a 1 MiB file limit: %s", r)
	if r.code == 0 {
		t.Fatal("the activation went through a full disk")
	}
	// The person's activation is finished by the next jk, or undone: either way coherent.
	coherent("2.0.1", "2.0.0")
}

// A home installed read-only (its bin, versions and packs): every verb runs, nothing is updated,
// and self status says why in one line.
func TestReadOnlyHomeIsNotUpdated(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	h.rel.latest(t, h.site, "2.0.1", 0)
	var dirs []string
	for _, top := range []string{"bin", "versions", "packs"} {
		_ = filepath.Walk(filepath.Join(h.e.home, top), func(p string, fi os.FileInfo, err error) error {
			if err == nil && fi.IsDir() {
				dirs = append(dirs, p)
			}
			return nil
		})
	}
	for _, d := range dirs {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, d := range dirs {
			_ = os.Chmod(d, 0o755)
		}
	})
	if r := h.run(t, dir, nil, "build", "-S"); r.code != 0 {
		t.Fatalf("build in a read-only home: %s", r)
	}
	if r := h.run(t, dir, nil, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.0" {
		t.Errorf("--version: %s", r)
	}
	r := h.run(t, dir, nil, "self", "status")
	if r.code != 0 || strings.Count(r.stdout+r.stderr, "cannot be written") != 1 || !strings.Contains(r.stdout, "permission denied") {
		t.Errorf("self status in a read-only home: %s", r)
	}
	time.Sleep(3 * time.Second) // the daemon's first check would come at once under the test's tag
	if st := release.State(h.e.home); st.Current != "2.0.0" || release.Staged(h.e.home) != "" {
		t.Errorf("a read-only home was updated: %+v, staged %q", st, release.Staged(h.e.home))
	}
	_ = h.run(t, dir, nil, "daemon", "stop")
}
