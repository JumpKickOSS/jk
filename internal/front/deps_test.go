package front

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/protocol"
)

type fakeDepsPipeline struct {
	asked []string
	edits []protocol.DepsEditParams
	r     protocol.DepsResult
}

func (f *fakeDepsPipeline) Deps(_ context.Context, method string, in protocol.DepsParams) (protocol.DepsResult, error) {
	f.asked = append(f.asked, method+" "+in.Package)
	return f.r, nil
}

func (f *fakeDepsPipeline) DepsEdit(_ context.Context, in protocol.DepsEditParams) (protocol.DepsEditResult, error) {
	f.edits = append(f.edits, in)
	if len(in.Add) > 0 && in.Add[0].Package == "nope" {
		return protocol.DepsEditResult{}, errors.New("no repository serves nope")
	}
	return protocol.DepsEditResult{Edits: []protocol.FileEdit{{File: "/w/jk.toml"}}, Declared: []string{"declared " + in.Member}}, nil
}

func TestMCPDepsOverThePipeline(t *testing.T) {
	ctx := context.Background()
	p := &fakeDepsPipeline{r: protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app",
		Paths: []protocol.DepPath{{Chain: []string{"maven:g:x@1", "maven:g:y@2"}, Rule: "the highest version a path asks for"}},
		Updates: []protocol.DepUpdate{
			{Package: "maven:g:pinned", Current: "1.0", Compatible: "1.2", Latest: "2.0", Direct: true, Selector: "1.0", Scope: "main"},
			{Package: "maven:g:range", Current: "1.0", Compatible: "1.2", Direct: true, Selector: "[1,2)"},
			{Package: "maven:g:transitive", Current: "1.0", Latest: "3.0"},
		},
		Tree: []protocol.DepNode{{Package: "maven:g:x", Version: "1", Scope: "main", Deps: []protocol.DepNode{{Package: "maven:g:y", Version: "2"}}}},
	}}}}
	d := mcpDeps{p}

	// Names reach the pack as spelled, the version split off after the last '@'.
	if _, err := d.Edit(ctx, tools.DepsEdit{Dir: "/w", Action: "add", Packages: []string{"g:a@1.0", "@scope/pkg@2", "bare"}, Scope: "test"}); err != nil {
		t.Fatal(err)
	}
	add := p.edits[0].Add
	if add[0] != (protocol.DepChange{Package: "g:a", Version: "1.0", Scope: "test"}) || add[1].Package != "@scope/pkg" || add[1].Version != "2" || add[2].Package != "bare" {
		t.Errorf("add %+v", add)
	}
	if res, _ := d.Edit(ctx, tools.DepsEdit{Dir: "/w", Action: "add", Packages: []string{"nope"}}); res.Error == "" || res.Changed {
		t.Errorf("a refusal: %+v", res)
	}
	if res, _ := d.Edit(ctx, tools.DepsEdit{Dir: "/w", Action: "remove", Packages: []string{"g:a"}, Preview: true}); !res.Changed || !p.edits[2].DryRun || p.edits[2].Remove[0] != "g:a" {
		t.Errorf("remove preview: %+v %+v", res, p.edits[2])
	}

	why, _ := d.Why(ctx, "/w", "y")
	if why != "app: maven:g:x@1 → maven:g:y@2 (the highest version a path asks for)" {
		t.Errorf("why %q", why)
	}

	out, _ := d.Outdated(ctx, "/w", false)
	if rows := out["rows"].([]map[string]any); len(rows) != 3 || out["checked"] != 3 {
		t.Errorf("outdated %+v", out)
	}

	// Only an exact direct pin moves in the manifest; with major, to the latest.
	plan, _ := d.Update(ctx, tools.DepsUpdate{Dir: "/w", Preview: true})
	last := p.edits[len(p.edits)-1]
	if !slices.Equal(plan.Moved, []string{"maven:g:pinned"}) || !last.DryRun || last.Add[0].Version != "1.2" || len(last.Add) != 1 {
		t.Errorf("update %+v, edit %+v", plan, last)
	}
	if _, _ = d.Update(ctx, tools.DepsUpdate{Dir: "/w", Major: true, Packages: []string{"g:pinned"}}); p.edits[len(p.edits)-1].Add[0].Version != "2.0" {
		t.Errorf("update major: %+v", p.edits[len(p.edits)-1])
	}

	direct, _ := d.Tree(ctx, "/w", nil, false)
	all, _ := d.Tree(ctx, "/w", nil, true)
	if strings.Join(direct, "|") != "app:|  maven:g:x 1 [main]" || strings.Join(all, "|") != "app:|  maven:g:x 1 [main]|    maven:g:y 2" {
		t.Errorf("tree %q / %q", direct, all)
	}
}

func TestMCPJobSpecsAsTheCLISendsThem(t *testing.T) {
	// tests=["C#m"] is jk test -S C#m: a container and a case, not a container named "C#m".
	sel := testSelection(tools.JobSpec{Tests: []string{"ShopTest#buys", "ShopTest", "CartTest"}, IncludeTags: []string{"fast"}})
	if !slices.Equal(sel.Containers, []string{"ShopTest", "CartTest"}) || !slices.Equal(sel.Cases, []string{"buys"}) || sel.IncludeTags[0] != "fast" {
		t.Errorf("selection %+v", sel)
	}
	if testSelection(tools.JobSpec{}) != nil {
		t.Error("no selection must be nil: the default suite")
	}
	// What this jkd would ignore is refused, not dropped.
	if err := unservedJobFields(tools.JobSpec{Kind: "test", Affected: true}); err == nil {
		t.Error("affected must be refused")
	}
	if err := unservedJobFields(tools.JobSpec{Kind: "build", Check: true}); err == nil {
		t.Error("check outside format must be refused")
	}
	if err := unservedJobFields(tools.JobSpec{Kind: "format", Check: true}); err != nil {
		t.Error(err)
	}
}

// build(kind=publish) never starts a publish: only the publish tool does, a dry run unless it
// says upload (an agent's build call must not send a release).
func TestMCPBuildKindPublishIsRefused(t *testing.T) {
	m := &mcpBackends{}
	if slices.Contains(m.JobKinds(), "publish") {
		t.Errorf("build's kinds %v name publish", m.JobKinds())
	}
	_, err := m.Submit(context.Background(), tools.JobSpec{Kind: "publish", Dir: t.TempDir()})
	var inv *tools.InvalidError
	if !errors.As(err, &inv) || !strings.Contains(inv.Msg, "publish tool") {
		t.Errorf("kind=publish without the publish tool: %v", err)
	}
	if !m.Publishes() {
		t.Errorf("the pipeline plans publish, so the publish tool is served")
	}
}

// A job an MCP call starts runs in the environment its client sent (jk mcp: the agent's), less
// the signing passphrase (a publish an agent starts signs nothing); none sent is jkd's minimal one.
func TestAgentEnv(t *testing.T) {
	for _, tc := range []struct {
		name    string
		in, out map[string]string
	}{
		{"none sent", nil, nil},
		{"the agent's", map[string]string{"GOMODCACHE": "/m", "PATH": "/bin"}, map[string]string{"GOMODCACHE": "/m", "PATH": "/bin"}},
		{"never the passphrase", map[string]string{"PATH": "/bin", "JK_GPG_PASSPHRASE": "p", "jk_gpg_passphrase": "q"}, map[string]string{"PATH": "/bin"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentEnv(tc.in); !maps.Equal(got, tc.out) || (got == nil) != (tc.out == nil) {
				t.Errorf("agentEnv %v = %v, want %v", tc.in, got, tc.out)
			}
		})
	}
}
