package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// Updates without asking (docs/design/release.md): the daemon checks LATEST and the release index,
// fetches, verifies and stages the newest release (Updater.Check), and swaps it in when no job runs
// (SwapStaged); the first invocations of the new version prove it reaches its daemon (the trial)
// or hand the same proof to the version before (RollBack), which refuses the new one only when it
// passes where the new one failed (ProbePassed), and puts it back when it fails as well
// (ProbeFailed). The state is files under <home>/versions:
//
//	staged      the version fetched, verified and waiting for the swap
//	trial       "trial <to> <from>" until <to> reached its daemon;
//	            "probe <to> <from> <unix> <why>" while <from>, restored, tries what <to> failed;
//	            "retry <to> <from> <unix> <why>" while <to>, put back after <from> passed, tries
//	            a second time;
//	            "rolledback <to> <from> <why>" until <from> said that <to> was refused;
//	            "warn <v> <text>" until <v> said text (a withdrawal it cannot follow)
//	notice      "<to> <from>": the first invocation of <to> to remove it says jk was updated
//	refused     "<version> <unix> <why>" lines: versions not fetched or swapped in again until a
//	            newer release exists or a person installs one by name
//	last-check  "<unix> ok" or "<unix> failed <why>": the last background check
//	<v>/last-used  "<unix>": the last time a daemon of <v> started
//
// What is current, the staged version, the trial and the notice change only through an
// activation (activate.go), under the home's lock.
const (
	stagedFile    = "staged"
	trialFile     = "trial"
	noticeFile    = "notice"
	refusedFile   = "refused"
	deferredFile  = "deferred"
	lastCheckFile = "last-check"
	lastUsedFile  = "last-used"
)

func readLine(home, name string) string {
	b, _ := os.ReadFile(filepath.Join(versionsDir(home), name))
	return strings.TrimSpace(string(b))
}

// writeLine writes <home>/versions/name durably, through the home's root.
func writeLine(o Owned, name, line string) error {
	h, err := ownFS(o)
	if err != nil {
		return err
	}
	defer h.close()
	return h.writeLine(name, line)
}

// Staged is the version waiting to be swapped in ("" none).
func Staged(home string) string { return readLine(home, stagedFile) }

// DropStaged forgets the staged version (its files stay until the cleanup).
func DropStaged(o Owned) error {
	return activate(o, func(now pointers) (pointers, bool, error) {
		if now[stagedFile] == "" {
			return nil, false, nil
		}
		after := maps.Clone(now)
		after[stagedFile] = ""
		return after, true, nil
	})
}

// Refusal is one refused version: when, and why.
type Refusal struct {
	Version string
	At      time.Time
	Why     string
}

// Refusals are the refused versions.
func Refusals(home string) []Refusal { return readRefusals(home, refusedFile) }

// readRefusals reads a file of "<version> <unix> <why>" lines; a line that does not name a
// release version is no refusal.
func readRefusals(home, name string) []Refusal {
	var out []Refusal
	for _, l := range strings.Split(readLine(home, name), "\n") {
		f := strings.SplitN(strings.TrimSpace(l), " ", 3)
		if len(f) < 2 || !ValidVersion(f[0]) || slices.ContainsFunc(out, func(r Refusal) bool { return r.Version == f[0] }) {
			continue
		}
		n, err := strconv.ParseInt(f[1], 10, 64)
		if err != nil {
			continue
		}
		r := Refusal{Version: f[0], At: time.Unix(n, 0)}
		if len(f) == 3 {
			r.Why = f[2]
		}
		out = append(out, r)
	}
	return out
}

// Refused are the refused versions' names.
func Refused(home string) []string {
	var out []string
	for _, r := range Refusals(home) {
		out = append(out, r.Version)
	}
	return out
}

func writeRefusals(o Owned, rs []Refusal) error { return writeRefusalsTo(o, refusedFile, rs) }

func writeRefusalsTo(o Owned, name string, rs []Refusal) error {
	if len(rs) == 0 {
		h, err := ownFS(o)
		if err != nil {
			return err
		}
		defer h.close()
		return h.remove("versions/" + name)
	}
	var b strings.Builder
	for i, r := range rs {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%s %d %s", r.Version, r.At.Unix(), strings.Join(strings.Fields(r.Why), " "))
	}
	return writeLine(o, name, b.String())
}

// deferFor is how long a version whose trial the machine interrupted (ProbeFailed) waits before
// the background update tries it again.
const deferFor = 24 * time.Hour

// Deferrals are the versions whose trial was abandoned because the version before failed the same
// way (the machine's doing): when, and both failures. Not refusals: each is tried again a day later.
func Deferrals(home string) []Refusal { return readRefusals(home, deferredFile) }

// Deferred are the versions the background update does not try now: abandoned less than a day ago.
func Deferred(home string, now time.Time) []string {
	var out []string
	for _, d := range Deferrals(home) {
		if now.Sub(d.At) < deferFor && !d.At.After(now.Add(time.Hour)) {
			out = append(out, d.Version)
		}
	}
	return out
}

func deferTrial(o Owned, v, why string, at time.Time) error {
	home := o.dir
	ds := slices.DeleteFunc(Deferrals(home), func(r Refusal) bool { return r.Version == v || at.Sub(r.At) >= deferFor })
	return writeRefusalsTo(o, deferredFile, append(ds, Refusal{Version: v, At: at, Why: why}))
}

// Refuse refuses v, saying why (it replaces an earlier refusal of v).
func Refuse(o Owned, v, why string, at time.Time) error {
	home := o.dir
	rs := slices.DeleteFunc(Refusals(home), func(r Refusal) bool { return r.Version == v })
	return writeRefusals(o, append(rs, Refusal{Version: v, At: at, Why: why}))
}

// Unrefuse takes v out of the refused and the deferred versions (a person installed it by name).
func Unrefuse(o Owned, v string) error {
	home := o.dir
	if ds := Deferrals(home); slices.ContainsFunc(ds, func(r Refusal) bool { return r.Version == v }) {
		if err := writeRefusalsTo(o, deferredFile, slices.DeleteFunc(ds, func(r Refusal) bool { return r.Version == v })); err != nil {
			return err
		}
	}
	rs := Refusals(home)
	kept := slices.DeleteFunc(slices.Clone(rs), func(r Refusal) bool { return r.Version == v })
	if len(kept) == len(rs) {
		return nil
	}
	return writeRefusals(o, kept)
}

// pruneRefused drops the refusals of versions older than newest: a refusal holds until a newer
// release exists.
func pruneRefused(o Owned, newest string) {
	home := o.dir
	rs := Refusals(home)
	kept := slices.DeleteFunc(slices.Clone(rs), func(r Refusal) bool { return CompareVersions(r.Version, newest) < 0 })
	if len(kept) != len(rs) {
		_ = writeRefusals(o, kept)
	}
}

// Trial is <home>/versions/trial (see above): Kind "trial", "probe", "rolledback" or "warn".
type Trial struct {
	Kind, To, From, Why string
	// At is when the probe began (Kind "probe").
	At time.Time
}

// ReadTrial reads the trial file: the one read every invocation of jk pays (absent but for the
// first invocations after a swap).
func ReadTrial(home string) (Trial, bool) {
	b, err := os.ReadFile(filepath.Join(home, "versions", trialFile))
	if err != nil {
		return Trial{}, false
	}
	return parseTrial(strings.TrimSpace(string(b)))
}

func parseTrial(s string) (Trial, bool) {
	f := strings.SplitN(s, " ", 5)
	if len(f) < 3 || !ValidVersion(f[1]) || f[0] != "warn" && !ValidVersion(f[2]) {
		return Trial{}, false
	}
	switch {
	case len(f) == 3 && f[0] == "trial":
		return Trial{Kind: f[0], To: f[1], From: f[2]}, true
	case len(f) >= 4 && (f[0] == "probe" || f[0] == "retry"):
		n, err := strconv.ParseInt(f[3], 10, 64)
		if err != nil {
			return Trial{}, false
		}
		t := Trial{Kind: f[0], To: f[1], From: f[2], At: time.Unix(n, 0)}
		if len(f) == 5 {
			t.Why = f[4]
		}
		return t, true
	case len(f) >= 3 && f[0] == "rolledback":
		t := Trial{Kind: f[0], To: f[1], From: f[2]}
		if len(f) >= 4 {
			t.Why = strings.Join(f[3:], " ")
		}
		return t, true
	case len(f) >= 3 && f[0] == "warn":
		return Trial{Kind: f[0], To: f[1], Why: strings.Join(f[2:], " ")}, true
	}
	return Trial{}, false
}

// trialIs reports whether the trial pointer p is of kind for v (To).
func trialIs(p pointers, kind, v string) (Trial, bool) {
	t, ok := parseTrial(p[trialFile])
	return t, ok && t.Kind == kind && t.To == v
}

// PassTrial ends the trial of v, or its second try: it reached its daemon.
func PassTrial(o Owned, v string) error {
	return activateTrial(o, func(now pointers) (pointers, bool, error) {
		_, first := trialIs(now, "trial", v)
		_, again := trialIs(now, "retry", v)
		if !first && !again {
			return nil, false, nil
		}
		after := maps.Clone(now)
		after[trialFile] = ""
		return after, true, nil
	})
}

// TakeRolledBack consumes the record that v was refused while from was restored: true for the one
// caller that removed it (which says so), false for every other, and while the lock is busy (the
// line stays for the next invocation).
func TakeRolledBack(o Owned, from string) (Trial, bool) {
	return takeTrial(o, func(t Trial) bool { return t.Kind == "rolledback" && t.From == from })
}

// TakeWarning consumes a warning for v: true for the one caller that removed it.
func TakeWarning(o Owned, v string) (string, bool) {
	t, ok := takeTrial(o, func(t Trial) bool { return t.Kind == "warn" && t.To == v })
	return t.Why, ok
}

// takeTrial removes the trial file under the lock when match accepts it, and returns it.
func takeTrial(o Owned, match func(Trial) bool) (Trial, bool) {
	home := o.dir
	if t, ok := ReadTrial(home); !ok || !match(t) {
		return Trial{}, false
	}
	var took Trial
	var ok bool
	err := activateHow(o, func(now pointers) (pointers, bool, error) {
		t, parsed := parseTrial(now[trialFile])
		if !parsed || !match(t) {
			return nil, false, nil
		}
		took, ok = t, true
		after := maps.Clone(now)
		after[trialFile] = ""
		return after, true, nil
	}, how{})
	return took, ok && err == nil
}

// warnedFile holds the last warning the daemon left for its clients, so each is left once.
const warnedFile = "warned"

// Warn leaves text for the next invocation of v to say, once: never twice the same text, and never
// over a trial.
func Warn(o Owned, v, text string) error {
	home := o.dir
	text = strings.Join(strings.Fields(text), " ")
	if readLine(home, warnedFile) == text {
		return nil
	}
	return activate(o, func(now pointers) (pointers, bool, error) {
		if now[trialFile] != "" {
			return nil, false, nil
		}
		after := maps.Clone(now)
		after[trialFile] = "warn " + v + " " + text
		return after, true, writeLine(o, warnedFile, text)
	})
}

// TakeNotice consumes the notice of the swap to v, under the lock: the one caller that removed it
// says that jk was updated, and from which version.
func TakeNotice(o Owned, v string) (from string, ok bool) {
	if o.IsZero() {
		return "", false
	}
	home := o.dir
	if f := strings.Fields(readLine(home, noticeFile)); len(f) != 2 || f[0] != v {
		return "", false
	}
	err := activateHow(o, func(now pointers) (pointers, bool, error) {
		f := strings.Fields(now[noticeFile])
		if len(f) != 2 || f[0] != v {
			return nil, false, nil
		}
		from, ok = f[1], true
		after := maps.Clone(now)
		after[noticeFile] = ""
		return after, true, nil
	}, how{})
	return from, ok && err == nil
}

// Activate makes an installed version current, a person's choice (jk self update, an installer
// through jk self activate): its binaries and packs copied in, the version it replaces the rollback
// target, and any staged version, trial or notice dropped. It waits for the lock as w says, and
// supersedes a record an interrupted activation left.
func Activate(o Owned, v string, w *Wait, extra Keys) error {
	return activateHow(o, func(now pointers) (pointers, bool, error) {
		after := pointers{"current": v, "previous": now["previous"]}
		if now["current"] != "" && now["current"] != v {
			after["previous"] = now["current"]
		}
		return after, true, nil
	}, how{wait: w, explicit: true, keys: extra})
}

// Rollback makes the previous version current again, a person's choice (jk self rollback), and
// returns it.
func Rollback(o Owned, w *Wait, keys Keys) (string, error) {
	var to string
	err := activateHow(o, func(now pointers) (pointers, bool, error) {
		if now["previous"] == "" {
			return nil, false, errors.New("no previous version to roll back to")
		}
		to = now["previous"]
		return pointers{"current": to, "previous": now["current"]}, true, nil
	}, how{wait: w, explicit: true, keys: keys})
	return to, err
}

// activateTrial is an activation of a trial's verdict, made by a client: it waits for the lock
// (a daemon finishing the swap it just made holds it a moment), up to lockWaitLimit.
func activateTrial(o Owned, p plan) error { return activateHow(o, p, how{wait: &Wait{}}) }

// RollBack undoes the swap to v, which failed to reach its daemon (why): the version it replaced
// is made current again, and the trial file asks it to try the same (a probe). v stays installed as
// the rollback target until the probe says. It returns the restored version; a second caller
// finds the work done and returns the version current.
func RollBack(o Owned, v, why string) (string, error) {
	var to string
	at := time.Now()
	err := activateTrial(o, func(now pointers) (pointers, bool, error) {
		t, ok := trialIs(now, "trial", v)
		if !ok {
			to = now["current"]
			return nil, false, nil
		}
		to = t.From
		return pointers{"current": t.From, "previous": v,
			trialFile: fmt.Sprintf("probe %s %s %d %s", v, t.From, at.Unix(), strings.Join(strings.Fields(why), " "))}, true, nil
	})
	return to, err
}

// ProbePassed is the restored version from reaching its daemon where to failed. One sample does
// not refuse a release: to is made current again for a second try (the trial file's "retry",
// which keeps to's first failure and when it happened), and refused only if it fails again
// (Retried).
func ProbePassed(o Owned, from, to string) error {
	return activateTrial(o, func(now pointers) (pointers, bool, error) {
		t, ok := trialIs(now, "probe", to)
		if !ok || t.From != from || now["current"] != from {
			return nil, false, nil
		}
		return pointers{"current": to, "previous": from,
			trialFile: fmt.Sprintf("retry %s %s %d %s", to, from, t.At.Unix(), t.Why)}, true, nil
	})
}

// Retried is the second try of v failing too (why): v is refused, with both failures and when the
// first happened, the version before it is made current again, and the trial file says so to
// that version. It returns the version restored; a second caller finds the work done and returns
// the version current.
func Retried(o Owned, v, why string) (string, error) {
	var to string
	err := activateTrial(o, func(now pointers) (pointers, bool, error) {
		t, ok := trialIs(now, "retry", v)
		if !ok {
			to = now["current"]
			return nil, false, nil
		}
		to = t.From
		both := t.Why + "; again: " + strings.Join(strings.Fields(why), " ")
		if err := Refuse(o, v, both, t.At); err != nil {
			return nil, false, err
		}
		return pointers{"current": t.From, trialFile: "rolledback " + v + " " + t.From + " " + both}, true, nil
	})
	return to, err
}

// ProbeFailed is the restored version (from) failing to reach its daemon as to did (fromWhy): the
// cause is the machine, not the release, so nothing is refused. The version current before the
// trial is the safe one: from stays current, the trial is abandoned, and to is tried again at a
// check a day later (Deferred), or now by jk self update <to>. A release is made current without a
// trial only by a person (jk self update, the installers). It returns to's failure.
func ProbeFailed(o Owned, from, to, fromWhy string) (string, error) {
	var why string
	at := time.Now()
	err := activateTrial(o, func(now pointers) (pointers, bool, error) {
		t, ok := trialIs(now, "probe", to)
		if !ok || t.From != from {
			return nil, false, nil
		}
		why = t.Why
		if err := deferTrial(o, to, t.Why+"; jk "+from+" too: "+strings.Join(strings.Fields(fromWhy), " "), at); err != nil {
			return nil, false, err
		}
		return pointers{"current": now["current"], "previous": now["previous"]}, true, nil
	})
	return why, err
}

// TouchUsed records that a daemon of v started (the cleanup's "has run" and "unused for"), in the
// home o owns, through its root: versions/<v> must be a directory of its own, never a link.
func TouchUsed(o Owned, v string, now time.Time) {
	h, err := ownFS(o)
	if err != nil {
		return
	}
	defer h.close()
	h.touchUsed(v, now)
}

func (h *homeFS) touchUsed(v string, now time.Time) {
	if !ValidVersion(v) {
		return
	}
	if fi, err := h.root.Lstat(fromSlash("versions/" + v)); err != nil || !fi.IsDir() {
		return
	}
	_ = h.writeSynced("versions/"+v+"/"+lastUsedFile, []byte(strconv.FormatInt(now.Unix(), 10)+"\n"))
}

// LastUsed is when a daemon of v last started (zero: never recorded).
func LastUsed(home, v string) time.Time {
	b, err := os.ReadFile(filepath.Join(versionsDir(home), v, lastUsedFile))
	if err != nil {
		return time.Time{}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0)
}

// CheckRecord is the last background check.
type CheckRecord struct {
	At  time.Time
	OK  bool
	Why string
}

// LastCheck reads the last background check (zero At: none). A check recorded later than now (a
// clock that ran ahead and was set back) counts as none.
func LastCheck(home string, now time.Time) CheckRecord {
	f := strings.SplitN(readLine(home, lastCheckFile), " ", 3)
	n, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil || len(f) < 2 || time.Unix(n, 0).After(now) {
		return CheckRecord{}
	}
	r := CheckRecord{At: time.Unix(n, 0), OK: f[1] == "ok"}
	if len(f) == 3 {
		r.Why = f[2]
	}
	return r
}

// RecordCheck writes the last background check.
func RecordCheck(o Owned, at time.Time, err error) {
	line := strconv.FormatInt(at.Unix(), 10) + " ok"
	if err != nil {
		line = strconv.FormatInt(at.Unix(), 10) + " failed " + strings.Join(strings.Fields(err.Error()), " ")
	}
	_ = o.writeLine(lastCheckFile, line)
}

// writeLine writes versions/name durably in the home o owns (nothing in the zero Owned).
func (o Owned) writeLine(name, line string) error {
	if o.IsZero() {
		return nil
	}
	h, err := ownFS(o)
	if err != nil {
		return err
	}
	defer h.close()
	return h.writeLine(name, line)
}

// ChooseTarget is the version a home running running should move to ("" none), from LATEST's
// version (latest, "" unknown), the index (nil unknown) and the refused versions: the running
// version's successor when the index withdraws it (an older one too: a signed withdrawal is the
// one way down); else LATEST's version, or its successor when withdrawn, when newer than the
// running one. Never a refused version, and never a successor Unfollowable refuses.
func ChooseTarget(running, latest string, ix *Index, refused []string) string {
	ok := func(v string) bool { return v != "" && v != running && !slices.Contains(refused, v) }
	if s, w := ix.Successor(running); w {
		if ok(s) && Unfollowable(running, s, ix) == "" {
			return s
		}
		return ""
	}
	if latest == "" {
		return ""
	}
	if s, w := ix.Successor(latest); w {
		if Unfollowable(running, s, ix) != "" {
			return ""
		}
		latest = s
	}
	if ok(latest) && CompareVersions(latest, running) > 0 {
		return latest
	}
	return ""
}

// Unfollowable says why a home running running does not move to the successor s of a withdrawn
// release ("" when it does): a successor must be a release the index names (published with the
// updater), of the running release's form, and that form live.
func Unfollowable(running, s string, ix *Index) string {
	if s == "" {
		return "the withdrawals name no successor (a cycle)"
	}
	form, ok := ix.ReleaseForm(s)
	if !ok {
		return "its successor " + s + " is not a release the index names"
	}
	mine, ok := ix.ReleaseForm(running)
	if !ok {
		mine = Form
	}
	if form != mine {
		return fmt.Sprintf("its successor %s reads form %d, and this jk form %d", s, form, mine)
	}
	if ix.Defunct(form) {
		return fmt.Sprintf("its successor %s reads form %d, which is defunct", s, form)
	}
	return ""
}

// Updater is the daemon's background update of an installer's home.
type Updater struct {
	// Config is the site, the keys and the home; Installed is ignored (the running version is
	// Running).
	Config Config
	// Running is the version this daemon is.
	Running string
	// PreFlight proves an unpacked version starts; nil runs its jk --version (preFlight).
	PreFlight func(ctx context.Context, exe, version string) error
}

// Eligible says why the daemon of version, run from exe, must not update home ("" when it may): a
// development build, a jk that is not installed in a home (a checkout's), a home named by the environment that is not the one the binary is installed in, a
// home whose bin, versions or packs lead out of it, no release key to verify against, or not the
// version the home's installer made current. The home an update belongs to is the binary's (InstalledHome),
// never the environment's: home must resolve to it.
func Eligible(home, version, exe string, keys Keys) string {
	if !versionRE().MatchString(version) || strings.HasSuffix(version, "-dev") {
		return "a development build"
	}
	if why := SameHome(home, exe); why != "" {
		return why
	}
	if err := writable(InstalledHome(exe)); err != nil {
		return "the home's installed versions cannot be written (" + err.Error() + ")"
	}
	switch {
	case len(keys) == 0:
		return "no trusted release key"
	case State(home).Current != version:
		return "not the version the home's installer made current"
	}
	return ""
}

// writable fails when home's bin, versions or packs cannot take a new file (a home installed
// read-only): the update would fail at its first write. It asks the system (canWrite) and creates
// nothing.
func writable(home string) error {
	for _, d := range []string{"bin", "versions", "packs"} {
		p := filepath.Join(home, d)
		if !dirExists(p) {
			continue
		}
		if err := canWrite(p); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
	}
	return nil
}

// SameHome says why home is not the home exe is installed in ("" when it is): exe resolves to
// <H>/bin/jk (or jkx, or a version's <H>/versions/<v>/bin/jk), home resolves to H, and H's bin,
// versions and packs are its own directories (CheckLayout).
func SameHome(home, exe string) string {
	h := InstalledHome(exe)
	if h == "" {
		return "not run from a home's bin"
	}
	rh, err := RealHome(home)
	if err != nil {
		return err.Error()
	}
	if !SameDir(rh, h) {
		return fmt.Sprintf("the home named (%s) is not the one this jk is installed in (%s)", home, h)
	}
	if err := CheckLayout(h); err != nil {
		return err.Error()
	}
	return ""
}

// SameDir reports whether a and b name one directory: compared as files, not as strings, since one
// directory has more than one spelling (on Windows its 8.3 short name and long name, any case).
func SameDir(a, b string) bool {
	if a == b {
		return true
	}
	fa, err := os.Stat(a)
	if err != nil || !fa.IsDir() {
		return false
	}
	fb, err := os.Stat(b)
	return err == nil && os.SameFile(fa, fb)
}

// InstalledHome is the home exe is installed in, links resolved: H when exe is <H>/bin/jk (jkx,
// .exe) or <H>/versions/<v>/bin/jk (an unpacked version: the installers run it); "" otherwise.
func InstalledHome(exe string) string {
	r, err := osfile.EvalLinks(exe)
	if errors.Is(err, os.ErrNotExist) {
		// Not there (yet): its directory decides.
		if d, derr := osfile.EvalLinks(filepath.Dir(exe)); derr == nil {
			r, err = filepath.Join(d, filepath.Base(exe)), nil
		}
	}
	if err != nil {
		return ""
	}
	if r, err = filepath.Abs(r); err != nil {
		return ""
	}
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(r)), ".exe")
	bin := filepath.Dir(r)
	if (name != "jk" && name != "jkx") || filepath.Base(bin) != "bin" {
		return ""
	}
	up := filepath.Dir(bin)
	if vs := filepath.Dir(up); filepath.Base(vs) == "versions" && ValidVersion(filepath.Base(up)) {
		return filepath.Dir(vs)
	}
	return up
}

// CheckResult is what one background check did.
type CheckResult struct {
	// Staged is the version staged ("" nothing to do).
	Staged string
	// Warning, when set, is for the person, once: the running release is withdrawn for a successor
	// this jk does not move to (Unfollowable), so it stays where it is.
	Warning string
}

// Check is one background check: the index and LATEST read and verified, the target chosen
// (ChooseTarget), fetched, verified, unpacked, proved to start, the payloads of the packs this
// home has used fetched for it, and staged.
func (u *Updater) Check(ctx context.Context) (CheckResult, error) {
	c := u.Config
	c.fill()
	c.Version, c.Installed, c.Running = "", "", u.Running
	ix, keep, ixErr := fetchIndex(ctx, c)
	var res CheckResult
	if s, w := ix.Successor(u.Running); w {
		if why := Unfollowable(u.Running, s, ix); why != "" {
			res.Warning = "jk " + u.Running + " is withdrawn, and " + why + ": it stays; run jk self update to choose a release"
		}
	}
	// The warning is recorded before the index that says it is kept: one not recorded (the lock
	// busy) is said by a later check, which finds the index still new.
	if res.Warning == "" || c.Home.IsZero() || Warn(c.Home, u.Running, res.Warning) == nil {
		keep()
	}
	latest, err := Resolve(ctx, c)
	if err != nil && ixErr == nil {
		ixErr = err
	}
	if latest != "" {
		pruneRefused(c.Home, latest)
	}
	refused := Refused(c.Home.dir)
	target := ChooseTarget(u.Running, latest, ix, append(slices.Clone(refused), Deferred(c.Home.dir, time.Now())...))
	if target == "" {
		if s := Staged(c.Home.dir); s != "" && (s == u.Running || slices.Contains(refused, s)) {
			_ = DropStaged(c.Home)
		}
		return res, ixErr
	}
	if Staged(c.Home.dir) == target && VerifyInstalled(c.Home.dir, target, c.Keys) == nil {
		res.Staged = target
		return res, nil
	}
	if err := fetch(ctx, c, target); err != nil {
		return res, err
	}
	pre := u.PreFlight
	if pre == nil {
		pre = preFlight
	}
	exe := func(v string) string { return filepath.Join(versionsDir(c.Home.dir), v, "bin", exeName("jk")) }
	if err := pre(ctx, exe(target), target); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		// The same proof of the running version tells the release from the machine: the target is
		// refused only when the running one passes where it failed.
		if perr := pre(ctx, exe(u.Running), u.Running); perr != nil {
			return res, fmt.Errorf("jk %s does not start (%w), and neither does jk %s here (%v): nothing refused", target, err, u.Running, perr)
		}
		why := "jk --version failed: " + err.Error()
		_ = Refuse(c.Home, target, why, time.Now())
		return res, fmt.Errorf("jk %s does not start (%w): refused", target, err)
	}
	payloadsFor(ctx, c, target)
	err = activate(c.Home, func(now pointers) (pointers, bool, error) {
		if now["current"] != u.Running || now[stagedFile] == target {
			return nil, false, nil
		}
		after := maps.Clone(now)
		after[stagedFile] = target
		return after, true, nil
	})
	if err != nil {
		return res, err
	}
	res.Staged = target
	return res, nil
}

// payloadsFor fetches version v's payload of every pack this home has used (a failure only means
// the first build after the swap fetches it).
func payloadsFor(ctx context.Context, c Config, v string) {
	packs := filepath.Join(versionsDir(c.Home.dir), v, "packs")
	ents, _ := os.ReadDir(packs)
	for _, e := range ents {
		stub := filepath.Join(packs, e.Name())
		p, err := ReadPackPayload(stub)
		if err != nil || p == nil {
			continue
		}
		if used, _ := os.ReadDir(filepath.Join(c.Home.dir, payloadsDir, p.Pack)); len(used) == 0 {
			continue
		}
		_, _ = InstallOwnedPackPayload(ctx, c.Home, PackFetch{Stub: stub, Payload: p, Base: c.Base})
	}
}

func exeName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

// preFlightTimeout bounds the new version's jk --version.
var preFlightTimeout = 30 * time.Second

// preFlight runs exe --version, which must print "jk <version>".
func preFlight(ctx context.Context, exe, version string) error {
	ctx, cancel := context.WithTimeout(ctx, preFlightTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, exe, "--version")
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return err
	}
	if got := strings.TrimSpace(out.String()); got != "jk "+version {
		return fmt.Errorf("it says %q", got)
	}
	return nil
}

// Swap is what SwapStaged did.
type Swap struct {
	From, To string
}

// SwapStaged makes the staged version current, with its trial and notice, when there is one, it is
// not refused, it is not the current one already, and its files are the ones it was installed with.
// The daemon calls it only while no job runs and none can start. A swap away from a version the
// kept index withdraws leaves no rollback target but the one before it.
func SwapStaged(o Owned) (Swap, error) {
	home := o.dir
	var sw Swap
	err := activate(o, func(now pointers) (pointers, bool, error) {
		v := now[stagedFile]
		if v == "" {
			return nil, false, nil
		}
		after := maps.Clone(now)
		after[stagedFile] = ""
		if v == now["current"] || slices.Contains(Refused(home), v) || !dirExists(filepath.Join(versionsDir(home), v, "bin")) {
			return after, true, nil
		}
		if err := VerifyInstalled(home, v, nil); err != nil {
			// Fetched again by the next check.
			return after, true, nil
		}
		cur := now["current"]
		after["current"] = v
		after["previous"] = cur
		if _, w := KeptIndex(home).Successor(cur); w {
			after["previous"] = ""
			if p := now["previous"]; p != "" && p != v && dirExists(filepath.Join(versionsDir(home), p)) {
				after["previous"] = p
			}
		}
		after[trialFile] = "trial " + v + " " + cur
		after[noticeFile] = v + " " + cur
		sw = Swap{From: cur, To: v}
		return after, true, nil
	})
	if err != nil {
		return Swap{}, err
	}
	return sw, nil
}
