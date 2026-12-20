package release

import (
	"context"
	"errors"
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
	// Broken is why the copy of Would in the home does not verify ("" none there): it names the
	// directory and the remedy.
	Broken string
}

func (e *FetchOffError) Error() string {
	if e.Broken != "" {
		return fmt.Sprintf("jk %s reads form %d, and its copy here does not verify (%s), and it is not fetched again: %s", e.Would, e.Form, e.Broken, e.Why)
	}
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
	// CheckedNow says this choice fetched and verified the release index: Version's withdrawal is
	// as of now. False (within FormCheckEvery of the last check, offline, the off switch, the site
	// unreachable): LastChecked is when withdrawals were last checked on this home (zero: never,
	// no verified index here), and the person is told so.
	CheckedNow  bool
	LastChecked time.Time
}

// SelectOptions are what SelectForForm goes by besides the form.
type SelectOptions struct {
	// Config is the home (owned: Own), and its site and keys (HomeRelease: never the
	// environment).
	Config Config
	// Running is this jk's version, never chosen (it does not read the form), and the floor of
	// the index it takes (servedIndex).
	Running string
	// Fetch allows asking the site (CI, online); NoFetch says why not when it is false.
	Fetch   bool
	NoFetch string
	Now     time.Time
}

// SelectForForm chooses and makes ready the release that runs a command in a project of form n for
// a jk that does not read n (docs/design/project-form.md, "In CI the project chooses the jk"). The
// index is the home's kept copy (verified at every read: KeptIndex) while the home's last check is
// under FormCheckEvery old, else the site's, fetched once and recorded as a check (a failed or
// refused fetch leaves the kept copy in force). A form the index names defunct is a RetiredError.
// The pick (Index.Pick) runs from its install when that verifies and its recorded form is the
// index's (VerifiedForm); else, where o.Fetch allows, it is fetched as the background update
// fetches (no lock: unpacked beside its place and renamed in, so two pipelines at once both get
// it) and checked the same way. Current, previous and staged never change. When the pick cannot be
// had, an installed release the index names that reads n, is not withdrawn and verifies runs
// instead; with no verified index at all, only an installed version that verifies and whose
// recorded form is n (LastChecked zero: its withdrawal is unknown). A version with no release line in a
// present index is never chosen. After a fetch the versions selected and no longer kept go
// (RetainOptions.SelectedOnly), when the lock is free.
func SelectForForm(ctx context.Context, n int, o SelectOptions) (Selection, error) {
	c := o.Config
	c.fill()
	c.Running = o.Running
	home := c.Home.dir
	if c.Home.IsZero() {
		return Selection{}, errNotOwned
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	ix := KeptIndex(home)
	last := LastCheck(home, o.Now)
	checkedNow := false
	noFetch := "" // why the pick is not fetched
	if !o.Fetch {
		noFetch = o.NoFetch
	}
	if o.Fetch && (ix == nil || last.At.IsZero() || o.Now.Sub(last.At) >= FormCheckEvery) {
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
		checkedNow = err == nil && got != nil
	}
	// The selection, marked, with when its withdrawal was known.
	selected := func(v string, fetched bool) Selection {
		sel := selected(c.Home, v, fetched, o.Now)
		sel.CheckedNow = checkedNow
		if !checkedNow {
			sel.LastChecked = WithdrawalsChecked(home)
		}
		return sel
	}
	if f, ok := ix.FormOf(n); ok && !f.Defunct.IsZero() {
		return Selection{}, &RetiredError{Form: n, Since: f.Defunct}
	}
	pick, picked := ix.Pick(n)
	if picked && pick == o.Running {
		// The index says this jk reads n, and this jk says it does not: neither is run again.
		picked = false
	}
	broken := "" // why the pick's copy here does not verify
	ready := func(v string) bool {
		f, err := VerifiedForm(home, v, c.Keys)
		broken = ""
		if err != nil && dirExists(filepath.Join(versionsDir(home), v)) {
			broken = err.Error()
		}
		return err == nil && f == releaseForm(ix, v)
	}
	if picked && ready(pick) {
		return selected(pick, false), nil
	}
	if picked && o.Fetch && noFetch == "" {
		err := fetch(ctx, c, c.Home.target(), pick)
		if ctx.Err() != nil {
			return Selection{}, ctx.Err()
		}
		// Another pipeline on this home may have placed it first: what counts is that it is there
		// and verifies.
		if ready(pick) {
			sel := selected(pick, true)
			retainSelected(c.Home, []string{o.Running, pick}, ix, o.Now)
			return sel, nil
		}
		if err == nil && broken != "" {
			err = errors.New(broken)
		} else if err == nil {
			f, _ := VerifiedForm(home, pick, c.Keys)
			err = fmt.Errorf("its archive is of form %d, and the release index says form %d", f, releaseForm(ix, pick))
		}
		broken = "" // what failed is the fetch, said below
		noFetch = fmt.Sprintf("fetching jk %s failed: %v", pick, err)
	}
	if v := installedReader(home, ix, n, o.Running, c.Keys); v != "" {
		return selected(v, false), nil
	}
	if !picked && (ix != nil || noFetch == "") {
		// The index this home has (or the site, which serves none) names no reader.
		return Selection{}, &NoReaderError{Form: n, Checked: last.At, CheckFailed: last.Why}
	}
	return Selection{}, &FetchOffError{Form: n, Would: pick, Why: noFetch, Broken: broken}
}

// retainSelected removes the versions a CI selected that the cleanup no longer keeps
// (RetainOptions.SelectedOnly): a home on a persistent runner holds at most the versions selected
// within UnusedFor besides what the cleanup keeps. Never waits for the lock: busy, it does nothing.
func retainSelected(o Owned, running []string, ix *Index, now time.Time) {
	_, _ = Retain(o, RetainOptions{Now: now, Running: running, Index: ix, SelectedOnly: true}, false)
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

// installedReader is the newest installed version, other than running, that may run for form n:
// with an index, one it names by a release line whose range holds n, not withdrawn, verified with
// its recorded form the index's; with none, one that verifies and whose recorded form is n. ""
// when none.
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
		want := n
		if ix != nil {
			if _, w := ix.Successor(v); w {
				continue
			}
			if reads, known := ix.reads(v, n); !reads || !known {
				continue
			}
			want = releaseForm(ix, v)
		}
		if f, err := VerifiedForm(home, v, keys); err == nil && f == want {
			return v
		}
	}
	return ""
}

// selected marks v selected now, and in use by this process (MarkInUse, the mark a daemon
// writes), and is the Selection that runs it. The in-use mark comes before any cleanup this choice
// runs and before the run: no cleanup, this one or another process's, removes v while this process
// lives, and the run is this process (an exec on Unix keeps the pid; on Windows this process waits
// for its child). It is never cleared here: it ages as a daemon's does, going with the process.
func selected(o Owned, v string, fetched bool, now time.Time) Selection {
	if markSelected(o, v, now) {
		MarkInUse(o, v)
	}
	return Selection{Version: v, Exe: filepath.Join(versionsDir(o.dir), v, "bin", exeName("jk")), Fetched: fetched}
}

// markSelected records that v was selected at now (false: v is not installed, or the record
// failed).
func markSelected(o Owned, v string, now time.Time) bool {
	h, err := ownFS(o)
	if err != nil {
		return false
	}
	defer h.close()
	if fi, err := h.root.Lstat(fromSlash("versions/" + v)); err != nil || !fi.IsDir() {
		return false
	}
	return h.writeSynced("versions/"+v+"/"+selectedFile, []byte(strconv.FormatInt(now.Unix(), 10)+"\n")) == nil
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
