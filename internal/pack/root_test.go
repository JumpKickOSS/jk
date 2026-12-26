package pack

import (
	"encoding/json"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Every request about a workspace names its root when the host gets it, and every one that may ask
// something of jkd its token; others are left alone, and the caller's value always is.
func TestAddressedNamesTheWorkspaceAndTheRequest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params any
		root   bool // the root is set
		token  bool // the token is set
	}{
		{"member/read", protocol.MemberReadParams{Member: "."}, true, true},
		{"member/read by pointer", &protocol.MemberReadParams{Member: "."}, true, true},
		{"workspace/members", protocol.WorkspaceMembersParams{File: "go.work"}, true, false},
		{"deps/resolve", protocol.ResolveParams{Mode: "lock"}, true, true},
		{"plan/actions", &protocol.PlanParams{Verb: "build"}, true, true},
		{"test/collect", protocol.CollectParams{Action: "a"}, true, false},
		{"graph/extract", protocol.ExtractParams{Tier: "exact"}, true, true},
		{"creds/lookup", protocol.CredsLookupParams{URL: "https://x"}, true, true},
		{"deps/tree", protocol.DepsParams{}, true, true},
		{"deps/edit", protocol.DepsEditParams{}, true, true},
		{"ide/model", protocol.IdeModelParams{}, true, true},
		{"project/export", protocol.ExportParams{Format: "maven"}, true, true},
		{"toolchain/catalog", protocol.CatalogParams{Kind: "jdk"}, false, true},
		{"tool/resolve", protocol.ToolResolveParams{Spec: "x"}, false, true},
		{"project/new", protocol.NewProjectParams{Target: "/x"}, false, true},
		{"project/import", &protocol.ImportParams{Dir: "/x"}, false, true},
		{"nothing", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := addressed(tc.params, "/ws", "r7")
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			if m["root"] == "/ws" != tc.root || m["token"] == "r7" != tc.token {
				t.Errorf("%s: want the root set %v, the token %v", b, tc.root, tc.token)
			}
		})
	}
	p := &protocol.MemberReadParams{Member: "."}
	addressed(p, "/ws", "r7")
	if p.Root != "" || p.Token != "" {
		t.Errorf("the caller's params were changed: %+v", p)
	}
}

// Every kind of request whose params have an offline setting is offline by it.
func TestOfflineParams(t *testing.T) {
	for _, on := range []any{
		protocol.MemberReadParams{Offline: true}, &protocol.DepsParams{Offline: true}, protocol.DepsEditParams{Offline: true},
		protocol.ResolveParams{Offline: true}, protocol.IdeModelParams{Offline: true}, protocol.ToolResolveParams{Offline: true},
		protocol.ExportParams{Offline: true}, &protocol.ImportParams{Offline: true}, protocol.NewProjectParams{Offline: true},
		protocol.PlanParams{Request: &protocol.BuildRequest{Offline: true}},
	} {
		if !offlineParams(on) {
			t.Errorf("%T asked for no network and is sent as online", on)
		}
	}
	for _, off := range []any{nil, protocol.DepsParams{}, protocol.PlanParams{}, protocol.PlanParams{Request: &protocol.BuildRequest{}}, protocol.CatalogParams{}} {
		if offlineParams(off) {
			t.Errorf("%#v did not ask for no network", off)
		}
	}
}
