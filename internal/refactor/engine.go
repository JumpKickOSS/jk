// Package refactor is jkd's refactoring engine: renames and safe deletes computed from the
// graph's exact facts, applied as edits jkd writes with an undo record, verified by recompiling
// through the ordinary build and comparing the compiler's references with the plan, and undone
// when the build or the proof fails. The language's own rules (what names are legal, which
// declarations go together, which files are named after what they declare) come from the packs'
// descriptors as data (protocol.RefactorRules); nothing here names a language.
package refactor

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/osfile"
)

// Graphs is the graph service as the engine reads it.
type Graphs interface {
	// Settled is the workspace's graph after a refresh, once its exact passes have landed.
	Settled(ctx context.Context, dir string) (graphsvc.View, error)
}

// Config wires an Engine.
type Config struct {
	Graphs  Graphs
	Jobs    tools.Jobs
	Journal tools.Journal
	// StateDir holds the undo records and the candidates a rename left (under refactor/).
	StateDir string
	// TestKinds are the step kinds of the test stage (from the packs' descriptors): a check build
	// skips them, so it compiles the tests without running them.
	TestKinds func() []string
	// CheckSteps is the step kinds the full check of the workspace holding dir plans that a build
	// may skip (the packs' checkDefault kinds the workspace has not turned off), each with its
	// label: a proof's answer names those of its packs its build did not run (notChecked).
	CheckSteps func(dir string) map[string]string
	// CheckKinds are every step kind of the check stage (from the packs' descriptors): a proof's
	// run of the check steps above skips the others.
	CheckKinds func() []string
	Logger     *slog.Logger
	// NoBuild, when set, reports whether a workspace file is one a passing compile of the tests
	// left without facts (no build compiles it): it does not keep the facts from being fresh.
	NoBuild func(root, p string) bool
	// TestDeadline caps a refactoring's test run inside its call (0: DefaultTestDeadline).
	TestDeadline time.Duration
}

// Engine implements tools.Refactor.
type Engine struct {
	cfg Config
	log *slog.Logger
	// turns holds, by workspace root, a token the refactoring in flight there has taken.
	mu    sync.Mutex
	turns map[string]chan struct{}
}

// call is one refactoring: the engine, and what it gathers for its answer.
type call struct {
	*Engine
	// wrote is its writes, for the files its answer gives a new sha of.
	wrote []*undoRec
	// listed is the candidates it left to apply, for its answer's record
	// (tools.RefactorResult.Listed).
	listed []Candidate
	// rec is what its answer cut, written to its record file once the answer is made.
	rec *record
	// proved is, by build number, the members each of its builds built (nil: every one), for the
	// check steps its proof runs after it (checks).
	proved map[int64][]string
	// before is the last build of the tree without its edits, nil when it ran none.
	before *standing
}

func (e *Engine) newCall() *call {
	return &call{Engine: e, rec: &record{}, proved: map[int64][]string{}}
}

// keep records a write.
func (e *call) keep(u *undoRec) { e.wrote = append(e.wrote, u) }

var _ tools.Refactor = (*Engine)(nil)

// New is an engine over cfg.
func New(cfg Config) *Engine {
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Engine{cfg: cfg, log: log, turns: map[string]chan struct{}{}}
}

// Available is true for rename, delete, move, pull up and signature.
func (e *Engine) Available(op string) bool {
	return e != nil && e.cfg.Graphs != nil && e.cfg.Jobs != nil && e.cfg.Journal != nil && (op == "rename" || op == "delete" || op == "move" || op == "pull-up" || op == "signature")
}

// rooter is the graph service naming the workspace of a directory (graphsvc.Service.Root).
type rooter interface {
	Root(ctx context.Context, dir string) (string, error)
}

// lockPoll is how often a refactoring waits for one of another jkd in the same workspace.
const lockPoll = 100 * time.Millisecond

// turn waits until no other refactoring runs in the workspace at root, in this jkd or (one still
// finishing while its successor serves) another of this home: each builds and edits the tree.
// Other workspaces' do not wait. A cancelled wait returns the context's error.
func (e *Engine) turn(ctx context.Context, root string) (done func(), err error) {
	e.mu.Lock()
	t := e.turns[root]
	if t == nil {
		t = make(chan struct{}, 1)
		e.turns[root] = t
	}
	e.mu.Unlock()
	select {
	case t <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	mine := func() { <-t }
	if !filepath.IsAbs(e.cfg.StateDir) {
		return mine, nil
	}
	dir := e.stateDir(root)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		mine()
		return nil, err
	}
	for {
		unlock, ok, err := cas.TryLockFile(dir + ".lock")
		if err != nil {
			mine()
			return nil, fmt.Errorf("refactor: the workspace's refactoring lock: %w", err)
		}
		if ok {
			return func() { unlock(); mine() }, nil
		}
		select {
		case <-time.After(lockPoll):
		case <-ctx.Done():
			mine()
			return nil, ctx.Err()
		}
	}
}

// Refactor runs one refactoring, after settling what one cut short left in its workspace
// (recoverUndone): the answer starts with what was done about it.
func (e *Engine) Refactor(ctx context.Context, r tools.RefactorRequest) (tools.RefactorResult, error) {
	if !e.Available(r.Op) {
		return tools.RefactorResult{}, tools.ErrRefactorUnavailable
	}
	root := r.Dir
	if g, ok := e.cfg.Graphs.(rooter); ok {
		var err error
		if root, err = g.Root(ctx, r.Dir); err != nil {
			return tools.RefactorResult{}, err
		}
	}
	done, err := e.turn(ctx, root)
	if err != nil {
		return tools.RefactorResult{}, err
	}
	defer done()
	var said string
	if filepath.IsAbs(e.cfg.StateDir) {
		for _, s := range recoverUndone(root, e.stateDir(root)) {
			e.log.Warn("refactor: one was cut short", "root", root, "did", s)
			said += s + "\n"
		}
	}
	res, err := e.newCall().run(ctx, r)
	if err != nil && said != "" {
		return res, fmt.Errorf("%s%w", said, err)
	}
	res.Text = said + res.Text
	return res, err
}

// run is one refactoring, its workspace its own.
func (e *call) run(ctx context.Context, r tools.RefactorRequest) (tools.RefactorResult, error) {
	// The graph passes it waits for and the proofs the packs give run in the caller's environment,
	// as its check build and test run do (r.Env): the agent's, the one its build() ran in.
	ctx = graphsvc.WithEnv(ctx, r.Env)
	var text string
	var err error
	switch r.Op {
	case "rename":
		text, err = e.rename(ctx, r)
	case "delete":
		text, err = e.safeDelete(ctx, r)
	case "move":
		text, err = e.move(ctx, r)
	case "pull-up":
		text, err = e.pullUp(ctx, r)
	case "signature":
		text, err = e.signature(ctx, r)
	}
	var ref *refusal
	if errors.As(err, &ref) {
		return tools.RefactorResult{Text: ref.msg, IsError: true}, nil
	}
	if err != nil {
		return tools.RefactorResult{}, err
	}
	res := tools.RefactorResult{Text: text, Listed: listedOf(e.listed)}
	for _, u := range e.wrote {
		if w := u.written(); len(w) > 0 {
			res.Root = u.Root
			res.Files = append(res.Files, w...)
		}
	}
	slices.Sort(res.Files)
	res.Files = slices.Compact(res.Files)
	e.attachRecord(&res, r, time.Now())
	return res, nil
}

// attachRecord ends res's answer with what it cut (e.rec): the line naming the file it went to,
// or, where none can be written, the cut lines themselves, whole.
func (e *call) attachRecord(res *tools.RefactorResult, r tools.RefactorRequest, now time.Time) {
	if e.rec.empty() {
		return
	}
	p, err := e.writeRecord(res.Root, r, now)
	if err != nil {
		e.log.Warn("refactor: writing the answer's record", "err", err)
		res.Text = strings.TrimRight(res.Text, "\n") + "\n" + strings.Join(e.rec.parts, "\n") + "\n"
		return
	}
	res.Text = strings.TrimRight(res.Text, "\n") + "\n" + recordLine(p) + "\n"
}

// keptRecords is how many record files a workspace's state directory keeps: each write deletes
// all but the newest.
const keptRecords = 20

// writeRecord writes what the answer of r cut (e.rec) to a file of its own in the refactoring
// state directory of the workspace at root, and answers its absolute path: one per answer, so a
// later refactoring or another agent's never overwrites one an agent was just pointed at. Its
// first line says which call wrote it (a change of parameters with the parameters asked). It
// keeps the newest keptRecords there, this one always, and deletes the rest. An error, and no
// file, where the state directory is not an absolute path.
func (e *call) writeRecord(root string, r tools.RefactorRequest, now time.Time) (string, error) {
	if root == "" || !filepath.IsAbs(e.cfg.StateDir) {
		return "", errors.New("no state directory to write it to")
	}
	dir := e.stateDir(root)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, recordPrefix+now.UTC().Format("20060102T150405.000000000Z")+"-*"+recordSuffix)
	if err != nil {
		return "", err
	}
	target := r.Address
	if r.To != "" {
		target += " to " + r.To
	}
	if len(r.Params) > 0 {
		target += " with params (" + strings.Join(r.Params, ", ") + ")"
	}
	head := fmt.Sprintf("Written by %s of %s at %s.", r.Op, target, now.UTC().Format(time.RFC3339))
	_, werr := f.WriteString(head + "\n" + strings.Join(e.rec.parts, "\n") + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(f.Name())
		return "", werr
	}
	pruneRecords(dir, keptRecords, filepath.Base(f.Name()))
	return f.Name(), nil
}

// pruneRecords deletes the record files in dir past the newest keep, never written, the one an
// answer is about to name: it is kept whatever its time says (a clock set back names it older),
// with the newest keep-1 of the others (their names start with their time, so the newest sort
// last).
func pruneRecords(dir string, keep int, written string) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, d := range ents {
		if n := d.Name(); !d.IsDir() && n != written && strings.HasPrefix(n, recordPrefix) && strings.HasSuffix(n, recordSuffix) {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	for _, n := range names[:max(0, len(names)-max(keep-1, 0))] {
		os.Remove(filepath.Join(dir, n))
	}
}

// listedOf is cs as a refactoring's result lists them.
func listedOf(cs []Candidate) []tools.RefactorListed {
	var out []tools.RefactorListed
	for _, c := range cs {
		where := c.Where
		if where == "" {
			where = "code"
		}
		grade := c.Grade.String()
		if c.Text {
			grade = "text"
		}
		out = append(out, tools.RefactorListed{ID: c.ID, Path: c.Path, Line: c.Span.Start.Line, Col: c.Span.Start.Col, Where: where, Grade: grade, Text: strings.TrimSuffix(c.Line, "\r")})
	}
	return out
}

// build runs a build of dir (members, or every one) that compiles the tests without running
// them, and waits for its record. Of the members' dependencies it builds only what the members
// consume: their facts are what a plan reads, and a dependency's own tests are not.
func (e *call) build(ctx context.Context, r tools.RefactorRequest, members []string) (tools.Run, error) {
	var skip []string
	if e.cfg.TestKinds != nil {
		skip = e.cfg.TestKinds()
	}
	run, err := e.job(ctx, tools.JobSpec{Kind: "build", Dir: r.Dir, Members: members, SkipKinds: skip, MembersOnly: len(members) > 0, Session: r.Session, Goal: r.Goal, Env: r.Env})
	if err == nil {
		e.proved[run.BuildNumber] = members
	}
	return run, err
}

func (e *Engine) job(ctx context.Context, spec tools.JobSpec) (tools.Run, error) {
	id, err := e.cfg.Jobs.Submit(ctx, spec)
	if err != nil {
		return tools.Run{}, err
	}
	if err := e.cfg.Jobs.Wait(ctx, id); err != nil {
		return tools.Run{}, err
	}
	run, ok, err := e.cfg.Journal.FindJob(ctx, id)
	if err != nil {
		return tools.Run{}, err
	}
	if !ok {
		return tools.Run{}, fmt.Errorf("refactor: job %d has no record", id)
	}
	return run, nil
}

// notBuildingWhy begins the refusal of a refactoring whose workspace does not build.
const notBuildingWhy = "Nothing was edited: the workspace does not build now, so its facts are not exact"

// notExact is the refusal when the build that brings a refactoring's facts up to date did not
// pass: nothing was edited.
func (e *Engine) notExact(ctx context.Context, run tools.Run) error {
	if run.Cancelled() {
		return refuse("Nothing was edited: the build that brings the facts up to date was cancelled before it finished; ask again.\n%s", e.failText(ctx, run))
	}
	return refuse("%s; fix this first:\n%s", notBuildingWhy, e.failText(ctx, run))
}

// failText is a failed run's verdict, for an answer.
func (e *Engine) failText(ctx context.Context, run tools.Run) string {
	v, err := e.cfg.Journal.Verdict(ctx, run)
	if err != nil || v == "" {
		return fmt.Sprintf("build #%d %s", run.BuildNumber, run.Status)
	}
	return strings.TrimRight(v, "\n")
}

// exactView builds dir (tests compiled, not run) and returns its settled graph: every file a build
// compiles has exact facts for its content, or the answer says which does not compile. Where the
// build fails, the graph serves as long as what the request names can be known whole (standsApart). With
// to the new name of a rename (else ""), and the declaration's language one whose uses spell the
// name, only the members whose files spell the names are built (scopeFor); the scope is returned
// for the check build after the edits.
func (e *call) exactView(ctx context.Context, r tools.RefactorRequest, to string) (graphsvc.View, buildScope, error) {
	if v, sc, ok := e.freshView(ctx, r, to); ok {
		return v, sc, nil
	}
	v, sc, err := e.builtView(ctx, r, to)
	if err == nil {
		err = e.standsApart(ctx, r, v, sc)
	}
	return v, sc, err
}

// builtView is exactView's graph after the builds that bring its facts up to date.
func (e *call) builtView(ctx context.Context, r tools.RefactorRequest, to string) (graphsvc.View, buildScope, error) {
	var sc buildScope
	if scoped(r.Op) {
		if f, ok := e.cfg.Graphs.(fileLister); ok {
			return e.exactViewOverlapped(ctx, r, to, f)
		}
		if before, err := e.cfg.Graphs.Settled(ctx, r.Dir); err == nil {
			sc = scopeFor(before, r.Address, to)
			e.log.Info("refactor: build scope", "address", r.Address, "members", len(sc.members), "of", len(before.Members), "names", sc.names)
		}
	}
	v, err := e.exactViewOf(ctx, r, sc.members)
	return v, sc, err
}

// scoped reports whether a refactoring builds only the members whose files spell the names it
// changes: a rename's, and a change of parameters, whose every use spells the function's name.
func scoped(op string) bool { return op == "rename" || op == "signature" }

// indexer tells whether a workspace's graph is indexed (in memory or on disk), so asking it is
// not a first index (graphsvc.Service.Indexed).
type indexer interface {
	Indexed(root string) bool
}

// freshView is the settled graph, with the refactoring's scope, when it is indexed already and a
// build of the scope would change no exact facts (graphsvc.View.FreshFor: nothing changed since
// its build, nothing never compiled, no pass pending or failed): the refactoring then needs no
// build of its own before it plans. False otherwise: the caller builds first.
func (e *Engine) freshView(ctx context.Context, r tools.RefactorRequest, to string) (graphsvc.View, buildScope, bool) {
	f, ok := e.cfg.Graphs.(fileLister)
	ix, ok2 := e.cfg.Graphs.(indexer)
	if !ok || !ok2 {
		return graphsvc.View{}, buildScope{}, false
	}
	root, _, _, err := f.Files(ctx, r.Dir)
	if err != nil || !ix.Indexed(root) {
		e.log.Info("refactor: no graph yet, building first", "root", root, "err", err)
		return graphsvc.View{}, buildScope{}, false
	}
	v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
	if err != nil {
		return graphsvc.View{}, buildScope{}, false
	}
	var sc buildScope
	if scoped(r.Op) {
		sc = scopeFor(v, r.Address, to)
	}
	if !e.freshFor(v, sc.members) {
		e.log.Info("refactor: facts not fresh, building first", "address", r.Address, "members", len(sc.members),
			"changed", len(v.Changed), "uncompiled", len(v.Uncompiled), "unbuilt", v.Unbuilt, "pending", v.Pending, "failed", len(v.Failed))
		return graphsvc.View{}, buildScope{}, false
	}
	e.log.Info("refactor: facts fresh, no build first", "address", r.Address, "members", len(sc.members), "of", len(v.Members))
	return v, sc, true
}

// hasExact reports whether some file of v has exact facts (a build gave them).
func hasExact(v graphsvc.View) bool {
	found := false
	v.Graph.Nodes(func(n graph.Node) bool {
		found = n.Type == graph.FileNode && n.Tier == graph.Exact
		return !found
	})
	return found
}

// fileLister is the graph service's walk without an index (graphsvc.Service.Files).
type fileLister interface {
	Files(ctx context.Context, dir string) (root string, members []graphsvc.Member, paths []string, err error)
}

// exactViewOverlapped is exactView for a rename, with the graph's index (a first one takes
// seconds on a large tree) off the build's path: the members whose test sources spell the bare
// old or new name (a walk and a text scan, no graph; a plain build leaves tests uncompiled)
// start building at once while the graph is brought up to date beside it; then the scope the
// graph gives (scopeFor: the declarations' companions' names, their own members) is built too
// where its facts are not fresh for those names (freshForNames: on a just-built tree, a member
// whose main sources alone spell them needs no build), and the view is the graph once those
// builds' facts landed.
func (e *call) exactViewOverlapped(ctx context.Context, r tools.RefactorRequest, to string, f fileLister) (graphsvc.View, buildScope, error) {
	root, ms, paths, err := f.Files(ctx, r.Dir)
	if err != nil {
		return graphsvc.View{}, buildScope{}, err
	}
	names := bareNames(r.Address, to)
	var pre []string
	if len(names) > 0 {
		pre = members(ms, slices.DeleteFunc(spelling(root, paths, names), func(p string) bool { return !query.TestPath(p) }))
	}
	type indexed struct {
		v   graphsvc.View
		err error
	}
	idx := make(chan indexed, 1)
	go func() {
		v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
		idx <- indexed{v, err}
	}()
	var preRun tools.Run
	var preErr error
	if len(pre) > 0 && len(pre) < len(ms) {
		preRun, preErr = e.build(ctx, r, pre)
	}
	before := <-idx
	var sc buildScope
	if before.err == nil {
		sc = scopeFor(before.v, r.Address, to)
		e.log.Info("refactor: build scope", "address", r.Address, "members", len(sc.members), "of", len(before.v.Members), "names", sc.names, "built first", len(pre))
	}
	if preErr != nil {
		return graphsvc.View{}, sc, preErr
	}
	if len(pre) > 0 && len(pre) < len(ms) {
		if preRun.Cancelled() {
			return graphsvc.View{}, sc, e.notExact(ctx, preRun)
		}
		e.before = &standing{run: preRun, members: pre}
	}
	rest := sc.members
	if len(pre) < len(ms) && sc.members != nil {
		v, err := e.cfg.Graphs.Settled(ctx, r.Dir)
		if err != nil {
			return v, sc, err
		}
		rest = slices.DeleteFunc(slices.Clone(sc.members), func(m string) bool {
			return slices.Contains(pre, m) || freshForNames(v, m, sc.names)
		})
		e.log.Info("refactor: built first", "members", len(pre), "fresh for the names", len(sc.members)-len(rest)-countIn(pre, sc.members), "to build", len(rest))
		if len(rest) == 0 {
			return v, sc, nil
		}
	}
	v, err := e.exactViewOf(ctx, r, rest)
	return v, sc, err
}

// countIn is how many of xs are in set.
func countIn(xs, set []string) int {
	n := 0
	for _, x := range xs {
		if slices.Contains(set, x) {
			n++
		}
	}
	return n
}

// freshForNames reports whether member d's exact facts serve a plan about names: nothing of it
// changed since its build, no pass of it is pending or failed, it was built, and every file of
// it no build compiled yet (tests a plain build skips) spells none of the names, so it cannot
// use what they name. Stricter facts (View.FreshFor) are for a refactoring with no build at all;
// here the check build after the edits compiles every member of the scope.
func freshForNames(v graphsvc.View, d string, names []string) bool {
	if len(v.Changed[d]) > 0 || slices.Contains(v.Pending, d) || slices.Contains(v.Unbuilt, d) {
		return false
	}
	if _, failed := v.Failed[d]; failed || len(names) == 0 {
		return false
	}
	return len(spelling(v.Root, v.Uncompiled[d], names)) == 0
}

// bareNames is the names a rename's text scan looks for before the graph can say more: the
// address's last name (a symbol id's own, a name's without its signature) and the new name's.
func bareNames(address, to string) []string {
	var out []string
	for _, a := range []string{normAddress(address), strings.TrimSpace(to)} {
		if sym, err := graph.ParseSymbol(a); err == nil && len(sym.Descriptors) > 0 {
			a = sym.Descriptors[len(sym.Descriptors)-1].Name
		} else {
			if i := strings.IndexByte(a, '('); i >= 0 {
				a = a[:i]
			}
			if i := strings.LastIndexAny(a, "./:"); i >= 0 {
				a = a[i+1:]
			}
		}
		a = strings.TrimPrefix(a, "@")
		if a != "" && !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

func (e *call) exactViewOf(ctx context.Context, r tools.RefactorRequest, members []string) (graphsvc.View, error) {
	run, err := e.build(ctx, r, members)
	if err != nil {
		return graphsvc.View{}, err
	}
	if run.Cancelled() {
		return graphsvc.View{}, e.notExact(ctx, run)
	}
	switch {
	case !run.Success() || e.before == nil:
		e.before = &standing{run: run, members: members}
	case !e.before.failed(): // else a build of other members failed, which stays the one told
		if len(members) > 0 {
			members = append(slices.Clone(members), e.before.members...)
		}
		e.before = &standing{run: run, members: members}
	}
	return e.cfg.Graphs.Settled(ctx, r.Dir)
}

// builtMembers is a test for whether a file without exact facts is one a build compiles: its
// member has exact facts (some file of it does) and the file is neither one no build compiles
// (graph.Graph.NoBuild: outside every source root its pack names for the member, such as guard
// sources or templates; the view lists those in no other set) nor one no build compiled yet
// (graphsvc.View.Uncompiled: tests after a build without them). Such a file changed since its
// build or did not compile, and a plan cannot see into it; the others are matched by name, as
// candidates.
func builtMembers(v graphsvc.View) func(p string) bool {
	built := map[string]bool{}
	v.Graph.Nodes(func(n graph.Node) bool {
		if n.Type == graph.FileNode && n.Tier == graph.Exact {
			built[memberDir(v.Members, n.File)] = true
		}
		return true
	})
	never := map[string]bool{}
	for _, ps := range v.Uncompiled {
		for _, p := range ps {
			never[p] = true
		}
	}
	return func(p string) bool {
		d := memberDir(v.Members, p)
		return d != "" && built[d] && !never[p] && !v.Graph.NoBuild(p)
	}
}

// memberDir is the member holding workspace path p (the longest directory), "" for none.
func memberDir(ms []graphsvc.Member, p string) string {
	best, n := "", -1
	for _, m := range ms {
		d := m.Dir
		if d == "." && n < 0 {
			best, n = d, 0
		} else if d != "." && strings.HasPrefix(p, d+"/") && len(d) > n {
			best, n = d, len(d)
		}
	}
	return best
}

// members is the members holding paths, sorted.
func members(ms []graphsvc.Member, paths []string) []string {
	var out []string
	for _, p := range paths {
		if d := memberDir(ms, p); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}

// stateDir is the workspace's refactoring state directory.
func (e *Engine) stateDir(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(e.cfg.StateDir, "refactor", hex.EncodeToString(sum[:8]))
}

func since(t time.Time) string { return time.Since(t).Round(100 * time.Millisecond).String() }

// buildPassed is a proof's "build #N<scope> passed", with what of the check steps its packs'
// check plans by default the proof ran or did not (checks): every refactoring's proof words it so.
func (e *call) buildPassed(ctx context.Context, r tools.RefactorRequest, run tools.Run, scope string) string {
	return fmt.Sprintf("build #%d%s passed%s", run.BuildNumber, scope, e.checks(ctx, r, run))
}

// missedChecks is the check steps of the packs run's build used that it did not run, by kind with
// its label: those the workspace's full check plans by default (Config.CheckSteps). A build of the
// build verb compiles without them unless the project turns them on (one pack's whole static check
// beside a build cost a large module 1.7x the build's wall), so a proof's build skips them too.
func (e *Engine) missedChecks(run tools.Run) map[string]string {
	if e.cfg.CheckSteps == nil || len(run.Ran) == 0 {
		return nil
	}
	packs := map[string]bool{}
	for _, k := range run.Ran {
		if ns, _, ok := strings.Cut(k, ":"); ok {
			packs[ns] = true
		}
	}
	out := map[string]string{}
	for kind, label := range e.cfg.CheckSteps(run.Workspace) {
		if ns, _, ok := strings.Cut(kind, ":"); ok && packs[ns] && !slices.Contains(run.Ran, kind) {
			out[kind] = label
		}
	}
	return out
}

// checks follows a proof's "build #N passed" with the check steps its packs' check plans by
// default that the build did not run (missedChecks). Asked to check (r.Check), the proof runs
// them, after the build, as a job of the check verb over the same members with every other check
// kind skipped: the static checks a pack declares the default of its check (vet), never tests,
// which check runs on their own, nor the checks a project opts into (format, guards, audits).
// What they say never fails the proof (its build passed, and the edits stay): the answer says
// what jk knows of their findings (findingsSaid: in a file the change edited, or in files it did
// not), a check run that does not pass with its verdict's first line, one
// cancelled or not run as such. Not asked, or for a step that still did not run, the answer names
// them: "; check steps not run: vet". An answer saying only "passed" left agents asking whether a
// check ran (on the agent bench, 4 of 5 moves ran the check by hand after, and 5 of 5 did when check=true
// still left it out). "" when every one ran, or none is known.
func (e *call) checks(ctx context.Context, r tools.RefactorRequest, run tools.Run) string {
	missed := e.missedChecks(run)
	if len(missed) == 0 {
		return ""
	}
	var said string
	if r.Check && ctx.Err() == nil {
		kinds := make([]string, 0, len(missed))
		for k := range missed {
			kinds = append(kinds, k)
		}
		var skip []string
		if e.cfg.CheckKinds != nil {
			skip = slices.DeleteFunc(slices.Clone(e.cfg.CheckKinds()), func(k string) bool { return missed[k] != "" })
		}
		members := e.proved[run.BuildNumber]
		cr, err := e.job(ctx, tools.JobSpec{Kind: "check", Dir: r.Dir, Members: members, MembersOnly: len(members) > 0, SkipKinds: skip,
			Session: r.Session, Goal: r.Goal, Env: r.Env})
		switch {
		case err != nil:
			e.log.Info("refactor: the proof's check steps did not run", "err", err)
		case cr.Cancelled():
			var labels []string
			for _, k := range kinds {
				labels = append(labels, missed[k])
			}
			slices.Sort(labels)
			said = fmt.Sprintf("; %s cancelled before it finished (build #%d)", strings.Join(slices.Compact(labels), ", "), cr.BuildNumber)
			return said
		default:
			var ran []string
			for _, k := range kinds {
				if slices.Contains(cr.Ran, k) {
					ran = append(ran, missed[k])
					delete(missed, k)
				}
			}
			slices.Sort(ran)
			ran = slices.Compact(ran)
			found := e.findingsSaid(cr)
			switch {
			case len(ran) == 0:
			case !cr.Success():
				said = fmt.Sprintf("; %s did not pass (build #%d", strings.Join(ran, ", "), cr.BuildNumber)
				if found != "" {
					said += ": " + found
				}
				said += "): " + firstLine(e.failText(ctx, cr))
			case found != "":
				said = fmt.Sprintf(", %s included (build #%d: %s)", strings.Join(ran, ", "), cr.BuildNumber, found)
			default:
				said = fmt.Sprintf(", %s included", strings.Join(ran, ", "))
			}
		}
	}
	var labels []string
	for _, label := range missed {
		if !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return said
	}
	slices.Sort(labels)
	return said + "; check steps not run: " + strings.Join(labels, ", ")
}

// findingsSaid is what jk knows of a check run's findings, by the files this refactoring wrote
// (e.wrote): those in a file it edited, with the first's place and message, and how many are in
// files it did not edit ("1 finding in a file this change edited, a.go:3 unreachable code; 2 in
// files this change did not edit"). It says nothing of when a finding came: one in a file the
// change did not edit may still be its doing (a renamed method a check reads by name). Both sides
// are compared by real path, so a workspace reached through a link still matches. "" for none.
func (e *call) findingsSaid(cr tools.Run) string {
	if len(cr.Findings) == 0 {
		return ""
	}
	edited := map[string]string{} // absolute path -> as the answer names it
	for _, u := range e.wrote {
		for _, p := range u.written() {
			edited[osfile.RealPath(filepath.Join(u.Root, filepath.FromSlash(p)))] = p
		}
	}
	var in []tools.Finding
	out := 0
	for _, f := range cr.Findings {
		if f.File == "" {
			continue
		}
		if _, ok := edited[osfile.RealPath(f.File)]; ok {
			in = append(in, f)
		} else {
			out++
		}
	}
	var parts []string
	if len(in) > 0 {
		first := in[0]
		where := "a file"
		if len(in) > 1 {
			where = "files"
		}
		parts = append(parts, fmt.Sprintf("%s in %s this change edited, %s:%d %s", count(len(in), "finding"), where,
			edited[osfile.RealPath(first.File)], first.Line, clip(first.Message, shownClip)))
	}
	if out > 0 {
		what := count(out, "finding")
		if len(in) > 0 {
			what = strconv.Itoa(out)
		}
		where := "files"
		if out == 1 {
			where = "a file"
		}
		parts = append(parts, fmt.Sprintf("%s in %s this change did not edit", what, where))
	}
	return strings.Join(parts, "; ")
}

// firstLine is s's first line.
func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(l)
}
