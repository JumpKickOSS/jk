package release

import (
	"errors"
	"fmt"
	"jumpkick.build/jk/internal/proc"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// UnusedFor is how long an installed version may go without a daemon of it starting before the
// cleanup deletes it.
const UnusedFor = 14 * 24 * time.Hour

// InstalledVersion is one version under <home>/versions and what the cleanup makes of it.
type InstalledVersion struct {
	Version string
	// Form is the project form it reads (its FORM file); Managed false when it has none: a
	// directory jk does not manage, kept only by the protections of current, previous, running and
	// staged, and removed by jk cache clean (RetainOptions.Unmanaged) when none applies.
	Form    int
	Managed bool
	// LastUsed is when a daemon of it last started (zero: never recorded); Installed when it was
	// unpacked; Selected when a client last ran it for a project's form (SelectForForm; zero:
	// never).
	LastUsed, Installed, Selected time.Time
	// Keep says why it stays ("running", "current", "rollback target", "staged", "selected
	// <date>", "newest of form <n>", "used <date>"); "" when the cleanup deletes it, for Gone's
	// reason.
	Keep, Gone string
}

// RetainOptions are what the cleanup goes by besides the home.
type RetainOptions struct {
	Now time.Time
	// Running are the versions running now (this jk, its daemon): never deleted.
	Running []string
	// Index is the release index (nil: KeptIndex): withdrawn releases and defunct forms go.
	Index *Index
	// Unmanaged removes the version directories with no FORM file (jk cache clean).
	Unmanaged bool
	// Wait waits for the activation lock (jk cache clean); nil only tries it, and a busy lock
	// removes nothing (the daemon).
	Wait *Wait
	// SelectedOnly removes only versions a CI selected (a selected mark) that the cleanup no
	// longer keeps: what a CI's choice runs after it fetched (retainSelected), where the daemon's
	// cleanup does not run.
	SelectedOnly bool
}

// Versions lists the installed versions under home, oldest first, with what the cleanup makes of
// each (docs/design/release.md, "Installed versions: cleanup by use"): never the running ones,
// current, the rollback target, the staged one or one the trial names; otherwise deleted when the
// index withdraws it or names its form defunct; otherwise kept when a client ran it for a project's
// form within UnusedFor (selected); otherwise deleted when a newer version of its form has run (or
// was selected), or when it went unused for UnusedFor. A time later than now (a clock that ran ahead when it was written,
// or one behind now) deletes nothing by age.
func Versions(home string, o RetainOptions) []InstalledVersion {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	if o.Index == nil {
		o.Index = KeptIndex(home)
	}
	ents, _ := os.ReadDir(versionsDir(home))
	var vs []InstalledVersion
	for _, e := range ents {
		if !e.IsDir() || !versionRE().MatchString(e.Name()) {
			continue // the pointers, the index, a half-unpacked .part- directory
		}
		dir := filepath.Join(versionsDir(home), e.Name())
		iv := InstalledVersion{Version: e.Name(), LastUsed: LastUsed(home, e.Name()), Selected: LastSelected(home, e.Name())}
		if fi, err := os.Stat(filepath.Join(dir, "bin")); err == nil {
			iv.Installed = fi.ModTime()
		} else if fi, err := e.Info(); err == nil {
			iv.Installed = fi.ModTime()
		}
		if b, err := os.ReadFile(filepath.Join(dir, FormFile)); err == nil {
			n, err := strconv.Atoi(strings.TrimSpace(string(b)))
			iv.Form, iv.Managed = n, err == nil && n > 0
		}
		vs = append(vs, iv)
	}
	slices.SortFunc(vs, func(a, b InstalledVersion) int { return CompareVersions(a.Version, b.Version) })
	st := State(home)
	staged := Staged(home)
	tr, _ := ReadTrial(home)
	inUse := InUse(home)
	day := func(t time.Time) string { return t.Local().Format(time.DateOnly) }
	for i := range vs {
		v := &vs[i]
		switch {
		case v.Version == st.Current:
			v.Keep = "current"
		case slices.Contains(o.Running, v.Version) || slices.Contains(inUse, v.Version):
			v.Keep = "running"
		case v.Version == st.Previous:
			v.Keep = "rollback target"
		case v.Version == staged:
			v.Keep = "staged"
		case tr.Kind != "" && (v.Version == tr.To || v.Version == tr.From):
			v.Keep = "on trial"
		}
		if v.Keep != "" {
			continue
		}
		if !v.Managed {
			v.Gone = "not managed (no " + FormFile + ")"
			if !o.Unmanaged {
				v.Keep = "not managed"
			}
			continue
		}
		if s, w := o.Index.Successor(v.Version); w {
			v.Gone = "withdrawn"
			if s != "" {
				v.Gone += " for " + s
			}
			continue
		}
		if o.Index.Defunct(v.Form) {
			v.Gone = fmt.Sprintf("form %d is defunct", v.Form)
			continue
		}
		// A version a CI ran for a project's form within UnusedFor stays: a newer one of its form
		// may not read that project's form (another ReadsSince), and the CI's cache holds the
		// home between its runs.
		if !v.Selected.IsZero() && !v.Selected.After(o.Now) && o.Now.Sub(v.Selected) <= UnusedFor {
			v.Keep = "selected " + day(v.Selected)
			continue
		}
		if j := slices.IndexFunc(vs[i+1:], func(w InstalledVersion) bool {
			return w.Managed && w.Form == v.Form && (!w.LastUsed.IsZero() || !w.Selected.IsZero())
		}); j >= 0 {
			v.Gone = "superseded by " + vs[i+1+j].Version + ", which has run"
			continue
		}
		ref := v.LastUsed
		if ref.IsZero() {
			ref = v.Installed
		}
		if !ref.After(o.Now) && o.Now.Sub(ref) > UnusedFor {
			v.Gone = "unused since " + day(ref)
			continue
		}
		switch {
		case !slices.ContainsFunc(vs[i+1:], func(w InstalledVersion) bool { return w.Form == v.Form }):
			v.Keep = fmt.Sprintf("newest of form %d", v.Form)
		case !v.LastUsed.IsZero():
			v.Keep = "used " + day(v.LastUsed)
		default:
			v.Keep = "installed " + day(v.Installed)
		}
	}
	return vs
}

// Retain deletes the installed versions Versions does not keep, each with its packs' payloads
// under <home>/pack-payloads/<pack>/<version>, and returns them (with dryRun, deletes nothing). It
// holds the home's activation lock (tried, unless o.Wait), so what it reads as current, previous and staged stays so. A
// last use recorded later than now is set back to now: the version is kept, and goes UnusedFor
// later unless it runs, rather than never.
func Retain(own Owned, o RetainOptions, dryRun bool) ([]InstalledVersion, error) {
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	// The daemon's cleanup, at every idle boundary, takes the lock only when there is something to
	// do: a lock held for nothing turns away a client's try (its notice, its recovery).
	if o.Wait == nil && !dryRun && !own.IsZero() && !retainWork(own.dir, o) {
		return nil, nil
	}
	h, unlock, err := lockHome(own, o.Wait)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := h.recoverLocked(); errors.Is(err, errNewerRecord) {
		return nil, &BusyError{Holder: "a newer jk's record of an interrupted change"}
	} else if err != nil {
		return nil, err
	}
	h.sweep()
	home := h.dir
	for _, m := range h.glob("versions/" + inUseDir + "/*") {
		if fi, err := h.root.Lstat(fromSlash(m)); err == nil && markLeft(home, fi) {
			_ = h.remove(m)
		}
	}
	var gone []InstalledVersion
	var errs []string
	for _, v := range Versions(home, o) {
		if v.LastUsed.After(o.Now) && !dryRun {
			h.touchUsed(v.Version, o.Now)
		}
		if v.Keep != "" || o.SelectedOnly && v.Selected.IsZero() {
			continue
		}
		if !dryRun {
			if err := h.removeAll("versions/" + v.Version); err != nil {
				errs = append(errs, err.Error())
				continue
			}
			h.prunePayloads(func(pv string) bool { return pv != v.Version })
		}
		gone = append(gone, v)
	}
	if len(errs) > 0 {
		return gone, fmt.Errorf("removing installed versions: %s", strings.Join(errs, "; "))
	}
	return gone, nil
}

// retainWork reports, without the lock, whether Retain would change anything in home: a record or
// a stopped activation's leftovers, an in-use mark of a dead process, a temporary of a dead writer,
// a fetch's or an installer's aside a day old, or a version that would go. Retain decides again under the lock.
func retainWork(home string, o RetainOptions) bool {
	if _, err := os.Lstat(filepath.Join(versionsDir(home), intentFile)); err == nil {
		return true
	}
	for _, g := range sweepGlobs() {
		if m, _ := filepath.Glob(filepath.Join(home, filepath.FromSlash(g))); len(m) > 0 {
			return true
		}
	}
	if m, _ := filepath.Glob(filepath.Join(versionsDir(home), ".*.tmp-*")); slices.ContainsFunc(m, func(p string) bool {
		fi, err := os.Lstat(p)
		return err == nil && tempLeft(home, p, fi.ModTime())
	}) {
		return true
	}
	for _, g := range staleAsideGlobs {
		m, _ := filepath.Glob(filepath.Join(home, filepath.FromSlash(g)))
		if slices.ContainsFunc(m, func(p string) bool {
			fi, err := os.Lstat(p)
			return err == nil && staleAside(fi.ModTime(), time.Now())
		}) {
			return true
		}
	}
	ents, _ := os.ReadDir(filepath.Join(versionsDir(home), inUseDir))
	for _, e := range ents {
		if fi, err := e.Info(); err == nil && markLeft(home, fi) {
			return true
		}
	}
	return slices.ContainsFunc(Versions(home, o), func(v InstalledVersion) bool { return v.Keep == "" && (!o.SelectedOnly || !v.Selected.IsZero()) })
}

// inUseDir holds a file per running daemon of the home, and per client running a release chosen for
// a project's form (SelectForForm), named for it (proc.Owner.FileName) and holding its version: what the cleanup
// never deletes while that process lives (it reads its packs there, or runs from it), whatever
// else (withdrawn, defunct) would remove it; the next cleanup after the process ends may.
const inUseDir = "in-use"

// markLeft reports whether fi, an entry of inUseDir, is not the mark of a running process.
func markLeft(home string, fi os.FileInfo) bool {
	o, ok := proc.ParseOwnerName(fi.Name())
	return !ok || ownerLeft(home, o, fi.ModTime())
}

// MarkInUse records that this process runs version from home until the returned func is called
// (or the process ends: a mark whose process is gone counts for nothing, and goes).
func MarkInUse(o Owned, version string) func() {
	if !ValidVersion(version) {
		return func() {}
	}
	rel := "versions/" + inUseDir + "/" + proc.CurrentOwner().FileName()
	if writeFile(o, rel, []byte(version+"\n")) != nil {
		return func() {}
	}
	return func() {
		if h, err := ownFS(o); err == nil {
			_ = h.remove(rel)
			h.close()
		}
	}
}

// InUse are the versions a live process of the home runs (MarkInUse); marks of processes gone
// count for nothing (the cleanup removes them).
func InUse(home string) []string {
	dir := filepath.Join(versionsDir(home), inUseDir)
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		p := filepath.Join(dir, e.Name())
		if fi, err := e.Info(); err != nil || markLeft(home, fi) {
			continue
		}
		b, _ := os.ReadFile(p)
		if v := strings.TrimSpace(string(b)); ValidVersion(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}
