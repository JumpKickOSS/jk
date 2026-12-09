package front

import (
	"bytes"
	"context"
	"encoding/json"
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
		results   string // what the log lines that end two refreshes in a row say
	}{
		{name: "one pack", file: marked, packs: []string{"alpha"}, want: []string{"## JumpKick", "alpha's line"}, not: []string{"beta's line"}, results: "updated unchanged"},
		{name: "both packs", file: marked, packs: []string{"beta", "alpha"}, want: []string{"alpha's line", "beta's line"}, results: "updated unchanged"},
		{name: "no markers", file: "# notes\n", packs: []string{"alpha"}, not: []string{"## JumpKick"}, results: "no section no section"},
		{name: "a workspace that does not load", file: marked, packs: []string{"alpha"}, err: errors.New("bad jk.toml"), not: []string{"## JumpKick"}, results: "no workspace no workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			guide := filepath.Join(root, agents.GuideFile)
			if err := os.WriteFile(guide, []byte(tc.file), 0o644); err != nil {
				t.Fatal(err)
			}
			pl := &packsOnly{root: root, packs: tc.packs, err: tc.err,
				dirs: map[string]string{"alpha": filepath.Join(sections, "alpha"), "beta": filepath.Join(sections, "beta")}}
			var logged bytes.Buffer
			f := &Front{cfg: Config{Pipeline: pl}, log: slog.New(slog.NewJSONHandler(&logged, nil))}
			f.agents = &agentsService{f: f}
			f.agents.set = tools.New(f.mcpBackends())
			f.agents.refresh(7, filepath.Join(root, "sub"))
			if pl.asked != 1 {
				t.Errorf("the workspace's packs were asked %d times, want 1", pl.asked)
			}
			b, _ := os.ReadFile(guide)
			f.agents.refresh(8, filepath.Join(root, "sub"))
			// Each refresh ends with one line naming its job and what it did, so a reader can tell
			// it is over.
			var results []string
			for i, l := range strings.Split(strings.TrimSpace(logged.String()), "\n") {
				var line struct {
					Msg, Result string
					Job         int64
				}
				if err := json.Unmarshal([]byte(l), &line); err != nil || line.Msg != RefreshEnded || line.Job != int64(7+i) {
					t.Errorf("log line %d: %s", i, l)
				}
				results = append(results, line.Result)
			}
			if got := strings.Join(results, " "); got != tc.results {
				t.Errorf("refreshes ended %q, want %q", got, tc.results)
			}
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
