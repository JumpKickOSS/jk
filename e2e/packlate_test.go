package e2e

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// A pack put in the home's packs after the daemon started: the daemon read its pack directories
// when it started, so the next build refuses the pack's table saying the pack came after it and
// that a restart loads it, never that the table is not jk.toml's; jk pack install of that pack
// stops such a daemon, and the build after it is the pack's.
func TestPackInstalledWhileTheDaemonRuns(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "suite")
	mkdir(t, dir)
	write(t, filepath.Join(dir, "jk.toml"), "name = \"suite\"\n\n[cases]\n")
	write(t, filepath.Join(dir, "cases.json"), `{"cases": 4, "classes": 1, "fail": 0, "skip": 0, "depth": 1, "report": false}`)

	r := e.jk(dir, "--no-ansi", "test")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "[cases]: not a jk.toml table") {
		t.Fatalf("a [cases] table with no cases pack: want it refused as no table of jk.toml's: %s", r)
	}

	casePack(t, filepath.Join(e.home, "packs"))
	r = e.jk(dir, "--no-ansi", "test")
	// The home by its real path, as jk names every directory it keeps.
	want := "[cases]: the cases pack in " + filepath.Join(osfile.RealPath(e.home), "packs", "cases") + " came after this daemon started; `jk daemon restart` loads it"
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
		t.Fatalf("the pack put in place under a running daemon: want %q: %s", want, r)
	}

	r = e.jk(dir, "--no-ansi", "pack", "install", "cases")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "the daemon is stopping; the next command starts one with the cases pack") {
		t.Fatalf("jk pack install under a daemon without the pack: want it stopped, and said: %s", r)
	}
	if r := e.jk(dir, "--no-ansi", "test"); r.code != 0 {
		t.Fatalf("the build after jk pack install: want the cases pack's tests run: %s", r)
	}
	// A daemon that has the pack is left running.
	r = e.jk(dir, "--no-ansi", "pack", "install", "cases")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "daemon") {
		t.Fatalf("jk pack install under a daemon that has the pack: want it left alone: %s", r)
	}
}

// A release's jk records the packs it ships. Run with a home that lacks one (JK_HOME at a fresh
// directory, the binary outside it, so no packs beside it either), a table named for that pack
// says the pack is not installed and the command that installs it, and so does jk pack install of
// it. A name the release does not ship reads as before.
func TestReleaseNamesAPackTheHomeLacks(t *testing.T) {
	parallel(t, generalSlots)
	rel := sharedRelease(t)
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "p")
	mkdir(t, dir)
	toml := filepath.Join(dir, "jk.toml")
	write(t, toml, "name = \"p\"\n\n[fakep]\n")

	want := "[fakep]: the fakep pack is not installed (" + osfile.RealPath(e.home) + " has no " + filepath.Join("packs", "fakep") +
		"); `jk self update 2.0.0` installs this jk's release, its packs with it (the installer, for a jk outside a home)"
	if r := e.run(dir, nil, rel.stamped, "--no-ansi", "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
		t.Errorf("a table named for a pack the release ships and the home lacks: want %q: %s", want, r)
	}
	if r := e.run(dir, nil, rel.stamped, "--no-ansi", "pack", "install", "fakep"); r.code == 0 ||
		!strings.Contains(r.stdout+r.stderr, "`jk self update 2.0.0` installs this jk's release, its packs with it") {
		t.Errorf("jk pack install of a pack the release ships and the home lacks: %s", r)
	}
	write(t, toml, "name = \"p\"\n\n[shiny]\n")
	if r := e.run(dir, nil, rel.stamped, "--no-ansi", "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "[shiny]: not a jk.toml table") {
		t.Errorf("a table the release ships no pack for: %s", r)
	}

	// This jk is installed in no home, so it changes none: jk self update names the installer, and
	// installs nothing into the home JK_HOME names.
	site := rel.site(t, "2.0.0")
	rel.latest(t, site, "2.0.0", 0)
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	if r := e.run(dir, []string{"JK_RELEASES_URL=" + srv.URL}, rel.stamped, "--no-ansi", "self", "update", "2.0.0"); r.code == 0 ||
		!strings.Contains(r.stdout+r.stderr, "the installer installs into a home") || fileExists(filepath.Join(e.home, "packs", "fakep")) {
		t.Errorf("jk self update 2.0.0 from a jk in no home: %s", r)
	}
}
