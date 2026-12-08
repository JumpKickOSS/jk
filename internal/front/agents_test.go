package front

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/pipeline"
)

// packsOnly is a pipeline that knows the workspace's member packs and nothing a pack host says.
type packsOnly struct {
	root  string
	packs []string
	err   error
	dirs  map[string]string // pack -> agents directory
	asked int
}

func (p *packsOnly) Root(string) (string, error)   { return p.root, p.err }
func (p *packsOnly) Journal() *journal.Journal     { return nil }
func (p *packsOnly) ToolchainKinds() []string      { return nil }
func (p *packsOnly) PackAgents() map[string]string { return p.dirs }
func (p *packsOnly) Toolchains(context.Context, string, bool) ([]pipeline.ToolchainRow, error) {
	return nil, nil
}
func (p *packsOnly) MemberPacks(string) (string, []string, error) {
	p.asked++
	return p.root, p.packs, p.err
}

// The AGENTS.md refresh after a build takes the members' packs from the workspace alone: the front
// here has no daemon, so a refresh that asked for project/info (a pack host's reading of a member,
// JK-XHNTM) would panic. It writes the packs' lines the workspace uses, and leaves a file without
// jk's markers, or a workspace that does not load, alone.
func TestAgentsRefreshAsksNoPackHost(t *testing.T) {
	sections := t.TempDir()
	for pk, text := range map[string]string{"alpha": "- alpha's line", "beta": "- beta's line"} {
		if err := os.MkdirAll(filepath.Join(sections, pk), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sections, pk, "section.md"), []byte(text+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	marked := "# notes\n\n" + agents.Begin + "\n" + agents.End + "\n"
	for _, tc := range []struct {
		name      string
		file      string
		packs     []string
		err       error
		want, not []string
	}{
		{name: "one pack", file: marked, packs: []string{"alpha"}, want: []string{"## JumpKick", "alpha's line"}, not: []string{"beta's line"}},
		{name: "both packs", file: marked, packs: []string{"beta", "alpha"}, want: []string{"alpha's line", "beta's line"}},
		{name: "no markers", file: "# notes\n", packs: []string{"alpha"}, not: []string{"## JumpKick"}},
		{name: "a workspace that does not load", file: marked, packs: []string{"alpha"}, err: errors.New("bad jk.toml"), not: []string{"## JumpKick"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			guide := filepath.Join(root, agents.GuideFile)
			if err := os.WriteFile(guide, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			pl := &packsOnly{root: root, packs: tc.packs, err: tc.err,
				dirs: map[string]string{"alpha": filepath.Join(sections, "alpha"), "beta": filepath.Join(sections, "beta")}}
			f := &Front{cfg: Config{Pipeline: pl}, log: slog.New(slog.DiscardHandler)}
			f.agents = &agentsService{f: f}
			f.agents.set = tools.New(f.mcpBackends())
			f.agents.refresh(filepath.Join(root, "sub"))
			if pl.asked != 1 {
				t.Errorf("the workspace's packs were asked %d times, want 1", pl.asked)
			}
			b, _ := os.ReadFile(guide)
			for _, w := range tc.want {
				if !strings.Contains(string(b), w) {
					t.Errorf("AGENTS.md lacks %q:\n%s", w, b)
				}
			}
			for _, w := range tc.not {
				if strings.Contains(string(b), w) {
					t.Errorf("AGENTS.md has %q:\n%s", w, b)
				}
			}
		})
	}
}
