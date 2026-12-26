package release

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
)

// Which release a CI runs for a project's form: the newest whose range holds it, a withdrawn one
// replaced by its successor when that reads the form, skipped otherwise.
func TestIndexPick(t *testing.T) {
	ix, err := ParseIndex([]byte("issued 1\nform 1 0.75.2 live\nform 2 0.76.1 live\nform 3 0.78.0 live\n" +
		"release 0.75.0 1 1\nrelease 0.75.1 1 1\nrelease 0.75.2 1 1\nrelease 0.76.0 2 1\nrelease 0.76.1 2 2\nrelease 0.77.0 3 3\nrelease 0.78.0 3 3\n" +
		"withdrawn 0.75.2 0.75.0\nwithdrawn 0.78.0 0.77.0\n" +
		"mirror https://example.invalid/jk\n")) // a kind a newer jk-dist writes: skipped
	if err != nil {
		t.Fatal(err)
	}
	// The index of an older day, that names neither this jk's release nor anything after 0.75.1.
	old, err := ParseIndex([]byte("issued 1\nform 1 0.75.1 live\nrelease 0.75.0 1 1\nrelease 0.75.1 1 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	everyWithdrawn, err := ParseIndex([]byte("issued 1\nform 1 0.75.1 live\nform 2 0.76.0 live\nrelease 0.75.0 1 1\nrelease 0.75.1 1 1\nrelease 0.76.0 2 2\nwithdrawn 0.75.0 0.76.0\nwithdrawn 0.75.1 0.76.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ix   *Index
		form int
		want string
	}{
		{"a range reaching back: the newer form's release that reads form 1 wins", ix, 1, "0.76.0"},
		{"form 2: the newest whose range holds it", ix, 2, "0.76.1"},
		{"form 3: its newest withdrawn, the successor", ix, 3, "0.77.0"},
		{"a form no release reads", ix, 4, ""},
		{"form 0 is read by none that starts at 1", ix, 0, ""},
		{"an older index names what it knew", old, 1, "0.75.1"},
		{"every reader withdrawn, the successors of another range", everyWithdrawn, 1, ""},
		{"no index", nil, 1, ""},
		{"an empty index", &Index{}, 1, ""},
	} {
		got, ok := tc.ix.Pick(tc.form)
		if got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: Pick(%d) = %q, %v; want %q", tc.name, tc.form, got, ok, tc.want)
		}
	}
	// 0.75.2 is withdrawn for 0.75.0, which reads form 1 too: picked when nothing newer reads it.
	noTwo, err := ParseIndex([]byte("issued 1\nform 1 0.75.2 live\nrelease 0.75.0 1 1\nrelease 0.75.1 1 1\nrelease 0.75.2 1 1\nwithdrawn 0.75.2 0.75.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := noTwo.Pick(1); got != "0.75.0" {
		t.Errorf("a withdrawn newest: Pick = %q, want its successor 0.75.0", got)
	}
	// A malformed line of a known kind refuses the whole index: nothing is picked from it.
	if _, err := ParseIndex([]byte("issued 1\nrelease 0.75.0 1 2\n")); err == nil {
		t.Error("a release line reading past its own form parsed")
	}
}

// selectSite is a release site of versions, each of the form given and reading from readsSince,
// served with a request counter, its index signed by priv.
type selectSite struct {
	dir   string
	priv  ed25519.PrivateKey
	pub   ed25519.PublicKey
	srv   *httptest.Server
	asked atomic.Int32
	at    time.Time
}

func newSelectSite(t *testing.T, rs ...Release) *selectSite {
	t.Helper()
	s := &selectSite{dir: t.TempDir(), at: time.Now().Add(-time.Hour).Truncate(time.Second)}
	s.priv = testReleaseKey // the test homes trust it (installed): their kept index verifies
	s.pub = s.priv.Public().(ed25519.PublicKey)
	for i, r := range rs {
		es := []Entry{{Path: "bin/" + exeName("jk"), Data: []byte("jk " + r.Version), Mode: 0o755}, {Path: FormFile, Data: []byte(strconv.Itoa(r.Form) + "\n"), Mode: 0o644}}
		if err := Layout(s.dir, r.Version, s.priv, map[string][]Entry{ArchiveName(r.Version, runtime.GOOS, runtime.GOARCH): es}, false, time.Unix(int64(1000+i), 0)); err != nil {
			t.Fatal(err)
		}
	}
	files := http.FileServer(http.Dir(s.dir))
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.asked.Add(1); files.ServeHTTP(w, r) }))
	t.Cleanup(s.srv.Close)
	return s
}

// index serves an index of rs (and forms' lines from them) with extra lines, issued after the last.
func (s *selectSite) index(t *testing.T, rs []Release, extra string) {
	t.Helper()
	s.at = s.at.Add(time.Minute)
	ix := &Index{Issued: s.at, Releases: rs}
	for _, r := range rs {
		if i := len(ix.Forms) - 1; i >= 0 && ix.Forms[i].Form == r.Form {
			ix.Forms[i].Newest = r.Version
		} else {
			ix.Forms = append(ix.Forms, FormLine{Form: r.Form, Newest: r.Version})
		}
	}
	b := ix.Bytes()
	if extra != "" {
		parsed, err := ParseIndex(append(b, extra...))
		if err != nil {
			t.Fatal(err)
		}
		b = parsed.Bytes()
	}
	for name, data := range map[string][]byte{IndexFile: b, IndexSigFile: Sign(s.priv, b)} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(s.dir, filepath.FromSlash(name))), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.dir, filepath.FromSlash(name)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// SelectForForm: the pick fetched side by side and run from its install after; the kept index
// answers within FormCheckEvery with no request; a withdrawal moves the pick to its successor; a
// defunct form is retired; with no fetch allowed an installed reader runs, else the refusal names
// the release that would; a changed install is fetched again; the home's current never moves.
func TestSelectForForm(t *testing.T) {
	rs := []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.0.1", Form: 1, ReadsSince: 1}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}
	s := newSelectSite(t, rs...)
	s.index(t, rs, "")
	home := t.TempDir()
	installed(t, home, "1.1.0") // current: form 2, reads from 2
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true}
	ctx := context.Background()
	now := time.Now()
	at := func(d time.Duration) SelectOptions { x := o; x.Now = now.Add(d); return x }

	sel, err := SelectForForm(ctx, 1, at(0))
	// The jk by identity, never by spelling: Windows may name the test's home by its short (8.3)
	// name and the selection by the long one.
	if err != nil || sel.Version != "1.0.1" || !sel.Fetched || !sameFile(sel.Exe, filepath.Join(home, "versions", "1.0.1", "bin", exeName("jk"))) {
		t.Fatalf("form 1: %+v, %v", sel, err)
	}
	if b, _ := os.ReadFile(sel.Exe); string(b) != "jk 1.0.1" {
		t.Fatalf("the pick's jk: %q", b)
	}
	if st := State(home); st.Current != "1.1.0" || Staged(home) != "" {
		t.Fatalf("a selection moved the home: %+v, staged %q", st, Staged(home))
	}
	if got := LastSelected(home, "1.0.1"); got.Unix() != now.Unix() {
		t.Errorf("1.0.1 marked selected at %v, want %v", got, now)
	}
	n := s.asked.Load()

	if !sel.CheckedNow || !sel.LastChecked.IsZero() {
		t.Errorf("a choice that fetched the index says it checked now: %+v", sel)
	}

	// Again within FormCheckEvery: the kept index and the install answer, no request; withdrawals
	// as of the kept copy's write.
	kept := filepath.Join(home, "versions", keptIndex)
	old := time.Now().Add(-3 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(kept, old, old); err != nil {
		t.Fatal(err)
	}
	if sel, err := SelectForForm(ctx, 1, at(FormCheckEvery/2)); err != nil || sel.Version != "1.0.1" || sel.Fetched || s.asked.Load() != n ||
		sel.CheckedNow || !sel.LastChecked.Equal(old) {
		t.Fatalf("form 1 again (%d requests): %+v, %v; want withdrawals last checked %v", s.asked.Load()-n, sel, err, old)
	}
	// Past it: the index is asked again (INDEX and its signature), the archive is not; the same
	// index, kept again, says the check is now.
	if sel, err := SelectForForm(ctx, 1, at(FormCheckEvery+time.Second)); err != nil || sel.Version != "1.0.1" || sel.Fetched || s.asked.Load() != n+2 || !sel.CheckedNow {
		t.Fatalf("form 1 past %s (%d requests): %+v, %v", FormCheckEvery, s.asked.Load()-n, sel, err)
	}
	if got := WithdrawalsChecked(home); !got.After(old) {
		t.Errorf("the same index fetched again did not renew the check: %v", got)
	}

	// A changed install is not run: fetched again.
	if err := os.WriteFile(sel.Exe, []byte("tampered"), 0o755); err != nil {
		t.Fatal(err)
	}
	if sel, err := SelectForForm(ctx, 1, at(FormCheckEvery+2*time.Second)); err != nil || !sel.Fetched {
		t.Fatalf("a changed install: %+v, %v", sel, err)
	}
	if b, _ := os.ReadFile(sel.Exe); string(b) != "jk 1.0.1" {
		t.Errorf("a changed install was run: %q", b)
	}

	// A form no release reads: by the fresh index, with when it was checked.
	var nr *NoReaderError
	if _, err := SelectForForm(ctx, 3, at(FormCheckEvery+3*time.Second)); !errors.As(err, &nr) || nr.Form != 3 || nr.Checked.IsZero() {
		t.Fatalf("form 3: %v", err)
	}

	// Withdrawn for its successor of the same form: the successor, fetched beside it.
	s.index(t, rs, "withdrawn 1.0.1 1.0.0\n")
	sel, err = SelectForForm(ctx, 1, at(3*FormCheckEvery))
	if err != nil || sel.Version != "1.0.0" || !sel.Fetched {
		t.Fatalf("1.0.1 withdrawn: %+v, %v", sel, err)
	}

	// No fetch allowed (the off switch): the installed reader runs; none, the refusal names the pick.
	off := at(3*FormCheckEvery + time.Second)
	off.Fetch, off.NoFetch = false, "auto-update is off (JK_AUTO_UPDATE)"
	n = s.asked.Load()
	if sel, err := SelectForForm(ctx, 1, off); err != nil || sel.Version != "1.0.0" || s.asked.Load() != n {
		t.Fatalf("off: %+v, %v", sel, err)
	}
	if err := os.RemoveAll(filepath.Join(home, "versions", "1.0.0")); err != nil {
		t.Fatal(err)
	}
	var fo *FetchOffError
	if _, err := SelectForForm(ctx, 1, off); !errors.As(err, &fo) || fo.Would != "1.0.0" || !strings.Contains(fo.Why, "auto-update is off") || s.asked.Load() != n {
		t.Fatalf("off, the pick not installed: %v", err)
	}

	// A defunct form is retired, whatever is installed.
	s.index(t, rs, "")
	ix, _ := ParseIndex(mustRead(t, filepath.Join(s.dir, "latest", "INDEX")))
	ix.Forms[0].Defunct = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	ix.Issued = ix.Issued.Add(time.Minute)
	b := ix.Bytes()
	_ = os.WriteFile(filepath.Join(s.dir, "latest", "INDEX"), b, 0o644)
	_ = os.WriteFile(filepath.Join(s.dir, "latest", "INDEX.sig"), Sign(s.priv, b), 0o644)
	var re *RetiredError
	if _, err := SelectForForm(ctx, 1, at(5*FormCheckEvery)); !errors.As(err, &re) || re.Form != 1 ||
		err.Error() != "form 1 is retired since 2027-01-02: run jk locally and commit the regenerated files" {
		t.Fatalf("a defunct form: %v", err)
	}
	if st := State(home); st.Current != "1.1.0" || st.Previous != "" || Staged(home) != "" {
		t.Errorf("the home moved: %+v, staged %q", st, Staged(home))
	}

	// A home this jk does not own: nothing.
	if _, err := SelectForForm(ctx, 1, SelectOptions{Fetch: true}); err == nil {
		t.Error("a selection for no home")
	}
}

// The site's word and the archive's must agree: a pick whose archive is of another form than its
// release line is not run; with no index at all and no fetch allowed, an installed version of the
// form runs by its FORM alone.
func TestSelectForFormChecksTheArchive(t *testing.T) {
	s := newSelectSite(t, Release{Version: "1.0.0", Form: 1, ReadsSince: 1}, Release{Version: "1.1.0", Form: 2, ReadsSince: 2})
	s.index(t, []Release{{Version: "1.0.0", Form: 3, ReadsSince: 3}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}, "") // 1.0.0 claimed of form 3
	home := t.TempDir()
	installed(t, home, "1.1.0")
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true, Now: time.Now()}
	var fo *FetchOffError
	if _, err := SelectForForm(context.Background(), 3, o); !errors.As(err, &fo) || !strings.Contains(fo.Why, "its archive is of form 1, and the release index says form 3") {
		t.Fatalf("an archive of another form: %v", err)
	}

	// No index, no fetch: 1.0.0 (fetched above, of FORM 1) reads form 1.
	_ = os.Remove(filepath.Join(home, "versions", keptIndex))
	o.Fetch, o.NoFetch = false, "offline (JK_OFFLINE, or [config] offline)"
	if sel, err := SelectForForm(context.Background(), 1, o); err != nil || sel.Version != "1.0.0" || sel.CheckedNow || !sel.LastChecked.IsZero() {
		t.Fatalf("by its recorded FORM alone, unchecked: %+v, %v", sel, err)
	}
	// FORM changed since it was installed: no fact this jk takes.
	formFile := filepath.Join(home, "versions", "1.0.0", FormFile)
	if err := os.WriteFile(formFile, []byte("2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectForForm(context.Background(), 2, o); !errors.As(err, &fo) {
		t.Fatalf("a FORM edited to 2 was believed: %v", err)
	}
	if err := os.WriteFile(formFile, []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := SelectForForm(context.Background(), 2, o); !errors.As(err, &fo) || fo.Would != "" {
		t.Fatalf("form 2, only the running jk reads it: %v", err)
	}
}

// A copy whose INSTALLED lacks a line the current record requires (no FORM: an earlier jk's
// record) is not intact: a fetch replaces it, and with no fetch the refusal names its directory
// and the remedy, never "form 0".
func TestSelectForFormRecordWithoutForm(t *testing.T) {
	rs := []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}
	s := newSelectSite(t, rs...)
	s.index(t, rs, "")
	home := t.TempDir()
	installed(t, home, "1.1.0")
	ctx := context.Background()
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true, Now: time.Now()}
	if sel, err := SelectForForm(ctx, 1, o); err != nil || sel.Version != "1.0.0" || !sel.Fetched {
		t.Fatalf("form 1: %+v, %v", sel, err)
	}
	record := filepath.Join(home, "versions", "1.0.0", installedRecord)
	dropForm := func() {
		t.Helper()
		var kept []string
		for _, l := range strings.SplitAfter(string(mustRead(t, record)), "\n") {
			if !strings.HasSuffix(l, "  "+FormFile+"\n") {
				kept = append(kept, l)
			}
		}
		if err := os.WriteFile(record, []byte(strings.Join(kept, "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dropForm()
	if err := VerifyInstalled(home, "1.0.0", Keys{s.pub}); err == nil || !strings.Contains(err.Error(), "lists no FORM") {
		t.Fatalf("a record without FORM verified: %v", err)
	}
	if sel, err := SelectForForm(ctx, 1, o); err != nil || sel.Version != "1.0.0" || !sel.Fetched {
		t.Fatalf("a record without FORM is not replaced: %+v, %v", sel, err)
	}
	if !strings.Contains(string(mustRead(t, record)), "  "+FormFile+"\n") {
		t.Fatalf("the replaced record lists no FORM:\n%s", mustRead(t, record))
	}
	dropForm()
	o.Fetch, o.NoFetch = false, "offline (JK_OFFLINE, or [config] offline)"
	var fo *FetchOffError
	_, err := SelectForForm(ctx, 1, o)
	// The directory by its tail: the home may be spelled otherwise (a short name on Windows).
	if !errors.As(err, &fo) || fo.Would != "1.0.0" || !strings.Contains(err.Error(), filepath.Join("versions", "1.0.0", installedRecord)) ||
		!strings.Contains(err.Error(), "install it again") || strings.Contains(err.Error(), "form 0") {
		t.Fatalf("offline, a record without FORM: %v", err)
	}
}

// The choosing process marks its pick in use before any cleanup and before it runs: no cleanup
// removes it while that process lives, withdrawn or not; once the mark is gone, the next does.
func TestSelectedIsInUse(t *testing.T) {
	rs := []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}
	s := newSelectSite(t, rs...)
	s.index(t, rs, "")
	home := t.TempDir()
	installed(t, home, "1.1.0")
	now := time.Now()
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true, Now: now}
	if sel, err := SelectForForm(context.Background(), 1, o); err != nil || sel.Version != "1.0.0" {
		t.Fatalf("form 1: %+v, %v", sel, err)
	}
	if got := InUse(home); !slices.Contains(got, "1.0.0") {
		t.Fatalf("the pick is not marked in use: %v", got)
	}
	// Withdrawn: still kept while in use.
	ix, err := ParseIndex([]byte("issued 1\nform 1 1.0.0 live\nform 2 1.1.0 live\nrelease 1.0.0 1 1\nrelease 1.1.0 2 2\nwithdrawn 1.0.0 1.1.0\n"))
	if err != nil {
		t.Fatal(err)
	}
	ro := RetainOptions{Now: now, Running: []string{"1.1.0"}, Index: ix}
	if gone, err := Retain(own(t, home), ro, false); err != nil || len(gone) != 0 {
		t.Fatalf("a cleanup removed %v while in use: %v", gone, err)
	}
	if !dirExists(filepath.Join(home, "versions", "1.0.0")) {
		t.Fatal("1.0.0 is gone while in use")
	}
	if err := os.Remove(filepath.Join(home, "versions", inUseDir, proc.CurrentOwner().FileName())); err != nil {
		t.Fatal(err)
	}
	if gone, err := Retain(own(t, home), ro, false); err != nil || len(gone) != 1 || gone[0].Version != "1.0.0" {
		t.Fatalf("once the mark is gone, the cleanup removes it: %v, %v", gone, err)
	}
}

// sameFile reports whether a and b name one existing file, however each is spelled.
func sameFile(a, b string) bool {
	fa, err := os.Stat(a)
	if err != nil {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A version a CI ran for a project's form stays 14 days, superseded or not; after that the usual
// rules hold. Withdrawn still goes.
func TestRetainKeepsSelected(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	for _, x := range []struct {
		v        string
		form     int
		selected time.Duration // ago; 0 never
		used     time.Duration
	}{
		{"0.80.0", 2, 3 * 24 * time.Hour, 0},  // selected 3 days ago, superseded by 0.81.0 which ran
		{"0.80.1", 2, 20 * 24 * time.Hour, 0}, // selected 20 days ago: superseded
		{"0.80.2", 2, time.Hour, 0},           // selected, withdrawn
		{"0.81.0", 2, 0, time.Hour},           // current
		{"0.79.0", 1, 0, 30 * 24 * time.Hour}, // superseded by 0.79.1, which was selected (it counts as run)
		{"0.79.1", 1, 2 * time.Hour, 0},       // selected
	} {
		dir := filepath.Join(home, "versions", x.v)
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, FormFile), []byte(strconv.Itoa(x.form)+"\n"), 0o644)
		if x.used != 0 {
			TouchUsed(own(t, home), x.v, now.Add(-x.used))
		}
		if x.selected != 0 {
			markSelected(own(t, home), x.v, now.Add(-x.selected))
		}
	}
	_ = os.WriteFile(filepath.Join(home, "versions", "current"), []byte("0.81.0\n"), 0o644)
	ix, _ := ParseIndex([]byte("issued 1\nwithdrawn 0.80.2 0.81.0\n"))
	want := map[string]string{
		"0.80.0": "selected 2027-01-29",
		"0.80.1": "-superseded by 0.80.2",
		"0.80.2": "-withdrawn for 0.81.0",
		"0.81.0": "current",
		"0.79.0": "-superseded by 0.79.1",
		"0.79.1": "selected 2027-02-01",
	}
	for _, v := range Versions(home, RetainOptions{Now: now, Index: ix}) {
		got := v.Keep
		if got == "" {
			got = "-" + v.Gone
		}
		w := want[v.Version]
		if strings.HasPrefix(w, "selected ") {
			w = "selected " + now.Add(-map[string]time.Duration{"0.80.0": 3 * 24 * time.Hour, "0.79.1": 2 * time.Hour}[v.Version]).Local().Format(time.DateOnly)
		}
		if !strings.HasPrefix(got, w) {
			t.Errorf("%s: %q, want %q", v.Version, got, w)
		}
	}
}

// With an index at hand, an installed version it names no release line for is never chosen, even
// one whose recorded form is the project's.
func TestSelectForFormNeedsAReleaseLine(t *testing.T) {
	s := newSelectSite(t, Release{Version: "1.0.0", Form: 1, ReadsSince: 1}, Release{Version: "1.1.0", Form: 2, ReadsSince: 2})
	s.index(t, []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}, "")
	home := t.TempDir()
	installed(t, home, "1.1.0")
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true, Now: time.Now()}
	if sel, err := SelectForForm(context.Background(), 1, o); err != nil || sel.Version != "1.0.0" {
		t.Fatalf("form 1: %+v, %v", sel, err)
	}
	// The site now names only 1.1.0 (and a newer index): 1.0.0, installed, is no release of it.
	s.index(t, []Release{{Version: "1.1.0", Form: 2, ReadsSince: 2}}, "")
	o.Now = o.Now.Add(2 * FormCheckEvery)
	var nr *NoReaderError
	if sel, err := SelectForForm(context.Background(), 1, o); !errors.As(err, &nr) {
		t.Fatalf("an installed version the index does not name was chosen: %+v, %v", sel, err)
	}
}

// Two pipelines on one home choosing the same release at once both get it, fetched once or
// twice, and it verifies; nothing waits for the activation lock.
func TestSelectForFormAtOnce(t *testing.T) {
	rs := []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}, {Version: "1.1.0", Form: 2, ReadsSince: 2}}
	s := newSelectSite(t, rs...)
	s.index(t, rs, "")
	home := t.TempDir()
	installed(t, home, "1.1.0")
	o := SelectOptions{Config: Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}}, Running: "1.1.0", Fetch: true, Now: time.Now()}
	// The lock held by another (an activation): the choice still goes through.
	h, unlock, err := lockHome(own(t, home), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = h
	defer unlock()
	errs := make(chan error, 4)
	for range 4 {
		go func() {
			sel, err := SelectForForm(context.Background(), 1, o)
			if err == nil && sel.Version != "1.0.0" {
				err = errors.New("chose " + sel.Version)
			}
			errs <- err
		}()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Errorf("a choice at once: %v", err)
		}
	}
	if _, err := VerifiedForm(home, "1.0.0", Keys{s.pub}); err != nil {
		t.Errorf("1.0.0 after four at once: %v", err)
	}
}

// After a choice that fetched, the versions selected and no longer kept go (and only those), when
// the lock is free; a busy lock removes nothing.
func TestRetainSelectedOnly(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	home := t.TempDir()
	for _, x := range []struct {
		v        string
		form     int
		selected time.Duration
	}{
		{"0.80.0", 1, 20 * 24 * time.Hour}, // selected 20 days ago: goes
		{"0.80.1", 1, 2 * 24 * time.Hour},  // selected 2 days ago: stays
		{"0.80.2", 1, 0},                   // never selected, unused long: not the CI's to remove
		{"0.81.0", 2, 30 * 24 * time.Hour}, // current, selected long ago: stays
	} {
		dir := filepath.Join(home, "versions", x.v)
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, FormFile), []byte(strconv.Itoa(x.form)+"\n"), 0o644)
		old := now.Add(-40 * 24 * time.Hour)
		_ = os.Chtimes(filepath.Join(dir, "bin"), old, old)
		if x.selected != 0 {
			markSelected(own(t, home), x.v, now.Add(-x.selected))
		}
	}
	_ = os.WriteFile(filepath.Join(home, "versions", "current"), []byte("0.81.0\n"), 0o644)
	h, unlock, err := lockHome(own(t, home), nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = h
	retainSelected(own(t, home), nil, &Index{}, now)
	unlock()
	if !dirExists(filepath.Join(home, "versions", "0.80.0")) {
		t.Fatal("removed under a lock another holds")
	}
	retainSelected(own(t, home), nil, &Index{}, now)
	for v, want := range map[string]bool{"0.80.0": false, "0.80.1": true, "0.80.2": true, "0.81.0": true} {
		if got := dirExists(filepath.Join(home, "versions", v)); got != want {
			t.Errorf("%s there: %v, want %v", v, got, want)
		}
	}
}

// The kept index is verified at every read; a served index that does not name the running jk's own
// release is refused (but for a development build).
func TestKeptIndexVerifiedAndFloor(t *testing.T) {
	rs := []Release{{Version: "1.0.0", Form: 1, ReadsSince: 1}}
	s := newSelectSite(t, rs...)
	s.index(t, rs, "")
	home := t.TempDir()
	if err := TrustKey(home, s.pub); err != nil {
		t.Fatal(err)
	}
	c := Config{Home: own(t, home), Base: s.srv.URL, Keys: Keys{s.pub}, Running: "1.0.0"}
	if _, err := FetchIndex(context.Background(), c); err != nil || KeptIndex(home) == nil {
		t.Fatalf("naming 1.0.0: %v, kept %v", err, KeptIndex(home))
	}
	kept := filepath.Join(home, "versions", keptIndex)
	b := mustRead(t, kept)
	if err := os.WriteFile(kept, append(b, "withdrawn 1.0.0 1.0.1\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if KeptIndex(home) != nil {
		t.Fatal("a kept index changed after it was verified was taken")
	}
	_ = os.WriteFile(kept, b, 0o644)
	for _, tc := range []struct {
		running string
		refused bool
	}{{"1.0.0", false}, {"1.2.0", true}, {"1.2.0-dev", false}, {"", false}} {
		c.Running = tc.running
		s.index(t, rs, "")
		_, err := FetchIndex(context.Background(), c)
		if (err != nil) != tc.refused || tc.refused && !strings.Contains(err.Error(), "names no release 1.2.0") {
			t.Errorf("running %q: %v, want refused %v", tc.running, err, tc.refused)
		}
	}
}
