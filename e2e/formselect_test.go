package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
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
	"jumpkick.build/jk/internal/workspace"
)

// In CI the project chooses the jk (docs/design/project-form.md): a jk installed in its home that
// does not read the project's form as it is runs, side by side, the newest release that does, by
// the signed release index; the home's current version stays, and no tracked file is written.

// selectRelease is 2.2.0 of the shared release's packs, of the next form and reading only it (so
// form-1 projects are no longer read as they are), built once per test binary.
var (
	selectReleaseOnce sync.Once
	selectReleaseDir  string
	selectReleaseErr  error
)

// selectVersion is the release of the next form the selection tests serve.
const selectVersion = "2.2.0"

// selectOptions shape the site of a selection test: the index's withdrawals and defunct forms.
type selectOptions struct {
	withdraw []release.Withdrawal
	defunct  map[int]time.Time
}

// selectHome is a home the installer put current in (2.0.2, of this form, or 2.2.0, of the next
// form reading only it), served by a site of 2.0.0, 2.0.1, 2.0.2 and 2.2.0 whose signed index names
// each release's range; every request to the site is counted.
func selectHome(t *testing.T, current string, o selectOptions) (*updateHome, *atomic.Int32) {
	t.Helper()
	tool := "sh"
	if runtime.GOOS == "windows" {
		tool = "powershell"
	}
	if _, err := exec.LookPath(tool); err != nil {
		t.Skip("no " + tool)
	}
	e := newEnv(t)
	rel := sharedRelease(t)
	next := release.Form + 1
	selectReleaseOnce.Do(func() {
		root, err := repoRoot()
		if err != nil {
			selectReleaseErr = err
			return
		}
		selectReleaseDir = filepath.Join(bin, "release", "select-site")
		packs := filepath.Join(bin, "release", "packs")
		if _, err := dist.Build(context.Background(), dist.Options{Root: root, Version: selectVersion, Out: selectReleaseDir,
			Platforms: [][2]string{{runtime.GOOS, runtime.GOARCH}}, Packs: []string{filepath.Join(packs, "fake"), filepath.Join(packs, "fakep")},
			AllowDirty: true, Epoch: time.Unix(1795000000, 0), Tags: []string{"jke2e"}, Overlay: formOverlay(t, next, next), Form: next}); err != nil {
			selectReleaseErr = err
			return
		}
		selectReleaseErr = dist.Sign(selectReleaseDir, selectVersion, rel.priv, false, time.Time{})
	})
	if selectReleaseErr != nil {
		t.Fatalf("the release of the next form: %v", selectReleaseErr)
	}
	unpacked := t.TempDir()
	if err := release.UnpackFile(filepath.Join(selectReleaseDir, selectVersion, release.ArchiveName(selectVersion, runtime.GOOS, runtime.GOARCH)), unpacked); err != nil {
		t.Fatalf("unpacking %s: %v", selectVersion, err)
	}
	if got := builtForm(t, filepath.Join(unpacked, "bin", exe("jk"))); got != next {
		t.Fatalf("%s, built of form %d, reads form %d: its overlay replaced nothing", selectVersion, next, got)
	}
	site := rel.site(t, releaseVersions...)
	copyTree(t, filepath.Join(selectReleaseDir, selectVersion), filepath.Join(site, selectVersion))
	if current == selectVersion {
		if err := dist.Sign(site, selectVersion, rel.priv, true, time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
	} else {
		rel.latest(t, site, current, 0)
	}
	now := time.Now()
	var ix *release.Index
	var err error
	changes := []dist.IndexChange{}
	for _, v := range releaseVersions {
		changes = append(changes, dist.IndexChange{Version: v, Form: release.Form, ReadsSince: release.ReadsSince})
	}
	changes = append(changes, dist.IndexChange{Version: selectVersion, Form: next, ReadsSince: next})
	if len(o.withdraw) > 0 || len(o.defunct) > 0 {
		changes = append(changes, dist.IndexChange{Withdraw: o.withdraw, Defunct: o.defunct})
	}
	for i, ch := range changes {
		prev := ""
		if ix != nil {
			prev = release.IndexDigest(ix.Bytes())
		}
		if ix, err = dist.UpdateIndex(ix, prev, ch, now.Add(time.Duration(i-len(changes)-1)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if err := dist.WriteIndex(site, ix, rel.priv); err != nil {
		t.Fatal(err)
	}
	var asked, archives atomic.Int32
	files := http.FileServer(http.Dir(site))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if strings.HasSuffix(r.URL.Path, ".tar.gz") || strings.HasSuffix(r.URL.Path, ".zip") {
			archives.Add(1)
		}
		files.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h := &updateHome{e: e, jk: filepath.Join(e.home, "bin", exe("jk")), site: site, rel: rel, url: srv.URL}
	h.installVars = []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key}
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
	if st := release.State(e.home); st.Current != current {
		t.Fatalf("installed %+v, want %s", st, current)
	}
	asked.Store(0)
	archives.Store(0)
	h.archives = &archives
	return h, &asked
}

// selectProject is the duo fixture with its lock at form, committed in a git repository.
func selectProject(t *testing.T, git string, form int) string {
	t.Helper()
	dir := formProjectAt(t, form)
	formGit(t, git, dir, "init", "-q")
	formGit(t, git, dir, "add", "-A")
	formGit(t, git, dir, "commit", "-q", "-m", "fixture")
	return dir
}

// ci runs the home's jk in dir as a CI does.
func (h *updateHome) ci(dir string, extra []string, args ...string) result {
	return h.e.run(dir, append([]string{"CI=true"}, extra...), h.jk, args...)
}

// strangerSite is a release site of its own key that counts its requests: what JK_RELEASES_URL
// and JK_RELEASE_KEYS name in a CI's environment, which the selection never reads.
func strangerSite(t *testing.T) (vars []string, asked *atomic.Int32) {
	t.Helper()
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	asked = &atomic.Int32{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { asked.Add(1); http.NotFound(w, r) }))
	t.Cleanup(srv.Close)
	return []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(pub)}, asked
}

// TestCIRunsTheReleaseOfAnOlderForm: 2.2.0 (the next form, reading only it) in a CI job of a form-1
// project runs 2.0.2, the newest release that reads form 1, fetched beside it: the build passes,
// one notice says which jk ran, the home stays on 2.2.0, and git status is clean. The next run
// takes the installed 2.0.2 without a request; -O jsonl carries the notice as a record and keeps
// stderr empty; JK_RELEASES_URL and JK_RELEASE_KEYS are never read; jk self status says why 2.0.2
// is kept. Off CI, 2.2.0 runs the build itself and brings the lock to its form, as before.
func TestCIRunsTheReleaseOfAnOlderForm(t *testing.T) {
	git := gitOrSkip(t)
	h, asked := selectHome(t, selectVersion, selectOptions{})
	dir := selectProject(t, git, release.Form)
	stranger, strangerAsked := strangerSite(t)
	notice := "jk 2.0.2 runs this project (form " + strconv.Itoa(release.Form) + "); installed " + selectVersion

	r := h.ci(dir, stranger, "build")
	if r.code != 0 {
		t.Fatalf("a CI build of form %d with jk %s: %s", release.Form, selectVersion, r)
	}
	if n := strings.Count(r.stderr, notice); n != 1 || strings.Contains(r.stdout, notice) {
		t.Errorf("%q said %d times on stderr (want once), or on stdout: %s", notice, n, r)
	}
	if st := release.State(h.e.home); st.Current != selectVersion || st.Previous != "" || release.Staged(h.e.home) != "" {
		t.Fatalf("the home moved: %+v, staged %q", st, release.Staged(h.e.home))
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("the CI build wrote tracked files:\n%s", st)
	}
	if asked.Load() == 0 || strangerAsked.Load() != 0 {
		t.Fatalf("the home's site was asked %d times, the environment's %d", asked.Load(), strangerAsked.Load())
	}
	chosen := filepath.Join(h.e.home, "versions", "2.0.2", "bin", exe("jk"))
	if got := builtForm(t, chosen); got != release.Form {
		t.Fatalf("the jk chosen for form %d reads form %d", release.Form, got)
	}

	// Again: the install and the kept index answer, nothing is asked; the notice says when the
	// withdrawals it went by were checked.
	n := asked.Load()
	r = h.ci(dir, nil, "build")
	if r.code != 0 || strings.Count(r.stderr, notice+"; withdrawals last checked 2") != 1 || asked.Load() != n {
		t.Fatalf("the second CI build (%d requests): %s", asked.Load()-n, r)
	}
	r = h.ci(dir, nil, "-O", "jsonl", "build")
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("a CI build under -O jsonl: %s", r)
	}
	said, chose := false, false
	for _, ev := range events(t, r.stdout) {
		if m, _ := jobj(ev["diagnostic"])["message"].(string); ev["type"] == "diagnostic" && strings.HasPrefix(m, notice+"; withdrawals last checked 2") {
			said = true
		}
		if last, _ := ev["withdrawalsLastChecked"].(string); ev["type"] == "form-release" && ev["version"] == "2.0.2" && ev["installed"] == selectVersion &&
			ev["fetched"] == false && ev["withdrawalsCheckedNow"] == false && last != "" {
			chose = true
		}
	}
	if !said || !chose {
		t.Errorf("-O jsonl carries no record of the notice (%v) or of the release chosen (%v):\n%s", said, chose, r.stdout)
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("a CI build wrote tracked files:\n%s", st)
	}

	// jk self status lists 2.0.2 with its form and why it stays once its daemon is gone ("running"
	// while it lives).
	if r := h.e.run(dir, nil, h.jk, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
	r = h.e.run(dir, nil, h.jk, "-O", "jsonl", "self", "status")
	kept := ""
	for _, ev := range events(t, r.stdout) {
		if ev["type"] != "self" {
			continue
		}
		vs, _ := ev["versions"].([]any)
		for _, v := range vs {
			if m, _ := v.(map[string]any); m["version"] == "2.0.2" {
				kept, _ = m["keep"].(string)
				if f, _ := m["form"].(float64); int(f) != release.Form {
					t.Errorf("2.0.2 listed of form %v", m["form"])
				}
			}
		}
	}
	if !strings.HasPrefix(kept, "selected ") {
		t.Errorf("jk self status keeps 2.0.2 for %q, want \"selected <date>\":\n%s", kept, r.stdout)
	}

	// Off CI: 2.2.0 itself, which resolves the lock anew at its form (today's behaviour).
	r = h.e.run(dir, nil, h.jk, "build")
	if r.code != 0 || strings.Contains(r.stderr, "runs this project") {
		t.Fatalf("a build off CI: %s", r)
	}
	if form, _, _ := workspace.ReadForm(filepath.Join(dir, workspace.LockName)); form != release.Form+1 {
		t.Errorf("off CI the lock is at form %d, want %d", form, release.Form+1)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}

// TestLockVerbsWriteWithUpdatesOff: with updates off, an installed jk (2.2.0, the next form, reading
// only it) runs jk lock and jk update itself in a project of an older form and brings the lock to its
// own, whether a release that reads the old one is installed beside it or not; a build goes to that
// release, or refuses naming it. On a CI jk lock is that release's, the off switch set too or not.
func TestLockVerbsWriteWithUpdatesOff(t *testing.T) {
	git := gitOrSkip(t)
	h, asked := selectHome(t, selectVersion, selectOptions{})
	off := []string{"JK_AUTO_UPDATE=0"}
	ran := "jk 2.0.2 runs this project"
	formOf := func(dir string) int {
		form, _, _ := workspace.ReadForm(filepath.Join(dir, workspace.LockName))
		return form
	}
	writes := func(when string) {
		for _, verb := range []string{"lock", "update"} {
			dir := selectProject(t, git, release.Form)
			n := asked.Load()
			r := h.e.run(dir, off, h.jk, verb)
			if r.code != 0 || strings.Contains(r.stderr, ran) || formOf(dir) != release.Form+1 {
				t.Errorf("%s, jk %s with updates off: the lock is at form %d, want %d: %s", when, verb, formOf(dir), release.Form+1, r)
			}
			if asked.Load() != n {
				t.Errorf("%s, jk %s with updates off asked the site", when, verb)
			}
		}
	}

	writes("no other release installed")
	dir := selectProject(t, git, release.Form)
	if r := h.e.run(dir, off, h.jk, "build"); r.code == 0 || formOf(dir) != release.Form {
		t.Errorf("a build with updates off and no release that reads the form: %s", r)
	}

	if r := h.ci(dir, nil, "lock"); r.code != 0 || strings.Count(r.stderr, ran) != 1 || formOf(dir) != release.Form {
		t.Errorf("jk lock on a CI is the chosen release's: form %d: %s", formOf(dir), r)
	}
	if !fileExists(filepath.Join(h.e.home, "versions", "2.0.2", "bin", exe("jk"))) {
		t.Fatal("2.0.2 is not installed beside " + selectVersion)
	}
	if r := h.ci(dir, off, "lock"); r.code != 0 || strings.Count(r.stderr, ran) != 1 || formOf(dir) != release.Form {
		t.Errorf("jk lock on a CI with updates off is the chosen release's: form %d: %s", formOf(dir), r)
	}

	writes("2.0.2 installed")
	if r := h.e.run(dir, off, h.jk, "build"); r.code != 0 || strings.Count(r.stderr, ran) != 1 || formOf(dir) != release.Form {
		t.Errorf("a build with updates off is the installed release's that reads the form: %s", r)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}

// TestCIRunsTheReleaseOfANewerForm: 2.0.2 (this form) in a CI job of a project of the next form
// runs 2.2.0 beside it; the home stays on 2.0.2 and nothing tracked is written.
func TestCIRunsTheReleaseOfANewerForm(t *testing.T) {
	git := gitOrSkip(t)
	h, _ := selectHome(t, "2.0.2", selectOptions{})
	next := release.Form + 1
	dir := selectProject(t, git, next)
	r := h.ci(dir, nil, "build")
	notice := "jk " + selectVersion + " runs this project (form " + strconv.Itoa(next) + "); installed 2.0.2"
	if r.code != 0 || strings.Count(r.stderr, notice) != 1 {
		t.Fatalf("a CI build of form %d with jk 2.0.2: %s", next, r)
	}
	if st := release.State(h.e.home); st.Current != "2.0.2" || release.Staged(h.e.home) != "" {
		t.Fatalf("the home moved: %+v", st)
	}
	if !fileExists(filepath.Join(h.e.home, "versions", selectVersion, "bin", exe("jk"))) {
		t.Errorf("%s is not installed beside 2.0.2", selectVersion)
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("the CI build wrote tracked files:\n%s", st)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}

// TestCISelectionFollowsAWithdrawal: a withdrawn release's successor of the same form runs in its
// place, and with the off switch the installed one runs with no request.
func TestCISelectionFollowsAWithdrawal(t *testing.T) {
	git := gitOrSkip(t)
	h, asked := selectHome(t, selectVersion, selectOptions{withdraw: []release.Withdrawal{{Version: "2.0.2", Successor: "2.0.1"}}})
	dir := selectProject(t, git, release.Form)
	r := h.ci(dir, nil, "build")
	if r.code != 0 || !strings.Contains(r.stderr, "jk 2.0.1 runs this project") {
		t.Fatalf("2.0.2 withdrawn for 2.0.1: %s", r)
	}
	if fileExists(filepath.Join(h.e.home, "versions", "2.0.2")) {
		t.Errorf("the withdrawn 2.0.2 was fetched")
	}
	// No check in this run (the off switch; a repository's own [config] offline): the notice says
	// when the withdrawals it went by were checked.
	n := asked.Load()
	r = h.ci(dir, []string{"JK_AUTO_UPDATE=0"}, "build")
	if r.code != 0 || !strings.Contains(r.stderr, "jk 2.0.1 runs this project") || !strings.Contains(r.stderr, "; withdrawals last checked 2") || asked.Load() != n {
		t.Fatalf("the off switch with 2.0.1 installed (%d requests): %s", asked.Load()-n, r)
	}
	manifest := filepath.Join(dir, "jk.toml")
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, append(b, "\n[config]\noffline = true\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	formGit(t, git, dir, "commit", "-q", "-am", "offline")
	// Past the rate limit: only the repository's offline keeps the index from being asked.
	if err := os.Remove(filepath.Join(h.e.home, "versions", "last-check")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	r = h.ci(dir, nil, "build")
	if r.code != 0 || !strings.Contains(r.stderr, "jk 2.0.1 runs this project") || !strings.Contains(r.stderr, "; withdrawals last checked 2") || asked.Load() != n {
		t.Fatalf("a repository's [config] offline (%d requests): %s", asked.Load()-n, r)
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("a CI build wrote tracked files:\n%s", st)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}

// TestCISelectionRefusesADefunctForm: a form the index names defunct is one plain error, exit 2,
// and nothing is fetched.
func TestCISelectionRefusesADefunctForm(t *testing.T) {
	git := gitOrSkip(t)
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	h, _ := selectHome(t, selectVersion, selectOptions{defunct: map[int]time.Time{release.Form: day}})
	dir := selectProject(t, git, release.Form)
	r := h.ci(dir, nil, "build")
	want := "form " + strconv.Itoa(release.Form) + " is retired since 2026-12-01: run jk locally and commit the regenerated files"
	if r.code != 2 || !strings.Contains(r.stderr, want) || strings.Contains(r.stdout, "retired") {
		t.Fatalf("a defunct form: %s", r)
	}
	ents, _ := os.ReadDir(filepath.Join(h.e.home, "versions"))
	for _, e := range ents {
		if e.IsDir() && release.ValidVersion(e.Name()) && e.Name() != selectVersion {
			t.Errorf("%s was fetched for a defunct form", e.Name())
		}
	}
	if st := status(t, git, dir); st != "" {
		t.Fatalf("wrote tracked files:\n%s", st)
	}
}

// TestCISelectionTwoAtOnce: two CI jobs on one home choosing the same release, not yet installed,
// at once both pass; it is fetched once or twice, never under the activation lock, and verifies.
func TestCISelectionTwoAtOnce(t *testing.T) {
	git := gitOrSkip(t)
	h, _ := selectHome(t, selectVersion, selectOptions{})
	dirs := []string{selectProject(t, git, release.Form), selectProject(t, git, release.Form)}
	results := make(chan result, len(dirs))
	for _, d := range dirs {
		go func() { results <- h.ci(d, nil, "build") }()
	}
	for range dirs {
		if r := <-results; r.code != 0 || !strings.Contains(r.stderr, "jk 2.0.2 runs this project") {
			t.Errorf("a CI build beside another: %s", r)
		}
	}
	if n := h.archives.Load(); n < 1 || n > 2 {
		t.Errorf("the archive was fetched %d times, want once or twice", n)
	}
	if f, err := release.VerifiedForm(h.e.home, "2.0.2", nil); err != nil || f != release.Form {
		t.Errorf("2.0.2 after two at once: form %d, %v", f, err)
	}
	for _, d := range dirs {
		if st := status(t, git, d); st != "" {
			t.Errorf("a CI build wrote tracked files:\n%s", st)
		}
	}
	h.e.run(dirs[0], nil, h.jk, "daemon", "stop")
}

// TestCISelectionLeavesARunningBuild: a build in flight on the installed 2.2.0's daemon (a slow
// test) finishes untouched when a CI client of 2.0.2 arrives for a project of form 1: main's rule,
// the old daemon drains (its jobs finish) and the new version starts its own.
func TestCISelectionLeavesARunningBuild(t *testing.T) {
	git := gitOrSkip(t)
	h, _ := selectHome(t, selectVersion, selectOptions{})
	busy := fixture(t, "duo")
	started := filepath.Join(t.TempDir(), "started")
	write(t, filepath.Join(busy, "lib", "slow_test.go"), "package lib\n\nimport (\n\t\"os\"\n\t\"testing\"\n\t\"time\"\n)\n\n"+
		"func TestSlow(t *testing.T) {\n\t_ = os.WriteFile("+strconv.Quote(started)+", nil, 0o644)\n\ttime.Sleep(8 * time.Second)\n}\n")
	slow := make(chan result, 1)
	go func() { slow <- h.e.run(busy, nil, h.jk, "build") }()
	deadline := time.Now().Add(90 * time.Second)
	for !fileExists(started) {
		if time.Now().After(deadline) {
			t.Fatal("the slow test never ran")
		}
		time.Sleep(200 * time.Millisecond)
	}
	dir := selectProject(t, git, release.Form)
	r := h.ci(dir, nil, "build")
	s := <-slow
	if s.code != 0 {
		t.Fatalf("the build in flight under 2.2.0: %s", s)
	}
	if r.code != 0 || !strings.Contains(r.stderr, "jk 2.0.2 runs this project") {
		t.Fatalf("the CI build of form 1 beside it: %s", r)
	}
	h.e.run(dir, nil, h.jk, "daemon", "stop")
}
