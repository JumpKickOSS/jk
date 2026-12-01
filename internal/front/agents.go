package front

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

// packAgents is the pipeline's packs' agents directories (internal/pipeline PackAgents).
type packAgents interface {
	PackAgents() map[string]string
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
func (a *agentsService) root(ctx context.Context, dir string) (string, []string) {
	root := dir
	if a.f.cfg.Pipeline != nil {
		if r, err := a.f.cfg.Pipeline.Root(dir); err == nil && r != "" {
			root = r
		}
	}
	var used []string
	if card, err := (&mcpBackends{f: a.f}).Card(ctx, root); err == nil {
		for _, m := range card.Members {
			for _, p := range m.Packs {
				if !slices.Contains(used, p) {
					used = append(used, p)
				}
			}
		}
	}
	return root, used
}

// caps is what the tool set serves an agent.
func (a *agentsService) caps() agents.Caps {
	return agents.Caps{Deps: a.set.Tool("deps") != nil, Rename: a.set.Tool("rename") != nil}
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
		root, used = a.root(ctx, p.Dir)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, recErr := a.record()
	var r agents.Result
	var err error
	switch {
	case p.Remove && p.Global:
		r, err = agents.RemoveGlobal(root, rec.Forget(true, root).Dirs...)
	case p.Remove:
		r, err = agents.Remove(root, a.caps(), a.workspacePacks(used), rec.Forget(false, root).Dirs...)
	case p.Global:
		r, err = agents.InstallGlobal(root, agents.GlobalOptions{Mode: mode, Present: p.Present})
		rec.Note(true, root, mode, r.Dirs)
	default:
		r, err = agents.Install(root, agents.Options{Mode: mode, Present: p.Present, Caps: a.caps(), Packs: a.workspacePacks(used)})
		rec.Note(false, root, mode, r.Dirs)
	}
	if recErr == nil && err == nil {
		if e := a.saveRecord(rec); e != nil {
			a.f.log.Warn("agents record", "err", e)
		}
	}
	out := protocol.AgentsSetupResult{Root: root, Wired: r.Wired, Notes: r.Notes}
	for _, c := range r.Changes {
		out.Changes = append(out.Changes, protocol.AgentsFileChange{File: c.File, Change: string(c.Change)})
	}
	return out, err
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

// refresh rewrites jk's section of the workspace's AGENTS.md after a build, where the file has
// one (as the earlier client did after every build), so it follows the tools and packs.
func (a *agentsService) refresh(dir string) {
	root := dir
	if a.f.cfg.Pipeline != nil {
		if r, err := a.f.cfg.Pipeline.Root(dir); err == nil && r != "" {
			root = r
		}
	}
	b, err := os.ReadFile(filepath.Join(root, agents.GuideFile))
	if err != nil || !strings.Contains(string(b), agents.Begin) {
		return
	}
	// A workspace that does not load (one written for jk 0.60 and earlier, which the build just
	// refused) is not written into: jk migrate refuses a dirty tree, and the section would be
	// written for packs the workspace does not name yet.
	card, err := (&mcpBackends{f: a.f}).Card(context.Background(), root)
	if err != nil {
		return
	}
	var used []string
	for _, m := range card.Members {
		for _, p := range m.Packs {
			if !slices.Contains(used, p) {
				used = append(used, p)
			}
		}
	}
	c, err := agents.RefreshGuide(root, agents.Section(a.caps(), a.workspacePacks(used)))
	if err == nil && c == agents.Updated {
		a.f.log.Info("updated JumpKick's section of AGENTS.md", "root", root)
	}
}
