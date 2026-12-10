package query

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// The outline tier is its own tier below syntactic: a file only it read is a file node of tier
// outline (one a syntactic extractor also read is syntactic); an answer about declarations that
// rests on such files says so in its coverage (Outline, Tier "outline" or "mixed") and is never
// complete; an answer about uses counts them as not searched, since the tier records no
// references.
func TestOutlineTier(t *testing.T) {
	const (
		sDeploy = "outline . . . `deploy/app.yaml`/`Deployment/shop`#"
		sWeb    = "outline . . . `deploy/app.yaml`/`Deployment/shop`#web#"
	)
	manifest := frag("deploy/app.yaml", graph.Outline, "manifest")
	manifest.Decls = []graph.Decl{
		{Symbol: sDeploy, Kind: graph.KindModule, Subkind: "deployment", Name: "Deployment/shop", Span: graph.SpanOn(1, 1, 5),
			Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 9, Col: 1}}, Signature: "Deployment shop"},
		{Symbol: sWeb, Kind: graph.KindType, Subkind: "container", Name: "web", Parent: sDeploy, Span: graph.SpanOn(6, 11, 14),
			Extent: graph.Span{Start: graph.Pos{Line: 6, Col: 1}, End: graph.Pos{Line: 9, Col: 1}}, Signature: "container web  image shop:1.2"},
	}
	manifest.Anchors = []graph.AnchorFact{{Kind: graph.AnchorEnv, Name: "TOKEN", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.SpanOn(8, 15, 20)}}
	// A file both tiers read is syntactic.
	both := frag("run.sh", graph.Outline, "shell")
	both.Unit = "run.sh#outline"
	both.Decls = []graph.Decl{{Symbol: "outline . . . `run.sh`/start#", Kind: graph.KindFunction, Name: "start", Span: graph.SpanOn(1, 1, 6)}}
	synSh := frag("run.sh", graph.Syntactic, "shell")
	frags := append(fixture(true), manifest, both, synSh)
	g := build(t, frags...)

	for p, want := range map[string]graph.Tier{"deploy/app.yaml": graph.Outline, "run.sh": graph.Syntactic, "a/Shop.x": graph.Exact} {
		if n, _ := g.Node(graph.FileID(p)); n.Tier != want {
			t.Errorf("file %s: tier %v, want %v", p, n.Tier, want)
		}
	}
	if n, _ := g.Node(sWeb); n.Tier != graph.Outline {
		t.Errorf("container: tier %v", n.Tier)
	}

	o := FileOutline(g, "deploy/app.yaml")
	if o.Coverage.Outline != 1 || o.Coverage.Files != 1 || o.Coverage.Tier() != "outline" || o.Complete {
		t.Errorf("outline of the manifest: coverage %+v complete %v", o.Coverage, o.Complete)
	}
	if text := o.Text(0); !strings.Contains(text, "Not complete: 1 of 1 files has only outline facts (declarations and structure with line ranges") ||
		!strings.Contains(text, "6|   container web  image shop:1.2") {
		t.Errorf("outline text:\n%s", text)
	}

	f := Find(g, "web")
	if len(f.Decls) != 1 || f.Coverage.Outline != 1 || f.Coverage.Tier() != "mixed" || f.Complete {
		t.Errorf("find web: %d decls, coverage %+v (tier %s), complete %v", len(f.Decls), f.Coverage, f.Coverage.Tier(), f.Complete)
	}
	if f := Find(g, "Shop"); f.Coverage.Outline != 0 {
		t.Errorf("a find with no match in an outline file counts one: %+v", f.Coverage)
	}

	// Uses: the manifest is not searched for them; run.sh is (a syntactic extractor read it).
	u := Usages(g, "Shop")
	if u.Coverage.Outline != 0 || u.Coverage.Unsearched != 1 ||
		!strings.Contains(u.Text(0), "deploy/app.yaml (read at the outline tier only, which records no references)") {
		t.Errorf("usages of Shop: coverage %+v\n%s", u.Coverage, u.Text(0))
	}
	if im := Impact(g, 0, "Shop"); im.Coverage.Unsearched != 1 {
		t.Errorf("impact of Shop: coverage %+v", im.Coverage)
	}
	// An anchor's uses rest on the files that name it, the manifest among them.
	a := Usages(g, "env:TOKEN")
	if a.Coverage.Outline != 1 || a.Coverage.Unsearched != 0 || !strings.Contains(a.Text(0), "deploy/app.yaml:8") {
		t.Errorf("usages of env:TOKEN: coverage %+v\n%s", a.Coverage, a.Text(0))
	}
	if im := Impact(g, 0, "env:TOKEN"); im.Coverage.Unsearched != 0 {
		t.Errorf("impact of an anchor counts the outline files unsearched: %+v", im.Coverage)
	}
}
