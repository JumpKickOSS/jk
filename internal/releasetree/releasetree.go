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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
	if out, ok := runGit(ctx, v.Checkout, "tag", "--points-at", "HEAD"); ok && out != "" {
		head = "HEAD carries " + strings.SplitN(out, "\n", 2)[0] + ", not " + v.Tag
	}
	return head + ", so this is a snapshot; publish from a clean checkout of " + v.Tag
}

// Committed reports whether HEAD holds file as it is on disk (CRLF line ends read as LF, git's
// autocrlf), read from the commit itself: git status says nothing of a file git ignores. False
// where there is no commit, and where git could not say.
func Committed(ctx context.Context, file string) bool {
	disk, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	held, ok := runGit(ctx, filepath.Dir(file), "cat-file", "blob", "HEAD:./"+filepath.Base(file))
	lf := func(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }
	return ok && lf(held) == lf(string(disk))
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

// runGit runs git in dir and returns its trimmed output.
func runGit(ctx context.Context, dir string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return strings.TrimSpace(out.String()), true
}
