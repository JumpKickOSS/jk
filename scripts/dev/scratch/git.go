package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// unsaved says what work dir, a git checkout or repository, holds that is nowhere else; "" for none.
func unsaved(dir string) string {
	git := func(args ...string) (string, bool) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
		for _, v := range os.Environ() {
			if !strings.HasPrefix(v, "GIT_") {
				cmd.Env = append(cmd.Env, v)
			}
		}
		cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	const unknown = "is a git checkout git cannot read"
	bare, ok := git("rev-parse", "--is-bare-repository")
	if !ok {
		return unknown
	}
	if bare == "true" {
		if url, _ := git("config", "--get-regexp", `^remote\..*\.url$`); url != "" {
			return "" // a copy of the repository it names, as jk's store keeps them
		}
		if refs, ok := git("for-each-ref", "--count=1"); !ok || refs != "" {
			return "is a git repository with no remote"
		}
		return ""
	}
	if changes, ok := git("status", "--porcelain", "--untracked-files=normal"); !ok {
		return unknown
	} else if changes != "" {
		return "has uncommitted work"
	}
	if _, stashed := git("rev-parse", "--verify", "--quiet", "refs/stash"); stashed {
		return "has stashed work"
	}
	if _, born := git("rev-parse", "--verify", "--quiet", "HEAD"); !born {
		if refs, ok := git("for-each-ref", "--count=1"); ok && refs == "" {
			return "" // no commit yet, and nothing to commit
		}
	}
	// What no remote's branch has: of every branch when the repository itself is here, of this one
	// when it is elsewhere (a linked worktree).
	from := []string{"HEAD"}
	if fi, err := os.Lstat(filepath.Join(dir, ".git")); err == nil && fi.IsDir() {
		from = append(from, "--branches")
		trees, ok := git("worktree", "list", "--porcelain")
		if !ok {
			return unknown
		}
		for i, t := range strings.Split(trees, "\n\n") {
			if i > 0 && !strings.Contains(t, "\nprunable") {
				return "is the repository of the worktree " + strings.TrimPrefix(strings.SplitN(t, "\n", 2)[0], "worktree ")
			}
		}
	}
	if ahead, ok := git(append(append([]string{"rev-list", "--max-count=1"}, from...), "--not", "--remotes")...); !ok {
		return unknown
	} else if ahead != "" {
		return "has unpushed commits"
	}
	return ""
}
