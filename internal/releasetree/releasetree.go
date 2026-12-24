// Package releasetree decides whether a build ships the version its manifest declares (a release)
// or a snapshot of the next release, from the verb and the tree, one rule for every front:
//
//   - In git, a build is the release of the declared version exactly when the working tree is
//     clean (untracked files count) and HEAD carries the release tag ([release] tag with
//     {version} replaced, v<version> by default; annotated or lightweight). jk release's own
//     jobs (Cut) are the release it is cutting, before the tag exists; jk publish is held to the
//     tag like every other verb.
//   - Outside git (a source archive), jk publish and jk release's jobs are releases by the verb,
//     and every other verb builds a snapshot.
//
// The tag is read from the refs without a git process; only a HEAD that carries it pays for the
// clean-tree check (git status). What a snapshot means for an artifact's name is the harness's
// business; this package says only which kind of build it is.
package releasetree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/proc"
)

// Verb is what the request's verb contributes to the rule.
type Verb int

const (
	// Build is every verb but publish and jk release's own jobs.
	Build Verb = iota
	// Publish uploads only a release.
	Publish
	// Cut is jk release's own build, install, publish check and undo: the release being cut.
	Cut
)

// Verdict is what a build is.
type Verdict struct {
	// Release says the build ships the declared version.
	Release bool
	// Tag is the release tag of the declared version ("" when the manifest declares none).
	Tag string
	// Line says so for a release decided by the tree ("Release 1.4.7 (tag v1.4.7)"), or why a
	// tree whose HEAD carries the tag builds a snapshot; "" otherwise.
	Line string
	// Checkout is the git working tree the build is in, "" outside git.
	Checkout string
}

// Tag is the tag a release of version carries: template with {version} replaced, else
// v<version>.
func Tag(template, version string) string {
	if template == "" {
		template = "v{version}"
	}
	return strings.ReplaceAll(template, "{version}", version)
}

// Decide is what verb builds of the project at dir, whose manifest declares version (empty when
// it declares none) and the [release] tag template tagTemplate. A fact that cannot be read makes
// a snapshot.
func Decide(ctx context.Context, dir, version, tagTemplate string, verb Verb) Verdict {
	v := Verdict{}
	if version != "" {
		v.Tag = Tag(tagTemplate, version)
	}
	g, ok := findGit(dir)
	if !ok {
		v.Release = verb != Build
		return v
	}
	v.Checkout = g.top
	if verb == Cut {
		v.Release = true
		return v
	}
	if v.Tag == "" || !g.headCarries(ctx, v.Tag) {
		return v
	}
	dirty, ok := g.dirty(ctx)
	if !ok {
		return v
	}
	if dirty {
		v.Line = "HEAD is " + v.Tag + " but the tree differs from it, so this build is a snapshot"
		return v
	}
	v.Release = true
	v.Line = "Release " + version + " (tag " + v.Tag + ")"
	return v
}

// PublishRefusal is why a publish of a snapshot verdict is refused: a publish ships only what a
// release build makes, a clean checkout of the tag. "" for a release, and outside git (where a
// publish is a release by its verb).
func (v Verdict) PublishRefusal(ctx context.Context) string {
	if v.Release || v.Checkout == "" {
		return ""
	}
	if v.Line != "" {
		return v.Line + "; commit or stash, then publish"
	}
	if v.Tag == "" {
		return "the manifest declares no version to release, so this is a snapshot"
	}
	head := "HEAD carries no tag " + v.Tag
	if out, ok := runGit(ctx, v.Checkout, "for-each-ref", "--points-at", "HEAD", "--format=%(refname:strip=2)", "refs/tags"); ok && out != "" {
		head = "HEAD carries " + strings.SplitN(out, "\n", 2)[0] + ", not " + v.Tag
	}
	return head + ", so this is a snapshot; publish from a clean checkout of " + v.Tag
}

// ErrNotHeld is Committed's answer for a file HEAD does not hold as it is on disk.
var ErrNotHeld = errors.New("HEAD does not hold it")

// Committed is nil where HEAD holds file as it is on disk, ErrNotHeld where it does not, and any
// other error where git could not say (a filter that is missing or fails). HEAD's copy is read from
// the commit, through the filters git checks it out with (line ends, git-lfs, git-crypt), so what
// git status leaves out (an ignored file, one told to be assumed unchanged) is told apart from the
// file the commit holds. A CRLF line end reads as LF.
//
// A symbolic link is held where the commit holds that same link and the file it leads to, in the
// same checkout: a relative link into the tree is in every clone, one that leads out is in none.
func Committed(ctx context.Context, file string) error {
	dir, err := osfile.EvalLinks(filepath.Dir(file))
	if err != nil {
		return err
	}
	home, ok := findGit(filepath.Dir(file))
	if !ok {
		return ErrNotHeld
	}
	top, err := osfile.EvalLinks(home.top)
	if err != nil {
		return err
	}
	name := filepath.Base(file)
	for hops := 0; hops < 16; hops++ {
		if g, ok := findGit(dir); !ok || g.top != top {
			return ErrNotHeld
		}
		p := filepath.Join(dir, name)
		fi, err := os.Lstat(p)
		if err != nil {
			return ErrNotHeld
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return heldAsIs(ctx, dir, name)
		}
		to, err := os.Readlink(p)
		if err != nil {
			return err
		}
		if held, _, err := gitOutput(ctx, dir, "cat-file", "blob", "HEAD:./"+name); err != nil || filepath.IsAbs(to) || held != filepath.ToSlash(to) {
			return ErrNotHeld
		}
		next := filepath.Join(dir, to)
		if dir, err = osfile.EvalLinks(filepath.Dir(next)); err != nil {
			return ErrNotHeld
		}
		name = filepath.Base(next)
	}
	return ErrNotHeld
}

// heldAsIs is Committed for the regular file name in dir. A filter the path's attributes name is
// made a required one: git would otherwise pass over one that is not configured, or fails, in
// silence, and the comparison would be of the unfiltered bytes.
func heldAsIs(ctx context.Context, dir, name string) error {
	disk, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	attr, said, err := gitOutput(ctx, dir, "check-attr", "-z", "filter", "--", name)
	if err != nil {
		return gitFailed(said, err)
	}
	args := []string{"cat-file", "--filters", "HEAD:./" + name}
	if f := strings.Split(attr, "\x00"); len(f) > 2 && f[2] != "unspecified" && f[2] != "unset" && f[2] != "set" {
		args = append([]string{"-c", "filter." + f[2] + ".required=true"}, args...)
	}
	held, said, err := gitOutput(ctx, dir, args...)
	if err != nil {
		if _, _, missing := gitOutput(ctx, dir, "cat-file", "-e", "HEAD:./"+name); missing != nil {
			return ErrNotHeld
		}
		return gitFailed(said, err)
	}
	lf := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	if lf(held) != lf(string(disk)) {
		return ErrNotHeld
	}
	return nil
}

// Hidden reports whether git status says nothing of file, were it written: git ignores it, or its
// index entry is flagged (assume-unchanged, skip-worktree).
func Hidden(ctx context.Context, file string) bool {
	dir, name := filepath.Dir(file), filepath.Base(file)
	if entry, ok := runGit(ctx, dir, "ls-files", "-v", "--", name); ok && entry != "" {
		return !strings.HasPrefix(entry, "H ")
	}
	_, ok := runGit(ctx, dir, "check-ignore", "-q", "--", name)
	return ok
}

// gitFailed is what git said of a command that failed, its last line, else err.
func gitFailed(said string, err error) error {
	if said = strings.TrimSpace(said); said == "" {
		return fmt.Errorf("git: %w", err)
	}
	return errors.New("git: " + said[strings.LastIndex(said, "\n")+1:])
}

// repo is a git checkout as its files lay it out: the working tree, its git directory (a
// worktree's own) and the common directory the refs and objects live in.
type repo struct {
	top, gitDir, common string
}

// findGit finds the checkout dir lies in, climbing to the nearest .git (a directory, or a file
// naming one: a linked worktree or a submodule).
func findGit(dir string) (repo, bool) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return repo{}, false
	}
	for {
		p := filepath.Join(d, ".git")
		if fi, err := os.Stat(p); err == nil {
			r := repo{top: d, gitDir: p}
			if !fi.IsDir() {
				b, err := os.ReadFile(p)
				if err != nil {
					return repo{}, false
				}
				line, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:")
				if !ok {
					return repo{}, false
				}
				g := strings.TrimSpace(line)
				if !filepath.IsAbs(g) {
					g = filepath.Join(d, g)
				}
				r.gitDir = filepath.Clean(g)
			}
			r.common = r.gitDir
			if b, err := os.ReadFile(filepath.Join(r.gitDir, "commondir")); err == nil {
				c := strings.TrimSpace(string(b))
				if !filepath.IsAbs(c) {
					c = filepath.Join(r.gitDir, c)
				}
				r.common = filepath.Clean(c)
			}
			return r, true
		}
		up := filepath.Dir(d)
		if up == d {
			return repo{}, false
		}
		d = up
	}
}

// ref is the value of a ref (a 40- or 64-digit object name), following symbolic refs, and the
// object it peels to when packed-refs records that; ok false when it is not there.
func (r repo) ref(name string, depth int) (value, peeled string, ok bool) {
	if depth > 5 {
		return "", "", false
	}
	for _, d := range []string{r.gitDir, r.common} {
		b, err := os.ReadFile(filepath.Join(d, filepath.FromSlash(name)))
		if err != nil {
			continue
		}
		s := strings.TrimSpace(string(b))
		if target, sym := strings.CutPrefix(s, "ref:"); sym {
			return r.ref(strings.TrimSpace(target), depth+1)
		}
		return s, "", s != ""
	}
	b, err := os.ReadFile(filepath.Join(r.common, "packed-refs"))
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(string(b), "\n")
	for i, l := range lines {
		obj, n, found := strings.Cut(strings.TrimSpace(l), " ")
		if !found || n != name || strings.HasPrefix(obj, "#") {
			continue
		}
		if i+1 < len(lines) && strings.HasPrefix(lines[i+1], "^") {
			peeled = strings.TrimSpace(lines[i+1][1:])
		}
		return obj, peeled, true
	}
	return "", "", false
}

// headCarries reports whether tag names the commit HEAD is at. Only a tag that exists and is
// not the commit itself (an annotated tag no packed-refs line peels) asks git to peel it.
func (r repo) headCarries(ctx context.Context, tag string) bool {
	head, _, ok := r.ref("HEAD", 0)
	if !ok {
		return false
	}
	val, peeled, ok := r.ref("refs/tags/"+tag, 0)
	if !ok {
		return false
	}
	if val == head || peeled == head {
		return true
	}
	if peeled != "" {
		return false
	}
	out, ok := runGit(ctx, r.top, "rev-parse", "-q", "--verify", "refs/tags/"+tag+"^{commit}")
	return ok && out == head
}

// dirty reports whether the working tree or the index differs from HEAD, untracked files
// included whatever status.showUntrackedFiles says; ok false when git could not say.
func (r repo) dirty(ctx context.Context) (dirty, ok bool) {
	out, ok := runGit(ctx, r.top, "status", "--porcelain", "--untracked-files=normal")
	return out != "", ok
}

// runGit is gitOutput's output, trimmed, and whether git succeeded.
func runGit(ctx context.Context, dir string, args ...string) (string, bool) {
	out, _, err := gitOutput(ctx, dir, args...)
	return strings.TrimSpace(out), err == nil
}

// gitLimit is how long one git may take, and gitDrain how long its output may stay open once it
// ended or was stopped: a filter it started (git-lfs, git-crypt) holds the same pipes, and one that
// hangs must not hold the job past the limit.
var (
	gitLimit = 30 * time.Second
	gitDrain = 2 * time.Second
)

// gitOutput runs git in dir, for gitLimit at most: its output as it is, and what it said on stderr. It
// only reads, and takes no lock a git that is stopped would leave behind.
func gitOutput(ctx context.Context, dir string, args ...string) (out, said string, err error) {
	limited, cancel := context.WithTimeout(ctx, gitLimit)
	defer cancel()
	cmd := exec.CommandContext(limited, "git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	cmd.WaitDelay = gitDrain
	sweep := proc.OwnGroup(cmd)
	err = cmd.Run()
	switch {
	case errors.Is(err, exec.ErrWaitDelay):
		err = nil // git ended well, and what it started keeps its output open
	case err != nil && ctx.Err() == nil && limited.Err() != nil:
		sweep()
		e.Reset() // what a filter said before it hung is not the reason
		err = fmt.Errorf("git %s did not end within %s (a filter or a hook of the repository that hangs?)", args[0], gitLimit)
	case err != nil && ctx.Err() != nil:
		sweep()
	}
	return o.String(), e.String(), err
}
