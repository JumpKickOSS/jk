package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// Updates without asking (docs/design/release.md): the daemon of an installer's home checks the
// signed LATEST and release index, stages the newest release and swaps it in when no job runs; the
// next invocation runs it, says so once, and proves it reaches its daemon, or rolls it back.

// updateHome is a home the shared release's installer put version v in (LATEST naming it), served
// by a site of its own: the env, the jk, the site's directory, the variables every run takes and
// those the installer takes (its site and key). The home's config.toml names the site and the key
// ([release] site, trusted-keys): the background update reads them nowhere else.
type updateHome struct {
	e           *env
	jk          string
	site        string
	url         string
	vars        []string
	installVars []string
	rel         *releaseSite
	extraConfig string
	// archives counts the release archives the site served since the install (selectHome's).
	archives *atomic.Int32
}

func newUpdateHome(t *testing.T, v string) *updateHome {
	t.Helper()
	tool := "sh"
	if runtime.GOOS == "windows" {
		tool = "powershell"
	}
	if _, err := exec.LookPath(tool); err != nil {
		t.Skip("no " + tool)
	}
	e := newEnv(t) // first: the shared release is built inside the test's slot
	rel := sharedRelease(t)
	site := rel.site(t, append(slices.Clone(releaseVersions), badRelease)...)
	rel.latest(t, site, v, 0)
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	t.Cleanup(srv.Close)
	h := &updateHome{e: e, jk: filepath.Join(e.home, "bin", exe("jk")), site: site, rel: rel, url: srv.URL,
		vars: []string{"JKD_UPDATE_EVERY=200ms"}}
	h.installVars = []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key, "JKD_UPDATE_EVERY=200ms"}
	h.config(t, "")
	root, _ := repoRoot()
	var r result
	if runtime.GOOS == "windows" {
		r = e.run(t.TempDir(), h.installVars, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(root, "install.ps1"))
	} else {
		r = e.run(t.TempDir(), h.installVars, "sh", filepath.Join(root, "install.sh"))
	}
	if r.code != 0 {
		t.Fatalf("installer: %s", r)
	}
	if st := release.State(e.home); st.Current != v {
		t.Fatalf("installed %+v, want %s", st, v)
	}
	// A test release outside its test (no JK_E2E_TMP naming the test's directory) refuses to run,
	// before it reads or writes a home.
	if r := e.run(t.TempDir(), []string{"JK_E2E_TMP="}, filepath.Join(e.home, "bin", exe("jkx")), "--version"); r.code != 2 || !strings.Contains(r.stderr, "refusing to run") {
		t.Fatalf("a test release run outside its test: %s", r)
	}
	return h
}

// config writes the home's config.toml: the release site and key, then extra.
func (h *updateHome) config(t *testing.T, extra string) {
	t.Helper()
	h.extraConfig = extra
	if err := os.MkdirAll(h.e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(h.e.home, "config.toml"), "[release]\nsite = \""+h.url+"\"\ntrusted-keys = [\""+h.rel.key+"\"]\n\n"+extra)
}

// setSite serves the home from url (in its config and the installer's variables): the background
// update reads its site and keys only from the home's config.
func (h *updateHome) setSite(t *testing.T, url string) {
	t.Helper()
	h.url = url
	for _, vars := range [][]string{h.installVars} {
		for i, kv := range vars {
			if strings.HasPrefix(kv, "JK_RELEASES_URL=") {
				vars[i] = "JK_RELEASES_URL=" + url
			}
		}
	}
	h.config(t, h.extraConfig)
}

// waitStaged waits for the daemon to stage v.
func (h *updateHome) waitStaged(t *testing.T, v string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if release.Staged(h.e.home) == v {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s not staged (staged %q, current %+v)", v, release.Staged(h.e.home), release.State(h.e.home))
}

func (h *updateHome) run(t *testing.T, dir string, extra []string, args ...string) result {
	t.Helper()
	return h.e.run(dir, append(slices.Clone(h.vars), extra...), h.jk, args...)
}

// waitCurrent waits for the home's current version to be v, the activation that made it so done
// (its intent, versions/activating, gone: the trial is written after current).
func (h *updateHome) waitCurrent(t *testing.T, v string) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if release.State(h.e.home).Current == v && release.Staged(h.e.home) == "" && !fileExists(filepath.Join(h.e.home, "versions", "activating")) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	log, _ := os.ReadFile(transport.Paths(h.e.home).Log)
	t.Fatalf("the home is on %+v (staged %q), not %s; last check %+v; the daemon's log:\n%s", release.State(h.e.home), release.Staged(h.e.home), v,
		release.LastCheck(h.e.home, time.Now()), logTail(string(log), 40))
}

func logTail(s string, n int) string {
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// TestBackgroundUpdate: with the off switch on, the daemon fetches nothing; with it off, a newer
// LATEST is fetched, verified, staged and swapped in by the daemon while no job runs, the next
// invocation is the new version, its first console says `jk 2.0.1 (was 2.0.0)` once (a
// self-updated record under -O jsonl at the next update), and its first dial ends the trial.
func TestBackgroundUpdate(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	h.rel.latest(t, h.site, "2.0.1", 0)
	dir := fixture(t, "duo")

	// The off switch: the environment, then the home's config.
	if r := h.run(t, dir, []string{"JK_AUTO_UPDATE=0"}, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	time.Sleep(1500 * time.Millisecond)
	if dirExists(filepath.Join(h.e.home, "versions", "2.0.1")) || release.Staged(h.e.home) != "" || !release.LastCheck(h.e.home, time.Now()).At.IsZero() {
		t.Fatalf("JK_AUTO_UPDATE=0 fetched an update (last check %+v)", release.LastCheck(h.e.home, time.Now()))
	}
	if r := h.run(t, dir, nil, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
	h.config(t, "[config]\nauto-update = false\n")
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	time.Sleep(1500 * time.Millisecond)
	if dirExists(filepath.Join(h.e.home, "versions", "2.0.1")) {
		t.Fatal("[config] auto-update = false fetched an update")
	}
	if log, _ := os.ReadFile(transport.Paths(h.e.home).Log); !strings.Contains(string(log), "auto-update is off") {
		t.Errorf("the daemon's log does not say why it does not update:\n%s", logTail(string(log), 20))
	}
	// CI=true holds it too: a CI never moves the home (it runs the release its project's form chooses).
	// The daemon the config held is stopped before the config is cleared: it reads the config
	// again at every check, and one between the two would fetch.
	if r := h.run(t, dir, nil, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
	h.config(t, "")
	if r := h.run(t, dir, []string{"CI=true"}, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	time.Sleep(1500 * time.Millisecond)
	if dirExists(filepath.Join(h.e.home, "versions", "2.0.1")) {
		t.Fatal("CI=true fetched an update")
	}
	if r := h.run(t, dir, nil, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}

	// Any client's switch holds it while that client is connected, whoever started the daemon:
	// the daemon is started off by the home's config, a client from another shell connects with
	// JK_AUTO_UPDATE=0, and the config is turned on again (re-read at each check).
	h.config(t, "[config]\nauto-update = false\n")
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	holder, _, err := transport.Dial(ctx, transport.DialOptions{Home: h.e.home, Purpose: protocol.PurposeConnect, Version: "2.0.0", UpdatesOff: "JK_AUTO_UPDATE=0"})
	if err != nil {
		t.Fatal(err)
	}
	h.config(t, "")
	time.Sleep(1500 * time.Millisecond)
	if dirExists(filepath.Join(h.e.home, "versions", "2.0.1")) {
		t.Fatal("a connected client's JK_AUTO_UPDATE=0 did not hold the update")
	}
	if r := h.run(t, dir, nil, "self", "status", "--no-ansi"); !strings.Contains(r.stdout, "auto-update off (a connected client has JK_AUTO_UPDATE=0)") {
		t.Errorf("jk self status does not say a client holds the update off: %s", r)
	}
	// When it disconnects, the daemon goes back to its own setting (on).
	holder.Close()

	// On: the running daemon (the switch is read at each check) stages 2.0.1 and swaps it in.
	h.waitCurrent(t, "2.0.1")
	if tr, ok := release.ReadTrial(h.e.home); !ok || tr.To != "2.0.1" || tr.From != "2.0.0" {
		t.Fatalf("no trial after the swap: %+v", tr)
	}
	if r := h.run(t, dir, nil, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Fatalf("the next invocation: %s", r)
	}
	if said := saidOnce(t, h, dir, "jk 2.0.1 (was 2.0.0)"); said != "" {
		t.Fatalf("the builds of 2.0.1 should say once that jk was updated: %s", said)
	}
	if _, ok := release.ReadTrial(h.e.home); ok {
		t.Error("the trial did not end with the first dial")
	}
	if r := h.run(t, dir, nil, "--version", "-v"); !strings.Contains(r.stdout, "daemon  2.0.1") {
		t.Errorf("the daemon is not 2.0.1's: %s", r)
	}

	// The next release: the notice under -O jsonl is a record.
	h.rel.latest(t, h.site, "2.0.2", 0)
	h.waitCurrent(t, "2.0.2")
	if said := saidOnce(t, h, dir, `"type":"self-updated","from":"2.0.1","to":"2.0.2"`, "build", "-S", "-O", "jsonl"); said != "" {
		t.Fatalf("-O jsonl after the update to 2.0.2 should carry one self-updated record: %s", said)
	}
	if st := release.State(h.e.home); st.Previous != "2.0.1" {
		t.Errorf("the rollback target after the update: %+v", st)
	}
	if r := h.run(t, dir, nil, "self", "status", "-O", "jsonl"); !strings.Contains(r.stdout, `"rollback":"2.0.1"`) {
		t.Errorf("self status does not offer the rollback to 2.0.1: %s", r)
	}
	// A rollback target whose signed sums are gone would be refused: status does not offer it.
	if err := os.Remove(filepath.Join(h.e.home, "versions", "2.0.1", "SHA256SUMS.sig")); err != nil {
		t.Fatal(err)
	}
	r := h.run(t, dir, nil, "self", "status", "-O", "jsonl")
	if !strings.Contains(r.stdout, `"rollback":""`) || !strings.Contains(r.stdout, `"rollbackRefused":"`) {
		t.Errorf("self status offers a rollback that would be refused: %s", r)
	}
	if r := h.run(t, dir, nil, "self", "status"); !strings.Contains(r.stdout, "none (jk 2.0.1 would be refused") {
		t.Errorf("self status (person): %s", r)
	}
}

// TestBackgroundUpdateRollback: a version swapped in whose daemon does not start (a release built
// to refuse) is rolled back by its first dial; the version before runs the command again and,
// reaching its own daemon, refuses it (with why) and says so once; it is not staged again.
func TestBackgroundUpdateRollback(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	dir := fixture(t, "duo")
	h.rel.latest(t, h.site, badRelease, 0)
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	h.waitCurrent(t, badRelease)
	r := h.run(t, dir, nil, "build", "-S")
	if st := release.State(h.e.home); st.Current != "2.0.0" {
		t.Fatalf("not rolled back: %+v\n%s", st, r)
	}
	if r.code != 0 {
		t.Fatalf("the command did not run again with 2.0.0: %s", r)
	}
	rs := release.Refusals(h.e.home)
	if len(rs) != 1 || rs[0].Version != badRelease || !strings.Contains(rs[0].Why, "jkd") || rs[0].At.IsZero() {
		t.Fatalf("%s not refused with why: %+v", badRelease, rs)
	}
	// Said once, by this run or the next.
	said := r.stderr + r.stdout
	r2 := h.run(t, dir, nil, "build", "-S")
	said += r2.stderr + r2.stdout
	if r2.code != 0 || strings.Count(said, "jk "+badRelease+" could not reach its daemon") != 1 {
		t.Errorf("the refusal was not said once: %s\n%s", r, r2)
	}
	if r := h.run(t, dir, nil, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.0" {
		t.Fatalf("after the rollback: %s", r)
	}
	if r := h.run(t, dir, nil, "self", "status", "--no-ansi"); !strings.Contains(r.stdout, badRelease+" since") {
		t.Errorf("jk self status does not say why %s is refused: %s", badRelease, r)
	}
	// Never staged again: checks pass and 2.0.1 stays refused.
	time.Sleep(1500 * time.Millisecond)
	if s := release.Staged(h.e.home); s != "" || release.State(h.e.home).Current != "2.0.0" {
		t.Fatalf("a refused version came back: staged %q, %+v", s, release.State(h.e.home))
	}
	if c := release.LastCheck(h.e.home, time.Now()); c.At.IsZero() {
		t.Error("no check after the rollback")
	}
}

// saidOnce runs jk args (build -S when none) until a run says line (at most five: an invocation
// that finds the activation lock busy leaves it for the next), then two more, which must not; ""
// when it was so, else what the runs said.
func saidOnce(t *testing.T, h *updateHome, dir, line string, args ...string) string {
	t.Helper()
	if len(args) == 0 {
		args = []string{"build", "-S"}
	}
	said := ""
	run := func() bool {
		r := h.run(t, dir, nil, args...)
		if r.code != 0 {
			t.Fatalf("jk %s: %s", strings.Join(args, " "), r)
		}
		said += r.stdout + r.stderr
		return strings.Contains(r.stdout+r.stderr, line)
	}
	found := false
	for i := 0; i < 5 && !found; i++ {
		found = run()
	}
	for range 2 {
		run()
	}
	if !found || strings.Count(said, line) != 1 {
		return strconv.Quote(said)
	}
	return ""
}

// TestBackgroundUpdateWithdrawal: a signed release index that withdraws the running release moves
// the home to the successor it names, older or not; a replayed (older) index changes nothing.
func TestBackgroundUpdateWithdrawal(t *testing.T) {
	h := newUpdateHome(t, "2.0.2")
	dir := fixture(t, "duo")
	// The index names 2.0.1 and 2.0.2 as releases of this form, as sign.sh leaves it after each.
	ix := func(issued time.Time, w ...release.Withdrawal) {
		t.Helper()
		var x *release.Index
		var err error
		digest := func() string {
			if x == nil {
				return ""
			}
			return release.IndexDigest(x.Bytes())
		}
		for i, v := range []string{"2.0.1", "2.0.2"} {
			if x, err = dist.UpdateIndex(x, digest(), dist.IndexChange{Version: v, Form: release.Form, ReadsSince: release.ReadsSince}, issued.Add(time.Duration(i-3)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		if x, err = dist.UpdateIndex(x, digest(), dist.IndexChange{Withdraw: w}, issued); err != nil {
			t.Fatal(err)
		}
		if err := dist.WriteIndex(h.site, x, h.rel.priv); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	ix(now.Add(-2 * time.Hour))
	if r := h.run(t, dir, nil, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	deadline := time.Now().Add(30 * time.Second)
	for release.KeptIndex(h.e.home) == nil && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if release.KeptIndex(h.e.home) == nil {
		t.Fatal("the daemon did not keep the release index")
	}
	// A replay of an older index withdrawing 2.0.2 is refused: nothing moves.
	ix(now.Add(-3*time.Hour), release.Withdrawal{Version: "2.0.2", Successor: "2.0.1"})
	time.Sleep(1500 * time.Millisecond)
	if st := release.State(h.e.home); st.Current != "2.0.2" || release.Staged(h.e.home) != "" {
		t.Fatalf("a replayed index moved the home: %+v", st)
	}
	// A withdrawal onto a successor of another form (an index only a hand could write: index.sh
	// refuses it): the home stays, and the person is told once.
	other, err := release.ParseIndex([]byte("issued " + strconv.FormatInt(now.Add(-time.Hour).Unix(), 10) + "\n" +
		"form " + strconv.Itoa(release.Form) + " 2.0.2 live\nform " + strconv.Itoa(release.Form+1) + " 2.0.1 live\n" +
		"release 2.0.1 " + strconv.Itoa(release.Form+1) + " 0\nrelease 2.0.2 " + strconv.Itoa(release.Form) + " 0\nwithdrawn 2.0.2 2.0.1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := dist.WriteIndex(h.site, other, h.rel.priv); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for kept := release.KeptIndex(h.e.home); (kept == nil || !kept.Issued.Equal(other.Issued)) && time.Now().Before(deadline); kept = release.KeptIndex(h.e.home) {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	if st := release.State(h.e.home); st.Current != "2.0.2" || release.Staged(h.e.home) != "" {
		t.Fatalf("a withdrawal onto another form moved the home: %+v", st)
	}
	if said := saidOnce(t, h, dir, "jk 2.0.2 is withdrawn"); said != "" {
		t.Errorf("the withdrawal it cannot follow was not said once: %s", said)
	}
	// The withdrawal, signed now: 2.0.2's users move to 2.0.1.
	ix(time.Now().Add(time.Second), release.Withdrawal{Version: "2.0.2", Successor: "2.0.1"})
	h.waitCurrent(t, "2.0.1")
	if said := saidOnce(t, h, dir, "jk 2.0.1 (was 2.0.2)"); said != "" {
		notice, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "notice"))
		trial, _ := os.ReadFile(filepath.Join(h.e.home, "versions", "trial"))
		t.Fatalf("after the withdrawal, the update was not said once: %s\nnotice %q, trial %q", said, notice, trial)
	}
	// LATEST still names the withdrawn 2.0.2: it is no target.
	time.Sleep(1500 * time.Millisecond)
	if st := release.State(h.e.home); st.Current != "2.0.1" || release.Staged(h.e.home) != "" {
		t.Fatalf("the withdrawn release came back: %+v", st)
	}
}

// TestInstalledVersionsCleanup: jk self status lists each installed version, its form and why it is
// kept; jk cache clean deletes a version a newer one of its form has superseded by running, and
// never the current version or the rollback target.
func TestInstalledVersionsCleanup(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	// The daemon does the same cleanup once idle: held off, or a slow machine finds 2.0.0 gone.
	h.vars = append(h.vars, "JKD_MAINTAIN_AFTER=1h")
	dir := fixture(t, "duo")
	for _, v := range []string{"", "2.0.1", "2.0.2"} {
		if v != "" {
			if r := h.run(t, dir, nil, "self", "update", v); r.code != 0 {
				t.Fatalf("self update %s: %s", v, r)
			}
		}
		if r := h.run(t, dir, nil, "build", "-S"); r.code != 0 { // a daemon of the version runs
			t.Fatalf("build: %s", r)
		}
	}
	r := h.run(t, dir, nil, "self", "status", "--no-ansi")
	if r.code != 0 || !strings.Contains(r.stdout, "2.0.2      form "+strconv.Itoa(release.Form)+"  current") ||
		!strings.Contains(r.stdout, "2.0.1      form "+strconv.Itoa(release.Form)+"  rollback target") || !strings.Contains(r.stdout, "removed at the next cleanup: superseded by 2.0.1") {
		t.Fatalf("jk self status: %s", r)
	}
	if r := h.run(t, dir, nil, "self", "status", "-O", "jsonl"); r.code != 0 || r.stderr != "" ||
		!strings.Contains(r.stdout, `"versions":[{"version":"2.0.0","form":`+strconv.Itoa(release.Form)) || !strings.Contains(r.stdout, `"keep":"current"`) {
		t.Fatalf("jk self status -O jsonl: %s", r)
	}
	if r := h.run(t, dir, nil, "cache", "clean", "--dry-run"); r.code != 0 || !strings.Contains(r.stdout, "Would remove jk 2.0.0") ||
		!dirExists(filepath.Join(h.e.home, "versions", "2.0.0")) {
		t.Fatalf("jk cache clean --dry-run: %s", r)
	}
	r = h.run(t, dir, nil, "cache", "clean")
	if r.code != 0 || !strings.Contains(r.stdout, "Removed jk 2.0.0 (superseded by 2.0.1") {
		t.Fatalf("jk cache clean: %s", r)
	}
	for v, kept := range map[string]bool{"2.0.0": false, "2.0.1": true, "2.0.2": true} {
		if dirExists(filepath.Join(h.e.home, "versions", v)) != kept {
			t.Errorf("version %s kept %v, want %v", v, !kept, kept)
		}
	}
	if r := h.run(t, dir, nil, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.2" {
		t.Fatalf("after the cleanup: %s", r)
	}
	// A rollback leaves 2.0.2 on purpose: refused for the background update.
	if r := h.run(t, dir, nil, "self", "rollback"); r.code != 0 || !slices.Contains(release.Refused(h.e.home), "2.0.2") {
		t.Fatalf("self rollback: %s (refused %v)", r, release.Refused(h.e.home))
	}
}
