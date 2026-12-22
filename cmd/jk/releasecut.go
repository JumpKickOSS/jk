package main

import (
	"context"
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
	"strings"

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

	file string // where it is kept
	top  string // the checkout, resolved: a file in it is recorded relative to it, as it may move
	git  gitRunner
}

// open reports whether something of a release with no version commit is still there to take back.
func (r *releaseRecord) open() bool {
	if r.Commit != "" {
		return false
	}
	id, _ := r.madeTag()
	return id != "" || slices.ContainsFunc(r.Files, func(f *cutFile) bool { return f.jks() && f.now() != f.Before.sum() })
}

// madeTag is the id of the tag jk made while it still is that one, else "" and whether another tag
// stands under the name. A record cut off right after the tag was made has no id: then the tag is
// jk's when it says what jk's says of the commit released (none was there a moment before).
func (r *releaseRecord) madeTag() (id string, other bool) {
	at, ok := r.git.output("rev-parse", "-q", "--verify", "refs/tags/"+r.Tag)
	switch {
	case !ok || at == "":
		return "", false
	case r.TagID != "":
		if at == r.TagID {
			return at, false
		}
		return "", true
	}
	peeled, _ := r.git.output("rev-parse", "-q", "--verify", at+"^{commit}")
	kind, _ := r.git.output("cat-file", "-t", at)
	text, _ := r.git.output("for-each-ref", "--format=%(contents:subject)", "refs/tags/"+r.Tag)
	if kind == "tag" && peeled == r.Head && text == "Release "+r.Version {
		return at, false
	}
	return "", true
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// recordsDir is where a checkout keeps its releases' records: its git directory, a linked
// worktree's own.
func recordsDir(git gitRunner) (string, bool) {
	d, ok := git.output("rev-parse", "--absolute-git-dir")
	return filepath.Join(filepath.FromSlash(d), "jk-releases"), ok && d != ""
}

// save writes the record, synced: what it says is there before what it says it of. first makes it,
// and refuses where another release of the same commit is under way.
func (r *releaseRecord) save(first bool) error {
	if first {
		dir, ok := recordsDir(r.git)
		if !ok {
			return errors.New("git names no directory of its own here")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		r.file = filepath.Join(dir, r.Head[:min(12, len(r.Head))]+"-"+unsafeName.ReplaceAllString(r.Tag, "_")+".json")
		f, err := os.OpenFile(r.file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("another jk release seems to be at work here (%v)", err)
		}
		f.Close()
	}
	kept := *r
	kept.Files = nil
	for _, f := range r.Files {
		g := *f
		if rel, ok := within(r.top, f.Path); ok {
			g.Path = rel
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
// back are dropped.
func findRelease(git gitRunner, home, top, dir, head string) *releaseRecord {
	recs, ok := recordsDir(git)
	if !ok || head == "" {
		return nil
	}
	git.apart, git.dir = true, top
	var found *releaseRecord
	files, _ := filepath.Glob(filepath.Join(recs, "*.json"))
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		r := &releaseRecord{file: p, git: git, top: resolvedDir(top)}
		if json.Unmarshal(b, r) != nil {
			if len(b) == 0 {
				r.drop() // cut off before it said anything, so before any change
			}
			continue
		}
		if r.Dir != projectIn(top, dir) {
			continue
		}
		if r.Commit != "" && r.Parent == head && !r.onABranch() {
			r.Head, r.Commit, r.Parent = r.Parent, "", "" // dropped, by an undo cut off or by hand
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
		if r.Commit == "" && r.Head != head && !r.adopt(head) {
			continue
		}
		if r.Commit == "" && !r.open() {
			r.drop()
			continue
		}
		found = r
	}
	return found
}

// onABranch reports whether a branch still holds the version commit, or git cannot say.
func (r *releaseRecord) onABranch() bool {
	on, ok := r.git.output("for-each-ref", "--contains", r.Commit, "--format=%(refname)", "refs/heads", "refs/remotes")
	return !ok || on != ""
}

// adopt takes head for the release's version commit, where git made it and no jk lived to record
// it: it follows the commit released, and every file in it is as jk wrote it.
func (r *releaseRecord) adopt(head string) bool {
	if parent, _ := r.git.output("rev-parse", "-q", "--verify", head+"^"); parent != r.Head {
		return false
	}
	out, _, err := r.git.exec("diff-tree", "-r", "-z", "--no-commit-id", "--no-renames", "--name-only", head)
	if err != nil || out == "" {
		return false
	}
	for _, p := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		f := r.at(filepath.Join(r.top, filepath.FromSlash(p)))
		if f == nil || !f.jks() {
			return false
		}
		in, there := r.git.output("rev-parse", "-q", "--verify", head+":"+p)
		if f.After == "" {
			if there {
				return false
			}
			continue
		}
		if id, _ := r.git.output("hash-object", "--", p); id == "" || id != in {
			return false
		}
	}
	r.Commit, r.Parent, r.Files, r.Added = head, r.Head, nil, nil
	return r.save(false) == nil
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
	rel, ok := within(resolvedDir(top), resolvedDir(dir))
	if !ok {
		return dir
	}
	return rel
}

// within is path relative to dir, slash-separated, and whether it is in it. Both are resolved.
func within(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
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
// then msg says why, what was taken back and what was left.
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
	if now, _ := r.git.output("rev-parse", "-q", "--verify", "HEAD"); now != r.rec.Head {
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
	defer r.hold.release()
	if err := r.rec.save(true); err != nil {
		return tui.ExitConfig, "could not record the release: " + err.Error() + nothing
	}
	asked := r.git // may ask for a passphrase: it stays at the terminal
	stepCtx, done := r.hold.step()
	asked.ctx = stepCtx
	err = asked.run("tag", "-a", r.rec.Tag, "-m", "Release "+r.rec.Version, r.rec.Head)
	done()
	r.rec.TagID, _ = r.rec.madeTag()
	if err != nil {
		return r.undone(tui.ExitConfig, "could not tag "+r.rec.Tag+": "+err.Error())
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
		return r.undone(code, "relocking failed with jk.toml moved to "+r.rec.Next)
	}
	if r.hold.pressed() {
		return r.undone(tui.ExitInterrupted, "")
	}
	if err := r.commit(); err != nil {
		return r.undone(tui.ExitConfig, "could not commit the move to "+r.rec.Next+": "+err.Error())
	}
	if r.hold.pressed() {
		return r.undone(tui.ExitInterrupted, "")
	}
	// The release is whole: its record says which commit is its own, for --undo.
	r.rec.Files, r.rec.Added = nil, nil
	if err := r.rec.save(false); err != nil {
		r.con.Warn(releaseTitle, "the release is not on record, so --undo will not find it: "+err.Error())
	}
	return tui.ExitOK, ""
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
		if rel, ok := within(resolvedDir(d), path); ok {
			return rel
		}
	}
	return path
}

// tracked is path in the checkout as git names it, and whether it is this checkout's: under its
// top, and in no other repository there (a submodule, a member with a .git of its own).
func (r *releaseCut) tracked(path string) (rel string, ok bool) {
	top := resolvedDir(r.top)
	if rel, ok = within(top, path); !ok {
		return "", false
	}
	for d := filepath.Dir(path); d != top && len(d) > len(top); d = filepath.Dir(d) {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return "", false
		}
	}
	return rel, true
}

// commit commits what jk wrote, and that alone: the paths are named to git (--only), so whatever
// else is staged or edited stays as it is.
func (r *releaseCut) commit() error {
	git := r.rec.git
	var paths []string
	for _, f := range r.rec.Files {
		if !f.Wrote || !f.Mixed && f.After == f.Before.sum() && f.jks() {
			continue
		}
		if !f.jks() {
			return errors.New(r.name(f.Path) + " was edited while the release ran")
		}
		rel, ok := r.tracked(f.Path)
		if !ok {
			r.left = append(r.left, f.Path)
			continue
		}
		if known, _ := git.output("--literal-pathspecs", "ls-files", "--cached", "--", rel); known == "" {
			if _, ignored := git.output("check-ignore", "-q", "--", rel); ignored || f.After == "" {
				continue // git is not told of it, as before the release
			}
			r.rec.Added = append(r.rec.Added, rel)
		}
		paths = append(paths, rel)
	}
	if len(paths) == 0 {
		return errors.New("git holds none of the files that carry the version")
	}
	if len(r.rec.Added) > 0 {
		if err := r.rec.save(false); err != nil {
			return err
		}
		if err := git.run(append([]string{"--literal-pathspecs", "add", "-N", "--"}, r.rec.Added...)...); err != nil {
			return err
		}
	}
	if now, _ := git.output("rev-parse", "-q", "--verify", "HEAD"); now != r.rec.Head {
		return errors.New("HEAD moved while the release ran")
	}
	asked := r.git
	ctx, done := r.hold.step()
	defer done()
	asked.ctx = ctx
	err := asked.run(append([]string{"--literal-pathspecs", "commit", "-q", "-m", "Start " + r.rec.Next, "--only", "--"}, paths...)...)
	// Whatever git answered, a commit it made is there.
	if now, _ := git.output("rev-parse", "-q", "--verify", "HEAD"); now != "" && now != r.rec.Head {
		if parent, _ := git.output("rev-parse", "-q", "--verify", now+"^"); parent == r.rec.Head {
			r.rec.Commit, r.rec.Parent = now, parent
			return nil
		}
		return firstErr(err, errors.New("HEAD moved while git committed"))
	}
	return firstErr(err, nil)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// outside names the files of the release that this checkout does not hold.
func (r *releaseCut) outside() []string { return r.left }

// undone takes the release back and is what the person is told: why, what was undone, what was
// left. An interrupt's exit code stands over the step's it ended.
func (r *releaseCut) undone(code int, why string) (int, string) {
	back, left, failed := r.takeBack()
	if r.hold.pressed() {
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
	switch {
	case failed != nil:
		return code, msg + "; not all of it could be taken back (" + failed.Error() + "): run `jk release --undo`"
	case len(left) > 0:
		return code, msg
	}
	return code, msg + "; the checkout is as it was: fix it and run `jk release` again"
}

func andList(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// takeBack undoes a release that is not whole: its version commit when HEAD still is it, what jk
// wrote where it still is what jk wrote, and the tag while it still names what jk made. failed is
// what stopped it, and then the record stays.
func (r *releaseCut) takeBack() (back, left []string, failed error) {
	git := r.rec.git
	if r.rec.Commit != "" {
		if err := git.run("update-ref", "-m", "jk release: taken back", "HEAD", r.rec.Parent, r.rec.Commit); err != nil {
			if now, _ := git.output("rev-parse", "-q", "--verify", "HEAD"); now != r.rec.Commit {
				r.rec.Files, r.rec.Added = nil, nil
				_ = r.rec.save(false)
				return nil, []string{"tag " + r.rec.Tag, "the version commit (HEAD moved on from it)"}, nil
			}
			return nil, nil, fmt.Errorf("the version commit: %v", err)
		}
		if err := r.unstage(r.rec.Commit); err != nil {
			failed = errors.Join(failed, err)
		}
		r.rec.Commit, r.rec.Parent = "", ""
		back = append(back, "the version commit")
	}
	files, kept, err := r.takeBackFiles()
	failed = errors.Join(failed, err)
	id, other := r.rec.madeTag()
	switch {
	case other:
		kept = append(kept, "tag "+r.rec.Tag+" (it names something else now)")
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

// unstage has the index of the paths commit changed as HEAD has them, where it holds commit's: one
// a person staged since stays.
func (r *releaseCut) unstage(commit string) error {
	git := r.rec.git
	out, _, err := git.exec("diff-tree", "-r", "-z", "--no-commit-id", "--no-renames", "--name-only", commit)
	if err != nil {
		return err
	}
	var paths []string
	for _, p := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		staged, _ := git.output("--literal-pathspecs", "ls-files", "-s", "--", p)
		in, _ := git.output("--literal-pathspecs", "ls-tree", "--full-tree", commit, "--", p)
		// "<mode> <id> 0\t<path>" and "<mode> blob <id>\t<path>"
		s, t := strings.Fields(staged), strings.Fields(in)
		if len(s) < 2 && len(t) < 3 || len(s) > 1 && len(t) > 2 && s[1] == t[2] {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil
	}
	if err := git.run(append([]string{"--literal-pathspecs", "reset", "-q", "--"}, paths...)...); err != nil {
		return fmt.Errorf("git's index: %v", err)
	}
	return nil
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
		if _, clean := git.output("--literal-pathspecs", "diff", "--cached", "--quiet", "--", rel); clean {
			continue
		}
		if _, same := git.output("--literal-pathspecs", "diff", "--quiet", "--", rel); !same {
			continue // another version of it is staged, or none (add -N)
		}
		if err := git.run("--literal-pathspecs", "reset", "-q", "--", rel); err != nil {
			return err
		}
	}
	return nil
}

// emptyBlobs are the id of the entry `git add -N` makes, in each of git's hashes.
var emptyBlobs = []string{"e69de29bb2d1d6434b8b29ae775ad8c2e48c5391", "473a0f4c3be8a93681a267e3b1e9a7dcda1185436fe141f7749120a303721813"}

// takeBackFiles puts back every file that still holds what jk wrote, last written first; one
// that does not is left, and named with why.
func (r *releaseCut) takeBackFiles() (back, left []string, failed error) {
	git := r.rec.git
	for _, rel := range r.rec.Added {
		if s := strings.Fields(first(git.output("--literal-pathspecs", "ls-files", "-s", "--", rel))); len(s) > 1 && slices.Contains(emptyBlobs, s[1]) {
			if err := git.run("update-index", "--force-remove", "--", rel); err != nil {
				failed = errors.Join(failed, err)
			}
		}
	}
	for _, f := range slices.Backward(r.rec.Files) {
		if !f.Wrote {
			if f.now() != f.Before.sum() {
				left = append(left, r.name(f.Path)+" (changed, not by jk)")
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

func first(s string, _ bool) string { return s }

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
	head, _ := git.output("rev-parse", "-q", "--verify", "HEAD")
	rec := findRelease(git, c.jkHome(), top, dir, head)
	if rec == nil {
		return fail(tui.ExitConfig, "no release that `jk release` cut here is at HEAD; one made or changed by hand is taken back by hand")
	}
	r := &releaseCut{c: c, git: git, top: top, dir: dir, home: c.jkHome(), rec: *rec}
	r.git.dir, r.rec.git.dir = top, top
	foreign, err := r.foreign()
	if err != nil {
		return fail(tui.ExitConfig, "git status: "+err.Error())
	}
	if len(foreign) > 0 {
		return fail(tui.ExitConfig, "the working tree has uncommitted changes that are not the release's; commit or stash them first:\n"+strings.Join(foreign, "\n"))
	}
	tagID, other := r.rec.madeTag()
	if tagID != "" {
		if why := releasePushed(git, &r.rec); why != "" {
			return fail(tui.ExitConfig, why)
		}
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
		if now, _ := git.output("rev-parse", "-q", "--verify", "HEAD"); now != r.rec.Commit {
			return fail(tui.ExitConfig, "HEAD moved meanwhile; nothing was taken back")
		}
		// --keep refuses rather than drop an edit made meanwhile of a file the commit changed.
		if err := r.rec.git.run("reset", "-q", "--keep", r.rec.Parent); err != nil {
			return fail(tui.ExitConfig, "could not drop the version commit: "+err.Error())
		}
		r.rec.Head, r.rec.Commit, r.rec.Parent = r.rec.Parent, "", ""
		did = append(did, "the version commit dropped")
	} else {
		if err := r.unstageOwn(); err != nil {
			return fail(tui.ExitConfig, "could not unstage "+rec.Version+"'s changes: "+err.Error())
		}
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

// foreign is the lines of git status that are not what jk wrote of a release cut off half way.
func (r *releaseCut) foreign() ([]string, error) {
	out, said, err := r.rec.git.exec("status", "--porcelain", "-z", "--no-renames", "--untracked-files=all")
	if err != nil {
		return nil, errors.New(firstNonEmpty(strings.TrimSpace(said), err.Error()))
	}
	var lines []string
	for _, l := range strings.Split(out, "\x00") {
		if len(l) < 4 {
			continue
		}
		path := resolvedPath(filepath.Join(r.top, filepath.FromSlash(l[3:])))
		if f := r.rec.at(path); r.rec.Commit != "" || f == nil || !f.jks() {
			lines = append(lines, l)
		}
	}
	return lines, nil
}
