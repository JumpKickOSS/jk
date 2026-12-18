package release

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// In CI the project chooses the jk, not the machine (docs/design/project-form.md, "In CI the
// project chooses the jk"): where jk may not write a project's files (UpdatesOff) and the installed
// jk does not read the project's form as it is, the client runs, side by side, the newest release
// that does. Selection is per invocation: the home's current version never moves for it.

// selectedFile is <home>/versions/<v>/selected: "<unix>", the last time a client ran <v> for a
// project's form. The cleanup keeps a version selected within UnusedFor.
const selectedFile = "selected"

// Reads reports whether r reads a project of form n as it is.
func (r Release) Reads(n int) bool { return r.ReadsSince <= n && n <= r.Form }

// Pick is the release a CI runs for a project of form n, by the index: the newest release whose
// range (ReadsSince to Form) holds n; one the index withdraws is replaced by its successor when that
// is a release the index names that reads n, and is skipped otherwise. ok false: none does (no
// index, an empty one, every reader withdrawn). Pick says nothing of a defunct form: Retired does.
func (ix *Index) Pick(n int) (string, bool) {
	if ix == nil {
		return "", false
	}
	rs := slices.Clone(ix.Releases)
	slices.SortFunc(rs, func(a, b Release) int { return CompareVersions(b.Version, a.Version) })
	for _, r := range rs {
		if !r.Reads(n) {
			continue
		}
		s, w := ix.Successor(r.Version)
		if !w {
			return r.Version, true
		}
		if i := slices.IndexFunc(ix.Releases, func(x Release) bool { return x.Version == s }); i >= 0 && ix.Releases[i].Reads(n) {
			return s, true
		}
	}
	return "", false
}

// reads reports whether the index says release v reads form n as it is (ok false: it names no
// release line for v).
func (ix *Index) reads(v string, n int) (reads, ok bool) {
	if ix == nil {
		return false, false
	}
	i := slices.IndexFunc(ix.Releases, func(r Release) bool { return r.Version == v })
	if i < 0 {
		return false, false
	}
	return ix.Releases[i].Reads(n), true
}

// RetiredError is a project of a form the index names defunct.
type RetiredError struct {
	Form  int
	Since time.Time
}

func (e *RetiredError) Error() string {
	return fmt.Sprintf("form %d is retired since %s: run jk locally and commit the regenerated files", e.Form, e.Since.UTC().Format(time.DateOnly))
}

// NoReaderError is a project of a form no release reads, by the index the home has: the last check
// was at Checked (zero: never) and failed for CheckFailed ("" it did not).
type NoReaderError struct {
	Form        int
	Checked     time.Time
	CheckFailed string
}

func (e *NoReaderError) Error() string { return fmt.Sprintf("no release reads form %d", e.Form) }

// FetchOffError is a project of a form no installed version reads where the client may not fetch
// one (the off switch, offline, or the fetch failed: Why). Would is the release that reads it by
// the home's index ("" it names none).
type FetchOffError struct {
	Form       int
	Would, Why string
}

func (e *FetchOffError) Error() string {
	if e.Would != "" {
		return fmt.Sprintf("jk %s reads form %d and is not installed: %s", e.Would, e.Form, e.Why)
	}
	return fmt.Sprintf("no installed jk reads form %d: %s", e.Form, e.Why)
}

// Selection is what SelectForForm chose.
type Selection struct {
	// Version is the release that runs the command; Exe its jk under <home>/versions/<v>/bin.
	Version, Exe string
	// Fetched says it was downloaded for this run (false: installed already).
	Fetched bool
}

// SelectOptions are what SelectForForm goes by besides the form.
type SelectOptions struct {
	// Config is the home (owned: Own), and its site and keys (HomeRelease: never the
	// environment). Wait waits for the activation lock while a version is fetched.
	Config Config
	// Running is this jk's version, never chosen (it does not read the form).
	Running string
	// Fetch allows asking the site (CI, online); NoFetch says why not when it is false.
	Fetch   bool
	NoFetch string
	Now     time.Time
}

// SelectForForm chooses and makes ready the release that runs a command in a project of form n for
// a jk that does not read n (docs/design/project-form.md, "In CI the project chooses the jk"). The
// index is the home's kept copy while the home's last check is under FormCheckEvery old, else the
// site's, fetched once and recorded as a check (a failed fetch leaves the kept copy in force). A
// form the index names defunct is a RetiredError. The pick (Index.Pick) runs from its install
// when that verifies (VerifyInstalled), else, where o.Fetch allows, it is fetched under the
// activation lock through the path every activation takes (signed SHA256SUMS, archive digest,
// unpacked through the home's root, INSTALLED), and its FORM checked against the index; current,
// previous and staged never change. When the pick cannot be had (no fetch allowed, the fetch
// failed, no index), the newest installed version that verifies, is not withdrawn and reads n (by
// the index's range, else by its FORM) runs instead. Every version chosen is marked selected.
func SelectForForm(ctx context.Context, n int, o SelectOptions) (Selection, error) {
	c := o.Config
	c.fill()
	home := c.Home.dir
	if c.Home.IsZero() {
		return Selection{}, errNotOwned
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	ix := KeptIndex(home)
	last := LastCheck(home, o.Now)
	noFetch := "" // why the pick is not fetched
	if !o.Fetch {
		noFetch = o.NoFetch
	}
	if o.Fetch && (last.At.IsZero() || o.Now.Sub(last.At) >= FormCheckEvery) {
		got, err := FetchIndex(ctx, c)
		if ctx.Err() != nil {
			return Selection{}, ctx.Err()
		}
		RecordCheck(c.Home, o.Now, err)
		last = CheckRecord{At: o.Now, OK: err == nil}
		if err != nil {
			last.Why = err.Error()
			noFetch = "fetching the release index failed: " + err.Error()
		}
		if got != nil {
			ix = got
		}
	}
	if f, ok := ix.FormOf(n); ok && !f.Defunct.IsZero() {
		return Selection{}, &RetiredError{Form: n, Since: f.Defunct}
	}
	pick, picked := ix.Pick(n)
	if picked && pick == o.Running {
		// The index says this jk reads n, and this jk says it does not: neither is run again.
		picked = false
	}
	if picked && VerifyInstalled(home, pick, c.Keys) == nil && installedForm(home, pick) == releaseForm(ix, pick) {
		return selected(c.Home, pick, false, o.Now), nil
	}
	if picked && o.Fetch && noFetch == "" {
		err := fetchSelected(ctx, c, ix, pick)
		if err == nil {
			return selected(c.Home, pick, true, o.Now), nil
		}
		if ctx.Err() != nil {
			return Selection{}, ctx.Err()
		}
		noFetch = fmt.Sprintf("fetching jk %s failed: %v", pick, err)
	}
	if v := installedReader(home, ix, n, o.Running, c.Keys); v != "" {
		return selected(c.Home, v, false, o.Now), nil
	}
	if !picked && (ix != nil || noFetch == "") {
		// The index this home has (or the site, which serves none) names no reader.
		return Selection{}, &NoReaderError{Form: n, Checked: last.At, CheckFailed: last.Why}
	}
	return Selection{}, &FetchOffError{Form: n, Would: pick, Why: noFetch}
}

// releaseForm is the form the index says v writes (-1 when it names no release line for v).
func releaseForm(ix *Index, v string) int {
	if ix == nil {
		return -1
	}
	if i := slices.IndexFunc(ix.Releases, func(r Release) bool { return r.Version == v }); i >= 0 {
		return ix.Releases[i].Form
	}
	return -1
}

// installedForm is the form <home>/versions/<v>/FORM names (-2 when it names none).
func installedForm(home, v string) int {
	b, err := os.ReadFile(filepath.Join(versionsDir(home), v, FormFile))
	if err != nil {
		return -2
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n <= 0 {
		return -2
	}
	return n
}

// fetchSelected fetches v into the home under the activation lock (two pipelines on one home
// unpack it once; the cleanup cannot remove it half way) and checks the form it was built for
// against the index's word. A version already there is kept when it verifies (fetch).
func fetchSelected(ctx context.Context, c Config, ix *Index, v string) error {
	_, unlock, err := lockHome(c.Home, c.Wait)
	if err != nil {
		return err
	}
	defer unlock()
	if err := fetch(ctx, c, v); err != nil {
		return err
	}
	if got, want := installedForm(c.Home.dir, v), releaseForm(ix, v); got != want {
		return fmt.Errorf("its archive is of form %d, and the release index says form %d", got, want)
	}
	return VerifyInstalled(c.Home.dir, v, c.Keys)
}

// installedReader is the newest installed version, other than running, that reads form n (by the
// index's release line, else by its FORM), is not withdrawn and verifies; "" when none.
func installedReader(home string, ix *Index, n int, running string, keys Keys) string {
	ents, _ := os.ReadDir(versionsDir(home))
	var vs []string
	for _, e := range ents {
		if e.IsDir() && ValidVersion(e.Name()) && e.Name() != running {
			vs = append(vs, e.Name())
		}
	}
	slices.SortFunc(vs, func(a, b string) int { return CompareVersions(b, a) })
	for _, v := range vs {
		if _, w := ix.Successor(v); w {
			continue
		}
		reads, known := ix.reads(v, n)
		if !known {
			reads = installedForm(home, v) == n
		} else if installedForm(home, v) != releaseForm(ix, v) {
			reads = false // the index and the archive disagree: neither is believed
		}
		if reads && VerifyInstalled(home, v, keys) == nil {
			return v
		}
	}
	return ""
}

// selected marks v selected now and is the Selection that runs it.
func selected(o Owned, v string, fetched bool, now time.Time) Selection {
	if h, err := ownFS(o); err == nil {
		if fi, err := h.root.Lstat(fromSlash("versions/" + v)); err == nil && fi.IsDir() {
			_ = h.writeSynced("versions/"+v+"/"+selectedFile, []byte(strconv.FormatInt(now.Unix(), 10)+"\n"))
		}
		h.close()
	}
	return Selection{Version: v, Exe: filepath.Join(versionsDir(o.dir), v, "bin", exeName("jk")), Fetched: fetched}
}

// LastSelected is when a client last ran v for a project's form (zero: never, or a time it cannot
// read).
func LastSelected(home, v string) time.Time {
	b, err := os.ReadFile(filepath.Join(versionsDir(home), v, selectedFile))
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}
