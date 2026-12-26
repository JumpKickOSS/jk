package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/fstamp"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/releasetree"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// lockState is the workspace's jk-lock.toml as one job reads it: each resolving pack's stored
// section, handed back to it unread, and the mode its deps/resolve runs in.
//
// A pack whose section was produced from the manifests as they are now (the lock's recorded
// input digest for the pack matches Workspace.LockInputs) resolves frozen: the lock is the truth
// and nothing is solved. A pack whose inputs moved, or that has no section yet, resolves in lock
// mode: it keeps what still holds, solves the rest, and the job writes the new section back. A
// request to freshen the lock resolves in update mode. jk lock never resolves frozen (relock).
type lockState struct {
	file   string
	home   string          // the jk home, where a write is noted (writeLockFile)
	lock   *workspace.Lock // as read; nil when there is none or it does not parse
	inputs map[string]string
	// foreign is a lock file that exists and is not jkd's (another tool's, or another version's):
	// a build never overwrites it, so the packs resolve in lock mode each time and nothing is
	// stored, until the user asks for a lock.
	foreign error
	// badLine and badText are the first line of a foreign lock its parse names (an unresolved
	// merge's first conflict marker), 0 and "" when none.
	badLine int
	badText string
	// replace is a job that asked for the lock itself (jk lock, jk update, a relock): it writes the
	// lock whatever the file holds. Of these only a whole jk lock gets as far over a foreign one (unusable),
	// as the foreign one's error tells the user to do.
	replace bool
	// packMembers is each pack's members in the workspace: a section a plan of only some of them
	// answered is not recorded as produced from the inputs as they are (write).
	packMembers map[string][]string
	// sources are the git repositories' pins this job included projects at (sourceFetch), nil
	// when it included none: write records them over the lock's of the same names.
	sources []workspace.SourcePin
	// form is the form the lock names (0: none, the record missing, or no file): the parsed
	// lock's where it parses, else its TOML document's (readFile); none from a file that does not parse. exists says there is a file;
	// owned that the root has a jk.toml, so it holds a lock whether a pack locks anything or not;
	// stale that the file is of a form older than any this jk reads as it is (release.ReadsSince),
	// so it is not parsed: regenerating it is resolving anew. frozen is why this job may not write
	// the project's files by itself (release.UpdatesOff, "" when it may), and explicit that the job is
	// the write itself (jk lock, jk update), which writes all the same
	// (docs/design/project-form.md).
	form                 int
	exists, owned, stale bool
	// lostRows and lostPins are what a file that was not read (unread) held beside its form and
	// inputs, as its table headers say: rows of a pack or a git dependency's commit, and toolchain
	// pins. A lock that held neither loses nothing when it is replaced.
	lostRows, lostPins bool
	frozen             string
	explicit           bool
	// wrote is every file of the project the job wrote by itself, for its outcome.
	wrote []protocol.FileWrite
	// ci is the variable that says the job's environment is a CI's (ci.Name), "" for none, whatever frozen names. There a job writes no lock by
	// itself (write): only one that is the write (explicit), or whose request asked for a fresh lock
	// (asked: --update-lock), does.
	ci    string
	asked bool
	// ships is a job whose results leave this machine (shipping) or are a release, release one that
	// makes a release from a git checkout, whatever its verb: it is made from the lock its commit
	// holds, or not at all, a fresh lock asked for or not (held). atHead asks git whether that commit
	// holds the file as it is (releasetree.Committed). tag is the release tag, cut a job of jk
	// release's own, before it: with verb, what the refusal says to do (remedy).
	ships, release bool
	// sealed is a job at a release's checkout, whatever its verb: it writes nothing into the tree by
	// itself (atRelease), so a lock its plan moved stays as it is.
	sealed bool
	atHead func() error
	tag    string
	verb   string
	cut    bool
}

// newer reports whether the lock is of a form newer than this jk's: nothing reads or writes it.
func (ls *lockState) newer() bool { return ls.form > release.Form }

// needsForm reports whether the project's record is not at this jk's form: a lock of an older form
// or of none (one that parses or a stale one), or no lock where the root's jk.toml asks for one. A
// foreign lock (one that does not parse) is not this: a build leaves it alone; jk lock replaces it
// with one at this form.
func (ls *lockState) needsForm() bool {
	if ls.foreign != nil {
		return ls.replace // jk lock writes a new lock over it, at this form
	}
	if ls.newer() {
		return false
	}
	return ls.exists && ls.form < release.Form || !ls.exists && ls.owned
}

// unread reports whether there is a lock and nothing of it was read: jk lock must write over it.
func (ls *lockState) unread() bool { return ls.stale || ls.foreign != nil }

// mayWrite reports whether this job may bring the project to this jk's form.
func (ls *lockState) mayWrite() bool { return ls.frozen == "" || ls.explicit }

// wiringAlone reports whether the root holds no lock and no jk.toml asks for one (a go.mod or a
// package.json alone): there the AGENTS.md marker is the only record of the project's form, and
// no lock is made to carry it (docs/design/project-form.md).
func (ls *lockState) wiringAlone() bool { return !ls.exists && !ls.owned }

// wiringNote is what a job that may not write (frozen) says of an older wiring it leaves (a
// well-formed marker of an older form, read where the lock does not vouch for it), "" for
// nothing. With the off switch off CI it is a notice naming jk agents, the one case where a
// person brings the wiring current by hand (the caller says it to a person once per daemon and
// root: offNotice); in CI, the switch set or not, nothing reads the wiring, and where it is a
// root's only record (wiringAlone) it is an info fact (in a root with a lock, the lock's
// absentNote says it).
func (ls *lockState) wiringNote(root string) (msg string, notice bool) {
	if ls.mayWrite() || !ls.wiringAlone() && !ls.needsForm() {
		return "", false
	}
	m := agents.ReadMarker(root)
	if !m.Older() {
		return "", false
	}
	if ls.ci == "" {
		return fmt.Sprintf("%s is at form %d and %s: jk agents brings the wiring to form %d", agents.GuideFile, m.Form, ls.frozen, release.Form), true
	}
	if !ls.wiringAlone() {
		return "", false
	}
	return fmt.Sprintf("%s is at form %d; jk reads it as it is and writes nothing by itself here: %s", agents.GuideFile, m.Form, ls.frozen), false
}

// absentNote is the info line of a job that may not write (frozen) and runs from a record not at
// this jk's form as it is, or "".
func (ls *lockState) absentNote() string {
	if !ls.needsForm() || ls.mayWrite() || ls.stale {
		return ""
	}
	switch {
	case !ls.exists:
		return workspace.LockName + " is missing, and jk writes none by itself here: " + ls.frozen
	case ls.form == 0:
		return workspace.LockName + " names no form; jk reads it as it is and writes nothing by itself here: " + ls.frozen
	}
	return fmt.Sprintf("%s is at form %d; jk reads it as it is and writes nothing by itself here: %s", workspace.LockName, ls.form, ls.frozen)
}

// refusal is the error that stops the job before it plans, or nil: a lock of a newer form (an
// older jkd than the project's), or, where the job may not write, a stale lock, which it would
// have to regenerate. A pipeline never breaks only because a release appeared: a record it reads
// as it is (a missing one, or an older form from release.ReadsSince on) does not refuse.
func (ls *lockState) refusal(version string) error {
	if ls.newer() {
		return formRefusal(release.NewerRefusal(workspace.LockName, ls.form, version))
	}
	if ls.stale && !ls.mayWrite() {
		return formRefusal(release.FrozenRefusal(workspace.LockName, ls.form, ls.frozen, version))
	}
	return nil
}

// formRefusal is a job's refusal over the project's form: its diagnostic is coded FormCode, as
// the client's check's is.
type formRefusal string

func (e formRefusal) Error() string { return string(e) }

// unusable is the error of a job that writes the lock and is not the whole workspace's jk lock (one
// with -m or --update-lock, jk update, the relock after an edit or a release, or the jobs of a release
// before it) over one that does not parse, or nil: only jk lock alone, which resolves every member, writes over that.
func (ls *lockState) unusable() error {
	if ls.foreign == nil {
		return nil
	}
	return errors.New(ls.brokenText() + ": resolve it, or run jk lock (for the whole workspace) to write it again")
}

// editable is why no manifest may be edited over this lock, which the relock after the edit would
// not write over, or nil. update is jk update, which writes over a lock of an older form everywhere.
func (ls *lockState) editable(version string, update bool) error {
	ls.explicit = ls.explicit || update
	if err := ls.refusal(version); err != nil {
		return err
	}
	return ls.unusable()
}

// readLockState reads the workspace's lock for a job; frozen is why it may not write the project's
// files by itself (Pipeline.FormFrozen; "" when it may).
func readLockState(home string, w *workspace.Workspace, freshen bool, frozen string) (*lockState, map[string]json.RawMessage, map[string]string) {
	ls := &lockState{home: home, file: filepath.Join(w.Root, workspace.LockName), inputs: w.LockInputs(), packMembers: map[string][]string{},
		frozen: frozen}
	for _, id := range w.IDs() {
		for _, p := range w.Member(id).Packs {
			ls.packMembers[p] = append(ls.packMembers[p], id)
		}
	}
	ls.readFile()
	if _, err := os.Stat(filepath.Join(w.Root, workspace.ManifestName)); err == nil {
		ls.owned = true
	}
	locks := map[string]json.RawMessage{}
	modes := map[string]string{}
	for pk, in := range ls.inputs {
		if pk == "core" {
			continue
		}
		switch {
		case freshen:
			modes[pk] = protocol.ResolveUpdate
		case ls.lock != nil && len(ls.lock.Packs[pk]) > 0 && ls.lock.Inputs[pk] == in:
			// A lock of an older form from release.ReadsSince on, or of none, is in this form's
			// layout: it is read as any lock is, and regenerating it is writing it back at this
			// form, which needs no resolve and no network. A stale one is not read (ls.lock nil).
			modes[pk] = protocol.ResolveFrozen
		default:
			modes[pk] = protocol.ResolveLock
		}
		if ls.lock != nil && len(ls.lock.Packs[pk]) > 0 {
			locks[pk] = ls.lock.Packs[pk]
		}
	}
	return ls, locks, modes
}

// ciName is the variable that says a job's environment (else jkd's) is a CI's, "" when none does.
func (p *Pipeline) ciName(env map[string]string) string {
	return ci.Name(p.jobGetenv(env))
}

// jobGetenv reads a job's variable: its client's environment env, else jkd's own.
func (p *Pipeline) jobGetenv(env map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		v, _ := p.cfg.LookupEnv(k)
		return v
	}
}

// FormFrozen is why a job whose client's environment is env may not write the project's files by
// itself (the AGENTS.md refresh after a build): the off switch or CI (release.UpdatesOff), each
// read from env first and from jkd's own environment after; "" when it may.
func (p *Pipeline) FormFrozen(env map[string]string) string {
	why, _ := release.UpdatesOff(p.cfg.Home, func(k string) (string, bool) {
		if v, ok := env[k]; ok {
			return v, true
		}
		return p.cfg.LookupEnv(k)
	})
	return why
}

// relock turns every frozen mode into lock mode: the job asked for the lock itself (jk lock), so no
// pack takes the lock as the truth because its manifests did not move. The recorded inputs cover
// the manifests only; a lock missing a row a build demands (a compiler plugin's pin, a tool's, a
// guard pack's, deleted by hand) is completed in lock
// mode, every version and digest it holds kept, and is up to date only when the pack's answer is
// the section it was given. A build still reads it frozen and names jk lock, which now fixes it.
func relock(modes map[string]string) {
	for pk, mode := range modes {
		if mode == protocol.ResolveFrozen {
			modes[pk] = protocol.ResolveLock
		}
	}
}

// readFile reads the lock file into ls. The form is trusted only from a lock that parses: this
// jk's lock (ParseLock), whose form is its own, else a TOML document whose form key names a form
// this jk does not read as it is (a newer one, or one older than release.ReadsSince, regenerated
// by resolving anew). Any other file that does not parse (an unresolved merge's conflict markers,
// a TOML error, a key this jk does not know at a form it reads) names no form: it is foreign, a
// build never writes it, and every job warns of it (brokenWarning) until it is resolved or jk lock
// replaces it.
func (ls *lockState) readFile() {
	ls.read()
	if !ls.unread() {
		return
	}
	if data, err := os.ReadFile(ls.file); err == nil {
		ls.lostRows, ls.lostPins = rowTable.Match(data), pinTable.Match(data)
	}
}

// The headers of the tables a lock holds rows and pins in, wherever they are in a file that may not
// parse.
var (
	rowTable = regexp.MustCompile(`(?m)^\s*\[+(pack\.|\[source)`)
	pinTable = regexp.MustCompile(`(?m)^\s*\[\[toolchain\]`)
)

func (ls *lockState) read() {
	l, err := readLockCached(ls.file)
	ls.exists = l != nil || err != nil
	if err == nil {
		if l != nil {
			ls.form = l.Form
		}
		if ls.newer() {
			return
		}
		if ls.form > 0 && ls.form < release.ReadsSince {
			ls.stale = true
			return
		}
		ls.lock = l
		return
	}
	if data, rerr := os.ReadFile(ls.file); rerr == nil {
		if form, derr := workspace.DocumentForm(ls.file, data); derr == nil && (form > release.Form || form > 0 && form < release.ReadsSince) {
			ls.form, ls.stale = form, form < release.ReadsSince
			return
		}
		ls.badLine, ls.badText = workspace.LockProblem(data, err)
	}
	ls.foreign = err
}

// LockCode is the code of a diagnostic about the lock.
const LockCode = "core:lock"

// brokenText says that the lock (foreign) does not parse, and where.
func (ls *lockState) brokenText() string {
	at := ""
	if ls.badLine > 0 {
		at = fmt.Sprintf(" at line %d", ls.badLine)
		if ls.badText != "" {
			at += " (" + ls.badText + ")"
		}
	}
	return workspace.LockName + " does not parse" + at
}

// brokenWarning is the warning of a job over a lock that does not parse (foreign), or nil: a
// person must act on it, so every job says so until it is fixed.
func (ls *lockState) brokenWarning() *protocol.Diagnostic {
	if ls.foreign == nil || ls.replace {
		return nil
	}
	d := &protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: LockCode,
		Message: ls.brokenText() + ", so jk resolved without it and wrote nothing: resolve it or run jk lock"}
	if ls.badLine > 0 {
		d.Location = &protocol.Location{File: ls.file, Line: ls.badLine}
	}
	return d
}

// staleText says that the stale lock was not read, and what to do.
func (ls *lockState) staleText() string {
	return fmt.Sprintf("%s is at form %d, older than any this jk reads, so jk resolved without it: run jk lock", workspace.LockName, ls.form)
}

// unreadWarning is the warning of an answer that writes no lock (jk deps, jk why, jk export) made
// without the one that is there (it does not parse, or is stale), or nil: what it says is not of
// the versions that lock names.
func (ls *lockState) unreadWarning() *protocol.Diagnostic {
	if ls.stale {
		return &protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: LockCode, Message: ls.staleText()}
	}
	return ls.brokenWarning()
}

// replacedWarning is the warning of a job that wrote its lock over one it did not read (stale, or
// one that does not parse), or nil: the rows and pins the old one held are gone, and a person must
// read the difference and pin again what a verb had pinned there. One that held neither lost
// nothing. The message names a few of the members resolved where they were not all of them; its
// data has every one.
func (ls *lockState) replacedWarning(plan *pack.Plan) *protocol.Diagnostic {
	if !ls.unread() || !ls.lostRows && !ls.lostPins {
		return nil
	}
	var said []string
	ids := slices.Sorted(maps.Keys(plan.Members))
	if ls.lostRows {
		what := "every version was chosen anew"
		if !ls.coversAll(plan) {
			what = "each version of " + some(ids, 3) + " was chosen anew, and the other members' will be"
		}
		said = append(said, what)
	}
	if ls.lostPins {
		said = append(said, "run jk toolchain pin again for what it pinned")
	}
	was := "did not parse"
	if ls.stale {
		was = fmt.Sprintf("was at form %d, which this jk does not read", ls.form)
	}
	d := &protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: LockCode,
		Message: workspace.LockName + " " + was + ": " + strings.Join(said, "; ")}
	if ls.lostRows {
		d.Data, _ = json.Marshal(map[string][]string{"members": ids})
	}
	return d
}

// some is the first most of all, and how many more there are.
func some(all []string, most int) string {
	if len(all) <= most {
		return strings.Join(all, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(all[:most], ", "), len(all)-most)
}

// write stores the sections the plan's packs answered, when any differs from what the lock holds
// or was produced from other inputs, and with stamp the form line of this jk: only settleLock
// stamps, with the wiring beside it. Without it the lock keeps the form it named. A lock nobody
// changed is not rewritten. A lock this job may not write (held) is left, and is the error.
func (ls *lockState) write(plan *pack.Plan, stamp bool) (bool, error) {
	if ls.newer() || ls.sealed && !ls.explicit && !ls.asked {
		return false, nil // what a sealed job says of a moved lock is snapshotWarning
	}
	if err := ls.held(plan); err != nil {
		return false, err
	}
	if ls.foreign != nil && !ls.replace {
		return false, nil // left as it is; the job's warning said so (brokenWarning)
	}
	l, moved := ls.sections(plan)
	if len(plan.Locks) == 0 && !moved && (!stamp || ls.wiringAlone()) {
		return false, nil // nothing to lock; where no jk.toml asks for a lock, the form makes none
	}
	if !moved && !stamp && !ls.stale && ls.foreign == nil {
		return false, nil
	}
	if ls.stale && !stamp {
		return false, errors.New(ls.staleText())
	}
	if stamp {
		l.Form = release.Form
	}
	before := fileSum(ls.file)
	err := writeLockFile(ls.home, ls.file, l)
	if data, eerr := l.Encode(); eerr == nil {
		// One that failed after its rename (writeLockFile) wrote the file all the same.
		if after := sumHex(data); after != before && (err == nil || fileSum(ls.file) == after) {
			ls.wrote = append(ls.wrote, protocol.FileWrite{Path: ls.file, Before: before, After: after})
		}
	}
	return true, err
}

// fileSum is the digest of the file at path as an outcome names it (protocol.FileWrite), "" where
// there is none to read.
func fileSum(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return sumHex(b)
}

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// sections is the lock as the plan's packs answered it, its form as read, and whether anything in
// it differs from the lock read (nothing kept of a foreign one, which jk lock replaces whole).
func (ls *lockState) sections(plan *pack.Plan) (*workspace.Lock, bool) {
	l := cloneLock(ls.lock)
	if l == nil || ls.foreign != nil {
		l = &workspace.Lock{}
	}
	changed := false
	if srcs, moved := ls.sourcePins(plan); moved {
		l.Sources, changed = srcs, true
	}
	if ls.replace {
		// The section of a pack that builds no member any more: nobody answers for it.
		for pk := range l.Packs {
			if _, builds := ls.inputs[pk]; !builds {
				delete(l.Packs, pk)
				delete(l.Inputs, pk)
				changed = true
			}
		}
	}
	for pk, sec := range plan.Locks {
		if l.Packs == nil {
			l.Packs = map[string]json.RawMessage{}
		}
		if l.Inputs == nil {
			l.Inputs = map[string]string{}
		}
		in := ls.inputs[pk]
		if !ls.covers(pk, plan) && l.Inputs[pk] != in {
			// A plan of some of the pack's members (jk build -m) answered for those alone: the
			// others are absent from the section, or as an older resolve left them. Recorded as
			// fresh, the next build of the whole workspace would read it frozen and refuse every
			// member it lacks; unrecorded, that build resolves in lock mode and records it whole.
			in = ""
		}
		if !sameJSON(l.Packs[pk], sec) || l.Inputs[pk] != in {
			l.Packs[pk] = sec
			if in == "" {
				delete(l.Inputs, pk)
			} else {
				l.Inputs[pk] = in
			}
			changed = true
		}
	}
	return l, changed
}

// held is why this job may not write a lock whose sections moved (errLockHeld), nil when it may or
// none did: on a CI a job that did not ask for the lock, and anywhere one that makes a release from
// a git checkout, asked or not, since what it ships would then be in no commit's lock: that one is
// held by a current lock too where its commit does not hold the file (fault).
// jk lock is never held.
func (ls *lockState) held(plan *pack.Plan) error {
	if ls.explicit || ls.newer() || !ls.release && (ls.ci == "" || ls.asked) {
		return nil
	}
	if ls.foreign != nil && !ls.ships {
		return nil // the job's warning said so (brokenWarning)
	}
	if f := ls.fault(plan); f.state != "" {
		return errLockHeld{lockFault: f, ci: ls.ci, ships: ls.ships, remedy: ls.remedy(f)}
	}
	return nil
}

// The states of a lock that is not the one a job's plan was made from.
const (
	lockMissing     = "is missing"
	lockMoved       = "is out of date"
	lockBroken      = "does not parse"
	lockUncommitted = "is not committed"
	lockUnread      = "cannot be compared with the one HEAD holds"
)

// lockFault is a state of the lock (state, "" for none) and, where git could not say, its reason.
type lockFault struct{ state, why string }

func (f lockFault) String() string {
	if f.why == "" {
		return f.state
	}
	return f.state + " (" + f.why + ")"
}

// fault is what the lock is where the plan was not made from it as it is, and for a release where
// it was but the commit does not hold the file (ignored by git, or hidden from its status), "" for
// neither. A plan that locks nothing asks nothing of the file.
func (ls *lockState) fault(plan *pack.Plan) lockFault {
	if _, moved := ls.sections(plan); moved {
		switch {
		case ls.foreign != nil:
			return lockFault{state: lockBroken}
		case !ls.exists:
			return lockFault{state: lockMissing}
		}
		return lockFault{state: lockMoved}
	}
	if ls.release && len(plan.Locks)+len(ls.sources) > 0 {
		switch err := ls.atHead(); {
		case errors.Is(err, releasetree.ErrNotHeld):
			return lockFault{state: lockUncommitted}
		case err != nil:
			return lockFault{lockUnread, err.Error()}
		}
	}
	return lockFault{}
}

// remedy is what makes the release's lock the one its commit holds, for a job that makes a release
// from a git checkout ("" for any other): the tag moves to the new commit where there is one, and a
// snapshot is the way out for a verb that makes one, where git status will show the lock jk lock
// writes.
func (ls *lockState) remedy(f lockFault) string {
	if !ls.release {
		return ""
	}
	hidden := f.state == lockUncommitted || releasetree.Hidden(context.Background(), ls.file)
	fix := "run jk lock, commit the file"
	switch {
	case f.state == lockUnread:
		return "fix what git names and run this again"
	case f.state == lockUncommitted:
		fix = "commit the file"
	}
	if hidden {
		fix += " (out of .gitignore, if a line there names it)"
	}
	if ls.cut {
		return fix + " and run jk release again"
	}
	fix += ", move the tag " + ls.tag + " there and run this again"
	if !hidden && !publishes(ls.verb) && effectOf(ls.verb) == makesArtifacts {
		fix += "; to make a snapshot instead, run jk lock and run this again"
	}
	return fix
}

// SnapshotCode is the diagnostic code of a run at a release tag that is of a snapshot all the same.
const SnapshotCode = "core:snapshot"

// snapshotWarning is the warning of a verb that makes nothing for others and so runs at the
// release tag without the lock its commit holds (f): what it built on the way, and what its tests
// saw, is version, not the release.
func (ls *lockState) snapshotWarning(f lockFault, version string) string {
	went := "is of " + version
	if f.state != lockUncommitted && f.state != lockUnread {
		went = "went on with what it resolved, as " + version
	}
	return fmt.Sprintf("HEAD is %s but %s %s, so this run %s, not the release: %s", ls.tag, workspace.LockName, f, went, ls.remedy(f))
}

// shipping reports whether the job sends what it builds away from this machine: jk publish (a dry
// run says what one would do, so it is held to the same), and jk image when it pushes, which its
// pack plans in the publish stage.
func shipping(verb string, plan *pack.Plan) bool {
	if verb != "image" {
		return publishes(verb)
	}
	for _, a := range plan.Actions {
		if a.Stage == string(sched.StagePublish) {
			return true
		}
	}
	return false
}

// errLockHeld is a lock whose sections moved and that its job may not write. A job that ships, or
// whose build is a release, ends with it, before it schedules anything. Any other goes on with what
// it resolved, and the text is its warning: every job says it until the lock is written (jk lock)
// and committed; nothing it resolved is kept, so each resolves again.
type errLockHeld struct {
	lockFault
	ci string // the CI's variable
	// ships is a job that uploads or makes a release; remedy what one that makes a release from a
	// git checkout does about it (lockState.remedy), "" for any other.
	ships  bool
	remedy string
}

func (e errLockHeld) Error() string {
	if e.remedy != "" {
		return fmt.Sprintf("%s %s, and a release is made only from the lock its commit holds: %s", workspace.LockName, e.lockFault, e.remedy)
	}
	if e.ships {
		return fmt.Sprintf("%s %s, and jk writes no lock by itself on a CI (%s is set) nor uploads what it made from another: run jk lock and commit the file, or pass --update-lock", workspace.LockName, e.state, e.ci)
	}
	return fmt.Sprintf("%s %s, and jk writes no lock by itself on a CI (%s is set): this run went on with what it resolved; run jk lock and commit the file", workspace.LockName, e.state, e.ci)
}

// writeLockFile is the one writer of a lock file: never a lower form over a higher one, whoever
// asks (a job, the IDE sync, jk toolchain pin), the file read again just before.
//
// The write is noted under the jk home first (ownwrite), and the note dropped when the write
// fails before the file holds its bytes: a watch of the tree knows it for jk's own and is not woken by it, while a person's edit
// of the lock still wakes it.
func writeLockFile(home, file string, l *workspace.Lock) error {
	if held, _, err := workspace.ReadForm(file); err == nil && held > l.Form && held > 0 {
		return fmt.Errorf("%s is at form %d and this jk writes form %d at most: it is left as it is", workspace.LockName, held, release.Form)
	}
	data, err := l.Encode()
	if err != nil {
		return err
	}
	if err := ownwrite.Note(home, file, data); err != nil {
		return err
	}
	if err := writeDurable(file, data, 0o644); err != nil {
		// A write that failed before its rename leaves the old bytes: no write of jk's for a watch
		// to excuse. One that failed after it (the directory's sync) landed, and keeps its note.
		if got, rerr := os.ReadFile(file); rerr != nil || !bytes.Equal(got, data) {
			ownwrite.Drop(home, file)
		}
		return err
	}
	return nil
}

// writeDurable is cas.WriteFileDurable (a test's stand-in for a write that fails at a given step).
var writeDurable = cas.WriteFileDurable

// sourcePins is the [[source]] rows the lock is to hold after the job, and whether they differ
// from its own: the job's pins over the lock's, or, when jk lock or jk update planned every member
// (replace), the job's pins alone, so a git dependency no member names any more leaves the lock.
func (ls *lockState) sourcePins(plan *pack.Plan) ([]workspace.SourcePin, bool) {
	var held []workspace.SourcePin
	if ls.lock != nil && ls.foreign == nil {
		held = ls.lock.Sources
	}
	base := held
	if ls.replace && ls.coversAll(plan) {
		base = nil
	}
	out := mergeSources(base, ls.sources)
	return out, !slices.Equal(out, held)
}

// coversAll reports whether plan planned every member of every pack that answered a section.
func (ls *lockState) coversAll(plan *pack.Plan) bool {
	for pk := range plan.Locks {
		if !ls.covers(pk, plan) {
			return false
		}
	}
	return true
}

// mergeSources is held with each pin of got in place of held's pin of the same name, in name
// order. A build keeps a pin no member of its plan asked for (another member's, under -m).
func mergeSources(held, got []workspace.SourcePin) []workspace.SourcePin {
	out := slices.Clone(held)
	for _, p := range got {
		i := slices.IndexFunc(out, func(h workspace.SourcePin) bool { return h.Name == p.Name })
		if i >= 0 {
			out[i] = p
		} else {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, func(a, b workspace.SourcePin) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// covers reports whether plan planned every member of pack pk the workspace has (true when the
// workspace's members are not known, as in a test's lockState).
func (ls *lockState) covers(pk string, plan *pack.Plan) bool {
	ids, ok := ls.packMembers[pk]
	if !ok {
		return true
	}
	for _, id := range ids {
		if _, ok := plan.Members[id]; !ok {
			return false
		}
	}
	return true
}

func sameJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// lockReads remembers the last parse of each lock file under its size and mtime: a large lock
// (or another tool's, which is parsed only to be refused) is not parsed again by every job.
var lockReads sync.Map // string -> lockRead

type lockRead struct {
	stamp fstamp.Stamp
	lock  *workspace.Lock
	err   error
}

// readLockCached is workspace.ReadLock through lockReads. The lock handed out is the caller's to
// change: its maps are copies.
func readLockCached(file string) (*workspace.Lock, error) {
	taken := time.Now() // before the stat: a slow parse is no reason to trust its stamp
	st, _, err := fstamp.Stat(file)
	if err != nil {
		return workspace.ReadLock(file)
	}
	if v, ok := lockReads.Load(file); ok {
		r := v.(lockRead)
		if r.stamp == st {
			return cloneLock(r.lock), r.err
		}
	}
	l, err := workspace.ReadLock(file)
	if !st.RacyNow(taken) {
		lockReads.Store(file, lockRead{stamp: st, lock: l, err: err})
	} else {
		lockReads.Delete(file)
	}
	return cloneLock(l), err
}

// readLockAsJob is the lock in file as a job takes it: nil for none, and for one of a form this jk
// does not read, whose pins bind nothing (lockState.readFile). form is the form that one names, 0
// where the lock was read; err says that and where the file does not parse.
func readLockAsJob(file string) (l *workspace.Lock, form int, err error) {
	ls := &lockState{file: file}
	ls.readFile()
	if ls.newer() || ls.stale {
		return nil, ls.form, nil
	}
	if ls.foreign != nil {
		return nil, 0, errors.New(ls.brokenText())
	}
	return ls.lock, 0, nil
}

func cloneLock(l *workspace.Lock) *workspace.Lock {
	if l == nil {
		return nil
	}
	c := *l
	c.Inputs = maps.Clone(l.Inputs)
	c.Packs = maps.Clone(l.Packs)
	c.Toolchains = slices.Clone(l.Toolchains)
	return &c
}

// offNotice is the severity of the updates-off notice of root's older wiring: a notice the first
// time this daemon says it for root, info after it. The severity decides, never the renderer: a
// person hears it once (info is -v), the agents' channels (-O jsonl, the details) every time.
func (p *Pipeline) offNotice(root string) protocol.Severity {
	if _, told := p.offTold.LoadOrStore(root, true); told {
		return protocol.SeverityInfo
	}
	return protocol.SeverityNotice
}
