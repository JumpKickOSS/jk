package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// The part of jk release that changes the checkout: the tag, the version moved on, the relock and
// the commit of both, or none of it. One rule holds for all of it, and for --undo: jk discards and
// commits no byte it did not write itself. So the bytes of each file are held before its first
// write, and the digest of what jk wrote after it: a file is put back only while it still holds
// what jk wrote, and is left and named otherwise. All of it is in a record in the git directory
// before the first change, so a release that a kill or a power loss cut off is taken back by
// --undo exactly as a step that fails takes it back here.

// heldFile is a file as it was before jk's first write to it.
type heldFile struct {
	Gone bool        `json:"gone,omitempty"`
	Link string      `json:"link,omitempty"` // a symlink jk replaces: where it led
	Data []byte      `json:"data,omitempty"`
	Mode fs.FileMode `json:"mode,omitempty"`
}

func (h heldFile) sum() string {
	switch {
	case h.Gone:
		return ""
	case h.Link != "":
		return linkSum(h.Link)
	}
	return byteSum(h.Data)
}

func byteSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func linkSum(to string) string { return "link:" + to }

// holdFile is the file at path as it is now, no link followed at path itself.
func holdFile(path string) (heldFile, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return heldFile{Gone: true}, nil
	}
	if err != nil {
		return heldFile{}, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		to, err := os.Readlink(path)
		return heldFile{Link: to}, err
	}
	if !fi.Mode().IsRegular() {
		return heldFile{}, fmt.Errorf("%s is no regular file", path)
	}
	b, err := os.ReadFile(path)
	return heldFile{Data: b, Mode: fi.Mode().Perm()}, err
}

// cutFile is one file a release changes, or may change.
type cutFile struct {
	Path   string   `json:"path"` // resolved (resolvedPath)
	Before heldFile `json:"before"`
	// Wrote says jk wrote it, or is about to; After is the digest of what it writes, "" for a
	// removal. Mixed says a person's edit was in it when jk wrote it.
	Wrote bool   `json:"wrote,omitempty"`
	After string `json:"after,omitempty"`
	Mixed bool   `json:"mixed,omitempty"`
}

// now is the digest of the file as it is; an unreadable one is like no other.
func (f *cutFile) now() string {
	h, err := holdFile(f.Path)
	if err != nil {
		return "unreadable: " + err.Error()
	}
	return h.sum()
}

// jks reports whether the file holds what jk wrote and nothing else.
func (f *cutFile) jks() bool { return f.Wrote && !f.Mixed && f.now() == f.After }

// last is the digest a job sees when nobody but jk wrote the file.
func (f *cutFile) last() string {
	switch {
	case f.Wrote:
		return f.After
	case f.Before.Link != "":
		if b, err := os.ReadFile(f.Path); err == nil {
			return byteSum(b) // a job reads through the link
		}
	}
	return f.Before.sum()
}

// replace writes data to the file at path, as long as it still is what want says.
func (f *cutFile) replace(data []byte, mode fs.FileMode, want string) error {
	err := cas.WriteFileAtomicIf(f.Path, data, mode, func() error {
		if f.now() != want {
			return errors.New("it was edited meanwhile")
		}
		return nil
	})
	if err != nil {
		return err
	}
	return os.Chmod(f.Path, mode) // the umask may have narrowed it
}

// putBack restores the file as it was before the release; the caller has seen it to be jks.
func (f *cutFile) putBack() error {
	switch {
	case f.Before.Gone:
		return os.Remove(f.Path)
	case f.Before.Link != "":
		if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return os.Symlink(f.Before.Link, f.Path)
	}
	mode := f.Before.Mode
	if fi, err := os.Stat(f.Path); err == nil {
		mode = fi.Mode().Perm()
	}
	return f.replace(f.Before.Data, mode, f.After)
}

// releaseRecord is what jk release changed, or is about to, in a checkout: a file per release in
// the checkout's git directory, there from before the first change until --undo took it back.
type releaseRecord struct {
	Version string `json:"version"`
	Next    string `json:"next"`
	Tag     string `json:"tag"`
	TagID   string `json:"tagId,omitempty"` // the tag object made; empty until it is
	Head    string `json:"head"`            // the commit released
	Dir     string `json:"dir"`             // the project, relative to the checkout
	// Commit is the version commit and Parent the one before it; empty until it is made, when the
	// release is whole.
	Commit string `json:"commit,omitempty"`
	Parent string `json:"parent,omitempty"`
	// Files is what the release changes; Added is those of them it named to git (add -N), by their
	// path in the checkout. Both go once the commit is made.
	Files []*cutFile `json:"files,omitempty"`
	Added []string   `json:"added,omitempty"`
	// ID is this release's own, random: the tag's message and the reflog of the version commit
	// carry it, so what jk made is known where it was cut off before it recorded it.
	ID string `json:"id"`
	// Push and Upload are what is to follow the version commit; Publishing is what is uploaded and
	// where to, from before its first byte; Done says all of it ended, or failed and was said to.
	Push       bool     `json:"push,omitempty"`
	Upload     bool     `json:"upload,omitempty"`
	Publishing []string `json:"publishing,omitempty"`
	Done       bool     `json:"done,omitempty"`

	adopted bool // adopt took the version commit from the reflog, and it is not on record yet

	file string // where it is kept
	top  string // the checkout, resolved: a file in it is recorded relative to it, as it may move
	git  gitRunner
}

// open reports whether something of a release with no version commit is still there to take back.
func (r *releaseRecord) open() (bool, error) {
	if r.Commit != "" {
		return false, nil
	}
	id, _, err := r.madeTag()
	if err != nil {
		return false, err
	}
	return id != "" || slices.ContainsFunc(r.Files, func(f *cutFile) bool { return f.jks() && f.now() != f.Before.sum() }), nil
}

// madeTag is the id of the tag jk made while it still is that one, else "" and whether another tag
// stands under the name. A record cut off right after the tag was made has no object: then the tag
// is jk's when its message carries the release's ID.
func (r *releaseRecord) madeTag() (id string, other bool, err error) {
	at, err := r.git.object("refs/tags/" + r.Tag)
	switch {
	case err != nil || at == "":
		return "", false, err
	case r.TagID != "":
		if at == r.TagID {
			return at, false, nil
		}
		return "", true, nil
	}
	kind, _, err := r.git.ask("cat-file", "-t", at)
	if err != nil {
		return "", false, err
	}
	text, _, err := r.git.ask("cat-file", "-p", at)
	if err != nil {
		return "", false, err
	}
	if r.ID != "" && kind == "tag" && slices.Contains(strings.Split(text, "\n"), r.mark()) {
		return at, false, nil
	}
	return "", true, nil
}

// mark is the line of the tag's message that says whose it is.
func (r *releaseRecord) mark() string { return "jk-release: " + r.ID }

// reflogAction begins the reflog entry of the version commit.
func (r *releaseRecord) reflogAction() string { return "jk release " + r.ID }

// madeCommit is the version commit git made of this release, by HEAD's reflog; "" for none, or
// where no reflog is kept.
func (r *releaseRecord) madeCommit() (string, error) {
	// No plumbing prints a reflog's messages.
	out, _, err := r.git.ask("log", "-g", "--no-show-signature", "--no-color", "-n", "50", "--format=%H %gs", "HEAD")
	for _, l := range strings.Split(out, "\n") {
		if id, said, ok := strings.Cut(l, " "); ok && r.ID != "" && strings.HasPrefix(said, r.reflogAction()+":") {
			return id, nil
		}
	}
	return "", err
}

// done records that nothing of the release is left to do, or to say.
func (r *releaseRecord) done() {
	r.Done = true
	_ = r.save(false)
}

// unfinished is what a release that was cut off after its version commit still lacks and what to
// run, "" when it lacks nothing. One that was to be neither pushed nor uploaded is whole: that is
// said once, unless dry.
func (r *releaseRecord) unfinished(dry bool) string {
	if r.Commit == "" || r.Done {
		return ""
	}
	pushed, silent := false, ""
	if r.Push {
		remotes, err := r.git.remotes()
		if err != nil {
			return err.Error()
		}
		for _, m := range remotes {
			id, ok := remoteTag(r.git, m, r.Tag)
			if pushed = pushed || id != ""; !ok {
				silent = m
			}
		}
	}
	msg := r.Version + " was cut off after its version commit: tag " + r.Tag + " and the commit were made, and "
	undo := ", or `jk release --undo` to take it back"
	switch {
	case !r.Push && !r.Upload:
		if !dry {
			r.done()
		}
		return msg + "it was neither pushed nor uploaded, as asked; `jk release` again releases " + r.Next + undo
	case pushed && !r.Upload:
		if !dry {
			r.done()
		}
		return ""
	}
	var run []string
	switch {
	case len(r.Publishing) > 0:
		msg += "its upload began (" + strings.Join(r.Publishing, ", ") + ") and may not be whole"
		undo = ""
	case pushed:
		msg += "it was pushed but not uploaded"
		undo = ""
	case silent != "":
		msg += "whether it was pushed could not be seen: " + silent + " did not answer"
	default:
		msg += "it was neither pushed nor uploaded"
	}
	if r.Push && !pushed {
		run = append(run, "`git push --follow-tags`")
	}
	if r.Upload {
		run = append(run, "`jk publish` in a checkout of "+r.Tag, "delete "+r.file)
	}
	return msg + "; to finish it run " + strings.Join(run, ", then ") + undo
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// recordsDir is where a checkout keeps its releases' records: its git directory, a linked
// worktree's own. A git that failed is the error, in its own words.
func recordsDir(git gitRunner) (string, error) {
	out, said, err := git.exec("rev-parse", "--absolute-git-dir")
	switch d := strings.TrimSpace(out); {
	case err != nil:
		return "", fmt.Errorf("git could not say where it keeps this checkout's records: %w", gitError(out, said, err))
	case d == "":
		return "", errors.New("git names no directory of its own here")
	default:
		return filepath.Join(filepath.FromSlash(d), "jk-releases"), nil
	}
}

// recordFile is where the record of the release of head as tag is kept in dir.
func recordFile(dir, head, tag string) string {
	return filepath.Join(dir, recordStem(head)+unsafeName.ReplaceAllString(tag, "_")+".json")
}

func recordStem(head string) string { return head[:min(12, len(head))] + "-" }

// lockReleases takes the checkout's release lock, which the process's end lets go: one release, or
// undo, at a time. busy says who holds it. A dry run holds it too, and makes no file for it.
func lockReleases(git gitRunner, dry bool) (unlock func(), busy string) {
	unlock = func() {}
	dir, err := recordsDir(git)
	if err != nil {
		return unlock, err.Error()
	}
	path, pid := filepath.Join(dir, "lock"), filepath.Join(dir, "pid")
	if dry {
		if _, err := os.Stat(path); err != nil {
			return unlock, ""
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return unlock, "could not lock the checkout for a release: " + err.Error()
	}
	free, ok, err := cas.TryLockFile(path)
	switch {
	case err != nil:
		return unlock, "could not lock the checkout for a release: " + err.Error()
	case !ok:
		who := ""
		if b, err := os.ReadFile(pid); err == nil && len(b) > 0 {
			who = " (pid " + string(b) + ")"
		}
		return unlock, "a release is running here" + who + ": wait until it ends"
	case dry:
		return free, ""
	}
	_ = os.WriteFile(pid, []byte(strconv.Itoa(os.Getpid())), 0o600)
	return func() { _ = os.Remove(pid); free() }, ""
}

// staleRecord is why no record can be made of the release of head as tag, "" when one can: another
// is there, of a release that is not at HEAD any more, or git did not say where to look.
func staleRecord(git gitRunner, head, tag string) string {
	dir, err := recordsDir(git)
	if err != nil {
		return err.Error()
	}
	file := recordFile(dir, head, tag)
	if _, err := os.Lstat(file); err != nil {
		return ""
	}
	return "this commit was released as " + tag + " before, and the record of it is still there: delete " + file + " to release it again"
}

// save writes the record, synced: what it says is there before what it says it of. first makes it,
// and refuses where one is there.
func (r *releaseRecord) save(first bool) error {
	if first {
		dir, err := recordsDir(r.git)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		r.file = recordFile(dir, r.Head, r.Tag)
		f, err := os.OpenFile(r.file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		f.Close()
	}
	kept := *r
	kept.Files = nil
	for _, f := range r.Files {
		g := *f
		if rel, ok := osfile.Below(r.top, f.Path); ok {
			g.Path = filepath.ToSlash(rel)
		}
		kept.Files = append(kept.Files, &g)
	}
	b, err := json.Marshal(&kept)
	if err != nil {
		return err
	}
	return cas.WriteFileDurable(r.file, b, 0o600)
}

func (r *releaseRecord) drop() { _ = os.Remove(r.file) }

// findRelease is the record of the release of the project at dir that head is of: its version
// commit, or the commit it released when it has none. Records at head with nothing left to take
// back are dropped; one of head, or of the commit before it, that does not read is an error. The
// caller holds the checkout's release lock.
func findRelease(git gitRunner, home, top, dir, head string) (*releaseRecord, error) {
	if head == "" {
		return nil, nil
	}
	recs, err := recordsDir(git)
	if err != nil {
		return nil, err
	}
	before, err := git.parent(head)
	if err != nil {
		return nil, err
	}
	git.apart, git.dir = true, top
	var found *releaseRecord
	files, _ := filepath.Glob(filepath.Join(recs, "*.json"))
	for _, p := range files {
		b, err := os.ReadFile(p)
		r := &releaseRecord{file: p, git: git, top: resolvedDir(top)}
		if err == nil && len(b) == 0 {
			r.drop() // cut off before it said anything, so before any change
			continue
		}
		if err == nil {
			err = json.Unmarshal(b, r)
		}
		if err != nil {
			if name := filepath.Base(p); strings.HasPrefix(name, recordStem(head)) || before != "" && strings.HasPrefix(name, recordStem(before)) {
				return nil, fmt.Errorf("the record of a release here does not read (%v): see that nothing of that release is left (git status, git tag), then delete %s", err, p)
			}
			continue
		}
		if r.Dir != projectIn(top, dir) {
			continue
		}
		if r.Commit != "" && r.Parent == head {
			on, err := r.onABranch()
			if err != nil {
				return nil, err
			}
			if !on {
				r.Head, r.Commit, r.Parent = r.Parent, "", "" // dropped, by an undo cut off or by hand
			}
		}
		if r.Commit != "" && r.Commit != head {
			continue
		}
		for _, f := range r.Files {
			if f.Path = filepath.FromSlash(f.Path); !filepath.IsAbs(f.Path) {
				f.Path = filepath.Join(r.top, f.Path)
			}
		}
		r.claimLock(home)
		if r.Commit == "" && r.Head != head {
			if its, err := r.adopt(head); err != nil {
				return nil, err
			} else if !its {
				continue
			}
		}
		if r.Commit == "" {
			if open, err := r.open(); err != nil {
				return nil, err
			} else if !open {
				r.drop()
				continue
			}
		}
		found = r
	}
	return found, nil
}

// onABranch reports whether a branch still holds the version commit; none does once git has pruned
// it. The commit is looked for among those the branches hold, never asked for by its id: git answers
// the same for a commit it cannot read and one that is gone.
func (r *releaseRecord) onABranch() (bool, error) {
	held, _, err := r.git.ask("rev-list", "--branches", "--remotes", "^"+r.Parent)
	if err != nil { // the parent may be gone too: every commit, then
		held, _, err = r.git.ask("rev-list", "--branches", "--remotes")
	}
	return slices.Contains(strings.Fields(held), r.Commit), err
}

// adopt takes head for the release's version commit, where git made it and no jk lived to record
// it: the reflog says so, or, where none is kept, it follows the commit released and every file in
// it is as jk wrote it.
func (r *releaseRecord) adopt(head string) (bool, error) {
	made, err := r.madeCommit()
	if err != nil {
		return false, err
	}
	parent, err := r.git.parent(head)
	if err != nil {
		return false, err
	}
	if made == head {
		if parent == "" {
			return false, nil
		}
		r.Commit, r.Parent, r.adopted = head, parent, true
		return true, nil
	}
	if parent != r.Head {
		return false, nil
	}
	paths, err := r.committed(head)
	if err != nil || len(paths) == 0 {
		return false, err
	}
	for _, p := range paths {
		f := r.at(filepath.Join(r.top, filepath.FromSlash(p)))
		if f == nil || !f.jks() {
			return false, nil
		}
		in, err := r.inTree(head, p)
		if err != nil {
			return false, err
		}
		if f.After == "" {
			if in != "" {
				return false, nil
			}
			continue
		}
		id, _, err := r.git.ask("hash-object", "--", p)
		if err != nil {
			return false, err
		}
		if id != in {
			return false, nil
		}
	}
	r.Commit, r.Parent, r.Files, r.Added = head, r.Head, nil, nil
	return true, r.save(false)
}

// settleAdopted settles the index of a version commit adopt took, and only then records the commit:
// what stops it, the next look meets again.
func (r *releaseRecord) settleAdopted() error {
	if !r.adopted {
		return nil
	}
	if err := r.settleIndex(r.wrote()); err != nil {
		return err
	}
	r.Files, r.Added, r.adopted = nil, nil, false
	return r.save(false)
}

// claimLock takes the relocked lock for jk's where no job lived to say so: its bytes are the last
// jk noted as its own (ownwrite).
func (r *releaseRecord) claimLock(home string) {
	for _, f := range r.Files {
		if !f.Wrote && filepath.Base(f.Path) == workspace.LockName && f.now() != f.Before.sum() && ownwrite.Holds(home, f.Path) {
			f.Wrote, f.After = true, f.now()
		}
	}
}

// projectIn is dir relative to the checkout at top, slash-separated.
func projectIn(top, dir string) string {
	rel, ok := osfile.Below(resolvedDir(top), resolvedDir(dir))
	if !ok {
		return dir
	}
	return filepath.ToSlash(rel)
}

// resolvedPath is path with the links of its directory resolved, not one at path itself; what of
// it is not there yet stays as it is.
func resolvedPath(path string) string {
	path = filepath.Clean(path)
	dir, base := filepath.Dir(path), filepath.Base(path)
	if dir == path {
		return path
	}
	if d, err := osfile.EvalLinks(dir); err == nil {
		return filepath.Join(d, base)
	}
	return filepath.Join(resolvedPath(dir), base)
}

// resolvedDir is dir, which is there, with every link resolved.
func resolvedDir(dir string) string {
	if d, err := osfile.EvalLinks(dir); err == nil {
		return d
	}
	return filepath.Clean(dir)
}

// move is one file's move to the next version: the file as read, and its new text.
type move struct {
	name string // as the project names it
	file *cutFile
	text string
}

// planMoves reads the manifest at dir, the workspace members whose manifests declare the same
// version, and the [release] files, and is what moving them to next writes. Nothing is written.
func planMoves(dir, version, next string) ([]*move, error) {
	var moves []*move
	at := func(path string) (*move, error) {
		real, err := osfile.EvalLinks(path) // a link stays, the file it leads to moves
		if err != nil {
			return nil, err
		}
		real = resolvedPath(real)
		for _, m := range moves {
			if m.file.Path == real {
				return m, nil
			}
		}
		held, err := holdFile(real)
		if err != nil {
			return nil, err
		}
		return &move{name: path, file: &cutFile{Path: real, Before: held, Wrote: true}, text: string(held.Data)}, nil
	}
	put := func(m *move, text string) {
		m.text, m.file.After = text, byteSum([]byte(text))
		if !slices.Contains(moves, m) {
			moves = append(moves, m)
		}
	}
	manifest := filepath.Join(dir, "jk.toml")
	m, err := at(manifest)
	if err != nil {
		return nil, err
	}
	text := m.text
	if v, ok := workspace.DeclaredVersion(text); !ok || v != version {
		return nil, errors.New("jk.toml no longer declares " + version)
	}
	settings, err := readRelease(text)
	if err != nil {
		return nil, err
	}
	moved, err := workspace.SetVersion(text, next)
	if err != nil {
		return nil, err
	}
	put(m, moved)
	for _, f := range settings.Files {
		m, err := at(filepath.Join(dir, filepath.FromSlash(f.Path)))
		if err != nil {
			return nil, fmt.Errorf("%s: %v", f.Path, err)
		}
		moved, err := workspace.ReplaceGroup(m.text, f.Pattern, next)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", f.Path, err)
		}
		put(m, moved)
	}
	patterns, err := workspace.MemberPatterns(text)
	if err != nil {
		return nil, err
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pat), "jk.toml"))
		for _, p := range matches {
			m, err := at(p)
			if err != nil {
				continue
			}
			if v, ok := workspace.DeclaredVersion(m.text); !ok || v != version {
				continue
			}
			moved, err := workspace.SetVersion(m.text, next)
			if err != nil {
				return nil, err
			}
			put(m, moved)
		}
	}
	return moves, nil
}

// applyMoves writes moves, each only over the bytes it was planned from, and names what it wrote.
func applyMoves(moves []*move) (bumped []string, err error) {
	for _, m := range moves {
		if err := m.file.replace([]byte(m.text), m.file.Before.Mode, m.file.Before.sum()); err != nil {
			return bumped, fmt.Errorf("%s: %v", filepath.Base(m.name), err)
		}
		bumped = append(bumped, m.name)
	}
	return bumped, nil
}

// relockCandidates is every file a relock of the project at dir may write, as it is now: the lock,
// and the wiring it regenerates when it moves the form with what the wiring there names, in dir and
// in every directory above it with a jk.toml, whichever of them jkd takes for the project's root.
// What the job wrote is what its outcome says (protocol.FileWrite).
func relockCandidates(dir string) []*cutFile {
	var out []*cutFile
	seen := map[string]bool{}
	add := func(path string) {
		if real, err := osfile.EvalLinks(path); err == nil && filepath.Base(path) != workspace.LockName {
			path = real // a wiring's link is written through, a lock's replaced
		}
		path = resolvedPath(path)
		if seen[path] {
			return
		}
		seen[path] = true
		if held, err := holdFile(path); err == nil {
			out = append(out, &cutFile{Path: path, Before: held})
		}
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "jk.toml")); err == nil || d == filepath.Clean(dir) {
			for _, f := range append([]string{workspace.LockName, agents.GuideFile}, agents.WiredFiles()...) {
				add(filepath.Join(d, filepath.FromSlash(f)))
			}
			for _, f := range agents.ReadMarker(d).Files {
				add(filepath.Join(d, filepath.FromSlash(f.Path)))
			}
		}
		if filepath.Dir(d) == d {
			return out
		}
	}
}

// releaseCut is one release's change of the checkout, from the tag to the version commit.
type releaseCut struct {
	c              *client
	con            *tui.Console
	git            gitRunner
	top, dir, home string
	rec            releaseRecord
	bumped         []string
	candidates     []*cutFile
	hold           *interruptHold
	left           []string // the files the release changed that are not of this checkout
}

// run tags the release and commits the move to the next version, or takes back what it did of it:
// then msg says why, what was taken back and what was left. The caller says msg, then calls release:
// until then an interrupt ends nothing, or jk could end without a word of what it took back.
func (r *releaseCut) run(ctx context.Context, inv *args.Invocation, offline bool) (code int, msg string) {
	defer r.c.survivePipeClose()()
	r.git.dir = r.top
	r.rec.Dir, r.rec.git, r.rec.top = projectIn(r.top, r.dir), r.git, resolvedDir(r.top)
	r.rec.git.apart = true
	const nothing = "; nothing was tagged or changed"
	// The build ran for as long as it did: what it is about to change is read now, and only then is
	// the tree seen to be clean and at the commit that was built.
	moves, err := planMoves(r.dir, r.rec.Version, r.rec.Next)
	if err != nil {
		return tui.ExitConfig, "could not move jk.toml to " + r.rec.Next + ": " + err.Error() + nothing
	}
	r.candidates = relockCandidates(r.dir)
	if why := releasePreflight(r.git, r.rec.Tag); why != "" {
		return tui.ExitConfig, "the checkout changed during the build" + nothing + ": " + why
	}
	if now, err := r.git.object("HEAD"); err != nil {
		return tui.ExitConfig, err.Error() + nothing
	} else if now != r.rec.Head {
		return tui.ExitConfig, "HEAD moved during the build" + nothing + ": run `jk release` again"
	}
	for _, m := range moves {
		r.rec.Files = append(r.rec.Files, m.file)
	}
	for _, f := range r.candidates {
		if filepath.Base(f.Path) == workspace.LockName && r.rec.at(f.Path) == nil {
			r.rec.Files = append(r.rec.Files, f)
		}
	}

	// From here to the commit an interrupt ends nothing: the step under way ends, and the release
	// is taken back.
	r.hold = r.c.holdInterrupts(func() {
		r.con.Warn(releaseTitle, "interrupted: taking the release of "+r.rec.Version+" back")
	})
	r.rec.ID = rand.Text()
	if err := r.rec.save(true); err != nil {
		return tui.ExitConfig, "could not record the release: " + err.Error() + nothing
	}
	asked := r.git // may ask for a passphrase: it stays at the terminal
	stepCtx, done := r.hold.step()
	asked.ctx = stepCtx
	err = asked.run("tag", "-a", r.rec.Tag, "-m", "Release "+r.rec.Version, "-m", r.rec.mark(), r.rec.Head)
	done()
	id, _, unread := r.rec.madeTag()
	r.rec.TagID = id
	if err != nil {
		return r.undone(tui.ExitConfig, "could not tag "+r.rec.Tag+": "+err.Error())
	}
	if unread != nil {
		return r.undone(tui.ExitConfig, "could not read tag "+r.rec.Tag+": "+unread.Error())
	}
	if r.rec.TagID == "" {
		return r.undone(tui.ExitConfig, "tag "+r.rec.Tag+" was changed as it was made")
	}
	if err := r.rec.save(false); err != nil {
		return r.undone(tui.ExitConfig, "could not record the release: "+err.Error())
	}
	if r.hold.pressed() {
		return r.undone(tui.ExitInterrupted, "")
	}
	if r.bumped, err = applyMoves(moves); err != nil {
		return r.undone(tui.ExitConfig, "could not move jk.toml to "+r.rec.Next+": "+err.Error())
	}
	code = r.c.runJobAt(ctx, inv, "lock", "Lock", r.dir, &protocol.BuildRequest{Offline: offline})
	r.relocked(r.c.wrote)
	if err := r.rec.save(false); err != nil {
		return r.undone(tui.ExitConfig, "could not record the release: "+err.Error())
	}
	if code != tui.ExitOK {
		// The job may have ended before it could say what it wrote (jkd was killed): what changed of
		// what it may write is named.
		for _, f := range r.candidates {
			if r.rec.at(f.Path) == nil && f.now() != f.Before.sum() {
				r.rec.Files = append(r.rec.Files, f)
			}
		}
		return r.undone(code, "relocking failed with jk.toml moved to "+r.rec.Next)
	}
	if r.hold.pressed() {
		return r.undone(tui.ExitInterrupted, "")
	}
	if err := r.commit(); err != nil {
		return r.undone(tui.ExitConfig, err.Error())
	}
	// The release is whole: its record says which commit is its own, for --undo. An interrupt up to
	// the hold's close still takes it back.
	files, added := r.rec.Files, r.rec.Added
	r.rec.Files, r.rec.Added = nil, nil
	err = r.rec.save(false)
	if !r.hold.close() {
		r.rec.Files, r.rec.Added = files, added
		return r.undone(tui.ExitInterrupted, "")
	}
	r.release()
	if err != nil {
		r.con.Warn(releaseTitle, "the release is not on record, so --undo will not find it: "+err.Error())
	}
	return tui.ExitOK, ""
}

// release ends the hold on interrupts, if one is on.
func (r *releaseCut) release() {
	if r.hold != nil {
		r.hold.release()
		r.hold = nil
	}
}

// tagLost is why the tag cannot be taken for the object jk made, "" when it still is that one.
func (r *releaseCut) tagLost() string {
	id, _, err := r.rec.madeTag()
	switch {
	case err != nil:
		return "tag " + r.rec.Tag + " could not be read (" + err.Error() + ")"
	case id == "":
		return "tag " + r.rec.Tag + " is no longer the one jk made"
	}
	return ""
}

// wrote is the paths in the checkout of the files jk wrote.
func (r *releaseRecord) wrote() []string {
	var out []string
	for _, f := range r.Files {
		if rel, ok := osfile.Below(r.top, f.Path); ok && f.Wrote {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	return out
}

func (r *releaseRecord) at(path string) *cutFile {
	if i := slices.IndexFunc(r.Files, func(f *cutFile) bool { return f.Path == path }); i >= 0 {
		return r.Files[i]
	}
	return nil
}

// relocked takes into the record what the relock says it wrote. A file whose bytes were not the
// ones seen before the release held someone's edit when the job wrote it: it is mixed.
func (r *releaseCut) relocked(wrote []protocol.FileWrite) {
	for _, w := range wrote {
		path := resolvedPath(filepath.FromSlash(w.Path))
		f := r.rec.at(path)
		if f == nil {
			if i := slices.IndexFunc(r.candidates, func(f *cutFile) bool { return f.Path == path }); i >= 0 {
				f = r.candidates[i]
			} else {
				f = &cutFile{Path: path, Mixed: true} // never seen: nothing to put back
			}
			r.rec.Files = append(r.rec.Files, f)
		}
		f.Mixed = f.Mixed || w.Before != f.last()
		f.Wrote, f.After = true, w.After
	}
	r.rec.claimLock(r.home)
}

// name is path as messages name it: relative to the project, else to the checkout, else whole.
func (r *releaseCut) name(path string) string {
	for _, d := range []string{r.dir, r.top} {
		if rel, ok := osfile.Below(resolvedDir(d), path); ok {
			return filepath.ToSlash(rel)
		}
	}
	return path
}

// tracked is path in the checkout as git names it, and whether it is this checkout's: under its
// top, and in no other repository there (a submodule, a member with a .git of its own).
func (r *releaseCut) tracked(path string) (rel string, ok bool) {
	top := resolvedDir(r.top)
	if rel, ok = osfile.Below(top, path); !ok {
		return "", false
	}
	for d := filepath.Dir(path); d != top && len(d) > len(top); d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return "", false
		}
	}
	return filepath.ToSlash(rel), true
}

// commit commits what jk wrote, and that alone: the paths are named to git (--only), so whatever
// else is staged or edited stays as it is. The error is all that is said of why.
func (r *releaseCut) commit() error {
	git := r.rec.git
	failed := func(err error) error {
		return fmt.Errorf("could not commit the move to %s: %w", r.rec.Next, err)
	}
	var paths []string
	for _, f := range r.rec.Files {
		if !f.Wrote || !f.Mixed && f.After == f.Before.sum() && f.jks() {
			continue
		}
		if !f.jks() {
			return failed(errors.New(r.name(f.Path) + " was edited while the release ran"))
		}
		rel, ok := r.tracked(f.Path)
		if !ok {
			r.left = append(r.left, f.Path)
			continue
		}
		known, _, err := git.ask("--literal-pathspecs", "ls-files", "--cached", "--", rel)
		if err != nil {
			return failed(err)
		}
		if known == "" {
			_, ignored, err := git.ask("check-ignore", "-q", "--", rel)
			if err != nil {
				return failed(err)
			}
			if ignored || f.After == "" {
				continue // git is not told of it, as before the release
			}
			r.rec.Added = append(r.rec.Added, rel)
		}
		paths = append(paths, rel)
	}
	if len(paths) == 0 {
		return failed(errors.New("git holds none of the files that carry the version"))
	}
	if len(r.rec.Added) > 0 {
		if err := r.rec.save(false); err != nil {
			return failed(err)
		}
		if err := git.run(append([]string{"--literal-pathspecs", "add", "-N", "--"}, r.rec.Added...)...); err != nil {
			return failed(err)
		}
	}
	if now, err := git.object("HEAD"); err != nil {
		return failed(err)
	} else if now != r.rec.Head {
		return errMeanwhile
	}
	asked := r.git
	asked.env = append(slices.Clip(asked.env), "GIT_REFLOG_ACTION="+r.rec.reflogAction())
	ctx, done := r.hold.step()
	defer done()
	asked.ctx = ctx
	err := asked.run(append([]string{"--literal-pathspecs", "commit", "-q", "-m", "Start " + r.rec.Next, "--only", "--"}, paths...)...)
	// Whatever git answered, a commit it made is there; and one somebody else made is not jk's. What
	// cannot be read here, the take-back reads again before it changes anything.
	now, unread := git.object("HEAD")
	if unread != nil {
		return failed(unread)
	}
	made, unread := r.rec.madeCommit()
	if unread != nil {
		return failed(unread)
	}
	if made == "" && err == nil {
		made = now // no reflog is kept
	}
	if made == "" {
		return failed(err)
	}
	parent, unread := git.parent(made)
	if unread != nil {
		return failed(unread)
	}
	r.rec.Commit, r.rec.Parent = made, parent
	if now != made || r.rec.Parent != r.rec.Head {
		return errMeanwhile
	}
	if err := r.rec.settleIndex(paths); err != nil {
		r.con.Warn(releaseTitle, "git's index is behind the version commit ("+err.Error()+"): `git status` shows what `git reset` brings up to it")
	}
	return nil
}

// errMeanwhile is a commit somebody made between the release's look at HEAD and its own commit, or
// right after that: what is released is not what HEAD holds.
var errMeanwhile = errors.New("a commit was made while the release ran")

// settleIndex brings git's index to the version commit for the paths it holds, where a hook left it
// behind (one that adds what it formatted, or git add -A: the commit has it, the index git
// prepared before has not): ours are the paths jk named to git; another only where the index still
// is as before the commit, since anything else somebody staged.
func (r *releaseRecord) settleIndex(ours []string) error {
	behind, err := r.behind(ours)
	if err != nil {
		return err
	}
	return r.resetIndex(behind)
}

// behind is the paths settleIndex brings up to the version commit.
func (r *releaseRecord) behind(ours []string) ([]string, error) {
	paths, err := r.committed(r.Commit)
	if err != nil {
		return nil, err
	}
	var behind []string
	for _, p := range paths {
		staged, err := r.staged(p)
		if err != nil {
			return nil, err
		}
		now, err := r.inTree(r.Commit, p)
		if err != nil {
			return nil, err
		}
		if staged == now {
			continue
		}
		if !slices.Contains(ours, p) {
			if was, err := r.inTree(r.Parent, p); err != nil {
				return nil, err
			} else if staged != was {
				continue
			}
		}
		behind = append(behind, p)
	}
	return behind, nil
}

// committed is the paths commit changed.
func (r *releaseRecord) committed(commit string) ([]string, error) {
	out, said, err := r.git.exec("diff-tree", "-r", "-z", "--no-commit-id", "--no-renames", "--name-only", commit)
	if err != nil {
		return nil, fmt.Errorf("git diff-tree: %w", gitError(out, said, err))
	}
	if out == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), nil
}

// staged is the blob the index holds at path, "" for none; inTree the one commit does.
func (r *releaseRecord) staged(path string) (string, error) {
	// "<mode> <id> 0\t<path>"
	out, _, err := r.git.ask("--literal-pathspecs", "ls-files", "-s", "--", path)
	if f := strings.Fields(out); len(f) > 1 {
		return f[1], err
	}
	return "", err
}

func (r *releaseRecord) inTree(commit, path string) (string, error) {
	// "<mode> blob <id>\t<path>"
	out, _, err := r.git.ask("--literal-pathspecs", "ls-tree", "--full-tree", commit, "--", path)
	if f := strings.Fields(out); len(f) > 2 {
		return f[2], err
	}
	return "", err
}

// resetIndex has the index hold paths as HEAD does.
func (r *releaseRecord) resetIndex(paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	if err := r.git.run(append([]string{"--literal-pathspecs", "reset", "-q", "--"}, paths...)...); err != nil {
		return fmt.Errorf("git's index: %v", err)
	}
	return nil
}

// outside names the files of the release that this checkout does not hold.
func (r *releaseCut) outside() []string { return r.left }

// undone takes the release back and is what the person is told: why, what was undone, what was
// left. An interrupt's exit code stands over the step's it ended.
func (r *releaseCut) undone(code int, why string) (int, string) {
	var back, left []string
	tagID, _, failed := r.rec.madeTag()
	if failed == nil {
		back, left, failed = r.takeBack()
	} else {
		_ = r.rec.save(false)
	}
	remote := r.stillOnRemote(tagID)
	if r.hold.settle() {
		if code = tui.ExitInterrupted; why == "" {
			why = "interrupted"
		} else {
			why = "interrupted (" + why + ")"
		}
	}
	msg := why
	if len(back) > 0 {
		msg += "; took back " + andList(back)
	}
	if len(left) > 0 {
		msg += "; left as they are: " + andList(left)
	}
	msg += remote
	now, _ := r.rec.git.output("rev-list", "-n", "1", "--format=%h (%s)", "HEAD")
	now = now[strings.LastIndexByte(now, '\n')+1:] // below its "commit <id>" line
	id, unread := r.rec.git.object("HEAD")
	switch {
	case failed != nil:
		return code, msg + "; not all of it could be taken back (" + failed.Error() + "): run `jk release --undo`"
	case len(left) > 0:
		return code, msg
	case unread != nil:
		return code, msg + "; where HEAD is could not be read (" + unread.Error() + ")"
	case id != r.rec.Head:
		return code, msg + "; HEAD stays at " + now + ", which jk did not make: run `jk release` again to release it"
	}
	return code, msg + "; the checkout is as it was: fix it and run `jk release` again"
}

// stillOnRemote says where the tag jk made, id, is all the same: somebody pushed it meanwhile. A
// remote that does not answer soon is passed over.
func (r *releaseCut) stillOnRemote(id string) string {
	if id == "" {
		return ""
	}
	git := r.rec.git
	step, done := r.hold.step()
	defer done()
	ctx, cancel := context.WithTimeout(step, 10*time.Second)
	defer cancel()
	git.ctx = ctx
	git.env = append(slices.Clip(git.env), "GIT_TERMINAL_PROMPT=0")
	remotes, err := git.remotes()
	if err != nil {
		return "; whether tag " + r.rec.Tag + " is on a remote could not be read (" + err.Error() + ")"
	}
	for _, m := range remotes {
		if at, _ := remoteTag(git, m, r.rec.Tag); at == id {
			return "; tag " + r.rec.Tag + " was pushed meanwhile and is still on " + m + ": `git push " + m + " :refs/tags/" + r.rec.Tag + "` deletes it there"
		}
	}
	return ""
}

func andList(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// takeBack undoes a release that is not whole: its version commit when HEAD still is it, what jk
// wrote where it still is what jk wrote, and the tag while it still names what jk made. failed is
// what stopped it, and then the record stays. All that git has to say is read before the first
// change, and the index moves with HEAD or HEAD stays: what is left is then a release --undo takes
// back whole.
func (r *releaseCut) takeBack() (back, left []string, failed error) {
	git := r.rec.git
	stop := func(err error) ([]string, []string, error) {
		_ = r.rec.save(false)
		return nil, nil, err
	}
	head, err := git.object("HEAD")
	if err != nil {
		return stop(err)
	}
	if r.rec.Commit == "" && head != r.rec.Head {
		// A commit git made and the release could not read to be its own.
		made, err := r.rec.madeCommit()
		if err != nil {
			return stop(err)
		}
		if made != "" && made == head {
			if r.rec.Parent, err = git.parent(head); err != nil {
				return stop(err)
			}
			r.rec.Commit = head
		}
	}
	id, other, err := r.rec.madeTag()
	if err != nil {
		return stop(err)
	}
	if r.rec.Commit != "" {
		held, err := r.rec.stagedAs(r.rec.Commit)
		if err != nil {
			return stop(err)
		}
		if err := git.run("update-ref", "-m", "jk release: taken back", "HEAD", r.rec.Parent, r.rec.Commit); err != nil {
			now, unread := git.object("HEAD")
			if unread == nil && now != r.rec.Commit {
				r.rec.Files, r.rec.Added = nil, nil
				_ = r.rec.save(false)
				return nil, []string{"tag " + r.rec.Tag, "the version commit (HEAD moved on from it)"}, nil
			}
			return stop(fmt.Errorf("the version commit: %v", err))
		}
		if err := r.rec.resetIndex(held); err != nil {
			if again := git.run("update-ref", "-m", "jk release: not taken back", "HEAD", r.rec.Commit, r.rec.Parent); again != nil {
				err = errors.Join(err, fmt.Errorf("the version commit: %v", again))
			}
			return stop(err)
		}
		r.rec.Commit, r.rec.Parent = "", ""
		back = append(back, "the version commit")
	}
	files, kept, err := r.takeBackFiles()
	failed = errors.Join(failed, err)
	switch {
	case other:
		kept = append(kept, "tag "+r.rec.Tag+" (it is not the one jk made)")
	case id != "":
		if err := git.run("update-ref", "-d", "refs/tags/"+r.rec.Tag, id); err != nil {
			failed = errors.Join(failed, fmt.Errorf("tag %s: %v", r.rec.Tag, err))
		} else {
			back = append(back, "tag "+r.rec.Tag)
		}
	}
	if failed == nil {
		r.rec.drop()
	} else {
		_ = r.rec.save(false)
	}
	return append(back, files...), kept, failed
}

// stagedAs is the paths commit changed that the index holds as commit does: those are unstaged with
// it, and one a person staged since stays.
func (r *releaseRecord) stagedAs(commit string) ([]string, error) {
	paths, err := r.committed(commit)
	if err != nil {
		return nil, err
	}
	var held []string
	for _, p := range paths {
		staged, err := r.staged(p)
		if err != nil {
			return nil, err
		}
		in, err := r.inTree(commit, p)
		if err != nil {
			return nil, err
		}
		if staged == in {
			held = append(held, p)
		}
	}
	return held, nil
}

// unstageOwn takes out of the index what somebody staged of the files as jk wrote them, after a
// release was cut off: they are about to be put back.
func (r *releaseCut) unstageOwn() error {
	git := r.rec.git
	for _, f := range r.rec.Files {
		rel, ok := r.tracked(f.Path)
		if !ok || !f.jks() {
			continue
		}
		if _, clean, err := git.ask(append(slices.Clip(diffQuiet), "--cached", "--", rel)...); err != nil {
			return err
		} else if clean {
			continue
		}
		if _, same, err := git.ask(append(slices.Clip(diffQuiet), "--", rel)...); err != nil {
			return err
		} else if !same {
			continue // another version of it is staged, or none (add -N)
		}
		if err := git.run("--literal-pathspecs", "reset", "-q", "--", rel); err != nil {
			return err
		}
	}
	return nil
}

// diffQuiet asks whether files differ, by their bytes whatever the person's settings.
var diffQuiet = []string{"--literal-pathspecs", "-c", "diff.autoRefreshIndex=true", "diff", "--no-ext-diff", "--no-textconv", "--quiet"}

// emptyBlobs are the id of the entry `git add -N` makes, in each of git's hashes.
var emptyBlobs = []string{"e69de29bb2d1d6434b8b29ae775ad8c2e48c5391", "473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813"}

// takeBackFiles puts back every file that still holds what jk wrote, last written first; one
// that does not is left, and named with why. The entries `git add -N` made go first: with a file
// gone and its entry there, --undo would take the file for one a person removed.
func (r *releaseCut) takeBackFiles() (back, left []string, failed error) {
	for _, rel := range r.rec.Added {
		staged, err := r.rec.staged(rel)
		if err == nil && slices.Contains(emptyBlobs, staged) {
			err = r.rec.git.run("update-index", "--force-remove", "--", rel)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	for _, f := range slices.Backward(r.rec.Files) {
		if !f.Wrote {
			if f.now() != f.Before.sum() {
				left = append(left, r.name(f.Path)+" (changed, and jk cannot tell by whom)")
			}
			continue
		}
		switch now := f.now(); {
		case f.Mixed:
			left = append(left, r.name(f.Path)+" (edited while the release ran)")
		case now == f.Before.sum():
		case now == f.After:
			if err := f.putBack(); err != nil {
				failed = errors.Join(failed, fmt.Errorf("%s: %v", r.name(f.Path), err))
				continue
			}
			back = append(back, r.name(f.Path))
		default:
			left = append(left, r.name(f.Path)+" (edited since jk wrote it)")
		}
	}
	slices.Reverse(back)
	slices.Reverse(left)
	return back, left, failed
}

// releaseUndo takes back the release cut at HEAD and never pushed: whole, its version commit; cut
// off half way, what jk wrote of it; then its installed artifacts and its tag. The record jk
// release made says what is its own: a tag or a commit someone else made is never touched.
func (c *client) releaseUndo(ctx context.Context, inv *args.Invocation, git gitRunner, dir string, dryRun bool,
	fail func(int, string) int, emit func(releasePlan, string) int) int {
	top, ok := git.output("rev-parse", "--show-toplevel")
	if !ok || top == "" {
		return fail(tui.ExitConfig, "not inside a git work tree")
	}
	top = filepath.FromSlash(top)
	unlock, busy := lockReleases(git, dryRun)
	if busy != "" {
		return fail(tui.ExitConfig, busy)
	}
	defer unlock()
	head, err := git.object("HEAD")
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	rec, err := findRelease(git, c.jkHome(), top, dir, head)
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	if rec == nil {
		return fail(tui.ExitConfig, "no release that `jk release` cut here is at HEAD; one made or changed by hand is taken back by hand")
	}
	r := &releaseCut{c: c, git: git, top: top, dir: dir, home: c.jkHome(), rec: *rec}
	r.git.dir, r.rec.git.dir = top, top
	var behind []string
	if r.rec.Commit != "" && len(r.rec.Files) > 0 {
		// Its take-back was stopped, or jk was, maybe before the index was seen to hold what a hook
		// committed: that is brought up to the commit once all has been read.
		if behind, err = r.rec.behind(r.rec.wrote()); err != nil {
			return fail(tui.ExitConfig, err.Error())
		}
	}
	clean := func(behind []string) string {
		foreign, err := r.foreign(behind)
		switch {
		case err != nil:
			return "git status: " + err.Error()
		case len(foreign) > 0:
			return "the working tree has uncommitted changes that are not the release's; commit or stash them first:\n" + strings.Join(foreign, "\n")
		}
		return ""
	}
	if why := clean(behind); why != "" {
		return fail(tui.ExitConfig, why)
	}
	tagID, other, err := r.rec.madeTag()
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	// Whatever became of the tag here: one deleted or moved in this checkout is on the remote yet.
	if why := releasePushed(git, &r.rec); why != "" {
		return fail(tui.ExitConfig, why)
	}
	if len(rec.Publishing) > 0 {
		return fail(tui.ExitConfig, rec.Version+" was uploaded, or its upload begun ("+strings.Join(rec.Publishing, ", ")+"); a published release stays")
	}
	whole := r.rec.Commit != ""
	plan := releasePlan{Version: rec.Version, Tag: rec.Tag, Git: true, DryRun: dryRun, Undone: !dryRun, Publish: "none"}
	if dryRun {
		drop := "delete tag " + rec.Tag
		if tagID == "" {
			drop = "leave tags as they are"
		}
		if whole {
			drop += ", drop the version commit"
		} else if len(r.rec.Files) > 0 {
			drop += ", put back the files it moved to " + rec.Next
		}
		return emit(plan, "Would "+drop+" and uninstall "+rec.Version)
	}
	var did []string
	if whole {
		if now, err := git.object("HEAD"); err != nil {
			return fail(tui.ExitConfig, err.Error()+"; nothing was taken back")
		} else if now != r.rec.Commit {
			return fail(tui.ExitConfig, "HEAD moved meanwhile; nothing was taken back")
		}
		if len(behind) > 0 {
			if err := r.rec.resetIndex(behind); err != nil {
				return fail(tui.ExitConfig, err.Error())
			}
			if why := clean(nil); why != "" { // edited since, below what the index hid
				return fail(tui.ExitConfig, why)
			}
		}
		if r.rec.adopted {
			r.rec.Files, r.rec.Added, r.rec.adopted = nil, nil, false
		}
		// --keep refuses rather than drop an edit made meanwhile of a file the commit changed.
		if err := r.rec.git.run("reset", "-q", "--keep", r.rec.Parent); err != nil {
			return fail(tui.ExitConfig, "could not drop the version commit: "+err.Error())
		}
		r.rec.Head, r.rec.Commit, r.rec.Parent = r.rec.Parent, "", ""
		did = append(did, "the version commit dropped")
	} else if err := r.unstageOwn(); err != nil {
		return fail(tui.ExitConfig, "could not unstage "+rec.Version+"'s changes: "+err.Error())
	}
	if len(r.rec.Files) > 0 { // one with a version commit has them when its take-back was stopped
		back, left, err := r.takeBackFiles()
		if err == nil && len(left) > 0 {
			err = errors.New("left as they are: " + andList(left))
		}
		if err != nil {
			return fail(tui.ExitConfig, "could not take all of "+rec.Version+" back: "+err.Error())
		}
		if len(back) > 0 {
			did = append(did, andList(back)+" put back")
		}
		r.rec.Files, r.rec.Added = nil, nil
	}
	_ = r.rec.save(false)
	if tagID != "" {
		// jk.toml declares the released version again: the packs take its artifacts back out.
		if code := c.runJobAt(ctx, inv, "uninstall", "Uninstall", dir, &protocol.BuildRequest{Cut: true}); code != tui.ExitOK {
			said := strings.Join(append(did, "but could not uninstall "+rec.Version), ", ")
			return fail(code, said+"; tag "+rec.Tag+" is kept, run `jk release --undo` again")
		}
		did = append(did, "its installed artifacts uninstalled")
		if err := r.rec.git.run("update-ref", "-d", "refs/tags/"+rec.Tag, tagID); err != nil {
			return fail(tui.ExitConfig, strings.Join(did, ", ")+", but could not delete tag "+rec.Tag+": "+err.Error())
		}
		did = append([]string{"tag " + rec.Tag + " deleted"}, did...)
	} else if other {
		did = append(did, "tag "+rec.Tag+" left, as it names something else now")
	}
	r.rec.drop()
	return emit(plan, "Took back "+rec.Version+": "+strings.Join(did, ", ")+", jk.toml at "+rec.Version)
}

// foreign is the lines of git status that are not what jk wrote of a release cut off half way, nor
// of a path whose index entry is behind the version commit.
func (r *releaseCut) foreign(behind []string) ([]string, error) {
	out, said, err := r.rec.git.exec("status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, errors.New(cmp.Or(strings.TrimSpace(said), err.Error()))
	}
	var lines []string
	for _, l := range strings.Split(out, "\x00") {
		if len(l) < 4 {
			continue
		}
		if slices.Contains(behind, l[3:]) {
			continue
		}
		path := resolvedPath(filepath.Join(r.top, filepath.FromSlash(l[3:])))
		if f := r.rec.at(path); r.rec.Commit != "" || f == nil || !f.jks() {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
