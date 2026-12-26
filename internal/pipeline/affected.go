package pipeline

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// rootFiles are workspace-root files no member holds that every member's build reads.
var rootFiles = []string{"jk.toml", "jk-lock.toml"}

// The code graph question Affected asks: callers a few hops out, in the largest budget.
const (
	affectedHops   = 6
	affectedBudget = 32000
)

// Affected names what a change reaches: the files that differ from a revision (git diff from the
// merge base with since, plus what is uncommitted and untracked), or the files given; the members
// holding them; every member depending on those (the workspace's member graph); and, when the
// code graph (code) answers, the test files that reach the changed code, each named as test
// selection takes a container (query.TestContainers). Output-tree paths (target/) are left out.
func (p *Pipeline) Affected(ctx context.Context, in protocol.AffectedParams, code daemon.AffectedGraph) (protocol.AffectedResult, error) {
	e, loc, err := p.workspace(in.Dir)
	if err != nil {
		return protocol.AffectedResult{}, err
	}
	w, _ := e.current()
	ctx, grow := p.questionSecrets(ctx, w, in.Dir, nil)
	w, uses, unread := p.readMembers(ctx, e, grow)
	res := protocol.AffectedResult{Root: loc.Root}
	files := in.Files
	if len(files) == 0 {
		if files, err = changedFiles(ctx, loc.Root, in.Since, p.cfg.Env()); err != nil {
			return res, rpc.Errorf(rpc.CodeInvalidParams, "%v", err)
		}
		// The projects on disk the workspace builds from source: what git says changed in each
		// (since the revision too when it shares the workspace's repository). One in jkd's git
		// store is a commit's tree no edit moves.
		for _, root := range p.includedRoots(w) {
			xs, err := changedFiles(ctx, root, sameRepository(ctx, root, loc.Root, in.Since, p.cfg.Env()), p.cfg.Env())
			if err != nil {
				continue
			}
			for _, x := range xs {
				files = append(files, filepath.Join(root, filepath.FromSlash(x)))
			}
		}
	}
	seen := map[string]bool{}
	var inside []string // the files under the root: those the code graph holds
	for _, f := range files {
		rel := f
		if filepath.IsAbs(f) {
			if r, ok := osfile.BelowReal(loc.Root, f); ok {
				rel = r
			} else if r, err := filepath.Rel(loc.Root, f); err == nil {
				rel = r
			}
		}
		rel = filepath.ToSlash(filepath.Clean(rel))
		if rel == "." || rel == "target" || strings.HasPrefix(rel, "target/") || seen[rel] {
			continue
		}
		if strings.HasPrefix(rel, "../") || filepath.IsAbs(filepath.FromSlash(rel)) {
			// Outside the workspace: a file of a project a member builds from source, or nothing.
			abs := filepath.Join(loc.Root, filepath.FromSlash(rel))
			if filepath.IsAbs(filepath.FromSlash(rel)) {
				abs = filepath.FromSlash(rel)
			}
			m := w.Member(w.MemberAt(filepath.Dir(abs)))
			if m == nil || m.From == nil || osfile.Holds(filepath.Join(m.Dir, "target"), abs) {
				continue
			}
		} else {
			inside = append(inside, rel)
		}
		seen[rel] = true
		res.Files = append(res.Files, rel)
	}
	sort.Strings(res.Files)
	sort.Strings(inside)
	changed := map[string]bool{}
	for _, f := range res.Files {
		if slices.Contains(rootFiles, f) {
			res.Everything = true
			continue
		}
		abs := filepath.FromSlash(f)
		if !filepath.IsAbs(abs) {
			abs = filepath.Join(loc.Root, abs)
		}
		if m := w.MemberAt(filepath.Dir(abs)); m != "" {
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
	if len(ids) > 0 {
		// A member not read may use any that changed: it is selected, with those that use it.
		for _, u := range unread {
			res.Diagnostics = append(res.Diagnostics, u.warning("selected whatever changed: "+strings.Join(u.members, ", ")))
			for _, id := range u.members {
				if !changed[id] {
					changed[id] = true
					ids = append(ids, id)
					res.Members = append(res.Members, protocol.AffectedMember{Member: id})
				}
			}
		}
	}
	for _, id := range uses.users(ids...) {
		via := ""
		for _, d := range uses.closure(id) {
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
	if len(inside) == 0 {
		// Files of included projects only: the code graph is the workspace's, and an included
		// project's tests never run in it.
		res.Note = "no changed file in the workspace's code graph: members only"
		return res, nil
	}
	if code == nil {
		res.Note = "no code graph here: members only"
		return res, nil
	}
	q := make([]string, len(inside))
	for i, f := range inside {
		q[i] = "file:" + f
	}
	ans, err := code.GraphImpact(ctx, protocol.GraphImpactParams{Dir: in.Dir, Query: q, MaxHops: affectedHops, Budget: affectedBudget})
	if err != nil {
		res.Note = "the code graph did not answer (" + err.Error() + "): members only"
		return res, nil
	}
	// The test sources the change reaches, each at its fewest hops.
	hops := map[string]int{}
	reach := func(file string, n int) {
		if !query.TestPath(file) {
			return
		}
		if h, ok := hops[file]; !ok || n < h {
			hops[file] = n
		}
	}
	for _, s := range ans.Seeds {
		reach(s.File, 0)
	}
	for _, d := range ans.Dependents {
		reach(d.Symbol.File, d.Hops)
	}
	for _, f := range inside {
		reach(f, 0)
	}
	// Each named as a test selection takes it (query.TestContainers), from its declarations: the
	// graph as the impact answer read it, not refreshed again.
	fresh := false
	tests := map[string]*protocol.AffectedTest{}
	for _, file := range slices.Sorted(maps.Keys(hops)) {
		member := w.MemberAt(filepath.Join(loc.Root, filepath.FromSlash(path.Dir(file))))
		if workspace.IsIncluded(member) {
			continue // an included project's tests never run in this build
		}
		memberDir := "."
		if m := w.Member(member); m != nil {
			if r, err := filepath.Rel(loc.Root, m.Dir); err == nil {
				memberDir = filepath.ToSlash(r)
			}
		}
		var decls []string
		if o, err := code.GraphOutline(ctx, protocol.GraphOutlineParams{Dir: in.Dir, File: file, Fresh: &fresh}); err == nil {
			for _, row := range o.Rows {
				decls = append(decls, row.Symbol.ID)
			}
		}
		for _, c := range query.TestContainers(decls, memberDir, file) {
			k := member + "\x00" + c
			if t, ok := tests[k]; ok {
				t.Hops = min(t.Hops, hops[file])
				continue
			}
			tests[k] = &protocol.AffectedTest{Member: member, Container: c, File: file, Hops: hops[file]}
		}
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
	res.Note = fmt.Sprintf("tests from the code graph (%s tier)", ans.Tier)
	if ans.Cut {
		res.Note = fmt.Sprintf("cut at the graph's budget (%s tier): more tests may reach the change", ans.Tier)
	}
	return res, nil
}

// memberUses is what each member of a workspace uses directly: its manifest's [uses] and what its
// pack reports of it (member/read's dependsOn). Members may use each other in a loop (one's tests the
// other), and an id no member has is no edge: a git repository's project that only a job included.
type memberUses struct {
	order []string // every member, included ones last
	uses  map[string][]string
}

func usesOf(w *workspace.Workspace, reported map[string][]string) memberUses {
	u := memberUses{uses: map[string][]string{}}
	for _, m := range w.Members() {
		u.order = append(u.order, m.ID)
		for _, x := range m.Uses {
			u.uses[m.ID] = append(u.uses[m.ID], x.Member)
		}
		for _, id := range reported[m.ID] {
			if w.Member(id) != nil {
				u.uses[m.ID] = append(u.uses[m.ID], id)
			}
		}
	}
	return u
}

// reach is ids and every member along edges from them, nearest first.
func reach(ids []string, edges map[string][]string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ids []string) {
		for _, id := range ids {
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	add(ids)
	for i := 0; i < len(out); i++ {
		add(edges[out[i]])
	}
	return out
}

// closure is ids and every member they use, directly or not, nearest first.
func (u memberUses) closure(ids ...string) []string { return reach(ids, u.uses) }

// users is every member that uses one of ids, directly or not, ids excluded, in the members' order.
func (u memberUses) users(ids ...string) []string {
	usedBy := map[string][]string{}
	for id, uses := range u.uses {
		for _, used := range uses {
			usedBy[used] = append(usedBy[used], id)
		}
	}
	reached := reach(ids, usedBy)
	return slices.DeleteFunc(slices.Clone(u.order), func(id string) bool {
		return slices.Contains(ids, id) || !slices.Contains(reached, id)
	})
}

// unreadMember is a member whose pack did not read it, or refused its manifest, or a project on disk
// that could not join the workspace: what it uses is not known.
type unreadMember struct {
	what    string   // "member app could not be read"
	members []string // the member, or those that build the project
	why     string
}

// warning says so, and what is made of it.
func (u unreadMember) warning(so string) protocol.Diagnostic {
	return protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:member-unread",
		Message: fmt.Sprintf("%s, so what it uses is not known: %s: %s", u.what, so, u.why)}
}

// readMembers reads e's members through their packs (member/read, through the plan cache) once
// for each workspace e holds (a reload after an edit to a manifest or lock is a new one): the edges
// the packs report (dependsOn) and the projects on disk the members build from source, which join e's
// workspace as a build's plan has them join (included members, read in turn). A fresh daemon so maps a
// change as one that has built. It answers the workspace, what its members use, and those that could
// not be read, which are read again the next time. grow is told the workspace before a pack is asked
// about it, as it is and with each project that joined it: what the job or question holds secret.
func (p *Pipeline) readMembers(ctx context.Context, e *wsEntry, grow func(*workspace.Workspace)) (*workspace.Workspace, memberUses, []unreadMember) {
	e.mu.Lock()
	w0, mgr := e.w, e.mgr
	if e.readW == w0 || mgr == nil {
		uses := usesOf(w0, e.dependsOn)
		e.mu.Unlock()
		grow(w0)
		return w0, uses, nil
	}
	e.mu.Unlock()
	w := w0
	var deps map[string][]string
	var unread []unreadMember
	lost := map[string]unreadMember{} // by the directory of a project that could not be included
	var builders map[string][]string  // by a project's directory: the members that build it
	opts := workspace.LoadOptions{Claims: p.claims, NativeMembers: p.nativeMembers}
	for range 8 {
		grow(w)
		held := map[string]bool{}
		for _, m := range w.Members() {
			if m.From != nil {
				held[filepath.Clean(m.From.Root)] = true
			}
		}
		var incs []protocol.Include
		deps, unread = map[string][]string{}, nil
		builders = map[string][]string{}
		for _, m := range w.Members() {
			if m.Primary == "" {
				continue
			}
			rd, err := readMember(ctx, w, mgr, m)
			if err != nil {
				unread = append(unread, unreadMember{"member " + m.ID + " could not be read", []string{m.ID}, err.Error()})
				continue
			}
			deps[m.ID] = rd.DependsOn
			for _, in := range rd.Includes {
				d := filepath.Clean(in.Dir)
				builders[d] = append(builders[d], m.ID)
				if _, failed := lost[d]; in.Git == "" && filepath.IsAbs(d) && !held[d] && !failed && w.MemberAt(d) == "" {
					held[d] = true
					incs = append(incs, in)
				}
			}
		}
		if len(incs) == 0 {
			break
		}
		for _, in := range incs { // one by one: one that fails keeps no other out
			w2, err := w.Include([]protocol.Include{in}, opts)
			if err != nil {
				lost[filepath.Clean(in.Dir)] = unreadMember{what: "project " + in.Name + " could not be included", why: err.Error()}
				continue
			}
			w = w2
		}
	}
	for _, d := range slices.Sorted(maps.Keys(lost)) {
		u := lost[d]
		u.members = builders[d]
		unread = append(unread, u)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, d := range deps {
		// A plan of a workspace since replaced may have noted other edges; one of a newer has the truth.
		if _, planned := e.dependsOn[id]; planned && e.w != w0 {
			continue
		}
		if len(d) == 0 {
			delete(e.dependsOn, id)
			continue
		}
		if e.dependsOn == nil {
			e.dependsOn = map[string][]string{}
		}
		e.dependsOn[id] = slices.Clone(d)
	}
	if e.w == w0 { // else a job or a reload moved the workspace meanwhile: this answer still reads w
		e.w = w
		if len(unread) == 0 {
			e.readW = w
		}
	}
	return w, usesOf(w, e.dependsOn), unread
}

// readMember is what m's pack reads of it; a manifest the pack refuses is an error, as what it answers
// beside one leaves out what m uses.
func readMember(ctx context.Context, w *workspace.Workspace, mgr *pack.Manager, m *workspace.Member) (protocol.MemberReadResult, error) {
	params, err := w.MemberRead(m.ID, m.Primary)
	if err != nil {
		return protocol.MemberReadResult{}, err
	}
	rd, err := mgr.ReadMember(ctx, m.Primary, params)
	if err != nil {
		return rd, err
	}
	for _, d := range rd.Diagnostics {
		if d.Severity == protocol.SeverityError {
			return rd, errors.New(d.Message)
		}
	}
	return rd, nil
}

// includedRoots are the roots of the projects on disk w's members build from source (not those
// in jkd's git store, commits' trees no edit moves).
func (p *Pipeline) includedRoots(w *workspace.Workspace) []string {
	store := p.gitStore().Dir
	var out []string
	for _, m := range w.Members() {
		if m.From == nil || osfile.Holds(store, m.From.Root) || slices.Contains(out, m.From.Root) {
			continue
		}
		out = append(out, m.From.Root)
	}
	return out
}

// sameRepository is since when root lies in the git repository holding ws (so the revision names
// a commit there too), else "": a project in a repository of its own reports what is uncommitted.
func sameRepository(ctx context.Context, root, ws, since string, env []string) string {
	if since == "" {
		return ""
	}
	top := func(dir string) string {
		cmd := proc.CommandContext(ctx, "git", "rev-parse", "--show-toplevel")
		cmd.Dir, cmd.Env = dir, env
		var out bytes.Buffer
		cmd.Stdout = &out
		if proc.RunGroup(cmd) != nil {
			return ""
		}
		return filepath.Clean(strings.TrimSpace(out.String()))
	}
	if t := top(root); t != "" && t == top(ws) {
		return since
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
		cmd := proc.CommandContext(ctx, "git", append([]string{"-c", "core.quotepath=off"}, args...)...)
		cmd.Dir, cmd.Env = root, env
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := proc.RunGroup(cmd); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err() // cancelled: git said nothing about the repository
			}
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
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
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
