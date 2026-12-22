package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/releasetree"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// jk release cuts the release the manifest declares, as the Java engine's ReleaseCommand did:
// build, test and install the declared version (the install job), tag the commit, move jk.toml
// (and the members and [release] files that carry the same version) to the next version in a
// commit of its own after relocking, push both, and publish the tag from a checkout of it when
// this machine is the one that publishes. --undo takes back a release cut here and never pushed:
// the version commit, the installed artifacts (the uninstall job), the tag. Everything here is
// neutral: the version literal, [release] (a core lane), git, and the install, lock, publish and
// uninstall jobs the packs plan.

const releaseTitle = "Release"

func (c *client) releaseCommand() *args.Command {
	return &args.Command{
		Name: "release", Help: "Tag the declared version, install it, and move jk.toml to the next one", OutputFormats: machineFormats,
		Options: []args.Opt{
			args.Flag("After the release, move the major version (1.4.7 → 2.0.0)", "--major"),
			args.Flag("After the release, move the minor version (1.4.7 → 1.5.0)", "--minor"),
			args.Flag("After the release, move the patch version (1.4.7 → 1.4.8); the default", "--patch"),
			args.Value("<ci|local|none>", "Who publishes the release: CI on the pushed tag, this machine, or nobody (default: [release] publish, else ci when CI runs jk publish, else none)", "--publish"),
			args.Flag("Keep the branch and tag local; push nothing", "--no-push"),
			args.Flag("Check everything and print what would happen; change nothing", "--dry-run"),
			args.Flag("Take back a release cut here and not pushed: its tag, the version commit, its installed artifacts", "--undo"),
			args.Flag("Skip tests: compile and package only", "-S", "--skip-tests"),
		},
		Run: c.cmdRelease,
	}
}

// releaseSettings is the [release] lane of a manifest.
type releaseSettings struct {
	Tag     string        `toml:"tag"`
	Publish string        `toml:"publish"`
	Files   []releaseFile `toml:"files"`
}

// releaseFile is a file outside the manifests that carries the version: the first group of every
// match of Pattern moves with it.
type releaseFile struct {
	Path    string `toml:"path"`
	Pattern string `toml:"pattern"`
}

func readRelease(manifest string) (releaseSettings, error) {
	var doc struct {
		Release releaseSettings `toml:"release"`
	}
	if err := toml.Unmarshal([]byte(manifest), &doc); err != nil {
		return releaseSettings{}, fmt.Errorf("[release]: %v", err)
	}
	return doc.Release, nil
}

// releaseTag is the tag a release carries: [release] tag with {version} replaced, else v<version>.
func releaseTag(template, version string) string { return releasetree.Tag(template, version) }

var plainVersion = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`) })

// nextVersion is the version declared after releasing released: segment goes up by one and the
// segments below it reset to zero. A snapshot, a pre-release or a version that is not three
// numbers is refused with the fix.
func nextVersion(released, segment string) (string, error) {
	m := plainVersion().FindStringSubmatch(released)
	if m == nil {
		if base, ok := strings.CutSuffix(released, "-SNAPSHOT"); ok {
			return "", fmt.Errorf("version `%s` is a snapshot; write `%s`", released, base)
		}
		return "", fmt.Errorf("version `%s` is not MAJOR.MINOR.PATCH, e.g. 1.4.0", released)
	}
	n := make([]uint64, 3)
	for i := range n {
		v, err := strconv.ParseUint(m[i+1], 10, 64)
		if err != nil {
			return "", fmt.Errorf("version `%s`: %v", released, err)
		}
		n[i] = v
	}
	switch segment {
	case "major":
		return fmt.Sprintf("%d.0.0", n[0]+1), nil
	case "minor":
		return fmt.Sprintf("%d.%d.0", n[0], n[1]+1), nil
	default:
		return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]+1), nil
	}
}

// ciFiles and ciDirs are where CI services keep their pipelines.
var (
	ciFiles     = []string{".gitlab-ci.yml", ".woodpecker.yml", ".circleci/config.yml", "Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".drone.yml"}
	ciDirs      = []string{".github/workflows", ".forgejo/workflows", ".gitea/workflows", ".woodpecker", ".buildkite"}
	publishLine = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile("(?:^|[\\s;&|(\"'`:-])jk(?:\\s+-\\S+)*\\s+publish(?:\\s|$|[;&|)\"'`])")
	})
)

// ciRunsPublish says whether a CI file under root has a line that runs jk publish (a pipeline
// that only tests does not count).
func ciRunsPublish(root string) bool {
	files := make([]string, 0, len(ciFiles))
	for _, f := range ciFiles {
		files = append(files, filepath.Join(root, filepath.FromSlash(f)))
	}
	for _, d := range ciDirs {
		ents, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(d)))
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !e.IsDir() {
				files = append(files, filepath.Join(root, filepath.FromSlash(d), e.Name()))
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "#") || strings.HasPrefix(l, "//") {
				continue
			}
			if publishLine().MatchString(l) {
				return true
			}
		}
	}
	return false
}

// gitRunner runs git in a directory with the client's environment.
type gitRunner struct {
	dir string
	env []string
}

// output is a successful command's trimmed stdout; ok is false when git failed.
func (g gitRunner) output(args ...string) (string, bool) {
	out, _, err := g.exec(args...)
	return strings.TrimSpace(out), err == nil
}

// run is nil on success, else git's own explanation.
func (g gitRunner) run(args ...string) error {
	out, errOut, err := g.exec(args...)
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(errOut)
	if msg == "" {
		msg = strings.TrimSpace(out)
	}
	if msg == "" {
		msg = err.Error()
	}
	return errors.New(msg)
}

func (g gitRunner) exec(args ...string) (string, string, error) {
	cmd := exec.Command("git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = g.env
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// inGit says whether dir is in a git checkout: an ancestor holds a .git, read without running git.
func inGit(dir string) bool {
	for d := filepath.Clean(dir); ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false
		}
		d = parent
	}
}

// releasePlan is what a release does, said before and after.
type releasePlan struct {
	Version string   `json:"version"`
	Next    string   `json:"next,omitempty"`
	Tag     string   `json:"tag,omitempty"`
	Publish string   `json:"publish"`
	Push    bool     `json:"push"`
	Git     bool     `json:"git"`
	Bumped  []string `json:"bumped,omitempty"`
	DryRun  bool     `json:"dryRun,omitempty"`
	Undone  bool     `json:"undone,omitempty"`
}

func (c *client) cmdRelease(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, true)
	con := c.console(d)
	defer con.Close()
	fail := func(code int, msg string) int {
		con.Fail(releaseTitle, msg)
		return code
	}
	dir, err := c.jobDir(inv)
	if err != nil {
		return fail(tui.ExitFailure, err.Error())
	}
	manifestPath := filepath.Join(dir, "jk.toml")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return fail(tui.ExitUsage, "no jk.toml here; run `jk release` inside a project")
	}
	segments := 0
	segment := "patch"
	for _, s := range []string{"major", "minor", "patch"} {
		if inv.IsSet(s) {
			segments++
			segment = s
		}
	}
	if segments > 1 {
		return fail(tui.ExitUsage, "--major, --minor and --patch are alternatives: name at most one")
	}
	publishWord, publishSet := inv.Value("publish")
	if publishSet && !slices.Contains([]string{"ci", "local", "none"}, publishWord) {
		return fail(tui.ExitUsage, "--publish must be ci, local or none, not `"+publishWord+"`")
	}
	undo, dryRun, noPush := inv.IsSet("undo"), inv.IsSet("dry-run"), inv.IsSet("no-push")
	if undo && (publishSet || noPush || segments > 0) {
		return fail(tui.ExitUsage, "--undo takes no --publish, --no-push or version segment")
	}
	text := string(raw)
	version, ok := workspace.DeclaredVersion(text)
	if !ok {
		return fail(tui.ExitConfig, "this jk.toml inherits its version; run `jk release` where `version` is set")
	}
	settings, err := readRelease(text)
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	git := gitRunner{dir: dir, env: c.environ()}
	hasGit := inGit(dir)
	emit := func(p releasePlan, line string) int {
		if d.Machine {
			_ = output.NewPrinter(c.stdout).EmitObject("release", p)
		}
		con.Out(tui.Chip(con.OutTheme(), tui.IconCheck, tui.OK, releaseTitle, line))
		return tui.ExitOK
	}
	if undo {
		if !hasGit {
			return fail(tui.ExitConfig, "no git here, so jk cannot tell which release to take back; set `version` in jk.toml back and uninstall that version by hand")
		}
		return c.releaseUndo(ctx, inv, git, dir, version, settings, dryRun, fail, emit)
	}
	next, err := nextVersion(version, segment)
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	tag := releaseTag(settings.Tag, version)
	plan := releasePlan{Version: version, Next: next, Git: hasGit, DryRun: dryRun}
	remotes := ""
	top := dir
	if hasGit {
		remotes, _ = git.output("remote")
		if t, ok := git.output("rev-parse", "--show-toplevel"); ok && t != "" {
			top = t
		}
	}
	plan.Push = hasGit && !noPush && remotes != ""
	mode, explicit := publishWord, publishSet
	if !explicit && settings.Publish != "" {
		mode, explicit = settings.Publish, true
	}
	if !slices.Contains([]string{"ci", "local", "none"}, mode) {
		switch {
		case explicit:
			return fail(tui.ExitConfig, "[release] publish must be ci, local or none, not `"+mode+"`")
		case hasGit && ciRunsPublish(top):
			mode = "ci"
		default:
			mode = "none"
		}
	}
	plan.Publish = mode
	if mode == "ci" && noPush && explicit {
		return fail(tui.ExitUsage, "--publish ci needs the tag pushed for CI to see it; drop --no-push")
	}
	if hasGit {
		if msg := releasePreflight(git, tag); msg != "" {
			return fail(tui.ExitConfig, msg)
		}
		plan.Tag = tag
	}
	if dryRun {
		steps := ""
		if hasGit {
			steps += ", tag " + tag
		}
		steps += ", move jk.toml to " + next
		if plan.Push {
			steps += ", push"
		}
		switch mode {
		case "local":
			steps += ", publish from here"
		case "ci":
			steps += ", leave the publish to CI"
		}
		return emit(plan, "Would release "+version+steps)
	}

	// Build, test and install the declared version: the release being cut, before its tag exists
	// (so its artifacts carry the declared version, not a snapshot's).
	req := c.buildRequest(inv)
	req.Cut = true
	if code := c.runJobAt(ctx, inv, "install", "Install", dir, req); code != tui.ExitOK {
		return code
	}
	// A release this machine publishes is checked before anything changes: the publish planned
	// as a dry run (the target, its signing, a snapshot) refuses what the upload would.
	if mode == "local" {
		dry := *req
		dry.Publish = &protocol.PublishRequest{DryRun: true}
		if code := c.runJobAt(ctx, inv, "publish", "Publish", dir, &dry); code != tui.ExitOK {
			return fail(code, "the release would not publish: nothing was tagged or changed")
		}
	}
	if !hasGit {
		if mode == "local" {
			pub := *req
			pub.Publish = &protocol.PublishRequest{}
			if code := c.runJobAt(ctx, inv, "publish", "Publish", dir, &pub); code != tui.ExitOK {
				return fail(code, version+" was not published; fix the publish and run `jk release` again")
			}
		}
		bumped, _, err := bumpVersions(dir, text, version, next, settings)
		plan.Bumped = bumped
		if err != nil {
			return fail(tui.ExitConfig, "released "+version+" but could not move jk.toml to "+next+": "+err.Error())
		}
		if code := c.runJobAt(ctx, inv, "lock", "Lock", dir, &protocol.BuildRequest{Offline: req.Offline}); code != tui.ExitOK {
			return fail(code, "released "+version+" and moved jk.toml to "+next+", but relocking failed; run `jk lock`")
		}
		return emit(plan, "Released "+version+", next "+next+" (no git here: nothing tagged or committed)")
	}

	if err := git.run("tag", "-a", tag, "-m", "Release "+version); err != nil {
		return fail(tui.ExitConfig, "could not tag "+tag+": "+err.Error())
	}
	// The version commit holds all of it or, where a step of it fails, the tag and every change are
	// taken back: the tree is clean either way, and jk release can run again.
	relocked := relockFiles(workspaceRoot(dir))
	bumped, was, err := bumpVersions(dir, text, version, next, settings)
	plan.Bumped = bumped
	undone := func(code int, msg string) int {
		if err := takeBack(git, top, tag, was, relocked); err != nil {
			return fail(code, msg+"; tag "+tag+" and the changes could not all be taken back: "+err.Error())
		}
		return fail(code, msg+"; nothing was tagged or changed: fix it and run `jk release` again")
	}
	if err != nil {
		return undone(tui.ExitConfig, "could not move jk.toml to "+next+": "+err.Error())
	}
	if code := c.runJobAt(ctx, inv, "lock", "Lock", dir, &protocol.BuildRequest{Offline: req.Offline}); code != tui.ExitOK {
		return undone(code, "relocking failed with jk.toml moved to "+next)
	}
	// What the relock changed beside the lock is its commit's too: the wiring, when it moved the form.
	changed, err := changedOf(git, top, relocked)
	if err == nil {
		add := append([]string{"--literal-pathspecs", "add", "--"}, bumped...)
		err = git.run(append(add, slices.Sorted(maps.Keys(changed))...)...)
	}
	if err == nil {
		err = git.run("commit", "-q", "-m", "Start "+next)
	}
	if err != nil {
		return undone(tui.ExitConfig, "could not commit the move to "+next+": "+err.Error())
	}
	if plan.Push {
		if err := git.run("push", "--follow-tags"); err != nil {
			return fail(tui.ExitConfig, "released "+version+" locally but the push failed: "+err.Error()+"; run `git push --follow-tags` later")
		}
	}
	line := "Released " + version + ", tag " + tag + ", next " + next
	switch {
	case plan.Push:
		line += ", pushed"
	case remotes == "":
		line += "; no git remote to push to"
	default:
		line += "; push with `git push --follow-tags`"
	}
	if mode == "local" {
		if code := c.publishTag(ctx, inv, git, top, dir, tag, req); code != tui.ExitOK {
			pushed := ""
			if plan.Push {
				pushed = " and pushed it"
			}
			return fail(code, "released "+version+" as "+tag+pushed+" but the upload failed; run `jk publish` on "+tag+" to finish it")
		}
		line += ", published"
	}
	if mode == "ci" && plan.Push {
		line += "; CI publishes " + tag
	}
	return emit(plan, line)
}

// releasePreflight is why this tree cannot release, or "" when it can.
func releasePreflight(git gitRunner, tag string) string {
	if inside, _ := git.output("rev-parse", "--is-inside-work-tree"); inside != "true" {
		return "not inside a git work tree"
	}
	dirty, ok := git.output("status", "--porcelain", "--untracked-files=normal")
	if !ok {
		return "git status failed here"
	}
	if dirty != "" {
		return "the working tree has uncommitted changes; commit or stash them first:\n" + dirty
	}
	if _, ok := git.output("rev-parse", "-q", "--verify", "refs/tags/"+tag); ok {
		return "tag " + tag + " already exists; raise the version in jk.toml or delete the tag"
	}
	return ""
}

// relockFiles is every file a relock of the project at root may write: the lock, and the wiring it
// regenerates when it moves the form, with what the wiring there names and this jk no longer writes.
func relockFiles(root string) []string {
	files := append([]string{workspace.LockName, agents.GuideFile}, agents.WiredFiles()...)
	for _, f := range agents.ReadMarker(root).Files {
		files = append(files, f.Path)
	}
	for i, f := range files {
		files[i] = filepath.Join(root, filepath.FromSlash(f))
	}
	return files
}

// changedOf is those of files git status shows, by their absolute path in the checkout at top, and
// whether git tracks each.
func changedOf(git gitRunner, top string, files []string) (map[string]bool, error) {
	out, said, err := git.exec(append([]string{"--literal-pathspecs", "status", "--porcelain", "-z", "--no-renames", "--untracked-files=all", "--"}, files...)...)
	if err != nil {
		return nil, fmt.Errorf("git status: %s", firstNonEmpty(strings.TrimSpace(said), err.Error()))
	}
	changed := map[string]bool{}
	for _, l := range strings.Split(out, "\x00") {
		if len(l) > 3 {
			changed[filepath.Join(top, filepath.FromSlash(l[3:]))] = l[:2] != "??"
		}
	}
	return changed, nil
}

// takeBack undoes a release whose version commit was not made: the tag, the moved versions (was,
// their files' text before) and what the relock changed of files.
func takeBack(git gitRunner, top, tag string, was map[string][]byte, files []string) error {
	errs := []error{git.run("tag", "-d", tag), git.run("reset", "-q")}
	for f, b := range was {
		errs = append(errs, os.WriteFile(f, b, 0o644)) // the file is there: it keeps its mode
	}
	changed, err := changedOf(git, top, files)
	errs = append(errs, err)
	for f, tracked := range changed {
		if tracked {
			errs = append(errs, git.run("--literal-pathspecs", "checkout", "-q", "HEAD", "--", f))
		} else {
			errs = append(errs, os.Remove(f))
		}
	}
	return errors.Join(errs...)
}

// bumpVersions moves the manifest at dir, the workspace members whose manifests declare the same
// version, and the [release] files to next; it returns the files it changed, and their text before.
func bumpVersions(dir, text, version, next string, settings releaseSettings) (bumped []string, was map[string][]byte, err error) {
	was = map[string][]byte{}
	write := func(path, content string) error {
		fi, err := os.Stat(path)
		if err != nil {
			return err
		}
		old, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		tmp := path + ".jk-release"
		if err := os.WriteFile(tmp, []byte(content), fi.Mode().Perm()); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			return err
		}
		if _, had := was[path]; !had {
			was[path], bumped = old, append(bumped, path)
		}
		return nil
	}
	manifest := filepath.Join(dir, "jk.toml")
	out, err := workspace.SetVersion(text, next)
	if err != nil {
		return bumped, was, err
	}
	if err := write(manifest, out); err != nil {
		return bumped, was, err
	}
	for _, f := range settings.Files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		b, err := os.ReadFile(p)
		if err != nil {
			return bumped, was, fmt.Errorf("%s: %v", f.Path, err)
		}
		moved, err := workspace.ReplaceGroup(string(b), f.Pattern, next)
		if err != nil {
			return bumped, was, fmt.Errorf("%s: %v", f.Path, err)
		}
		if err := write(p, moved); err != nil {
			return bumped, was, err
		}
	}
	patterns, err := workspace.MemberPatterns(text)
	if err != nil {
		return bumped, was, err
	}
	seen := map[string]bool{manifest: true}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pat), "jk.toml"))
		for _, m := range matches {
			if seen[m] {
				continue
			}
			seen[m] = true
			b, err := os.ReadFile(m)
			if err != nil {
				continue
			}
			if v, ok := workspace.DeclaredVersion(string(b)); !ok || v != version {
				continue
			}
			moved, err := workspace.SetVersion(string(b), next)
			if err != nil {
				return bumped, was, err
			}
			if err := write(m, moved); err != nil {
				return bumped, was, err
			}
		}
	}
	return bumped, was, nil
}

// publishTag runs jk publish on the tag just cut, from a detached checkout of it (the release
// commit is no longer HEAD once jk.toml has moved on), under the jk home; removed afterwards.
func (c *client) publishTag(ctx context.Context, inv *args.Invocation, git gitRunner, top, dir, tag string, req *protocol.BuildRequest) int {
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]`).ReplaceAllString(tag, "_")
	checkout := filepath.Join(c.jkHome(), "cache", "release-checkouts", filepath.Base(top)+"-"+safe)
	if err := os.MkdirAll(filepath.Dir(checkout), 0o755); err != nil {
		fmt.Fprintln(c.stderr, "jk release: "+err.Error())
		return tui.ExitFailure
	}
	_ = git.run("worktree", "remove", "--force", checkout)
	if err := git.run("worktree", "add", "--detach", checkout, tag); err != nil {
		fmt.Fprintln(c.stderr, "jk release: could not check out "+tag+" to publish it: "+err.Error())
		return tui.ExitConfig
	}
	defer func() { _ = git.run("worktree", "remove", "--force", checkout) }()
	rel, err := filepath.Rel(top, dir)
	if err != nil {
		rel = "."
	}
	pub := *req
	pub.Publish = &protocol.PublishRequest{}
	return c.runJobAt(ctx, inv, "publish", "Publish", filepath.Join(checkout, rel), &pub)
}

// cutRelease is the release jk release cut at HEAD: the tag on HEAD's parent when HEAD is the
// commit that moved jk.toml on (bumped), or on HEAD itself when the move was never committed.
type cutRelease struct {
	version, tag string
	bumped       bool
}

func cutAtHead(git gitRunner, template, declared string) (cutRelease, bool) {
	tagged := func(tag, rev string) bool {
		t, ok := git.output("rev-parse", "-q", "--verify", "refs/tags/"+tag+"^{commit}")
		r, ok2 := git.output("rev-parse", "-q", "--verify", rev+"^{commit}")
		return ok && ok2 && t == r
	}
	if tag := releaseTag(template, declared); tagged(tag, "HEAD") {
		return cutRelease{declared, tag, false}, true
	}
	parent, ok := git.output("show", "HEAD^:./jk.toml")
	if !ok {
		return cutRelease{}, false
	}
	released, ok := workspace.DeclaredVersion(parent)
	if !ok || released == declared {
		return cutRelease{}, false
	}
	tag := releaseTag(template, released)
	if !tagged(tag, "HEAD^") {
		return cutRelease{}, false
	}
	return cutRelease{released, tag, true}, true
}

// releasePushed is why cut is out of this checkout's hands, or "" when it can be taken back.
func releasePushed(git gitRunner, cut cutRelease) string {
	remotes, ok := git.output("remote")
	if !ok {
		return "git remote failed here"
	}
	for _, r := range strings.Fields(remotes) {
		found, ok := git.output("ls-remote", "--tags", r, "refs/tags/"+cut.tag)
		if !ok {
			return "could not ask " + r + " for tag " + cut.tag + "; try again online"
		}
		if found != "" {
			return "tag " + cut.tag + " is on " + r + "; a pushed release stays"
		}
	}
	if cut.bumped {
		pushed, ok := git.output("branch", "-r", "--contains", "HEAD")
		if !ok {
			return "git branch failed here"
		}
		if pushed != "" {
			return "the version commit is on " + strings.TrimSpace(strings.SplitN(pushed, "\n", 2)[0])
		}
	}
	return ""
}

func (c *client) releaseUndo(ctx context.Context, inv *args.Invocation, git gitRunner, dir, declared string, settings releaseSettings, dryRun bool,
	fail func(int, string) int, emit func(releasePlan, string) int) int {
	dirty, ok := git.output("status", "--porcelain", "--untracked-files=normal")
	switch {
	case !ok:
		return fail(tui.ExitConfig, "not inside a git work tree")
	case dirty != "":
		return fail(tui.ExitConfig, "the working tree has uncommitted changes; commit or stash them first:\n"+dirty)
	}
	cut, ok := cutAtHead(git, settings.Tag, declared)
	if !ok {
		return fail(tui.ExitConfig, "no release tag on HEAD or on the version commit before it")
	}
	if why := releasePushed(git, cut); why != "" {
		return fail(tui.ExitConfig, why)
	}
	plan := releasePlan{Version: cut.version, Tag: cut.tag, Git: true, DryRun: dryRun, Undone: !dryRun, Publish: "none"}
	if dryRun {
		drop := ""
		if cut.bumped {
			drop = ", drop the version commit"
		}
		return emit(plan, "Would delete tag "+cut.tag+drop+" and uninstall "+cut.version)
	}
	if cut.bumped {
		if err := git.run("reset", "-q", "--keep", "HEAD^"); err != nil {
			return fail(tui.ExitConfig, "could not drop the version commit: "+err.Error())
		}
	}
	// jk.toml declares the released version again: the packs take its artifacts back out.
	if code := c.runJobAt(ctx, inv, "uninstall", "Uninstall", dir, &protocol.BuildRequest{Cut: true}); code != tui.ExitOK {
		return fail(code, "dropped the version commit but could not uninstall "+cut.version+"; tag "+cut.tag+" is kept, run `jk release --undo` again")
	}
	if err := git.run("tag", "-d", cut.tag); err != nil {
		return fail(tui.ExitConfig, "could not delete tag "+cut.tag+": "+err.Error())
	}
	return emit(plan, "Took back "+cut.version+": tag "+cut.tag+" deleted, jk.toml at "+cut.version+", its installed artifacts uninstalled")
}
