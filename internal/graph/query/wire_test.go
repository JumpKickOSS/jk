package query

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// wire is a server type whose field is the JSON property oauth_host (server/model.x), a web
// client's type of the same message with that property (web/types.y, another language), a page
// that reads it (web/Login.y), a client type of a like name (web/ForgeForm.y) and a type of
// another name with a property of the same name (web/Repo.y), which is no mirror.
func wire() []*graph.Fragment {
	const (
		sForge   = "lang . . . server/model/Forge#"
		sHost    = "lang . . . server/model/Forge#OAuthHost."
		sURL     = "lang . . . server/model/Forge#URL."
		sTForge  = "web . . . web/types/Forge#"
		sTHost   = "web . . . web/types/Forge#oauth_host."
		sForm    = "web . . . web/ForgeForm#"
		sFormH   = "web . . . web/ForgeForm#oauth_host."
		sRepo    = "web . . . web/Repo#"
		sRepoH   = "web . . . web/Repo#oauth_host."
		sLogin   = "web . . . web/Login#names()."
		sPatchFn = "lang . . . server/api/patch()."
	)
	model := frag("server/model.x", graph.Exact, "code")
	model.Decls = []graph.Decl{
		{Symbol: sForge, Kind: graph.KindType, Name: "Forge", Span: graph.SpanOn(1, 6, 11)},
		{Symbol: sHost, Kind: graph.KindField, Name: "OAuthHost", Parent: sForge, Span: graph.SpanOn(2, 2, 11)},
		{Symbol: sURL, Kind: graph.KindField, Name: "URL", Parent: sForge, Span: graph.SpanOn(3, 2, 5)},
	}
	model.Anchors = []graph.AnchorFact{{From: sHost, Kind: graph.AnchorJSON, Name: "Forge.oauth_host", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.SpanOn(2, 20, 30)},
		{From: sURL, Kind: graph.AnchorJSON, Name: "Forge.url", Rel: graph.RelDefines, Grade: graph.Declared, Span: graph.SpanOn(3, 20, 23)}}
	api := frag("server/api.x", graph.Exact, "code")
	api.Decls = []graph.Decl{{Symbol: sPatchFn, Kind: graph.KindFunction, Name: "patch", Span: graph.SpanOn(1, 6, 11)}}
	api.Refs = []graph.Ref{{From: sPatchFn, To: sHost, Rel: graph.RelWrite, Span: graph.SpanOn(4, 8, 17)}}
	types := frag("web/types.y", graph.Exact, "code")
	types.Decls = []graph.Decl{
		{Symbol: sTForge, Kind: graph.KindInterface, Name: "Forge", Span: graph.SpanOn(1, 18, 23)},
		{Symbol: sTHost, Kind: graph.KindProperty, Name: "oauth_host", Parent: sTForge, Span: graph.SpanOn(2, 3, 13)},
	}
	form := frag("web/ForgeForm.y", graph.Exact, "code")
	form.Decls = []graph.Decl{
		{Symbol: sForm, Kind: graph.KindInterface, Name: "ForgeForm", Span: graph.SpanOn(1, 18, 27)},
		{Symbol: sFormH, Kind: graph.KindProperty, Name: "oauth_host", Parent: sForm, Span: graph.SpanOn(2, 3, 13)},
	}
	repo := frag("web/Repo.y", graph.Exact, "code")
	repo.Decls = []graph.Decl{
		{Symbol: sRepo, Kind: graph.KindInterface, Name: "Repo", Span: graph.SpanOn(1, 18, 22)},
		{Symbol: sRepoH, Kind: graph.KindProperty, Name: "oauth_host", Parent: sRepo, Span: graph.SpanOn(2, 3, 13)},
	}
	login := frag("web/Login.y", graph.Exact, "code")
	login.Decls = []graph.Decl{{Symbol: sLogin, Kind: graph.KindFunction, Name: "names", Span: graph.SpanOn(1, 10, 15)}}
	login.Refs = []graph.Ref{{From: sLogin, To: sTHost, Rel: graph.RelRead, Span: graph.SpanOn(5, 9, 19)},
		{From: sLogin, To: sTHost, Rel: graph.RelRead, Span: graph.SpanOn(6, 9, 19)},
		{From: sLogin, To: sRepoH, Rel: graph.RelRead, Span: graph.SpanOn(7, 9, 19)}}
	return []*graph.Fragment{model, api, types, form, repo, login}
}

// A field written under a JSON name is the same property as the declarations of that name in a
// type of a like name: its usages answer names them and their uses, matched by name, in either
// direction; a property of another type's is none. A field whose JSON name no other type
// declares says so.
func TestUsagesWireMirrors(t *testing.T) {
	g := build(t, wire()...)
	for _, tc := range []struct {
		q           string
		contains    []string
		notContains []string
	}{
		{"Forge.OAuthHost", []string{
			"Usages of Forge.OAuthHost: 1 site in 1 file",
			"  api.patch()  server/api.x:4",
			"On the wire it is json:Forge.oauth_host, the same property as (matched by name):",
			"  ForgeForm.oauth_host  web/ForgeForm.y:2, 0 uses:",
			"  Forge.oauth_host  web/types.y:2, 2 uses:\n    Login.names()  web/Login.y:5,6",
		}, []string{"Repo.oauth_host", "web/Login.y:7"}},
		{"Forge.oauth_host", []string{
			"Usages of Forge.oauth_host: 2 sites in 1 file",
			"On the wire it is json:Forge.oauth_host, the same property as (matched by name):",
			"  Forge.OAuthHost  server/model.x:2, 1 use:\n    api.patch()  server/api.x:4",
		}, []string{"Repo.oauth_host"}},
		{"Forge.URL", []string{"Nothing uses it.\nOn the wire it is json:Forge.url; no other type declares that property"}, nil},
		{"Repo.oauth_host", nil, []string{"On the wire"}},
	} {
		got := Usages(g, tc.q).Text(0)
		for _, s := range tc.contains {
			if !strings.Contains(got, s) {
				t.Errorf("usages %s lacks %q:\n%s", tc.q, s, got)
			}
		}
		for _, s := range tc.notContains {
			if strings.Contains(got, s) {
				t.Errorf("usages %s has %q:\n%s", tc.q, s, got)
			}
		}
	}
}
