package pipeline

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/gitsrc"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// sourceFetch is how a job fetches the projects its members build out of git repositories
// (protocol.Include with Git): at the commit its lock pins, or, with no pin for the include (or
// update asked for it), at the commit the reference names now. Pinned collects every pin used,
// for the lock the job writes.
type sourceFetch struct {
	lock *workspace.Lock
	// update moves the pins: every one when names is empty (jk update, --update-lock), else
	// those of the includes names lists (jk update <name>).
	update  bool
	names   []string
	held    []string // the includes only members ask for that the update does not move
	offline bool
	env     []string
	note    func(string)
	// warn takes what the person must know of a commit the job newly pins.
	warn   func(string)
	pinned []workspace.SourcePin
}

// gitStore is the cache git repositories are fetched into: <home>/cache/git.
func (p *Pipeline) gitStore() *gitsrc.Store {
	p.gitOnce.Do(func() { p.git = &gitsrc.Store{Dir: filepath.Join(p.cfg.Home, "cache", "git")} })
	return p.git
}

// fetch is incs with every git include's tree fetched and named by its directory.
func (f *sourceFetch) fetch(ctx context.Context, store *gitsrc.Store, incs []protocol.Include) ([]protocol.Include, error) {
	out := slices.Clone(incs)
	for i, in := range out {
		if in.Git == "" {
			continue
		}
		dir, pin, err := f.one(ctx, store, in)
		if err != nil {
			return nil, err
		}
		out[i].Dir = dir
		if j := slices.IndexFunc(f.pinned, func(p workspace.SourcePin) bool { return p.Name == pin.Name }); j >= 0 {
			if f.pinned[j] != pin {
				return nil, fmt.Errorf("git dependency %s: two members name it differently (%s %s and %s %s); write it alike in both", in.Name, f.pinned[j].Git, f.pinned[j].Ref, pin.Git, pin.Ref)
			}
		} else {
			f.pinned = append(f.pinned, pin)
		}
	}
	return out, nil
}

func (f *sourceFetch) one(ctx context.Context, store *gitsrc.Store, in protocol.Include) (string, workspace.SourcePin, error) {
	if err := gitsrc.CheckURL(in.Git); err != nil {
		return "", workspace.SourcePin{}, fmt.Errorf("git dependency %s: %w", in.Name, err)
	}
	what := "git dependency " + in.Name + " (" + in.Git + " " + in.Ref + ")"
	ref, err := gitsrc.ParseRef(in.Ref)
	if err != nil {
		return "", workspace.SourcePin{}, fmt.Errorf("%s: %w", what, err)
	}
	sub, ok := inside(in.Path)
	if !ok {
		return "", workspace.SourcePin{}, fmt.Errorf("%s: path %q is not a directory inside the repository", what, in.Path)
	}
	pin, held := f.lock.Source(in)
	moving := f.update && !slices.Contains(f.held, in.Name) && (len(f.names) == 0 || slices.Contains(f.names, in.Name))
	if !held || moving {
		if f.offline {
			if held {
				f.note(what + ": offline, so kept at the locked commit " + pin.Commit[:12])
			} else {
				return "", workspace.SourcePin{}, fmt.Errorf("%s: the lock pins no commit for it and the job is offline: run jk lock once online", what)
			}
		} else {
			commit, err := store.Resolve(ctx, f.env, in.Git, ref)
			if err != nil {
				return "", workspace.SourcePin{}, fmt.Errorf("%s: %w", what, err)
			}
			if held && pin.Commit != commit {
				f.note(fmt.Sprintf("%s: moved from %s to %s", what, pin.Commit[:12], commit[:12]))
			}
			pin = workspace.SourcePin{Name: in.Name, Git: in.Git, Ref: in.Ref, Path: in.Path, Commit: commit}
		}
	}
	got, err := store.Checkout(ctx, f.env, in.Git, pin.Commit, f.offline)
	if err != nil {
		return "", workspace.SourcePin{}, fmt.Errorf("%s: %w", what, err)
	}
	if pin.Tree != "" && pin.Tree != got.Tree {
		return "", workspace.SourcePin{}, fmt.Errorf("%s: commit %s has tree %s here, and the lock says %s: the repository is not the one locked; jk update %s pins what it holds now", what, pin.Commit, got.Tree, pin.Tree, in.Name)
	}
	pin.Tree = got.Tree
	if missing := submodulesUnder(got.Submodules, sub); len(missing) > 0 {
		say := f.note // said when it was pinned
		if !held || moving {
			say = f.warn
		}
		say(fmt.Sprintf("%s: jk fetches no submodules, so the build sees an empty folder at %s", what, strings.Join(missing, ", ")))
	}
	dir := got.Dir
	if sub != "" {
		var exists, within bool
		if dir, exists, within = insideTree(got.Dir, sub); !exists {
			return "", workspace.SourcePin{}, fmt.Errorf("%s: path %q: no such directory in commit %s", what, in.Path, pin.Commit)
		} else if !within {
			return "", workspace.SourcePin{}, fmt.Errorf("%s: path %q is not a directory inside the repository", what, in.Path)
		}
	}
	return dir, pin, nil
}

// submodulesUnder is those of subs (slash paths) inside sub, or that sub is inside of; every one
// for the repository's root (sub "").
func submodulesUnder(subs []string, sub string) []string {
	var out []string
	for _, s := range subs {
		if sub == "" || strings.HasPrefix(s+"/", sub+"/") || strings.HasPrefix(sub+"/", s+"/") {
			out = append(out, s)
		}
	}
	return out
}

// insideTree is the directory sub (cleaned, with slashes) of the checkout top, whether it exists,
// and whether it is inside top once both are resolved: a path through one of the tree's links stays
// inside it too.
func insideTree(top, sub string) (dir string, exists, inside bool) {
	dir = filepath.Join(top, filepath.FromSlash(sub))
	real, err := osfile.EvalLinks(dir)
	realTop, terr := osfile.EvalLinks(top)
	if err != nil || terr != nil {
		return dir, false, false
	}
	rel, err := filepath.Rel(realTop, real)
	return dir, true, err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// inside is p (a directory in a repository, as a manifest writes it) cleaned, with either
// separator, and whether it stays inside: neither absolute, nor a drive, nor climbing out.
func inside(p string) (string, bool) {
	if p == "" {
		return "", true
	}
	c := path.Clean(strings.ReplaceAll(p, `\`, "/"))
	if c == "." {
		return "", true
	}
	if path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") || strings.Contains(c, ":") {
		return "", false
	}
	return c, true
}
