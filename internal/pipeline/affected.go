package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// rootFiles are workspace-root files no member holds that every member's build reads.
var rootFiles = []string{"jk.toml", "jk-lock.toml"}

// Affected names what a change reaches: the files that differ from a revision (git diff from the
// merge base with since, plus what is uncommitted and untracked), or the files given; the members
// holding them; every member depending on those (the workspace's member graph); and, when the
// code graph answers, the test files that reach the changed code, each named as test selection
// takes a container. Output-tree paths (target/) are left out.
func (p *Pipeline) Affected(ctx context.Context, in protocol.AffectedParams, impact daemon.ImpactFunc) (protocol.AffectedResult, error) {
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return protocol.AffectedResult{}, err
	}
	e.mu.Lock()
	w, extra := e.w, maps.Clone(e.dependsOn)
	e.mu.Unlock()
	res := protocol.AffectedResult{Root: loc.Root}
	files := in.Files
	if len(files) == 0 {
		if files, err = changedFiles(ctx, loc.Root, in.Since, p.cfg.Env()); err != nil {
			return res, rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
		}
	}
	seen := map[string]bool{}
	for _, f := range files {
		rel := f
		if filepath.IsAbs(f) {
			if r, err := filepath.Rel(loc.Root, f); err == nil {
				rel = r
			}
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." || strings.HasPrefix(rel, "../") || rel == "target" || strings.HasPrefix(rel, "target/") || seen[rel] {
			continue
		}
		seen[rel] = true
		res.Files = append(res.Files, rel)
	}
	sort.Strings(res.Files)
	changed := map[string]bool{}
	for _, f := range res.Files {
		if slices.Contains(rootFiles, f) {
			res.Everything = true
			continue
		}
		if m := w.MemberAt(filepath.Join(loc.Root, filepath.FromSlash(path.Dir(f)))); m != "" {
			changed[m] = true
		}
	}
	if res.Everything {
		for _, id := range w.IDs() {
			changed[id] = true
		}
	}
	var ids []string
	for id := range changed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		res.Members = append(res.Members, protocol.AffectedMember{Member: id, Changed: true})
	}
	g := w.Graph()
	if len(extra) > 0 {
		if gw, err := w.GraphWith(extra); err == nil {
			g = gw
		}
	}
	for _, id := range g.Dependents(ids) {
		via := ""
		for _, d := range g.Closure([]string{id}) {
			if changed[d] && d != id {
				via = d
				break
			}
		}
		res.Members = append(res.Members, protocol.AffectedMember{Member: id, Via: via})
	}
	if len(res.Files) == 0 {
		res.Note = "no changed files"
		return res, nil
	}
	if impact == nil {
		res.Note = "no code graph here: members only"
		return res, nil
	}
	ans, err := impact(ctx, in.Dir, res.Files)
	if err != nil {
		res.Note = "the code graph did not answer (" + err.Error() + "): members only"
		return res, nil
	}
	tests := map[string]*protocol.AffectedTest{}
	add := func(file string, sym string, hops int) {
		if !query.TestPath(file) {
			return
		}
		member := w.MemberAt(filepath.Join(loc.Root, filepath.FromSlash(path.Dir(file))))
		container := testContainer(sym)
		if container == "" {
			rel := path.Dir(file)
			if m := w.Member(member); m != nil {
				if r, err := filepath.Rel(m.Dir, filepath.Join(loc.Root, filepath.FromSlash(rel))); err == nil {
					rel = filepath.ToSlash(r)
				}
			}
			container = "./" + strings.TrimPrefix(rel, "./")
			if rel == "." {
				container = "."
			}
		}
		k := member + "\x00" + container
		if t, ok := tests[k]; ok {
			t.Hops = min(t.Hops, hops)
			return
		}
		tests[k] = &protocol.AffectedTest{Member: member, Container: container, File: file, Hops: hops}
	}
	for _, s := range ans.Seeds {
		add(s.File, s.ID, 0)
	}
	for _, d := range ans.Dependents {
		add(d.Symbol.File, d.Symbol.ID, d.Hops)
	}
	for _, f := range res.Files {
		add(f, "", 0)
	}
	for _, t := range tests {
		res.Tests = append(res.Tests, *t)
	}
	sort.Slice(res.Tests, func(i, j int) bool {
		a, b := res.Tests[i], res.Tests[j]
		if a.Hops != b.Hops {
			return a.Hops < b.Hops
		}
		if a.Member != b.Member {
			return a.Member < b.Member
		}
		return a.Container < b.Container
	})
	// A file holding a type is named by its type; drop the directory rows such a file also made.
	byFile := map[string]bool{}
	for _, t := range res.Tests {
		if !strings.HasPrefix(t.Container, ".") {
			byFile[t.File] = true
		}
	}
	res.Tests = slices.DeleteFunc(res.Tests, func(t protocol.AffectedTest) bool {
		return strings.HasPrefix(t.Container, ".") && byFile[t.File]
	})
	res.Note = fmt.Sprintf("tests from the code graph (%s tier)", ans.Tier)
	if ans.Cut {
		res.Note = fmt.Sprintf("cut at the graph's budget (%s tier): more tests may reach the change", ans.Tier)
	}
	return res, nil
}

// testContainer is the outermost type a symbol is declared in, as namespace.Type ("" when the
// symbol names no type: a file, a function at package level).
func testContainer(id string) string {
	s, err := graph.ParseSymbol(id)
	if err != nil {
		return ""
	}
	var parts []string
	for _, d := range s.Descriptors {
		switch d.Kind {
		case graph.Namespace:
			parts = append(parts, d.Name)
		case graph.Type:
			return strings.Join(append(parts, d.Name), ".")
		default:
			return ""
		}
	}
	return ""
}

// nonBlankLines are s's non-blank lines, trimmed.
func nonBlankLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// elevatedOwner says why jkd may not treat a path as its own (osfile.ElevatedOwner); a variable for
// the tests.
var elevatedOwner = osfile.ElevatedOwner

// notARepository is the error for git failing to find root's repository (err): no repository
// when no directory from root up holds .git; otherwise git's own reason, and when the repository
// is one an elevated terminal made, which git refuses to an unelevated jkd, why and the remedy.
func notARepository(root string, err error) error {
	top := ""
	for d := root; ; d = filepath.Dir(d) {
		if _, serr := os.Lstat(filepath.Join(d, ".git")); serr == nil {
			top = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if top == "" {
		return errors.New("no git repository: name the changed files with --files")
	}
	for _, p := range []string{top, filepath.Join(top, ".git")} {
		if why := elevatedOwner(p); why != "" {
			return fmt.Errorf("%v: %s; or name the changed files with --files", err, why)
		}
	}
	return fmt.Errorf("%v: name the changed files with --files", err)
}

// changedFiles is what differs in root's repository: from the merge base with since (committed
// on this branch since it forked), and what is uncommitted or untracked; with no since, only the
// uncommitted and untracked. Paths are relative to root.
func changedFiles(ctx context.Context, root, since string, env []string) ([]string, error) {
	git := func(args ...string) ([]string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off"}, args...)...)
		cmd.Dir, cmd.Env = root, env
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			// git's first line says what went wrong; a usage screen may follow it.
			msg, _, _ := strings.Cut(strings.TrimSpace(errb.String()), "\n")
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
		}
		return nonBlankLines(out.String()), nil
	}
	if _, err := git("rev-parse", "--git-dir"); err != nil {
		return nil, notARepository(root, err)
	}
	var out []string
	if since != "" {
		xs, err := git("diff", "--name-only", "--relative", "--end-of-options", since+"...HEAD")
		if err != nil {
			return nil, err
		}
		out = append(out, xs...)
	}
	xs, err := git("diff", "--name-only", "--relative", "HEAD")
	if err != nil {
		return nil, err
	}
	out = append(out, xs...)
	xs, err = git("ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	return append(out, xs...), nil
}
