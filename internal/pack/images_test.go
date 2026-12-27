package pack

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestImagePlansAreChecked(t *testing.T) {
	file := func(p string) *protocol.Input { return &protocol.Input{Role: "file", Path: p} }
	layers := func(es ...protocol.ImageEntry) []protocol.ImageLayer {
		return []protocol.ImageLayer{{Name: "app", Entries: es}}
	}
	good := protocol.ImageEntry{Input: file("a"), To: "/a"}
	for _, c := range []struct {
		name string
		plan protocol.ImagePlan
		says string // "" for a sound one
	}{
		{"sound", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good, protocol.ImageEntry{Text: "x", To: "/b"})}, ""},
		{"only an output", protocol.ImagePlan{Member: "m", Output: file("dist")}, ""},
		{"nothing", protocol.ImagePlan{Member: "m"}, "an image has a base and layers"},
		{"no base", protocol.ImagePlan{Member: "m", Layers: layers(good)}, "an image has a base and layers"},
		{"another's member", protocol.ImagePlan{Member: "n", Base: "b", Layers: layers(good)}, `member "n" is not one`},
		{"a relative place", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: file("a"), To: "a"})}, "want an absolute path in the image"},
		{"a climbing place", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: file("a"), To: "/a/../../b"})}, "want an absolute path in the image"},
		{"a climbing source", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: file("../a"), To: "/a"})}, "../a"},
		{"a climbing part", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: file("a"), Sub: "../b", To: "/a"})}, "sub"},
		{"no source", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{To: "/a"})}, "has no source"},
		{"two sources", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: file("a"), Text: "x", To: "/a"})}, "has two sources"},
		{"a variable for a source", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: &protocol.Input{Role: "file", Env: "X"}, To: "/a"})}, "a source is a path"},
		{"an action nobody planned", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(protocol.ImageEntry{Input: &protocol.Input{Role: "file", Action: "m:x", Output: "o"}, To: "/a"})}, "is not planned"},
		{"an empty layer", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers()}, "no entries"},
		{"a base read by nobody's action", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good), OnBase: []protocol.ImageBaseUse{{Action: "m:x", Platform: "linux/amd64"}}}, "is not one planned for the member"},
		{"a base read for no image", protocol.ImagePlan{Member: "m", Output: file("dist"), OnBase: []protocol.ImageBaseUse{{Action: "m:made", Platform: "linux/amd64"}}}, "a base the image does not have"},
		{"a document and a base's reader", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good), OnBase: []protocol.ImageBaseUse{{Action: "m:made", Platform: "linux/amd64"}},
			Attach: []protocol.ImageDocument{{Type: "a/b", Input: protocol.Input{Role: "document", Action: "m:made", Output: "o"}}}}, ""},
		{"a document of a path", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good), Attach: []protocol.ImageDocument{{Type: "a/b", Input: *file("a")}}}, "its source is an action's output"},
		{"a document of no type", protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good), Attach: []protocol.ImageDocument{{Type: "sbom", Input: protocol.Input{Role: "document", Action: "m:made", Output: "o"}}}}, "want a media type"},
		{"a layer's odd name", protocol.ImagePlan{Member: "m", Base: "b", Layers: []protocol.ImageLayer{{Name: "../x", Entries: []protocol.ImageEntry{good}}}}, "want a word"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := &validator{members: map[string]bool{"m": true}, known: map[string]*PlannedAction{
				"m:made": {Action: protocol.Action{ID: "m:made", Member: "m", Outputs: []protocol.OutputDecl{{Name: "o", Path: "o", Kind: "file"}}}}}}
			ok := v.images([]protocol.ImagePlan{c.plan})
			said := ""
			for _, p := range v.problems {
				said += p + "\n"
			}
			if (len(ok) == 1) != (c.says == "") || !strings.Contains(said, c.says) || c.says == "" && said != "" {
				t.Errorf("kept %d, says %q, want %q", len(ok), said, c.says)
			}
		})
	}
	v := &validator{members: map[string]bool{"m": true}, known: map[string]*PlannedAction{}}
	p := protocol.ImagePlan{Member: "m", Base: "b", Layers: layers(good)}
	if v.images([]protocol.ImagePlan{p, p}); len(v.problems) != 1 {
		t.Errorf("one image twice: %v", v.problems)
	}
}

// A path another step writes into the tree is that step's output, whoever's image takes it.
func TestImageSources(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "web")
	build := &PlannedAction{Action: protocol.Action{ID: "web:build", Member: "web", Outputs: []protocol.OutputDecl{{Name: "site", Path: "dist", Kind: "dir", Base: protocol.BaseMember}}}, Dir: web, Root: root}
	uses := &PlannedAction{Action: protocol.Action{ID: "app:link", Member: "app", Inputs: []protocol.Input{{Action: "web:build", Output: "site"}}}, Dir: filepath.Join(root, "app"), Root: root}
	p := &Plan{root: root, Actions: map[string]*PlannedAction{"web:build": build, "app:link": uses},
		Members: map[string]PlannedMember{"web": {Member: Member{ID: "web", Dir: web}}}}
	for _, c := range []struct {
		in     protocol.Input
		action string
		path   string
		sub    string
		root   string
	}{
		{in: protocol.Input{Path: "dist"}, action: "web:build"},
		{in: protocol.Input{Path: "dist/en"}, action: "web:build", sub: "en"},
		{in: protocol.Input{Path: "distant"}, path: "distant"},
		{in: protocol.Input{Path: "web/dist", Base: protocol.BaseWorkspace}, action: "web:build"},
		{in: protocol.Input{Glob: "conf/**"}, root: filepath.Join(web, "conf")},
	} {
		out, sub, r := p.Source("web", c.in)
		if out.Action != c.action || out.Path != c.path || sub != c.sub || r != c.root {
			t.Errorf("%+v: %+v %q %q", c.in, out, sub, r)
		}
	}
	if by := p.TakenBy("web", "web:build"); len(by) != 1 || by[0] != "app" {
		t.Errorf("taken by %v", by)
	}
}

// What was planned for an image nobody makes goes, down to what only it reads.
func TestPrune(t *testing.T) {
	reads := func(id string, from ...string) *PlannedAction {
		pa := &PlannedAction{Action: protocol.Action{ID: id}}
		for _, f := range from {
			pa.Inputs = append(pa.Inputs, protocol.Input{Action: f, Output: "o"})
		}
		return pa
	}
	p := &Plan{Actions: map[string]*PlannedAction{}}
	for _, pa := range []*PlannedAction{reads("classes"), reads("jar", "classes"), reads("libs"), reads("trained", "jar", "libs"), reads("test", "classes"), reads("bill")} {
		p.Actions[pa.ID] = pa
	}
	p.Prune([]string{"libs", "jar", "trained", "bill", "classes", "gone"}, []*PlannedAction{reads("push", "bill")})
	if got := strings.Join(slices.Sorted(maps.Keys(p.Actions)), " "); got != "bill classes test" {
		t.Errorf("left %s", got)
	}
}
