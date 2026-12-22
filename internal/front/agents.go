package front

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// packAgents is the pipeline's packs' agents directories (internal/pipeline PackAgents).
type packAgents interface {
	PackAgents() map[string]string
}

// memberPacks is the workspace root holding a directory and the packs its members build with,
// from the workspace alone (internal/pipeline MemberPacks): the texts need no pack's reading of a
// member, so writing them starts no pack host.
type memberPacks interface {
	MemberPacks(dir string) (string, []string, error)
}

// agentsService answers agents/setup and agents/skill, and refreshes AGENTS.md after a build: the
// texts name what the MCP tool set serves, and each pack the workspace builds with adds its part.
type agentsService struct {
	f   *Front
	set *tools.Set
	mu  sync.Mutex // the record (agents.RecordFile in the jk home)
}

var _ daemon.AgentsService = (*agentsService)(nil)

// loaded is every loaded pack's agents part, by pack name, sorted; a directory that does not
// read is logged and skipped.
func (a *agentsService) loaded() []agents.Pack {
	pa, ok := a.f.cfg.Pipeline.(packAgents)
	if a.f.cfg.Pipeline == nil || !ok {
		return nil
	}
	dirs := pa.PackAgents()
	names := make([]string, 0, len(dirs))
	for n := range dirs {
		names = append(names, n)
	}
	slices.Sort(names)
	var out []agents.Pack
	for _, n := range names {
		p, err := agents.LoadPack(n, dirs[n])
		if err != nil {
			a.f.log.Warn("pack agents directory", "pack", n, "err", err)
			continue
		}
		out = append(out, p)
	}
	return out
}

// pages is the loaded packs' skill pages, for the skill's topics.
func packPages(packs []agents.Pack) []tools.PackPage {
	var out []tools.PackPage
	for _, p := range packs {
		topics := make([]string, 0, len(p.Topics))
		for t := range p.Topics {
			topics = append(topics, t)
		}
		slices.Sort(topics)
		for _, t := range topics {
			out = append(out, tools.PackPage{Pack: p.Name, Topic: t, Text: p.Topics[t]})
		}
	}
	return out
}

// root is the workspace root dir is in, else dir itself; and the packs its members build with.
func (a *agentsService) root(dir string) (string, []string) {
	if mp, ok := a.f.cfg.Pipeline.(memberPacks); ok && a.f.cfg.Pipeline != nil {
		if r, used, err := mp.MemberPacks(dir); err == nil && r != "" {
			return r, used
		}
	}
	return dir, nil
}

// caps is what the tool set serves an agent in a workspace whose members build with the packs
// used: signature only where one of them declares jkd changes its functions' parameters.
func (a *agentsService) caps(used []string) agents.Caps {
	rename := a.set.Tool("rename") != nil
	return agents.Caps{Rename: rename, Signature: rename && a.set.Tool("signature") != nil && a.f.signatures(used)}
}

// signatureRules is a pipeline that says which packs' functions the signature refactoring changes.
type signatureRules interface {
	Signatures(pack string) bool
}

// signatures reports whether one of the packs used declares that jkd changes its functions'
// parameters.
func (f *Front) signatures(used []string) bool {
	sr, ok := f.cfg.Pipeline.(signatureRules)
	if f.cfg.Pipeline == nil || !ok {
		return false
	}
	return slices.ContainsFunc(used, sr.Signatures)
}

// signaturesAt is signatures for the workspace holding dir.
func (f *Front) signaturesAt(dir string) bool {
	mp, ok := f.cfg.Pipeline.(memberPacks)
	if f.cfg.Pipeline == nil || !ok {
		return false
	}
	_, used, err := mp.MemberPacks(dir)
	return err == nil && f.signatures(used)
}

// workspacePacks is the loaded packs' parts for the packs the workspace uses.
func (a *agentsService) workspacePacks(used []string) []agents.Pack {
	return slices.DeleteFunc(a.loaded(), func(p agents.Pack) bool { return !slices.Contains(used, p.Name) })
}

func (a *agentsService) AgentsSetup(ctx context.Context, p protocol.AgentsSetupParams) (protocol.AgentsSetupResult, error) {
	mode := agents.Mode(p.Mode)
	if mode == "" {
		mode = agents.Detect
	}
	if mode != agents.Detect && mode != agents.All && mode != agents.None {
		return protocol.AgentsSetupResult{}, tools.Invalid("mode is detect, all or none")
	}
	root, used := "", []string(nil)
	if p.Global {
		if p.Home == "" || !filepath.IsAbs(p.Home) {
			return protocol.AgentsSetupResult{}, tools.Invalid("global needs the home directory (an absolute path)")
		}
		root = filepath.Clean(p.Home)
	} else {
		root, used = a.root(p.Dir)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, recErr := a.record()
	version := "" // a front without its daemon (a test's) names no version
	if a.f.cfg.Daemon != nil {
		version = a.f.cfg.Daemon.Version()
	}
	if why := a.newerWiring(root, p.Global, p.Remove, rec, version); why != "" {
		return protocol.AgentsSetupResult{}, formRefusal(why)
	}
	var r agents.Result
	var err error
	switch {
	case p.Remove && p.Global:
		r, err = agents.RemoveGlobal(root, rec.Global[root].Dirs...)
		if err == nil && r.Whole() {
			rec.Forget(true, root)
		}
	case p.Remove:
		// The record keeps the directories until the removal is whole: the next -R takes them out.
		r, err = agents.Remove(root, a.caps(used), a.workspacePacks(used), rec.Projects[root].Dirs...)
		if err == nil && r.Whole() {
			rec.Forget(false, root)
		}
	case p.Global:
		r, err = agents.InstallGlobal(root, agents.GlobalOptions{Mode: mode, Present: p.Present})
		rec.Note(true, root, mode, r.Dirs)
	default:
		r, err = agents.Install(root, agents.Options{Mode: mode, Present: p.Present, Caps: a.caps(used), Packs: a.workspacePacks(used), Group: workspace.DeclaresGroup(root)})
		rec.Note(false, root, mode, r.Dirs)
	}
	var left interface{ LeftByForm() }
	if errors.As(err, &left) {
		return protocol.AgentsSetupResult{}, formRefusal(err.Error())
	}
	if recErr == nil && (err == nil || !p.Remove) {
		// A setup's record is written even when it stopped, for the directories it made (a -R
		// takes them out); its form rises only by a whole -g.
		rec.Form = recordForm(rec, err == nil && p.Global && !p.Remove && r.Whole())
		if e := a.saveRecord(rec); e != nil {
			a.f.log.Warn("agents record", "err", e)
		}
	}
	out := protocol.AgentsSetupResult{Root: root, Wired: r.Wired, Notes: r.Notes}
	if p.Remove && !r.Whole() {
		out.Notes, out.Warnings = removalWarnings(r.Notes, r.Failures())
	}
	for _, c := range append(slices.Clone(r.Changes), r.Retired...) {
		out.Changes = append(out.Changes, protocol.AgentsFileChange{File: c.File, Change: string(c.Change)})
	}
	return out, err
}

// removalWarnings splits a removal's notes: what it could not do is a warning, each ending with the
// remedy that finishes it (a build does not take jk's section out; jk agents -R again does).
func removalWarnings(notes, failed []string) (rest, warnings []string) {
	const again = "then run jk agents -R again"
	for _, n := range notes {
		if !slices.Contains(failed, n) {
			rest = append(rest, n)
			continue
		}
		if !strings.HasSuffix(n, again) {
			n = strings.TrimSuffix(n, "; edit it by hand") + "; edit it by hand, " + again
		}
		warnings = append(warnings, n)
	}
	return rest, warnings
}

// recordForm is the form a write of the home's record carries, the user-level wiring's: it only
// rises, so a newer jk's stays and an older jk keeps refusing -g over it (Y2); and it rises to this
// jk's only where that wiring is this jk's whole: wholeHome, a -g of this jk that wrote every file
// it was asked to, or no home wiring recorded at all. A -g that left a file keeps the older form,
// and the next daemon start tries again (homeForm).
func recordForm(rec agents.Record, wholeHome bool) int {
	switch {
	case rec.Form >= release.Form:
		return rec.Form
	case wholeHome || len(rec.Global) == 0:
		return release.Form
	}
	return rec.Form
}

// newerWiring is why jk agents may not write root's wiring, "": a newer jk wrote what is there (an
// AGENTS.md marker or a lock of a form newer than this jk's; for the home's user-level wiring, the
// record's form), and an older jk never writes over a newer form (docs/design/project-form.md).
// Taking it out (-R) is refused too: this jk knows only the files its own form wrote, and would
// leave the rest. The refusal names the call that updates jk first, wherever it was run from.
func (a *agentsService) newerWiring(root string, global, remove bool, rec agents.Record, version string) string {
	flag := ""
	if remove {
		flag = " -R"
	}
	if global {
		if rec.Form > release.Form {
			return release.AgentsNewerRefusal(filepath.Join(a.f.cfg.Home, agents.RecordFile), rec.Form, version, "", "jk agents -g"+flag)
		}
		return ""
	}
	if form, wired := agents.ReadGuideForm(root); wired && form > release.Form {
		return release.AgentsNewerRefusal(agents.GuideFile, form, version, root, "jk agents"+flag)
	}
	if form, ok, _ := workspace.ReadForm(filepath.Join(root, workspace.LockName)); ok && form > release.Form {
		return release.AgentsNewerRefusal(workspace.LockName, form, version, root, "jk agents"+flag)
	}
	return ""
}

// record is the jk home's record of wired roots (empty without a home, or when it does not read,
// which is logged; such a record is not written back).
func (a *agentsService) record() (agents.Record, error) {
	if a.f.cfg.Home == "" {
		return agents.Record{}, os.ErrNotExist
	}
	r, err := agents.LoadRecord(filepath.Join(a.f.cfg.Home, agents.RecordFile))
	if err != nil {
		a.f.log.Warn("agents record", "err", err)
	}
	return r, err
}

// homeForm moves the home's user-level wiring to this jk's form, once: a record of an older form
// has each recorded home's wiring re-applied (jk agents -g, in its mode, the agents present being
// those with a directory under that home) and is stamped. A record of a newer form is an older
// jkd's to leave alone. Nothing is printed: no tracked file changes (docs/design/project-form.md).
// The record is stamped only when every home's wiring was written whole; one left keeps the
// older form, and the next start tries again.
func (a *agentsService) homeForm() {
	if a.f.cfg.Home == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	path := filepath.Join(a.f.cfg.Home, agents.RecordFile)
	if _, err := os.Stat(path); err != nil {
		return
	}
	rec, err := a.record()
	if err != nil || rec.Form >= release.Form {
		return
	}
	whole := true
	for _, home := range slices.Sorted(maps.Keys(rec.Global)) {
		w := rec.Global[home]
		if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
			continue
		}
		r, err := agents.InstallGlobal(home, agents.GlobalOptions{Mode: w.Mode, Present: agents.PresentAt(home)})
		rec.Note(true, home, w.Mode, r.Dirs)
		if err != nil || !r.Whole() {
			whole = false
			a.f.log.Warn("agents home form", "home", home, "err", err, "notes", r.Notes)
			continue
		}
		a.f.log.Info("agents home form", "home", home, "changes", len(r.Changes))
	}
	if whole {
		rec.Form = release.Form
	}
	if err := a.saveRecord(rec); err != nil {
		a.f.log.Warn("agents record", "err", err)
	}
}

// rewire is pipeline.Rewire: root's wiring regenerated in this jk's form (agents.Regenerate), only
// what is jk's already, what it took out of the files it no longer writes, and the facts of what it
// left. It does not hold the record's lock: a root
// whose regeneration waits for another jk's (agents.LockRegeneration) stalls no other root and no
// jk agents.
func (a *agentsService) rewire(_ context.Context, dir string) (pipeline.Rewired, error) {
	root, used := a.root(dir)
	r, err := agents.Regenerate(root, a.caps(used), a.workspacePacks(used))
	out := pipeline.Rewired{Retired: r.Retired, Left: r.Left, Facts: r.Facts}
	for _, f := range r.Wrote {
		out.Wrote = append(out.Wrote, protocol.FileWrite{Path: f.File, Before: f.Before, After: f.After})
	}
	for _, c := range r.Changes {
		out.Files = append(out.Files, c.File)
	}
	return out, err
}

// formRefusal is jk agents' refusal of a wiring of a form it does not write over: the same error
// code (release.FormCode) and exit as every refusal over a project's form, wherever it is said.
func formRefusal(why string) error {
	return rpc.Errorf(rpc.CodeInvalidParams, "%s", why).WithData(map[string]string{"code": release.FormCode})
}

func (a *agentsService) saveRecord(r agents.Record) error {
	return r.Save(filepath.Join(a.f.cfg.Home, agents.RecordFile))
}

func (a *agentsService) AgentsSkill(_ context.Context, p protocol.AgentsSkillParams) (protocol.AgentsSkillResult, error) {
	out := protocol.AgentsSkillResult{Topics: a.set.SkillTopics()}
	if strings.TrimSpace(p.Topic) == "" {
		out.Text = a.set.SkillPage("")
		return out, nil
	}
	out.Text = a.set.SkillPage(strings.TrimSpace(p.Topic))
	return out, nil
}

// formFrozen is a pipeline that says why a job of a client environment may not write the
// project's files by itself (internal/pipeline FormFrozen: CI, the off switch), "" when it may.
type formFrozen interface {
	FormFrozen(env map[string]string) string
}

// refresh rewrites jk's section of the workspace's AGENTS.md after a build job, where the file
// has one (as the earlier client did after every build), so it follows the tools and packs. The
// packs come from the workspace itself: no pack host is asked. It is an implicit write, so where
// the job's environment freezes the project (CI, the off switch: env, the job's client's), or at a
// release's checkout, it writes nothing. It ends with one line in jkd's log, whatever it did (RefreshEnded), so a reader
// can tell the refresh after a job is over.
func (a *agentsService) refresh(job int64, dir string, env map[string]string) {
	mp, ok := a.f.cfg.Pipeline.(memberPacks)
	if !ok || a.f.cfg.Pipeline == nil {
		return
	}
	if ff, ok := a.f.cfg.Pipeline.(formFrozen); ok {
		if why := ff.FormFrozen(env); why != "" {
			a.f.log.Info(RefreshEnded, "job", job, "dir", dir, "result", "frozen: "+why)
			return
		}
	}
	a.mu.Lock() // one writer at a time of a section of this form: the refresh, jk agents
	result, root := a.refreshGuide(mp, dir)
	a.mu.Unlock()
	a.f.log.Info(RefreshEnded, "job", job, "dir", dir, "root", root, "result", result)
}

// RefreshEnded is the message of the jkd log line that ends the AGENTS.md refresh after a build
// job; its result is updated, unchanged, no section, no workspace, a release's checkout or an error's text.
const RefreshEnded = "AGENTS.md refresh ended"

// atRelease is a pipeline that knows a release's checkout, whose tree stays as its tag has it.
type atRelease interface {
	AtRelease(ctx context.Context, dir string) bool
}

func (a *agentsService) refreshGuide(mp memberPacks, dir string) (result, root string) {
	// A workspace that does not load (the build just refused it) is not written into: the section
	// would be written for packs the workspace does not name.
	root, used, err := mp.MemberPacks(dir)
	if err != nil || root == "" {
		return "no workspace", root
	}
	b, err := os.ReadFile(filepath.Join(root, agents.GuideFile))
	if err != nil || !strings.Contains(string(b), agents.BeginPrefix) {
		return "no section", root
	}
	if r, ok := mp.(atRelease); ok && r.AtRelease(context.Background(), dir) {
		return "a release's checkout", root
	}
	c, err := agents.RefreshGuide(root, agents.Section(a.caps(used), a.workspacePacks(used)))
	if err != nil {
		return err.Error(), root
	}
	return string(c), root
}

// AgentsVerdict is daemon.AgentsService: the verdict the build tool answers for a settled job,
// with its stale-anchor lines, the calls it names as jk's command line. It opens no MCP session,
// so a workspace's graph is not made active by a shell's build.
func (a *agentsService) AgentsVerdict(ctx context.Context, p protocol.AgentsVerdictParams) (protocol.AgentsVerdictResult, error) {
	m := &mcpBackends{f: a.f}
	r, ok, err := m.FindJob(ctx, p.Job)
	if err != nil || !ok {
		return protocol.AgentsVerdictResult{}, err
	}
	text, err := m.Verdict(callform.With(ctx, callform.CLI), r)
	return protocol.AgentsVerdictResult{Text: text}, err
}
