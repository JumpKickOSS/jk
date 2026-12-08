package pack

import (
	"encoding/json"
	"testing"

	"jumpkick.build/jk/protocol"
)

// Every request about a workspace names its root when the host gets it; others are left alone.
func TestWithRootNamesTheWorkspace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		params any
		want   bool // the root is set
	}{
		{"member/read", protocol.MemberReadParams{Member: "."}, true},
		{"member/read by pointer", &protocol.MemberReadParams{Member: "."}, true},
		{"workspace/members", protocol.WorkspaceMembersParams{File: "go.work"}, true},
		{"deps/resolve", protocol.ResolveParams{Mode: "lock"}, true},
		{"plan/actions", &protocol.PlanParams{Verb: "build"}, true},
		{"test/collect", protocol.CollectParams{Action: "a"}, true},
		{"graph/extract", protocol.ExtractParams{Tier: "exact"}, true},
		{"creds/lookup", protocol.CredsLookupParams{URL: "https://x"}, true},
		{"deps/tree", protocol.DepsParams{}, true},
		{"deps/edit", protocol.DepsEditParams{}, true},
		{"ide/model", protocol.IdeModelParams{}, true},
		{"project/export", protocol.ExportParams{Format: "maven"}, true},
		{"toolchain/catalog", protocol.CatalogParams{Kind: "jdk"}, false},
		{"tool/resolve", protocol.ToolResolveParams{Spec: "x"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := withRoot(tc.params, "/ws")
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatal(err)
			}
			if has := m["root"] == "/ws"; has != tc.want {
				t.Errorf("%s: root %v in %s, want set %v", tc.name, m["root"], b, tc.want)
			}
		})
	}
}
