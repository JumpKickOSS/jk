package release

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/osfile"
)

// Activation (docs/design/release.md, "Activation: one lock, one journal"): what is current in a
// home changes only here, under one home-wide lock (<home>/versions/activation.lock), whoever
// changes it: the daemon's swap, a rollback after a failed trial, jk self update and jk self
// rollback. Each change is journaled: the pointers before and after are written durably to
// <home>/versions/activating first, then the steps run (each idempotent: the binaries copied in, the
// packs, the pointers), and the journal is removed last. A jk or daemon that starts and finds a
// journal finishes the change, or undoes it when it cannot, under the lock (Recover) before
// anything else.

const (
	activationLockFile = "activation.lock"
	intentFile         = "activating"
	// intentTmp is the record on its way in: one name (only the lock's holder writes it), so a
	// kill that leaves it is found by the same stat that finds a record.
	intentTmp = ".activating.tmp"
)

// pointerFiles are the files under <home>/versions an activation sets, in the order it writes
// them: what is current last but for the trial, which says the change is done.
var pointerFiles = []string{stagedFile, noticeFile, "previous", "current", trialFile}

// pointers are the values of pointerFiles ("" absent).
type pointers map[string]string

func readPointers(home string) pointers {
	p := pointers{}
	for _, n := range pointerFiles {
		p[n] = readLine(home, n)
	}
	return p
}

func (h *homeFS) readPointers() pointers {
	p := pointers{}
	for _, n := range pointerFiles {
		p[n] = h.readLine(n)
	}
	return p
}

// stepHook, when set (tests), runs before each step of an activation by its name; an error stops
// the activation there. errKilled stops it as a kill would: no undo, the journal left behind.
var stepHook func(step string) error

var errKilled = errors.New("killed (test)")

func step(name string) error {
	if stepHook != nil {
		return stepHook(name)
	}
	return nil
}

// The activation lock is tried, never waited on, by everything a person did not ask to change
// the installed jk: the daemon (a busy lock is no swap, no stage and no cleanup this time, and
// never held job admission), an ordinary invocation finishing a record (busy: it runs as the binary
// it is, a coherent one since it runs) and the trial. Only a person's verbs (jk self update,
// rollback, status and activate, the installers through jk self activate, jk cache clean) wait for
// it (Wait), up to lockWaitLimit, saying after lockNoticeAfter who holds it. A holder that died
// holds nothing: the lock is the open file's, released by the system when its process ends (flock
// on Unix; on Windows LockFileEx's lock, released when the process's handles close).
var (
	lockWaitLimit   = 30 * time.Second
	lockNoticeAfter = 2 * time.Second
	lockPoll        = 100 * time.Millisecond
)

// holderFile, beside the lock, says who holds it: "<pid> <unix> <what it does>" (Doing).
const holderFile = "activation.holder"

// Doing is what this process says it does while it holds the activation lock: its program and
// first words ("jk self update"), unless set.
var Doing = defaultDoing()

func defaultDoing() string {
	if len(os.Args) == 0 {
		return "jk"
	}
	words := []string{strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")}
	for _, a := range os.Args[1:] {
		if len(words) == 3 {
			break
		}
		if !strings.HasPrefix(a, "-") {
			words = append(words, a)
		}
	}
	return strings.Join(words, " ")
}

// Wait is how a person's verb takes the activation lock: waiting up to lockWaitLimit, and telling
// Say (when set) after lockNoticeAfter who holds it.
type Wait struct {
	Say func(line string)
}

// BusyError is the activation lock held by another process when it was only tried.
type BusyError struct{ Holder string }

func (e *BusyError) Error() string {
	return "the installed jk is being changed by " + e.Holder
}

// IsBusy reports whether err is a tried lock found busy.
func IsBusy(err error) bool {
	var b *BusyError
	return errors.As(err, &b)
}

// holder describes who holds home's lock, and its PID (0 unknown).
func holder(home string) (string, int) {
	b, err := os.ReadFile(filepath.Join(versionsDir(home), holderFile))
	f := strings.SplitN(strings.TrimSpace(string(b)), " ", 3)
	if err != nil || len(f) < 3 {
		// Absent, empty or cut short: the holder has not said yet (or is not jk).
		return "another jk (unknown process)", 0
	}
	pid, perr := strconv.Atoi(f[0])
	at, aerr := strconv.ParseInt(f[1], 10, 64)
	if perr != nil || aerr != nil || pid <= 0 {
		return "another jk (unknown process)", 0
	}
	since := time.Since(time.Unix(at, 0)).Round(time.Second)
	return fmt.Sprintf("%s (pid %d, for %s)", f[2], pid, since), pid
}

func endHint(pid int) string {
	switch {
	case pid <= 0:
		return ""
	case runtime.GOOS == "windows":
		return fmt.Sprintf(" (Stop-Process -Id %d)", pid)
	}
	return fmt.Sprintf(" (kill %d)", pid)
}

// RealHome is home made absolute with its links resolved: the one directory an activation writes
// into.
func RealHome(home string) (string, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	return osfile.EvalLinks(abs)
}

// CheckLayout fails unless the home's bin, versions, packs and pack-payloads are each its own
// directory, or absent: a link (or a junction) leading anywhere would let an activation write outside the home
// it was asked to change, into another home's bin say. home is a RealHome. An activation checks it
// again under the lock, through the root it writes through (lockHome).
func CheckLayout(home string) error {
	h, err := openHome(home)
	if err != nil {
		return err
	}
	defer h.close()
	return h.checkLayout()
}

// plan is what one activation changes: given the pointers now, the pointers after, or ok false
// when there is nothing to do (another holder of the lock did the work first).
type plan func(now pointers) (after pointers, ok bool, err error)

// how is how an activation runs: waiting for the lock (a person's verb), copying the current
// version in again even when it stays current, and explicit: a person's choice of version, which
// supersedes any record an interrupted activation left instead of finishing it (recovery never
// moves a home away from what an explicit install asked for).
type how struct {
	wait             *Wait
	recopy, explicit bool
	// keys are trusted beside the home's and the built-in ones (a person's jk self update's).
	keys Keys
}

// activate runs one activation, tried (the daemon, the trial): a record left by an earlier one
// finished first, then p's change recorded, applied, and the record removed; a change that fails
// part way is undone.
func activate(o Owned, p plan) error { return activateHow(o, p, how{}) }

func activateHow(o Owned, p plan, ho how) error {
	h, unlock, err := lockHome(o, ho.wait)
	if err != nil {
		return err
	}
	defer unlock()
	if ho.explicit {
		h.sweep()
		if err := h.clearIntent(); err != nil {
			return err
		}
	} else if _, err := h.recoverLocked(); errors.Is(err, errNewerRecord) {
		return &BusyError{Holder: "a newer jk, whose record of an interrupted change (" + h.abs("versions/"+intentFile) + ") only it can finish"}
	} else if err != nil {
		return err
	}
	before := h.readPointers()
	if err := checkPointers(h.dir, before); err != nil {
		if !ho.explicit {
			return err
		}
		// A person's install or update repairs it: what it asks for is all that counts.
		before = pointers{}
	}
	after, ok, err := p(before)
	if !ok || err != nil {
		return err
	}
	recopy := ho.recopy || ho.explicit
	if v := after["current"]; v != "" && (v != before["current"] || recopy) {
		if _, err := h.verify(v, ho.keys); err != nil {
			return err
		}
	}
	if err := step("intent"); err != nil {
		return err
	}
	if err := h.writeIntent(before, after); err != nil {
		return err
	}
	from := before["current"]
	if recopy {
		from = ""
	}
	if err := h.apply(from, after, ho.keys); err != nil {
		if errors.Is(err, errKilled) {
			return err
		}
		if uerr := h.apply(after["current"], before, ho.keys); uerr != nil {
			return fmt.Errorf("%w; undoing it: %v (the next jk finishes or undoes it)", err, uerr)
		}
		return errors.Join(err, h.clearIntent())
	}
	if err := step("clear"); err != nil {
		return err
	}
	return h.clearIntent()
}

// sweep removes the temporaries an activation makes, which a kill can leave: the binaries' and
// pointers' temporary files, and packs directories on their way in or out. It runs under the lock
// (recovery, an explicit activation, the cleanup), so none of them is another's in progress.
func (h *homeFS) sweep() {
	for _, g := range sweepGlobs() {
		for _, m := range h.glob(g) {
			_ = h.removeAll(m) // an aside a process still runs from (Windows) goes at a later sweep
		}
	}
	// The other files of versions are written without the lock: a temporary of one is removed once
	// the process that wrote it is gone.
	for _, m := range h.glob("versions/.*.tmp-*") {
		if fi, err := h.root.Lstat(fromSlash(m)); err == nil && tempLeft(h.dir, m, fi.ModTime()) {
			_ = h.remove(m)
		}
	}
	// A version unpacked beside its place, or moved aside, by a fetch or an installer that stopped
	// before it renamed: no lock covers those (two CI jobs fetch at once), so one goes only once it
	// is a day old, past any fetch still writing it.
	for _, g := range staleAsideGlobs {
		for _, m := range h.glob(g) {
			if fi, err := h.root.Lstat(fromSlash(m)); err == nil && staleAside(fi.ModTime(), time.Now()) {
				_ = h.removeAll(m)
			}
		}
	}
}

// staleAsideGlobs are the unpacked or moved-aside versions of a fetch (versions/<v>.part-<n>,
// versions/<v>.old-<n>) or an installer (install.ps1's versions/<v>.part among them), relative to
// the home.
var staleAsideGlobs = []string{"versions/*.part-*", "versions/*.part", "versions/*.old-*"}

// staleAside reports whether an aside last changed at mod is old enough at now to go: a day.
func staleAside(mod, now time.Time) bool { return now.Sub(mod) > 24*time.Hour }

// sweepGlobs are the leftovers of a stopped activation the sweep removes, relative to the home.
func sweepGlobs() []string {
	globs := []string{"bin/.*.new-*", "bin/*.old-*", "packs.new-*", "packs.old-*", "versions/" + intentTmp}
	for _, n := range append(slices.Clone(pointerFiles), intentFile) {
		globs = append(globs, "versions/."+n+".tmp-*")
	}
	return globs
}

// apply makes the home what to says: the binaries and packs of its current version (when it is not
// from, the version current before), verified then and there, then every pointer.
func (h *homeFS) apply(from string, to pointers, keys Keys) error {
	if v := to["current"]; v != "" && v != from {
		want, err := h.verify(v, keys)
		if err != nil {
			return err
		}
		if err := h.placeVersion(v, want); err != nil {
			return err
		}
	}
	for _, n := range pointerFiles {
		if err := step("pointer " + n); err != nil {
			return err
		}
		if err := h.setPointer(n, to[n]); err != nil {
			return err
		}
	}
	return nil
}

func (h *homeFS) setPointer(name, val string) error {
	rel := "versions/" + name
	if val == "" {
		if err := h.remove(rel); err != nil {
			return err
		}
		return h.syncDir("versions")
	}
	return h.writeSynced(rel, []byte(val+"\n"))
}

// placeVersion copies version v's executables into <home>/bin (jkx linked beside jk) and its packs
// into <home>/packs, each file checked as it is copied against want (v's record, verified).
func (h *homeFS) placeVersion(v string, want map[string]string) error {
	src := "versions/" + v
	if !h.isDir(src + "/bin") {
		return fmt.Errorf("version %s is not installed under %s", v, h.abs("versions"))
	}
	if err := h.mkdirAll("bin"); err != nil {
		return err
	}
	ents, err := fs.ReadDir(h.root.FS(), src+"/bin")
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		if err := step("bin " + e.Name()); err != nil {
			return err
		}
		sum := want["bin/"+e.Name()]
		if sum == "" {
			return fmt.Errorf("jk %s: bin/%s is not one of the files it was installed with", v, e.Name())
		}
		if !h.holds("bin/"+e.Name(), src+"/bin/"+e.Name(), sum) {
			if err := h.copyIn(src+"/bin/"+e.Name(), "bin/"+e.Name(), sum); err != nil {
				return err
			}
		}
		switch e.Name() {
		case "jk":
			err = h.linkAlias("bin", "jk", args.JkxName)
		case "jk.exe":
			err = h.linkAlias("bin", "jk.exe", args.JkxName+".exe")
		}
		if err != nil {
			return err
		}
	}
	if err := h.syncDir("bin"); err != nil {
		return err
	}
	if !h.isDir(src + "/packs") {
		return nil
	}
	if err := step("packs"); err != nil {
		return err
	}
	tmp := "packs.new-" + tempSuffix()
	if err := h.copyTree(src+"/packs", tmp, src, want); err != nil {
		_ = h.removeAll(tmp)
		return err
	}
	if h.exists("packs") {
		old := "packs.old-" + tempSuffix()
		if err := h.renameHeld("packs", old, "packs"); err != nil {
			_ = h.removeAll(tmp)
			return err
		}
		defer func() { _ = h.removeAll(old) }()
	}
	if err := h.renameHeld(tmp, "packs", "packs"); err != nil {
		return err
	}
	return h.syncDir(".")
}

// The journal: "before <file> <value>" and "after <file> <value>" lines, one per pointer file.
func (h *homeFS) writeIntent(before, after pointers) error {
	var b strings.Builder
	for _, side := range []struct {
		name string
		p    pointers
	}{{"before", before}, {"after", after}} {
		for _, n := range pointerFiles {
			fmt.Fprintf(&b, "%s %s %s\n", side.name, n, side.p[n])
		}
	}
	tmp := "versions/" + intentTmp
	f, err := h.root.OpenFile(fromSlash(tmp), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	return h.writeSyncedTo(f, tmp, "versions/"+intentFile, []byte(b.String()))
}

type intentState int

const (
	intentOK intentState = iota
	intentBroken
	intentNewer
)

// parseIntent reads a record: whole (every pointer on both sides), broken (cut short, or lines of
// another shape), or a newer jk's (well formed, naming a pointer this jk does not know).
func parseIntent(b []byte) (before, after pointers, state intentState) {
	before, after = pointers{}, pointers{}
	newer := false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.SplitN(sc.Text(), " ", 3)
		if len(f) < 2 || (f[0] != "before" && f[0] != "after") || f[1] == "" {
			return nil, nil, intentBroken
		}
		if !slices.Contains(pointerFiles, f[1]) {
			newer = true
			continue
		}
		val := ""
		if len(f) == 3 {
			val = strings.TrimSpace(f[2])
		}
		if f[0] == "before" {
			before[f[1]] = val
		} else {
			after[f[1]] = val
		}
	}
	switch {
	case len(after) != len(pointerFiles) || len(before) != len(pointerFiles):
		return nil, nil, intentBroken
	case checkPointers("", before) != nil || checkPointers("", after) != nil:
		return nil, nil, intentBroken
	case newer:
		return nil, nil, intentNewer
	}
	return before, after, intentOK
}

func (h *homeFS) clearIntent() error {
	if err := h.remove("versions/" + intentFile); err != nil {
		return err
	}
	return h.syncDir("versions")
}

// Recovery is what Recover did.
type Recovery struct {
	// Done: a record was finished, undone or removed.
	Done bool
	// Warning, when set, is for the person, once: a record that could be neither finished nor
	// undone, or not read, was removed (what it said is in the text).
	Warning string
}

// errNewerRecord is a record with a pointer this jk does not know: a newer jk wrote it, and only it
// can finish it. It is left alone, and this jk goes on as when the lock is busy.
var errNewerRecord = errors.New("the record of an interrupted change names a pointer this jk does not know (a newer jk's): left for it")

// Recover finishes, or undoes, an activation a kill or a failure left recorded in o. It costs
// one stat when there is none: every jk calls it before anything else (when it is installed in
// the home it is asked to use: Own), and the daemon when it starts. It only tries the lock: busy,
// or a record a newer jk left, it does nothing, and this jk runs as the binary it is.
func Recover(o Owned) (Recovery, error) {
	if o.IsZero() {
		return Recovery{}, nil
	}
	if _, err := os.Lstat(filepath.Join(versionsDir(o.dir), intentFile)); err != nil {
		if _, err := os.Lstat(filepath.Join(versionsDir(o.dir), intentTmp)); err != nil {
			return Recovery{}, nil
		}
	}
	return recoverWith(o, nil)
}

// RecoverWaiting is Recover for a person's verb (jk self status): it waits for the lock.
func RecoverWaiting(o Owned, w *Wait) (Recovery, error) {
	if o.IsZero() {
		return Recovery{}, nil
	}
	if _, err := os.Lstat(filepath.Join(versionsDir(o.dir), intentFile)); err != nil {
		return Recovery{}, nil
	}
	return recoverWith(o, w)
}

func recoverWith(o Owned, w *Wait) (Recovery, error) {
	h, unlock, err := lockHome(o, w)
	if IsBusy(err) {
		return Recovery{}, nil
	}
	if err != nil {
		return Recovery{}, err
	}
	defer unlock()
	r, err := h.recoverLocked()
	if errors.Is(err, errNewerRecord) {
		return Recovery{}, nil
	}
	return r, err
}

func (h *homeFS) recoverLocked() (Recovery, error) {
	p := h.abs("versions/" + intentFile)
	b, err := h.readFile("versions/" + intentFile)
	if errors.Is(err, os.ErrNotExist) {
		// No record, but perhaps what a kill left before one was written (its temporary file):
		// nothing was changed yet, so it only goes.
		h.sweep()
		return Recovery{}, nil
	}
	if err != nil {
		return Recovery{}, err
	}
	before, after, state := parseIntent(b)
	switch state {
	case intentNewer:
		return Recovery{}, errNewerRecord
	case intentBroken:
		h.sweep()
		return Recovery{Done: true, Warning: fmt.Sprintf("removed %s, an unreadable record of an interrupted change of the installed jk (%q)", p, clip(b))},
			h.clearIntent()
	}
	r := Recovery{Done: true}
	// Forward: the binaries are copied whatever is in bin now (the kill may have come mid-copy),
	// each version verified then and there; one that no longer verifies is not placed, and the
	// version before is put back instead, verified the same way.
	if err := h.apply("", after, nil); err != nil {
		if errors.Is(err, errKilled) {
			return r, err
		}
		if uerr := h.apply("", before, nil); uerr != nil {
			if errors.Is(uerr, errKilled) {
				return r, uerr
			}
			h.sweep()
			return r, errors.Join(fmt.Errorf("%s changed jk %s to %s, and neither can be made current (%v; %v): run the installer to repair this home",
				p, orNone(before["current"]), orNone(after["current"]), err, uerr), h.clearIntent())
		}
		r.Warning = fmt.Sprintf("%s changed jk %s to %s, which cannot be made current (%v): undone, and removed",
			p, orNone(before["current"]), orNone(after["current"]), err)
	}
	h.sweep()
	return r, h.clearIntent()
}

func orNone(v string) string {
	if v == "" {
		return "(none)"
	}
	return v
}

func clip(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

// installedRecord is <home>/versions/<v>/INSTALLED: written when the version is unpacked from an
// archive checked against the signed SHA256SUMS ("archive <name> <sha256>"), then one
// "<sha256>  <path>" line per file of its bin and packs and its FORM, by path in byte order: jk
// and both installers write the same bytes for one tree. Beside it the release's SHA256SUMS and
// its signature, as fetched, tie the record to a release key (VerifyInstalled).
const (
	installedRecord = "INSTALLED"
	sumsFile        = "SHA256SUMS"
	sumsSigFile     = "SHA256SUMS.sig"
)

// WriteInstalled records dir's archive and its files' digests (dir is a version just unpacked),
// and keeps the release's signed SHA256SUMS beside the record.
func WriteInstalled(dir, archive, digest string, sums, sig []byte) error {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	return writeInstalledIn(r, ".", archive, digest, sums, sig)
}

// writeInstalledIn is WriteInstalled of dir under root, read and written through it.
func writeInstalledIn(root *os.Root, dir, archive, digest string, sums, sig []byte) error {
	h := &homeFS{dir: root.Name(), root: root}
	var b strings.Builder
	fmt.Fprintf(&b, "archive %s %s\n", archive, digest)
	// The files by path in byte order, all together: install.sh (LC_ALL=C sort) and install.ps1
	// (an ordinal sort) write the same bytes, and an installer keeps a copy jk fetched only when
	// its record is byte for byte the one it would write (TestInstalledRecordSameEverywhere).
	var files []string
	for _, sub := range []string{"bin", "packs"} {
		top := path.Join(dir, sub)
		if !h.isDir(top) {
			continue
		}
		err := fs.WalkDir(root.FS(), top, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type().IsRegular() {
				files = append(files, strings.TrimPrefix(p, path.Clean(dir)+"/"))
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	// FORM too: the form a version reads is an input of the CI's choice (SelectForForm), held to
	// the record as its binary is.
	if fi, err := root.Lstat(fromSlash(path.Join(dir, FormFile))); err == nil && fi.Mode().IsRegular() {
		files = append(files, FormFile)
	}
	slices.Sort(files)
	for _, f := range files {
		sum, err := h.digest(path.Join(dir, f))
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s  %s\n", sum, f)
	}
	for _, f := range []struct {
		name string
		b    []byte
	}{{sumsFile, sums}, {sumsSigFile, sig}, {installedRecord, []byte(b.String())}} {
		if err := root.WriteFile(fromSlash(path.Join(dir, f.name)), f.b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// installedArchive is the archive and digest version v was unpacked from ("" none recorded).
func installedArchive(home, v string) (name, digest string) {
	b, err := os.ReadFile(filepath.Join(versionsDir(home), v, installedRecord))
	if err != nil {
		return "", ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) != 3 || f[0] != "archive" {
		return "", ""
	}
	return f[1], f[2]
}

// VerifyInstalled checks that version v is a signed release, unpacked as it was published: the
// SHA256SUMS kept beside it verifies against a key this jk trusts (built in, the home's
// [release] trusted-keys, or extra: the keys a person's jk self update was given), it lists the
// archive INSTALLED records with the same digest, and the files under bin and packs are the ones
// recorded (none changed, missing or added). Anything else is never made current: a directory laid
// out by hand, a record written by hand, a version unpacked by an older installer. An activation
// verifies again under its lock, and checks each file as it copies it.
func VerifyInstalled(home, v string, extra Keys) error {
	if !ValidVersion(v) {
		return fmt.Errorf("%q is not a release version", v)
	}
	real, err := RealHome(home)
	if err != nil {
		return err
	}
	h, err := openHome(real)
	if err != nil {
		return err
	}
	defer h.close()
	_, err = h.verify(v, extra)
	return err
}

// verify is VerifyInstalled through the home's root; it returns v's recorded file digests by path
// under versions/<v> (bin/jk, packs/...).
func (h *homeFS) verify(v string, extra Keys) (map[string]string, error) {
	if !ValidVersion(v) {
		return nil, fmt.Errorf("%q is not a release version", v)
	}
	dir := "versions/" + v
	again := fmt.Sprintf("install it again with the installer or jk self update %s", v)
	b, err := h.readFile(dir + "/" + installedRecord)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("jk %s has no record of what was installed (%s): %s", v, h.abs(dir+"/"+installedRecord), again)
	}
	if err != nil {
		return nil, err
	}
	sums, err1 := h.readFile(dir + "/" + sumsFile)
	sig, err2 := h.readFile(dir + "/" + sumsSigFile)
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("jk %s has no signed SHA256SUMS beside its record (%s): %s", v, h.abs(dir), again)
	}
	keys, err := HomeKeys(h.dir)
	if err != nil {
		return nil, err
	}
	if err := append(keys, extra...).Verify(sums, sig); err != nil {
		return nil, fmt.Errorf("jk %s: %s: %w: %s", v, h.abs(dir+"/"+sumsFile), err, again)
	}
	table, err := ParseSums(sums)
	if err != nil {
		return nil, fmt.Errorf("jk %s: %w", v, err)
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	head := strings.Fields(lines[0])
	if len(head) != 3 || head[0] != "archive" || table[head[1]] == "" || table[head[1]] != head[2] {
		return nil, fmt.Errorf("jk %s: %s names an archive (%q) its signed SHA256SUMS does not list with that digest: %s", v, installedRecord, lines[0], again)
	}
	want := map[string]string{}
	for _, l := range lines[1:] {
		sum, p, ok := strings.Cut(l, "  ")
		if !ok || !fs.ValidPath(p) {
			return nil, fmt.Errorf("jk %s: %s: a line of another shape: %q", v, installedRecord, l)
		}
		want[p] = sum
	}
	// A record lacking a line the current format requires is not one of an intact version: every
	// release ships its FORM, and a record without it (an earlier jk's) is refused, never read as
	// form 0. fetch then replaces the copy (a cache of a signed archive).
	if _, ok := want[FormFile]; !ok {
		return nil, fmt.Errorf("jk %s: %s lists no %s: %s", v, h.abs(dir+"/"+installedRecord), FormFile, again)
	}
	for _, sub := range []string{"bin", "packs"} {
		if !h.isDir(dir + "/" + sub) {
			continue
		}
		err := fs.WalkDir(h.root.FS(), dir+"/"+sub, func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			if _, ok := want[p[len(dir)+1:]]; !ok {
				return fmt.Errorf("jk %s: %s is not one of the files it was installed with", v, p[len(dir)+1:])
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for p, sum := range want {
		got, err := h.digest(dir + "/" + p)
		if err != nil {
			return nil, fmt.Errorf("jk %s: %w", v, err)
		}
		if got != sum {
			return nil, fmt.Errorf("jk %s: %s changed since it was installed (sha256 %s, installed as %s)", v, p, got, sum)
		}
	}
	return want, nil
}

// VerifiedForm is the form installed version v reads, by its FORM file as INSTALLED records it,
// once v verifies (VerifyInstalled, which refuses a record that lists no FORM): an error when it
// does not.
func VerifiedForm(home, v string, extra Keys) (int, error) {
	real, err := RealHome(home)
	if err != nil {
		return 0, err
	}
	h, err := openHome(real)
	if err != nil {
		return 0, err
	}
	defer h.close()
	want, err := h.verify(v, extra)
	if err != nil {
		return 0, err
	}
	sum := want[FormFile] // verify refuses a record without it
	b, err := h.readFile("versions/" + v + "/" + FormFile)
	if err != nil {
		return 0, err
	}
	got := sha256.Sum256(b)
	if hex.EncodeToString(got[:]) != sum {
		return 0, fmt.Errorf("jk %s: %s changed since it was installed", v, FormFile)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("jk %s: %s holds %q, not a form", v, FormFile, b)
	}
	return n, nil
}

// holds reports whether rel is a file of its own (no link) with the digest sum and src's
// permissions already: a placement has nothing to copy (a recovery undoing a change that never
// reached bin).
func (h *homeFS) holds(rel, src, sum string) bool {
	fi, err := h.root.Lstat(fromSlash(rel))
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if si, err := h.root.Stat(fromSlash(src)); err != nil || si.Mode().Perm() != fi.Mode().Perm() {
		return false
	}
	d, err := h.digest(rel)
	return err == nil && d == sum
}

func (h *homeFS) digest(rel string) (string, error) {
	f, err := h.root.Open(fromSlash(rel))
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
