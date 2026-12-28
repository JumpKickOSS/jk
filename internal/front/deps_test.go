package front

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp"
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
	var changed []string
	var members []protocol.MemberDeclared
	for _, m := range in.Members {
		for _, a := range m.Add {
			changed = append(changed, a.Package)
		}
		members = append(members, protocol.MemberDeclared{Member: m.Member, Declared: []string{"declared"}})
	}
	return protocol.DepsEditResult{Changed: changed, Members: members, Edits: []protocol.FileEdit{{File: "/w/jk.toml"}}, Declared: []string{"declared " + in.Member}, Relock: []string{"app", "web"}}, nil
}

func TestMCPDepsOverThePipeline(t *testing.T) {
	ctx := context.Background()
	p := &fakeDepsPipeline{r: protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app",
		Paths: []protocol.DepPath{{Chain: []string{"maven:g:x@1", "maven:g:y@2"}, Rule: "the highest version a path asks for"}},
		Updates: []protocol.DepUpdate{
			{Package: "maven:g:pinned", Current: "1.0", Compatible: "1.2", Latest: "2.0", Direct: true, Selector: "1.0", Scope: "main"},
			{Package: "maven:g:range", Current: "1.0", Compatible: "1.2", Direct: true, Selector: "[1,2)"},
			{Package: "maven:g:transitive", Current: "1.0", Latest: "3.0"},
			{Package: "maven:g:pinned", Current: "0.9", Latest: "2.0", Scope: "processor"},
		},
		Tree: []protocol.DepNode{{Package: "maven:g:x", Version: "1", Scope: "main", Deps: []protocol.DepNode{{Package: "maven:g:y", Version: "2"}}}},
	}}}}
	d := mcpDeps{p}

	// Names reach the pack as spelled, the version split off after the last '@'.
	if res, err := d.Edit(ctx, tools.DepsEdit{Dir: "/w", Action: "add", Packages: []string{"g:a@1.0", "@scope/pkg@2", "bare"}, Scope: "test"}); err != nil || len(res.Relock) != 2 {
		t.Fatal(res, err)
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
	if rows := out["rows"].([]map[string]any); len(rows) != 4 || out["checked"] != 4 || rows[0]["scope"] != "main" || rows[3]["scope"] != "processor" {
		t.Errorf("outdated %+v", out)
	}

	// Only an exact direct pin moves in the manifest; with major, to the latest.
	plan, _ := d.Update(ctx, tools.DepsUpdate{Dir: "/w", Preview: true})
	if len(plan.Relock) != 2 {
		t.Errorf("the relock names %v", plan.Relock)
	}
	last := p.edits[len(p.edits)-1]
	if !slices.Equal(plan.Moved, []string{"maven:g:pinned"}) || !last.DryRun || !last.Update || len(last.Members) != 1 || len(last.Members[0].Add) != 1 || last.Members[0].Add[0].Version != "1.2" || !slices.Equal(plan.Notes, []string{"app: declared"}) {
		t.Errorf("update %+v, edit %+v", plan, last)
	}
	if _, _ = d.Update(ctx, tools.DepsUpdate{Dir: "/w", Major: true, Packages: []string{"g:pinned"}}); p.edits[len(p.edits)-1].Members[0].Add[0].Version != "2.0" {
		t.Errorf("update major: %+v", p.edits[len(p.edits)-1])
	}

	direct, _ := d.Tree(ctx, "/w", nil, false)
	all, _ := d.Tree(ctx, "/w", nil, true)
	if strings.Join(direct, "|") != "app:|  maven:g:x 1 [main]" || strings.Join(all, "|") != "app:|  maven:g:x 1 [main]|    maven:g:y 2" {
		t.Errorf("tree %q / %q", direct, all)
	}
}

// A lock that was not read is said with every answer, ahead of what a tool may cut, and does not hide
// that there is no answer; a pack that refused the question does.
func TestMCPDepsSayTheLockWasNotRead(t *testing.T) {
	ctx := context.Background()
	unread := protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:lock", Message: "jk resolved without it"}
	refused := protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "core:unsupported", Message: "no answer"}
	members := []protocol.MemberDeps{{Member: "app", Paths: []protocol.DepPath{{Chain: []string{"x"}}}, Tree: []protocol.DepNode{{Package: "x"}}}}
	for _, c := range []struct {
		name      string
		r         protocol.DepsResult
		why, tree string
	}{
		{"rows", protocol.DepsResult{Members: members, Diagnostics: []protocol.Diagnostic{unread}},
			"warning: jk resolved without it\napp: x", "warning: jk resolved without it\napp:\n  x"},
		{"no row", protocol.DepsResult{Diagnostics: []protocol.Diagnostic{unread}},
			"warning: jk resolved without it\nno member depends on y", "warning: jk resolved without it"},
		{"refused", protocol.DepsResult{Diagnostics: []protocol.Diagnostic{refused}}, "warning: no answer", "warning: no answer"},
	} {
		d := mcpDeps{&fakeDepsPipeline{r: c.r}}
		if why, _ := d.Why(ctx, "/w", "y"); why != c.why {
			t.Errorf("%s: why %q", c.name, why)
		}
		if tree, _ := d.Tree(ctx, "/w", nil, false); strings.Join(tree, "\n") != c.tree {
			t.Errorf("%s: tree %q", c.name, tree)
		}
		if out, _ := d.Outdated(ctx, "/w", false); out["problems"] == nil {
			t.Errorf("%s: outdated %v", c.name, out)
		}
	}
}

// envPipeline records the environment every request that is no job is sent with.
type envPipeline struct {
	lifecyclePipeline
	got map[string]map[string]string
}

func (p envPipeline) Deps(_ context.Context, method string, in protocol.DepsParams) (protocol.DepsResult, error) {
	p.got[method] = in.Env
	return protocol.DepsResult{}, nil
}

func (p envPipeline) DepsEdit(_ context.Context, in protocol.DepsEditParams) (protocol.DepsEditResult, error) {
	p.got["deps/edit"] = in.Env
	return protocol.DepsEditResult{}, nil
}

func (p envPipeline) IdeModel(_ context.Context, in protocol.IdeModelParams) (protocol.IdeModelResult, error) {
	p.got["ide/model"] = in.Env
	return protocol.IdeModelResult{}, errors.New("no model")
}

func (p envPipeline) ProjectExport(_ context.Context, in protocol.ExportParams) (protocol.ExportResult, error) {
	p.got["project/export"] = in.Env
	return protocol.ExportResult{}, nil
}

func (p envPipeline) ProjectTemplates(_ context.Context, in protocol.TemplatesParams) (protocol.TemplatesResult, error) {
	p.got["project/templates"] = in.Env
	return protocol.TemplatesResult{}, nil
}

func (p envPipeline) ProjectNew(_ context.Context, in protocol.NewProjectParams) (protocol.NewProjectResult, error) {
	p.got["project/new"] = in.Env
	return protocol.NewProjectResult{}, errors.New("not made")
}

func (p envPipeline) ProjectImport(_ context.Context, in protocol.ImportParams) (protocol.ImportResult, error) {
	p.got["project/import"] = in.Env
	return protocol.ImportResult{}, nil
}

func (p envPipeline) Serves(string) bool { return true }

// An MCP call's deps, ide, new, import and export carry the environment its client sent, as the
// command line's do; what is asked over HTTP carries none, whatever its params say.
func TestRequestsCarryTheCallsEnvironment(t *testing.T) {
	want := map[string]string{"CI": "true", "JK_RELEASES_URL": "http://mirror.test"}
	ctx := mcp.WithEnv(context.Background(), want)
	p := envPipeline{got: map[string]map[string]string{}}
	d, l := mcpDeps{p}, mcpLifecycle{p: p}
	_, _ = d.Tree(ctx, "/w", nil, false)
	_, _ = d.Why(ctx, "/w", "x")
	_, _ = d.Outdated(ctx, "/w", false)
	_, _ = d.Edit(ctx, tools.DepsEdit{Dir: "/w", Action: "remove", Packages: []string{"x"}})
	_, _ = mcpIde{p: p}.Ide(ctx, tools.IdeRequest{Dir: "/w"})
	_, _ = l.Export(ctx, tools.ExportAsk{Dir: "/w"})
	_, _ = l.Templates(ctx, "/w", "")
	_, _ = l.New(ctx, tools.NewProject{Dir: "/w"})
	_, _ = l.Import(ctx, tools.ImportBuild{Dir: "/w"})
	for _, m := range []string{"deps/tree", "deps/why", "deps/outdated", "deps/edit", "ide/model", "project/export", "project/templates", "project/new", "project/import"} {
		if !maps.Equal(p.got[m], want) {
			t.Errorf("%s was sent %v, want the call's environment", m, p.got[m])
		}
	}
	_, _ = httpIdeModels{p}.IdeModel(context.Background(), json.RawMessage(`{"dir":"/w","env":{"PATH":"/x"}}`))
	if p.got["ide/model"] != nil {
		t.Errorf("ide/model over HTTP was sent %v", p.got["ide/model"])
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

// A registry that did not answer is in what the update tool says, so it never answers that every
// pin is at its newest version.
func TestMCPUpdateNamesARegistryThatDidNotAnswer(t *testing.T) {
	d := mcpDeps{&fakeDepsPipeline{r: protocol.DepsResult{Members: []protocol.MemberDeps{{Member: "app"}},
		Diagnostics: []protocol.Diagnostic{{Severity: protocol.SeverityWarning, Code: "fake:unanswered", Message: "registry corp could not be asked"}}}}}
	plan, err := d.Update(context.Background(), tools.DepsUpdate{Dir: "/w", Preview: true})
	if err != nil || plan.Error != "" || !slices.Equal(plan.Notes, []string{"warning: registry corp could not be asked"}) {
		t.Errorf("plan %+v (%v)", plan, err)
	}
}
