package release

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestChooseTarget(t *testing.T) {
	ix, err := ParseIndex([]byte("issued 1\nform " + strconv.Itoa(Form) + " 0.74.3 live\nwithdrawn 0.74.2 0.74.3\nwithdrawn 0.75.0 0.74.3\n"))
	if err != nil {
		t.Fatal(err)
	}
	forms, err := ParseIndex([]byte("issued 1\nform 1 0.75.0 defunct 2026-12-01\nform 2 0.80.0 live\nform 3 0.81.0 live\n" +
		"release 0.75.0 1 0\nrelease 0.76.0 2 0\nrelease 0.77.0 2 0\nrelease 0.79.0 2 0\nrelease 0.80.0 2 0\nrelease 0.81.0 3 0\n" +
		"withdrawn 0.76.0 0.81.0\nwithdrawn 0.77.0 0.75.0\nwithdrawn 0.78.0 0.78.1\nwithdrawn 0.79.0 0.80.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, running, latest string
		ix                    *Index
		refused               []string
		want                  string
	}{
		{"newer latest", "0.74.0", "0.74.1", nil, nil, "0.74.1"},
		{"the latest already", "0.74.1", "0.74.1", nil, nil, ""},
		{"an older latest is no target", "0.74.1", "0.74.0", nil, nil, ""},
		{"no LATEST known", "0.74.1", "", nil, nil, ""},
		{"a refused latest", "0.74.0", "0.74.1", nil, []string{"0.74.1"}, ""},
		{"a withdrawn latest: its successor", "0.74.0", "0.74.2", ix, nil, "0.74.3"},
		{"running a withdrawn release: its successor", "0.74.2", "0.74.2", ix, nil, "0.74.3"},
		{"a withdrawal moves down", "0.75.0", "0.75.0", ix, nil, "0.74.3"},
		{"a withdrawal to a refused successor", "0.75.0", "", ix, []string{"0.74.3"}, ""},
		{"pre-release below its release", "0.74.0-rc.1", "0.74.0", nil, nil, "0.74.0"},
		{"a successor of another form", "0.76.0", "0.76.0", forms, nil, ""},
		{"a successor of a defunct form", "0.77.0", "0.77.0", forms, nil, ""},
		{"a successor the index does not name", "0.78.0", "0.78.0", forms, nil, ""},
		{"a successor of the same live form", "0.79.0", "0.79.0", forms, nil, "0.80.0"},
		{"a withdrawn latest whose successor cannot be followed", "0.79.5", "0.76.0", forms, nil, ""},
	} {
		if got := ChooseTarget(tc.running, tc.latest, tc.ix, tc.refused); got != tc.want {
			t.Errorf("%s: ChooseTarget = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// fakeRelease lays out versions on a site signed by priv, each archive holding bin/jk (a file
// saying its version), FORM and a pack stub; LATEST names the last.
func fakeRelease(t *testing.T, priv ed25519.PrivateKey, versions ...string) string {
	t.Helper()
	site := t.TempDir()
	for i, v := range versions {
		name := ArchiveName(v, runtime.GOOS, runtime.GOARCH)
		es := []Entry{{Path: "bin/" + exeName("jk"), Data: []byte("jk " + v), Mode: 0o755}, {Path: FormFile, Data: []byte("1\n"), Mode: 0o644}}
		if err := Layout(site, v, priv, map[string][]Entry{name: es}, i == len(versions)-1, time.Unix(int64(1000+i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	return site
}

// installed makes home look as an installer leaves it, on version v.
func installed(t *testing.T, home string, vs ...string) {
	t.Helper()
	for _, v := range vs {
		dir := filepath.Join(home, "versions", v, "bin")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, exeName("jk")), []byte("jk "+v), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
		if err := Activate(own(t, home), v, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// Updater.Check fetches, verifies, proves and stages the newest release; a release that does not
// start where the running one does is refused, with why, until a newer one exists; one that fails
// as the running one fails is the machine's doing and refuses nothing; nothing newer, nothing
// staged.
func TestUpdaterCheck(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	site := fakeRelease(t, priv, "1.0.0", "1.0.1")
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	home := t.TempDir()
	installed(t, home, "1.0.0")
	var proved []string
	up := Updater{Config: Config{Home: own(t, home), Base: srv.URL, Keys: Keys{pub}}, Running: "1.0.0",
		PreFlight: func(_ context.Context, exe, v string) error {
			b, _ := os.ReadFile(exe)
			proved = append(proved, v)
			if string(b) != "jk "+v {
				return errors.New("wrong binary")
			}
			return nil
		}}
	r, err := up.Check(context.Background())
	if err != nil || r.Staged != "1.0.1" || Staged(home) != "1.0.1" || !slices.Equal(proved, []string{"1.0.1"}) {
		t.Fatalf("Check = %+v, %v; staged %q, proved %v", r, err, Staged(home), proved)
	}
	if b, _ := os.ReadFile(filepath.Join(home, "versions", "1.0.1", FormFile)); string(b) != "1\n" {
		t.Errorf("the staged version's FORM: %q", b)
	}
	if n, d := installedArchive(home, "1.0.1"); n != ArchiveName("1.0.1", runtime.GOOS, runtime.GOARCH) || len(d) != 64 {
		t.Errorf("the staged version's INSTALLED record: %q %q", n, d)
	}
	if st := State(home); st.Current != "1.0.0" {
		t.Errorf("a check swapped: %+v", st)
	}
	if r, err := up.Check(context.Background()); err != nil || r.Staged != "1.0.1" || len(proved) != 1 {
		t.Errorf("a second check of the staged version: %+v, %v, proved %v", r, err, proved)
	}

	// A staged version whose files changed since is fetched and unpacked again.
	jk := filepath.Join(home, "versions", "1.0.1", "bin", exeName("jk"))
	if err := os.WriteFile(jk, []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r, err := up.Check(context.Background()); err != nil || r.Staged != "1.0.1" {
		t.Fatalf("a changed staged version: %+v, %v", r, err)
	}
	if b, _ := os.ReadFile(jk); string(b) != "jk 1.0.1" {
		t.Errorf("a changed version was kept: %q", b)
	}

	// Both versions fail the proof: the machine, not the release; nothing refused or staged.
	if err := DropStaged(own(t, home)); err != nil {
		t.Fatal(err)
	}
	up.PreFlight = func(context.Context, string, string) error { return errors.New("exit status 2") }
	if r, err := up.Check(context.Background()); err == nil || r.Staged != "" || !strings.Contains(err.Error(), "nothing refused") || Staged(home) != "" {
		t.Fatalf("a machine where nothing starts: %+v, %v", r, err)
	}
	if len(Refused(home)) != 0 {
		t.Fatalf("refused on the machine's failure: %v", Refused(home))
	}

	// Only the new one fails: refused, with why and when, and not tried again.
	up.PreFlight = func(_ context.Context, _, v string) error {
		if v == "1.0.1" {
			return errors.New("exit status 2")
		}
		return nil
	}
	if r, err := up.Check(context.Background()); err == nil || r.Staged != "" || !strings.Contains(err.Error(), "does not start") || Staged(home) != "" {
		t.Fatalf("a version that does not start: %+v, %v", r, err)
	}
	if rs := Refusals(home); len(rs) != 1 || rs[0].Version != "1.0.1" || !strings.Contains(rs[0].Why, "exit status 2") || rs[0].At.IsZero() {
		t.Fatalf("refusals: %+v", rs)
	}
	if r, err := up.Check(context.Background()); err != nil || r.Staged != "" {
		t.Errorf("a refused version again: %+v, %v", r, err)
	}

	// The latest already: nothing to do.
	up.Running = "1.0.1"
	if err := Unrefuse(own(t, home), "1.0.1"); err != nil {
		t.Fatal(err)
	}
	if r, err := up.Check(context.Background()); err != nil || r.Staged != "" {
		t.Errorf("up to date: %+v, %v", r, err)
	}
}

// A release from before forms (its archive has no FORM), asked for by name, is refused after its
// download with the reason, and nothing of it is left under versions/.
func TestInstallRefusesAReleaseWithoutForm(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	site := fakeRelease(t, priv, "1.0.1")
	name := ArchiveName("1.0.0", runtime.GOOS, runtime.GOARCH)
	if err := Layout(site, "1.0.0", priv, map[string][]Entry{name: {{Path: "bin/" + exeName("jk"), Data: []byte("jk 1.0.0"), Mode: 0o755}}}, false, time.Unix(900, 0)); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	home := t.TempDir()
	installed(t, home, "1.0.1")
	v, err := Install(context.Background(), Config{Home: own(t, home), Base: srv.URL, Keys: Keys{pub}, Version: "1.0.0"})
	if err == nil || !strings.Contains(err.Error(), "archive has no "+FormFile+": this jk does not install it") {
		t.Fatalf("Install 1.0.0 (no FORM) = %q, %v", v, err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "versions"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "1.0.0") {
			t.Errorf("versions/%s left behind", e.Name())
		}
	}
	if st := State(home); st.Current != "1.0.1" {
		t.Errorf("current after the refusal: %+v", st)
	}
}

// A refusal holds until a newer release exists.
func TestRefusalsPrunedByANewerRelease(t *testing.T) {
	home := t.TempDir()
	for _, v := range []string{"1.0.1", "1.0.3"} {
		if err := Refuse(own(t, home), v, "dial failed", time.Unix(100, 0)); err != nil {
			t.Fatal(err)
		}
	}
	pruneRefused(own(t, home), "1.0.2")
	if got := Refused(home); !slices.Equal(got, []string{"1.0.3"}) {
		t.Errorf("after a newer 1.0.2: %v", got)
	}
}

// SwapStaged activates the staged version with its trial and notice; the trial passes, or hands
// the same proof to the version before: refused only when that one passes, put back when it fails.
func TestSwapTrialRollback(t *testing.T) {
	home := t.TempDir()
	installed(t, home, "1.0.0", "1.0.1")
	if sw, err := SwapStaged(own(t, home)); err != nil || sw.To != "" {
		t.Fatalf("nothing staged: %+v, %v", sw, err)
	}
	if _, ok := ReadTrial(home); ok {
		t.Fatal("a trial with no swap")
	}
	stage := func(v string) {
		dir := filepath.Join(home, "versions", v, "bin")
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, exeName("jk")), []byte("jk "+v), 0o755)
		if err := SealInstalled(filepath.Dir(dir), "jk-"+v+".tar.gz", strings.Repeat("0", 64), testReleaseKey); err != nil {
			t.Fatal(err)
		}
		if err := TrustKey(filepath.Dir(filepath.Dir(filepath.Dir(dir))), testReleaseKey.Public().(ed25519.PublicKey)); err != nil {
			t.Fatal(err)
		}
		if err := writeLine(own(t, home), stagedFile, v); err != nil {
			t.Fatal(err)
		}
	}
	bin := func() string {
		b, _ := os.ReadFile(filepath.Join(home, "bin", exeName("jk")))
		return string(b)
	}
	stage("1.0.2")
	sw, err := SwapStaged(own(t, home))
	if err != nil || sw != (Swap{From: "1.0.1", To: "1.0.2"}) || Staged(home) != "" {
		t.Fatalf("swap: %+v, %v", sw, err)
	}
	if bin() != "jk 1.0.2" {
		t.Fatalf("bin holds %q", bin())
	}
	if tr, ok := ReadTrial(home); !ok || tr != (Trial{Kind: "trial", To: "1.0.2", From: "1.0.1"}) {
		t.Fatalf("trial %+v", tr)
	}
	if _, ok := TakeNotice(own(t, home), "1.0.1"); ok {
		t.Error("another version took the notice")
	}
	if from, ok := TakeNotice(own(t, home), "1.0.2"); !ok || from != "1.0.1" {
		t.Errorf("notice: %q, %v", from, ok)
	}
	if _, ok := TakeNotice(own(t, home), "1.0.2"); ok {
		t.Error("the notice was taken twice")
	}
	if err := PassTrial(own(t, home), "1.0.2"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadTrial(home); ok {
		t.Fatal("the trial did not pass")
	}

	// The next one fails to reach its daemon, and the version before passes the same proof.
	stage("1.0.3")
	if _, err := SwapStaged(own(t, home)); err != nil {
		t.Fatal(err)
	}
	if to, err := RollBack(own(t, home), "1.0.2", "x"); err != nil || to != "1.0.3" || State(home).Current != "1.0.3" {
		t.Errorf("rolled back a version not on trial: %q, %v", to, err)
	}
	from, err := RollBack(own(t, home), "1.0.3", "jkd: exit\nstatus 2")
	if err != nil || from != "1.0.2" || bin() != "jk 1.0.2" {
		t.Fatalf("rollback: %q, %v; bin %q", from, err, bin())
	}
	if st := State(home); st.Current != "1.0.2" || st.Previous != "1.0.3" {
		t.Errorf("during the probe: %+v", st)
	}
	if len(Refused(home)) != 0 {
		t.Errorf("refused before the probe: %v", Refused(home))
	}
	if tr, ok := ReadTrial(home); !ok || tr.Kind != "probe" || tr.To != "1.0.3" || tr.From != "1.0.2" || tr.Why != "jkd: exit status 2" {
		t.Errorf("trial during the probe: %+v", tr)
	}
	if again, err := RollBack(own(t, home), "1.0.3", "y"); err != nil || again != "1.0.2" {
		t.Errorf("a second rollback: %q, %v", again, err)
	}
	// One sample refuses nothing: the version before passing puts 1.0.3 back for a second try,
	// which fails again: refused, with both failures.
	if err := ProbePassed(own(t, home), "1.0.2", "1.0.3"); err != nil {
		t.Fatal(err)
	}
	if st, tr := State(home), func() Trial { tr, _ := ReadTrial(home); return tr }(); st.Current != "1.0.3" || bin() != "jk 1.0.3" || tr.Kind != "retry" || len(Refused(home)) != 0 {
		t.Fatalf("after the probe passed: %+v, trial %+v, refused %v", st, tr, Refused(home))
	}
	if back, err := Retried(own(t, home), "1.0.3", "jkd: exit status 2"); err != nil || back != "1.0.2" || bin() != "jk 1.0.2" {
		t.Fatalf("the second try failed: %q, %v; bin %q", back, err, bin())
	}
	if rs := Refusals(home); len(rs) != 1 || rs[0].Version != "1.0.3" || rs[0].Why != "jkd: exit status 2; again: jkd: exit status 2" {
		t.Errorf("refusals after the second try failed: %+v", rs)
	}
	if st := State(home); st.Current != "1.0.2" || st.Previous != "" {
		t.Errorf("after the probe passed: %+v", st)
	}
	if _, ok := TakeRolledBack(own(t, home), "1.0.3"); ok {
		t.Error("the failed version took the rollback's record")
	}
	if tr, ok := TakeRolledBack(own(t, home), "1.0.2"); !ok || tr.To != "1.0.3" || tr.Why != "jkd: exit status 2; again: jkd: exit status 2" {
		t.Errorf("TakeRolledBack: %+v, %v", tr, ok)
	}
	// Staged again (a stale stage of a refused version) it is dropped, not swapped in.
	stage("1.0.3")
	if sw, err := SwapStaged(own(t, home)); err != nil || sw.To != "" || Staged(home) != "" {
		t.Errorf("a refused version swapped: %+v, %v", sw, err)
	}

	// The next one fails, and so does the version before: the machine's doing. Nothing refused;
	// the version before the trial stays current, and the new one waits a day before it is tried
	// again (a person's jk self update tries it now).
	stage("1.0.4")
	if _, err := SwapStaged(own(t, home)); err != nil {
		t.Fatal(err)
	}
	if _, err := RollBack(own(t, home), "1.0.4", "socket directory locked"); err != nil {
		t.Fatal(err)
	}
	why, err := ProbeFailed(own(t, home), "1.0.2", "1.0.4", "socket directory locked as well")
	if err != nil || why != "socket directory locked" {
		t.Fatalf("probe failed: %q, %v", why, err)
	}
	if st := State(home); st.Current != "1.0.2" || bin() != "jk 1.0.2" {
		t.Errorf("after both failed: %+v, bin %q", st, bin())
	}
	if _, ok := ReadTrial(home); ok || slices.Contains(Refused(home), "1.0.4") {
		t.Errorf("after both failed: a trial, or 1.0.4 refused (%v)", Refused(home))
	}
	now := time.Now()
	if !slices.Contains(Deferred(home, now), "1.0.4") || slices.Contains(Deferred(home, now.Add(25*time.Hour)), "1.0.4") {
		t.Errorf("1.0.4 is not deferred for a day: %+v", Deferrals(home))
	}
	if ds := Deferrals(home); len(ds) != 1 || !strings.Contains(ds[0].Why, "jk 1.0.2 too: socket directory locked as well") {
		t.Errorf("the deferral does not keep both failures: %+v", ds)
	}
	if ChooseTarget("1.0.2", "1.0.4", nil, append(Refused(home), Deferred(home, now)...)) != "" {
		t.Error("a deferred version chosen within its day")
	}
	if err := Unrefuse(own(t, home), "1.0.4"); err != nil || len(Deferrals(home)) != 0 {
		t.Errorf("a person's install of 1.0.4 did not end its deferral: %v %+v", err, Deferrals(home))
	}
}

// A warning is left once, never over a trial, and taken by its version only.
func TestWarnOnce(t *testing.T) {
	home := t.TempDir()
	installed(t, home, "1.0.0")
	if err := Warn(own(t, home), "1.0.0", "withdrawn,\n stays"); err != nil {
		t.Fatal(err)
	}
	if _, ok := TakeWarning(own(t, home), "0.9.0"); ok {
		t.Error("another version took the warning")
	}
	if w, ok := TakeWarning(own(t, home), "1.0.0"); !ok || w != "withdrawn, stays" {
		t.Errorf("TakeWarning: %q, %v", w, ok)
	}
	if err := Warn(own(t, home), "1.0.0", "withdrawn, stays"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ReadTrial(home); ok {
		t.Error("the same warning left twice")
	}
}

func TestEligible(t *testing.T) {
	home := t.TempDir()
	installed(t, home, "1.0.0")
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	keys := Keys{k.Public().(ed25519.PublicKey)}
	exe := filepath.Join(home, "bin", exeName("jk"))
	for _, tc := range []struct {
		name, version, exe string
		keys               Keys
		want               string
	}{
		{"the home's installed jk", "1.0.0", exe, keys, ""},
		{"a development build", "0.0.0-dev", exe, keys, "development"},
		{"no key", "1.0.0", exe, nil, "no trusted"},
		{"another version", "1.0.1", exe, keys, "not the version"},
		{"another place", "1.0.0", filepath.Join(t.TempDir(), "bin", "jk"), keys, "not run from"},
	} {
		if got := Eligible(home, tc.version, tc.exe, tc.keys); tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("%s: Eligible = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestLastCheckRecord(t *testing.T) {
	home := t.TempDir()
	now := time.Unix(1000, 0)
	if r := LastCheck(home, now); !r.At.IsZero() {
		t.Fatalf("no check yet: %+v", r)
	}
	RecordCheck(own(t, home), time.Unix(100, 0), nil)
	if r := LastCheck(home, now); r.At.Unix() != 100 || !r.OK {
		t.Errorf("ok: %+v", r)
	}
	RecordCheck(own(t, home), time.Unix(200, 0), errors.New("dial tcp:\n refused"))
	if r := LastCheck(home, now); r.At.Unix() != 200 || r.OK || r.Why != "dial tcp: refused" {
		t.Errorf("failed: %+v", r)
	}
	// Recorded while the clock ran ahead: no check.
	RecordCheck(own(t, home), time.Unix(5000, 0), nil)
	if r := LastCheck(home, now); !r.At.IsZero() {
		t.Errorf("a check from the future: %+v", r)
	}
}

// BenchmarkReadTrial is the cost every invocation of jk pays for the background update: one read
// of a file that is absent but for the first invocations after a swap.
func BenchmarkReadTrial(b *testing.B) {
	home := b.TempDir()
	for b.Loop() {
		if _, ok := ReadTrial(home); ok {
			b.Fatal("a trial")
		}
	}
}
