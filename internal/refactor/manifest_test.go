package refactor

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// namedRules are langRules whose manifests name types.
var namedRules = func() map[string]*protocol.RefactorRules {
	r := *langRules["lang"]
	r.Moves = moveRules["lang"].Moves
	r.Manifest = &protocol.RefactorManifest{
		Tables: []string{"lang", "profiles.*.lang"}, Entry: []string{"lang.app.main"}, Simple: []string{"lang.test.classes", "lang.test.suites.*.classes"},
		Names:     []protocol.RefactorTypeName{{Namespace: ".", Nested: "$"}, {Namespace: ".", Nested: "."}, {Namespace: "/", Nested: "$"}},
		FileTypes: []protocol.RefactorFileType{{Suffix: ".kx", Name: "{Name}Kx"}},
	}
	return map[string]*protocol.RefactorRules{"lang": &r}
}()

// typesIn is an exact file that declares the types ids (their names on lines of their own) and, in the
// type owner, a function main.
func typesIn(tr *tree, p string, owner string, ids ...string) {
	var body strings.Builder
	var ds []graph.Decl
	for i, id := range ids {
		t, _, _ := typeNameOf(id)
		name := t.types[len(t.types)-1]
		body.WriteString("class " + name + " {}\n")
		d := graph.Decl{Symbol: id, Kind: graph.KindType, Name: name, Span: graph.SpanOn(i+1, 7, 7+len(name)), Extent: graph.SpanOn(i+1, 1, 10+len(name))}
		if len(t.types) > 1 {
			d.Parent = ids[0]
		}
		ds = append(ds, d)
	}
	if owner != "" {
		body.WriteString("static main() {}\n")
		d := graph.Decl{Symbol: owner + "main().", Kind: graph.KindFunction, Name: "main", Span: graph.SpanOn(len(ids)+1, 8, 12), Extent: graph.SpanOn(len(ids)+1, 1, 17)}
		if slices.Contains(ids, owner) {
			d.Kind, d.Parent = graph.KindMethod, owner
		}
		ds = append(ds, d)
	}
	tr.file(p, body.String(), graph.Exact).Decls = ds
}

func readMs(t *testing.T, tr *tree, dirs ...string) *manifests {
	t.Helper()
	var members []graphsvc.Member
	for _, d := range dirs {
		members = append(members, graphsvc.Member{Dir: d})
	}
	ms, err := readManifests(tr.root, members, namedRules)
	if err != nil {
		t.Fatal(err)
	}
	return ms
}

// after is the file at p with es made in it.
func after(t *testing.T, tr *tree, p string, es []Edit) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(tr.root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	out, err := spliced(b, es)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// A rename of a type edits each place a manifest names it, whichever way it is written, and no longer
// name, pattern or other table.
func TestRenameEditsTheManifests(t *testing.T) {
	const manifest = `# com.acme.Main is the program
name = "com.acme.Main"
[lang.app]
main = "com.acme.Main" # com.acme.Main
args = ["-Dx=com.acme.Main", "com.acme.Main$Config,com.acme.Main.Config", 'com/acme/Main.class', "com.acme.MainKx", "com.acme.Main*", "x.com.acme.Main", "com.acme.Mainé"]
attrs = { "com.acme.Main" = "com.acme.Main" }
[lang.test]
classes = ["Main", "core:Main", "MainTest", "Main*", "com.acme.Main"]
[lang.test.suites.slow]
classes = ["Main"]
[profiles.fast.lang]
args = """
  -main
  com.acme.Main"""
[other]
main = "com.acme.Main"
`
	for _, eol := range []string{"\n", "\r\n"} {
		tr := &tree{t: t, root: t.TempDir()}
		typesIn(tr, "src/Main.x", "lang . . . com/acme/Main#", "lang . . . com/acme/Main#", "lang . . . com/acme/Main#Config#")
		writeFiles(t, tr.root, map[string]string{"jk.toml": strings.ReplaceAll(manifest, "\n", eol)})
		p, err := planRename(tr.graph(), tr.root, namedRules, readMs(t, tr, "."), "Main", "Launch", noneBuilt, callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.NewReplacer(
			"main = \"com.acme.Main\" #", "main = \"com.acme.Launch\" #", "x=com.acme.Main\"", "x=com.acme.Launch\"", "Main$Config,com.acme.Main.Config", "Launch$Config,com.acme.Launch.Config",
			"Main.class", "Launch.class", "= \"com.acme.Main\" }", "= \"com.acme.Launch\" }", "[\"Main\"", "[\"Launch\"", "core:Main", "core:Launch", "\"com.acme.Main\"]", "\"com.acme.Launch\"]",
			"  com.acme.Main\"", "  com.acme.Launch\"").Replace(strings.ReplaceAll(manifest, "\n", eol))
		if got := after(t, tr, "jk.toml", p.Edits["jk.toml"]); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
		// Each is edited at its name alone, so no comment on it is a candidate at the same place.
		if es := p.Edits["jk.toml"]; es[0].Old != "Main" || es[0].New != "Launch" {
			t.Errorf("edits %+v", es[0])
		}

		// The nested type alone.
		if p, err = planRename(tr.graph(), tr.root, namedRules, readMs(t, tr, "."), "Main.Config", "Setup", noneBuilt, callform.MCP); err != nil {
			t.Fatal(err)
		}
		if got, want := after(t, tr, "jk.toml", p.Edits["jk.toml"]), strings.NewReplacer("$Config", "$Setup", ".Config\"", ".Setup\"").Replace(strings.ReplaceAll(manifest, "\n", eol)); got != want {
			t.Errorf("nested: got\n%s\nwant\n%s", got, want)
		}
	}
}

// A type with no namespace is named where the whole string is a type's name, and nowhere else.
func TestRenameOfATypeWithNoNamespace(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	typesIn(tr, "src/Main.x", "", "lang . . . Main#")
	writeFiles(t, tr.root, map[string]string{"jk.toml": "[lang.app]\nmain = \"Main\"\nargs = [\"Main\"]\n"})
	p, err := planRename(tr.graph(), tr.root, namedRules, readMs(t, tr, "."), "Main", "Launch", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := after(t, tr, "jk.toml", p.Edits["jk.toml"]); got != "[lang.app]\nmain = \"Launch\"\nargs = [\"Main\"]\n" {
		t.Errorf("got\n%s", got)
	}
}

// A manifest means its own member's type; one of a member that declares none of the name, and the
// root's, mean the one that does. What a member that keeps its own type of the name says stays.
func TestManifestsOfOtherMembers(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	const app = "[lang.app]\nmain = \"com.acme.Main\"\n"
	typesIn(tr, "app/src/Main.x", "", "lang . . . com/acme/Main#")
	typesIn(tr, "other/src/Main.x", "", "lang . . . com/other/Main#")
	writeFiles(t, tr.root, map[string]string{"jk.toml": "[profiles.ci.lang]\nmain = \"com.acme.Main\"\n", "app/jk.toml": app + "[lang.test]\nclasses = [\"Main\"]\n",
		"web/jk.toml": app + "[lang.test]\nclasses = [\"Main\"]\n", "other/jk.toml": "[lang.app]\nmain = \"com.other.Main\"\n[lang.test]\nclasses = [\"Main\"]\n"})
	ms := func() *manifests { return readMs(t, tr, "app", "web", "other", "gone") }
	rename := func(g *graph.Graph) map[string]string {
		p, err := planRename(g, tr.root, namedRules, ms(), "com.acme.Main", "Launch", noneBuilt, callform.MCP)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, f := range []string{"jk.toml", "app/jk.toml", "web/jk.toml", "other/jk.toml"} {
			out[f] = strings.Join(strings.Fields(after(t, tr, f, p.Edits[f])), " ")
		}
		return out
	}
	want := map[string]string{
		"jk.toml":       `[profiles.ci.lang] main = "com.acme.Launch"`,
		"app/jk.toml":   `[lang.app] main = "com.acme.Launch" [lang.test] classes = ["Launch"]`,
		"web/jk.toml":   `[lang.app] main = "com.acme.Launch" [lang.test] classes = ["Main"]`,
		"other/jk.toml": `[lang.app] main = "com.other.Main" [lang.test] classes = ["Main"]`,
	}
	for f, got := range rename(tr.graph()) {
		if got != want[f] {
			t.Errorf("%s: %s\nwant %s", f, got, want[f])
		}
	}

	// A move takes one file's: where another member has the type too, only the file's own manifest follows.
	typesIn(tr, "web/src/Main.x", "", "lang . . . com/acme/Main#")
	g := tr.graph()
	cs := respelledTypes(g, namedRules["lang"], "app/src/Main.x", []protocol.Spelling{{Old: "com.acme.Main", New: "com.acme.run.Main"}})
	edits := map[string][]Edit{}
	if n := ms().edits(g, namedRules["lang"], cs, edits); n != 1 || len(edits["app/jk.toml"]) != 1 {
		t.Errorf("%d edits: %+v", n, edits)
	}
	if got := after(t, tr, "app/jk.toml", edits["app/jk.toml"]); !strings.Contains(got, `main = "com.acme.run.Main"`) {
		t.Errorf("moved: %s", got)
	}
}

// The type that holds what a file declares outside any type goes by the file's name: a rename of the
// file, and one of a type that takes its file with it, change it.
func TestManifestsNameAFilesType(t *testing.T) {
	const owner = "lang . . . com/acme/MainKx#"
	rules := namedRules["lang"]
	for _, c := range []struct{ name, from, to, owner, was, now string }{
		{"the file", "src/Main.kx", "src/App.kx", owner, "com.acme.MainKx", "com.acme.AppKx"},
		{"a name that is none", "src/Main.kx", "src/my-app.kx", owner, "com.acme.MainKx", "com.acme.My_appKx"},
		{"another directory", "src/Main.kx", "src/x/Main.kx", owner, "com.acme.MainKx", "com.acme.MainKx"},
		{"a name of its own", "src/Main.kx", "src/App.kx", "lang . . . com/acme/Start#", "com.acme.Start", "com.acme.Start"},
	} {
		tr := &tree{t: t, root: t.TempDir()}
		typesIn(tr, c.from, c.owner)
		writeFiles(t, tr.root, map[string]string{"jk.toml": "[lang.app]\nmain = \"" + c.was + "\"\n"})
		g := tr.graph()
		edits := map[string][]Edit{}
		readMs(t, tr, ".").edits(g, rules, fileTypes(g, rules, []Move{{From: c.from, To: c.to}}), edits)
		if got := after(t, tr, "jk.toml", edits["jk.toml"]); got != "[lang.app]\nmain = \""+c.now+"\"\n" {
			t.Errorf("%s: %s", c.name, got)
		}
	}

	tr := &tree{t: t, root: t.TempDir()}
	typesIn(tr, "src/Main.kx", owner, "lang . . . com/acme/Main#")
	writeFiles(t, tr.root, map[string]string{"jk.toml": "[lang.app]\nmain = \"com.acme.MainKx\"\nargs = [\"com.acme.Main\"]\n"})
	p, err := planRename(tr.graph(), tr.root, namedRules, readMs(t, tr, "."), "com.acme.Main", "Launch", noneBuilt, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	if got := after(t, tr, "jk.toml", p.Edits["jk.toml"]); got != "[lang.app]\nmain = \"com.acme.LaunchKx\"\nargs = [\"com.acme.Launch\"]\n" {
		t.Errorf("a class that takes its file with it: %s", got)
	}
}

// The function a program starts with keeps its name while a manifest names its type, and takes the
// manifest with it to another type; a type that a manifest names is used.
func TestManifestsAndTheEntryFunction(t *testing.T) {
	tr := &tree{t: t, root: t.TempDir()}
	const id = "lang . . . com/acme/Main#"
	body := "class Main {\n  static main() {}\n  static port() {}\n}\n"
	f := tr.file("src/Main.x", body, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: id, Kind: graph.KindType, Name: "Main", Span: span(body, 1, "Main", 0), Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 4, Col: 2}}},
		{Symbol: id + "main().", Kind: graph.KindMethod, Name: "main", Parent: id, Span: span(body, 2, "main", 0), Extent: graph.SpanOn(2, 3, 19)},
		{Symbol: id + "port().", Kind: graph.KindMethod, Name: "port", Parent: id, Span: span(body, 3, "port", 0), Extent: graph.SpanOn(3, 3, 19)},
	}
	other := "class Other {\n}\n"
	tr.file("src/Other.x", other, graph.Exact).Decls = []graph.Decl{{Symbol: "lang . . . com/acme/Other#", Kind: graph.KindType, Name: "Other", Span: span(other, 1, "Other", 0),
		Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 2, Col: 2}}}}
	writeFiles(t, tr.root, map[string]string{"jk.toml": "[lang.app]\nmain = \"com.acme.Main\"\nargs = [\"com.acme.Main\"]\n"})
	g, ms := tr.graph(), readMs(t, tr, ".")
	_, err := planRename(g, tr.root, namedRules, ms, "Main.main", "start", noneBuilt, callform.MCP)
	if err == nil || !strings.Contains(err.Error(), `jk.toml:2 [lang.app] main  main = "com.acme.Main"`) {
		t.Errorf("a rename of the entry function: %v", err)
	}
	if _, err := planRename(g, tr.root, namedRules, ms, "Main.port", "door", noneBuilt, callform.MCP); err != nil {
		t.Errorf("a rename of another: %v", err)
	}
	_, err = planDelete(g, tr.root, namedRules, ms, "com.acme.Main", "", noneBuilt)
	if err == nil || !strings.Contains(err.Error(), `  jk.toml:2 [lang.app] main  main = "com.acme.Main"`) || !strings.Contains(err.Error(), "jk.toml:3 [lang.app] args") {
		t.Errorf("a delete: %v", err)
	}
	mp, err := planMove(g, tr.root, namedRules, ms, "Main.main", "Other", noneBuilt)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(mp.contents["jk.toml"]); got != "[lang.app]\nmain = \"com.acme.Other\"\nargs = [\"com.acme.Main\"]\n" {
		t.Errorf("a move of the entry function: %s", got)
	}
}

// A manifest that cannot be read may name what changes: nothing is planned.
func TestAManifestThatCannotBeRead(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "jk.toml"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := readManifests(root, nil, namedRules); err == nil || !strings.Contains(err.Error(), "jk.toml, which may name what changes, cannot be read") {
		t.Errorf("%v", err)
	}
	if _, err := readManifests(root, nil, langRules); err != nil {
		t.Errorf("rules that name nothing in it read it: %v", err)
	}
}
