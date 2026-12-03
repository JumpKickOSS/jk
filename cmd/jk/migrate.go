package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
)

// jk migrate: a workspace written for jk 0.60 and earlier (a language's settings at the top level
// of jk.toml, that jk's own jk-lock.toml) rewritten in place for this jk. The manifests go through
// each installed pack's rewriter (pack.json "migrate": the one implementation of its rules, which
// `jk new` and `jk import` run too); the lock goes through jk lock, which hands the old lock to the
// packs so that every version and digest it pins stays (internal/pipeline, adoptLegacy). Like the
// other verbs that change files, it writes unless --dry-run, and it refuses a git work tree with
// uncommitted changes under the workspace unless --allow-dirty: the way back is `git checkout`.
// --dry-run still resolves the lock, on a scratch copy (previewLock), so that it shows what the
// translation keeps, moves and adds, as the real run reports it.

const migrateTitle = "Migrate"

func (c *client) migrateCommand() *args.Command {
	return &args.Command{
		Name: "migrate", Help: "Rewrite a workspace written for jk 0.60 and earlier (jk.toml, jk-guards.toml, jk-lock.toml) for this jk",
		Params: []args.Param{{Name: "path", Help: "The workspace, or a group root of workspaces (default: this directory's)", Arity: args.ZeroOrOne}},
		Options: []args.Opt{
			args.Flag("Print what would change; change nothing", "--dry-run"),
			args.Flag("Migrate even when git shows uncommitted changes under the workspace", "--allow-dirty"),
		},
		Run: c.cmdMigrate,
	}
}

// migration is one workspace's plan.
type migration struct {
	root string
	// files are the files the rewriters would change or make, relative to root.
	files []string
	// notes are what the rewriters say they leave out ("<file>: [env] strict: dropped: …").
	notes []string
	// refused is a rewriter's refusal ("" when none): nothing of the workspace is written.
	refused string
	// legacy is the old lock, nil when the workspace has none (or this jk's).
	legacy *workspace.LegacyLockError
	// rows counts the old lock's [[artifact]] rows.
	rows int
	// noLock: the workspace has no jk-lock.toml at all.
	noLock bool
}

func (m migration) empty() bool { return len(m.files) == 0 && m.legacy == nil && m.refused == "" }

func (c *client) cmdMigrate(ctx context.Context, inv *args.Invocation) int {
	d := c.decide(inv, false)
	con := c.console(d)
	defer con.Close()
	dir, err := c.jobDir(inv)
	if err != nil {
		return c.fail(con, migrateTitle, err.Error())
	}
	if pos := inv.Positionals(); len(pos) > 0 {
		dir = pos[0]
		if !filepath.IsAbs(dir) {
			if wd, err := c.getwd(); err == nil {
				dir = filepath.Join(wd, dir)
			}
		}
	}
	root, group := workspace.MigrationRoot(dir)
	if root == "" {
		return c.fail(con, migrateTitle, "no "+workspace.ManifestName+" in "+dir+" or above it: nothing to migrate")
	}
	roots := []string{root}
	if group {
		g, err := workspace.LoadGroup(root, workspace.LoadOptions{})
		if err != nil {
			return c.fail(con, migrateTitle, err.Error())
		}
		roots = roots[:0]
		for _, m := range g.Members {
			roots = append(roots, m.Dir)
		}
	}
	rewriters := c.migrators()
	if len(rewriters) == 0 {
		return c.fail(con, migrateTitle, "no installed pack carries a manifest rewriter (pack.json \"migrate\"): the packs are not installed beside this jk")
	}
	dry, dirtyOK := inv.IsSet("dry-run"), inv.IsSet("allow-dirty")
	out := c.stdout
	var plans []migration
	for _, r := range roots {
		plans = append(plans, c.migrationPlan(ctx, r, rewriters))
	}
	if !dry && !dirtyOK {
		var dirty []string
		for _, p := range plans {
			if p.empty() {
				continue
			}
			if st := gitDirty(p.root, c.environ()); st != "" {
				dirty = append(dirty, p.root+":\n"+st)
			}
		}
		if len(dirty) > 0 {
			return c.fail(con, migrateTitle, "uncommitted changes under the workspace; commit them first (the way back from a migration is git), or pass --allow-dirty:\n"+strings.Join(dirty, "\n"))
		}
	}
	code := tui.ExitOK
	changed, migrated, noted := 0, 0, 0
	for _, p := range plans {
		rel := p.root
		if group {
			if r, err := filepath.Rel(root, p.root); err == nil {
				rel = filepath.ToSlash(r)
			}
		}
		switch {
		case p.refused != "":
			fmt.Fprintf(out, "%s: refused, nothing written: %s\n", rel, p.refused)
			code = tui.ExitFailure
			continue
		case p.empty():
			fmt.Fprintf(out, "%s: nothing to migrate: already in this jk's format\n", rel)
			continue
		}
		verb := "rewrote"
		if dry {
			verb = "would rewrite"
		}
		fmt.Fprintf(out, "%s: written for jk 0.60 and earlier\n", rel)
		for _, f := range p.files {
			fmt.Fprintf(out, "  %s %s\n", verb, f)
		}
		for _, n := range p.notes {
			fmt.Fprintf(out, "  %s\n", n)
		}
		switch {
		case p.legacy != nil && dry:
			fmt.Fprintf(out, "  would translate %s (%s, %d rows) into this jk's lock, keeping every version and digest it pins; what it lacks is resolved and listed:\n", workspace.LockName, p.legacy.GeneratedBy, p.rows)
		case p.legacy != nil:
			fmt.Fprintf(out, "  translating %s (%s, %d rows) into this jk's lock, keeping every version and digest it pins:\n", workspace.LockName, p.legacy.GeneratedBy, p.rows)
		case p.noLock && dry:
			fmt.Fprintf(out, "  no %s: would lock the workspace afresh:\n", workspace.LockName)
		case p.noLock:
			fmt.Fprintf(out, "  no %s: locking the workspace afresh:\n", workspace.LockName)
		}
		if dry {
			if p.legacy != nil || p.noLock {
				preview, rc, err := c.previewLock(ctx, inv, p.root, rewriters)
				switch {
				case err != nil:
					fmt.Fprintf(out, "  the lock could not be previewed: %v\n", err)
				default:
					fmt.Fprint(out, preview)
					if rc != tui.ExitOK {
						code = tui.ExitFailure
					}
				}
			}
			continue
		}
		if !inGit(p.root) {
			fmt.Fprintln(out, "  not in a git work tree: there is no way back but a copy of your own")
		}
		if err := c.runMigrators(ctx, p.root, rewriters, false); err != nil {
			fmt.Fprintf(out, "  refused, nothing written: %v\n", err)
			code = tui.ExitFailure
			continue
		}
		changed += len(p.files)
		if p.legacy != nil || p.noLock {
			argv := []string{"-C", p.root}
			if inv.IsSet("offline") {
				argv = append(argv, "--offline")
			}
			rc := c.app().Run(ctx, append(argv, "lock"))
			lockFile := filepath.Join(p.root, workspace.LockName)
			_, statErr := os.Stat(lockFile)
			converted := statErr == nil && workspace.LegacyLock(lockFile) == nil
			switch {
			case converted && rc == tui.ExitOK:
				changed++
			case converted && p.legacy != nil:
				// Some members are refused (named above, as a build names them): the others'
				// pins are in the new lock.
				changed++
				noted++
				code = tui.ExitFailure
				fmt.Fprintf(out, "  migrated with notes: the members refused above are not built by this jk, and %s pins nothing of theirs (version control keeps the old lock); in a workspace, leave them out of [workspace] members (or exclude them) to build the rest\n", workspace.LockName)
			default:
				fmt.Fprintf(out, "  the manifests are rewritten; %s is not: run `jk lock` in %s once the problem above is fixed (the old lock is kept until then, and builds stop on it)\n", workspace.LockName, p.root)
				code = tui.ExitFailure
				continue
			}
		}
		migrated++
	}
	switch {
	case dry:
		fmt.Fprintln(out, "dry run: nothing written (the lock above was resolved on a scratch copy of the workspace, since removed); `jk migrate` writes it. The rewrite is one-way: jk 0.60 and earlier cannot build the workspace afterwards")
	case migrated > 0:
		back := "`git diff` shows the change, `git checkout -- .` takes it back"
		notes := ""
		if noted > 0 {
			notes = fmt.Sprintf(" (%d with notes)", noted)
		}
		fmt.Fprintf(out, "migrated %d of %d workspaces%s, %d files written. One-way: jk 0.60 and earlier cannot build them any more; %s\n", migrated, len(plans), notes, changed, back)
	}
	return code
}

// previewLock is what jk migrate's jk lock would report for the workspace at root, found without
// writing it: the migration runs on a scratch copy of the workspace under the jk home (the source
// tree as jk verify copies it), its jk lock's report is returned with the copy's path read as
// root's and its "wrote" as "would write", and the copy is removed. rc is that jk lock's exit
// code: a member a build would refuse fails the preview as it fails the migration.
func (c *client) previewLock(ctx context.Context, inv *args.Invocation, root string, rewriters []string) (string, int, error) {
	cache := filepath.Join(c.jkHome(), "cache")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", 0, err
	}
	scratch, err := os.MkdirTemp(cache, "migrate-")
	if err != nil {
		return "", 0, err
	}
	defer os.RemoveAll(scratch)
	tree := filepath.Join(scratch, filepath.Base(root))
	if err := copySourceTree(root, tree); err != nil {
		return "", 0, fmt.Errorf("copying %s: %v", root, err)
	}
	if err := c.runMigrators(ctx, tree, rewriters, false); err != nil {
		return "", 0, err
	}
	argv := []string{"-C", tree, "--no-progress"}
	if inv.IsSet("offline") {
		argv = append(argv, "--offline")
	}
	var buf bytes.Buffer
	so, se := c.stdout, c.stderr
	c.stdout, c.stderr = &buf, &buf
	rc := c.app().Run(ctx, append(argv, "lock"))
	c.stdout, c.stderr = so, se
	return previewText(buf.String(), tree, root), rc, nil
}

// previewText is a scratch copy's jk lock report as the workspace's: the copy's path (tree) read as
// root, and a line saying the lock was written said as what would be written.
func previewText(report, tree, root string) string {
	var b strings.Builder
	for _, l := range strings.SplitAfter(report, "\n") {
		l = strings.ReplaceAll(l, tree, root)
		if rest, ok := strings.CutPrefix(l, "wrote "+workspace.LockName); ok {
			l = "would write " + workspace.LockName + rest
		}
		b.WriteString(l)
	}
	return b.String()
}

// migrationPlan is what migrating root would change, found without writing anything.
func (c *client) migrationPlan(ctx context.Context, root string, rewriters []string) migration {
	p := migration{root: root}
	files, notes, err := c.migratorFiles(ctx, root, rewriters)
	if err != nil {
		p.refused = err.Error()
		return p
	}
	p.files, p.notes = files, notes
	lock := filepath.Join(root, workspace.LockName)
	if _, err := os.Stat(lock); err != nil {
		// No lock: one is written only when the manifests change (a current workspace without a
		// lock is left as it is: its first build locks it).
		p.noLock = len(files) > 0
		return p
	}
	if p.legacy = workspace.LegacyLock(lock); p.legacy != nil {
		p.rows = bytes.Count(p.legacy.Data, []byte("\n[[artifact]]"))
	}
	return p
}

// migratorFiles runs each rewriter with --check over root: the files it would change, relative to
// root, and its notes ("note: <file>: <what it leaves out>"), with the file relative to root.
func (c *client) migratorFiles(ctx context.Context, root string, rewriters []string) ([]string, []string, error) {
	var files, notes []string
	rel := func(f string) string {
		if r, err := filepath.Rel(root, f); err == nil {
			return filepath.ToSlash(r)
		}
		return f
	}
	for _, rw := range rewriters {
		lines, code, err := c.runMigrator(ctx, rw, root, true)
		if err != nil {
			return nil, nil, err
		}
		if code > 1 {
			return nil, nil, errors.New(strings.Join(lines, "; "))
		}
		for _, l := range lines {
			if f, ok := strings.CutPrefix(l, "would rewrite "); ok {
				if f = rel(f); !slices.Contains(files, f) {
					files = append(files, f)
				}
			}
			if n, ok := strings.CutPrefix(l, "note: "); ok {
				if f, why, ok := strings.Cut(n, ": "); ok {
					n = rel(f) + ": " + why
				}
				notes = append(notes, n)
			}
		}
	}
	return files, notes, nil
}

// runMigrators runs each rewriter over root, writing.
func (c *client) runMigrators(ctx context.Context, root string, rewriters []string, check bool) error {
	for _, rw := range rewriters {
		lines, code, err := c.runMigrator(ctx, rw, root, check)
		if err != nil {
			return err
		}
		if code != 0 {
			return errors.New(strings.Join(lines, "; "))
		}
	}
	return nil
}

// runMigrator runs one rewriter: its output lines (stderr's after stdout's) and exit code.
func (c *client) runMigrator(ctx context.Context, rw, root string, check bool) ([]string, int, error) {
	argv := []string{root}
	if check {
		argv = []string{"--check", root}
	}
	cmd := exec.CommandContext(ctx, rw, argv...)
	cmd.Dir = root
	cmd.Env = c.environ()
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	err := cmd.Run()
	var lines []string
	for _, b := range []*bytes.Buffer{&so, &se} {
		sc := bufio.NewScanner(b)
		for sc.Scan() {
			if l := strings.TrimSpace(sc.Text()); l != "" {
				lines = append(lines, strings.TrimPrefix(l, filepath.Base(rw)+": "))
			}
		}
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return lines, ee.ExitCode(), nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %v", rw, err)
	}
	return lines, 0, nil
}

// migrators are the manifest rewriters the installed packs carry (pack.json "migrate"), as paths,
// the first pack of each id ($JK_PACKS, the packs beside this jk, <home>/packs).
func (c *client) migrators() []string {
	var dirs []string
	for _, d := range filepath.SplitList(c.envLookup()("JK_PACKS")) {
		if d != "" {
			dirs = append(dirs, d)
		}
	}
	if exe, err := os.Executable(); err == nil {
		if p := release.PacksBeside(exe); p != "" {
			dirs = append(dirs, p)
		}
	}
	dirs = append(dirs, filepath.Join(c.jkHome(), "packs"))
	var out, seen []string
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			var pj struct {
				Pack    string `json:"pack"`
				Migrate string `json:"migrate"`
			}
			b, err := os.ReadFile(filepath.Join(dir, e.Name(), "pack.json"))
			if err != nil || json.Unmarshal(b, &pj) != nil || pj.Pack == "" || slices.Contains(seen, pj.Pack) {
				continue
			}
			seen = append(seen, pj.Pack)
			if pj.Migrate == "" || filepath.IsAbs(pj.Migrate) || strings.Contains(pj.Migrate, "..") {
				continue
			}
			p := filepath.Join(dir, e.Name(), filepath.FromSlash(pj.Migrate))
			if runtime.GOOS == "windows" && !strings.HasSuffix(p, ".exe") {
				p += ".exe"
			}
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
				out = append(out, p)
			}
		}
	}
	return out
}

// gitDirty is git's short status of tracked files changed under dir, "" when there are none or dir
// is not in a git work tree.
func gitDirty(dir string, env []string) string {
	if !inGit(dir) {
		return ""
	}
	out, ok := gitRunner{dir: dir, env: env}.output("status", "--porcelain", "--untracked-files=no", "--", ".")
	if !ok {
		return ""
	}
	return out
}
