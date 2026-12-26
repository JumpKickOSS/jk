package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/proc"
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

// gitRunner runs git in a directory with the client's environment, and so with the person's
// settings: what is read of git is asked of its plumbing, or with the settings that change the
// answer pinned.
type gitRunner struct {
	dir string
	env []string
	// ctx, when set, ends a running git: softly first, so it removes its lock files.
	ctx context.Context
	// apart runs git in a process group of its own, which a terminal's Ctrl-C does not reach: for
	// a step that must not stop half way and asks the person nothing.
	apart bool
}

// output is a successful command's trimmed stdout; ok is false when git failed.
func (g gitRunner) output(args ...string) (string, bool) {
	out, _, err := g.exec(args...)
	return strings.TrimSpace(out), err == nil
}

// ask is the trimmed answer to a question git may answer with "there is none", which it says by
// exit status 1: yes is false then. A git that failed any other way, or did not start, answered
// nothing, and is the error.
func (g gitRunner) ask(args ...string) (answer string, yes bool, err error) {
	out, said, err := g.exec(args...)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return strings.TrimSpace(out), true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "", false, nil
	}
	return "", false, fmt.Errorf("git %s: %w", gitVerb(args), gitError(out, said, err))
}

// object is the id of the object ref (HEAD, or a full ref name) names, "" for none. git answers a
// ref it cannot read as one that is not there: none is believed only where no file holds it.
func (g gitRunner) object(ref string) (string, error) {
	id, found, err := g.ask("rev-parse", "-q", "--verify", ref)
	if err != nil || found {
		return id, err
	}
	if ref == "HEAD" { // on a branch with no commit yet, or not to be read
		name, on, err := g.ask("symbolic-ref", "-q", "HEAD")
		if err != nil {
			return "", err
		}
		if !on {
			return "", errors.New("git could not read HEAD")
		}
		ref = name
	}
	path, _, err := g.ask("rev-parse", "--git-path", ref)
	if err != nil {
		return "", err
	}
	if path = filepath.FromSlash(path); !filepath.IsAbs(path) {
		path = filepath.Join(g.dir, path)
	}
	switch fi, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist) || err == nil && fi.IsDir(): // a directory: of refs once below it
		return "", nil
	case err != nil:
		return "", fmt.Errorf("git could not read %s: %w", ref, err)
	}
	return "", fmt.Errorf("git could not read %s, which is there: %s", ref, path)
}

// parent is the first parent of commit, "" for a first commit.
func (g gitRunner) parent(commit string) (string, error) {
	out, _, err := g.ask("rev-list", "--parents", "-n", "1", commit) // "<commit> <parent>…"
	if err != nil {
		return "", err
	}
	ids := strings.Fields(out)
	if len(ids) == 0 || slices.ContainsFunc(ids, func(id string) bool { return !objectID.MatchString(id) }) {
		return "", fmt.Errorf("git rev-list: %q names no commit's parents", out)
	}
	if len(ids) == 1 {
		return "", nil
	}
	return ids[1], nil
}

// objectID is an object's id in either of git's hashes.
var objectID = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// remotes are the names of the checkout's remotes.
func (g gitRunner) remotes() ([]string, error) {
	out, _, err := g.ask("remote")
	return strings.Fields(out), err
}

// gitVerb is the subcommand among args.
func gitVerb(args []string) string {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") && (i == 0 || args[i-1] != "-c") {
			return a
		}
	}
	return ""
}

// run is nil on success, else git's own explanation.
func (g gitRunner) run(args ...string) error {
	out, errOut, err := g.exec(args...)
	if err == nil {
		return nil
	}
	return gitError(out, errOut, err)
}

// gitError is what a git that failed with err said of why.
func gitError(out, errOut string, err error) error {
	msg := strings.TrimSpace(errOut)
	if msg == "" {
		msg = strings.TrimSpace(out)
	}
	if msg == "" {
		msg = err.Error()
	}
	return errors.New(msg)
}

// exec runs git. One run apart is started again when an interrupt ended it: a process is born in its
// parent's group and leaves it a moment later, before it becomes git, so a Ctrl-C reaches it only
// while nothing of git has run.
func (g gitRunner) exec(args ...string) (string, string, error) {
	for tries := 1; ; tries++ {
		out, said, err := g.execOnce(args...)
		if !g.apart || tries == 5 || !interrupted(err) {
			return out, said, err
		}
	}
}

// interrupted reports whether err is a command's that SIGINT ended; never on Windows.
func interrupted(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	st, ok := exit.Sys().(syscall.WaitStatus)
	return ok && st.Signaled() && st.Signal() == syscall.SIGINT
}

func (g gitRunner) execOnce(args ...string) (string, string, error) {
	ctx := g.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := proc.CommandContext(ctx, "git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = g.env
	// A hook or a filter may leave a process behind that keeps git's output open.
	cmd.WaitDelay = 2 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if g.apart {
		err := proc.RunGroup(cmd)
		return out.String(), errb.String(), err
	}
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM) // never on Windows (interruptHold.waits)
	}
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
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
	// Outside is what the release changed that is no file of this checkout's: another
	// repository's, or none's.
	Outside []string `json:"outside,omitempty"`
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
		return c.releaseUndo(ctx, inv, git, dir, dryRun, fail, emit)
	}
	next, err := nextVersion(version, segment)
	if err != nil {
		return fail(tui.ExitConfig, err.Error())
	}
	tag := releaseTag(settings.Tag, version)
	plan := releasePlan{Version: version, Next: next, Git: hasGit, DryRun: dryRun}
	var remotes []string
	top := dir
	if hasGit {
		if remotes, err = git.remotes(); err != nil {
			return fail(tui.ExitConfig, err.Error())
		}
		t, _, err := git.ask("rev-parse", "--show-toplevel")
		if err != nil {
			return fail(tui.ExitConfig, err.Error())
		}
		if t != "" {
			top = t
		}
	}
	plan.Push = hasGit && !noPush && len(remotes) > 0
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
	head := ""
	if hasGit {
		// Held until the release, its push and its upload are over.
		unlock, why := lockReleases(git, dryRun)
		if why != "" {
			return fail(tui.ExitConfig, why)
		}
		defer unlock()
		if head, err = git.object("HEAD"); err != nil {
			return fail(tui.ExitConfig, err.Error())
		}
		rec, err := findRelease(git, c.jkHome(), top, dir, head)
		if err != nil {
			return fail(tui.ExitConfig, err.Error())
		}
		open := false
		if rec != nil {
			if open, err = rec.open(); err != nil {
				return fail(tui.ExitConfig, err.Error())
			}
		}
		if open {
			return fail(tui.ExitConfig, "releasing "+rec.Version+" was cut off half way; run `jk release --undo` to take it back, then release again")
		}
		if rec != nil && !dryRun {
			if err := rec.settleAdopted(); err != nil {
				return fail(tui.ExitConfig, err.Error())
			}
		}
		if rec != nil {
			if why := rec.unfinished(dryRun); why != "" {
				return fail(tui.ExitConfig, why)
			}
		}
		if msg := releasePreflight(git, tag); msg != "" {
			return fail(tui.ExitConfig, msg)
		}
		if why := staleRecord(git, head, tag); why != "" {
			return fail(tui.ExitConfig, why)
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
	var ships []string
	if mode == "local" {
		dry := *req
		dry.Publish = &protocol.PublishRequest{DryRun: true}
		if code := c.runJobAt(ctx, inv, "publish", "Publish", dir, &dry); code != tui.ExitOK {
			return fail(code, "the release would not publish: nothing was tagged or changed")
		}
		if ships = c.ships; len(ships) == 0 {
			ships = []string{"to the repository jk.toml names"}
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
		// jk.toml is read again: the build may have run for minutes, and an edit made meanwhile stays.
		moves, err := planMoves(dir, version, next)
		if err == nil {
			plan.Bumped, err = applyMoves(moves)
		}
		if err != nil {
			return fail(tui.ExitConfig, "released "+version+" but could not move jk.toml to "+next+": "+err.Error())
		}
		if code := c.runJobAt(ctx, inv, "lock", "Lock", dir, &protocol.BuildRequest{Offline: req.Offline}); code != tui.ExitOK {
			return fail(code, "released "+version+" and moved jk.toml to "+next+", but relocking failed; run `jk lock`")
		}
		return emit(plan, "Released "+version+", next "+next+" (no git here: nothing tagged or committed)")
	}

	cut := &releaseCut{c: c, con: con, git: git, top: top, dir: dir, home: c.jkHome(),
		rec: releaseRecord{Version: version, Next: next, Tag: tag, Head: head, Push: plan.Push, Upload: mode == "local"}}
	code, msg := cut.run(ctx, inv, req.Offline)
	plan.Bumped = cut.bumped
	if msg != "" {
		code = fail(code, msg)
		cut.release()
		return code
	}
	if out := cut.outside(); len(out) > 0 {
		plan.Outside = out
		con.Warn(releaseTitle, "changed outside this checkout, and not in the version commit: "+strings.Join(out, ", "))
	}
	if plan.Push {
		if why := cut.tagLost(); why != "" {
			return fail(tui.ExitConfig, "released "+version+" locally, but "+why+": nothing was pushed or uploaded")
		}
		if err := git.run("push", "--follow-tags"); err != nil {
			cut.rec.done()
			return fail(tui.ExitConfig, "released "+version+" locally but the push failed: "+err.Error()+"; run `git push --follow-tags` later")
		}
	}
	line := "Released " + version + ", tag " + tag + ", next " + next
	switch {
	case plan.Push:
		line += ", pushed"
	case len(remotes) == 0:
		line += "; no git remote to push to"
	default:
		line += "; push with `git push --follow-tags`"
	}
	if mode == "local" {
		if why := cut.tagLost(); why != "" {
			return fail(tui.ExitConfig, "released "+version+", but "+why+": nothing was uploaded")
		}
		// On record before a byte goes: an upload is never taken back, whatever becomes of this one.
		cut.rec.Publishing = ships
		if err := cut.rec.save(false); err != nil {
			return fail(tui.ExitConfig, "released "+version+", but nothing was uploaded: the upload could not be recorded: "+err.Error())
		}
		if code := c.publishTag(ctx, inv, git, top, dir, tag, req); code != tui.ExitOK {
			if code != tui.ExitInterrupted {
				cut.rec.done()
			}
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
	cut.rec.done()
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
	if at, err := git.object("refs/tags/" + tag); err != nil {
		return err.Error()
	} else if at != "" {
		return "tag " + tag + " already exists; raise the version in jk.toml or delete the tag"
	}
	return ""
}

// publishTag runs jk publish on the tag just cut, from a detached checkout of it (the release
// commit is no longer HEAD once jk.toml has moved on), under the jk home; removed afterwards.
func (c *client) publishTag(ctx context.Context, inv *args.Invocation, git gitRunner, top, dir, tag string, req *protocol.BuildRequest) int {
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]`).ReplaceAllString(tag, "_")
	checkout := filepath.Join(c.jkHome(), "cache", "release-checkouts", filepath.Base(top)+"-"+safe)
	if err := os.MkdirAll(filepath.Dir(checkout), 0o755); err != nil {
		return c.failAlone(inv, "Release", err.Error(), tui.ExitFailure)
	}
	_ = git.run("worktree", "remove", "--force", checkout)
	if err := git.run("worktree", "add", "--detach", checkout, tag); err != nil {
		return c.failAlone(inv, "Release", "could not check out "+tag+" to publish it: "+err.Error(), tui.ExitConfig)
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

// remoteTag is the id of the object tag names on remote, "" for none; ok is false when it could not
// be asked.
func remoteTag(git gitRunner, remote, tag string) (id string, ok bool) {
	found, ok := git.output("ls-remote", "--tags", remote, "refs/tags/"+tag)
	id, _, _ = strings.Cut(found, "\t")
	return id, ok
}

// releasePushed is why the release of rec is out of this checkout's hands, or "" when it can be
// taken back.
func releasePushed(git gitRunner, rec *releaseRecord) string {
	remotes, err := git.remotes()
	if err != nil {
		return err.Error()
	}
	for _, r := range remotes {
		found, ok := remoteTag(git, r, rec.Tag)
		if !ok {
			return "could not ask " + r + " for tag " + rec.Tag + "; try again online"
		}
		if found != "" {
			return "tag " + rec.Tag + " is on " + r + "; a pushed release stays"
		}
	}
	if rec.Commit != "" {
		pushed, _, err := git.ask("for-each-ref", "--contains", "HEAD", "--format=%(refname:strip=2)", "refs/remotes")
		if err != nil {
			return err.Error()
		}
		if pushed != "" {
			return "the version commit is on " + strings.SplitN(pushed, "\n", 2)[0]
		}
	}
	return ""
}
