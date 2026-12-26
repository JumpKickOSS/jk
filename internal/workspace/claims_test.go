package workspace

import (
	"reflect"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestNewClaimsRefusals(t *testing.T) {
	cases := []struct {
		name  string
		lanes []string
		packs []PackClaim
		want  string
	}{
		{"a core key", nil, []PackClaim{{Pack: "env"}}, `pack "env": the core owns the table [env]`},
		{"a default lane", nil, []PackClaim{{Pack: "test"}}, `pack "test": the core owns the table [test]`},
		{"an extra lane", []string{"lint"}, []PackClaim{{Pack: "lint"}}, `pack "lint": the core owns the table [lint]`},
		{"a dotted id", nil, []PackClaim{{Pack: "x.y"}}, `pack "x.y": a pack id is one lower-case name (its jk.toml table is named for it)`},
		{"an upper-case id", nil, []PackClaim{{Pack: "Java"}}, `pack "Java": a pack id is one lower-case name (its jk.toml table is named for it)`},
		{"a dotted lane", []string{"a.b"}, nil, `lane table "a.b": a lane is one top-level name`},
		{"a bad native role", nil, []PackClaim{{Pack: "a", NativeFiles: []NativeFile{{Pattern: "x", Role: "truthy"}}}}, `pack a: native file "x": unknown role "truthy"`},
		{"a native path", nil, []PackClaim{{Pack: "a", NativeFiles: []NativeFile{{Pattern: "a/b", Role: RoleMarker}}}}, `pack a: native file "a/b": a pattern is a file name or a one-segment glob`},
		{"a pack twice", nil, []PackClaim{{Pack: "a"}, {Pack: "a"}}, `pack "a" is described twice`},
		{"no id", nil, []PackClaim{{}}, `a pack claim needs a pack id`},
	}
	for _, c := range cases {
		if _, err := NewClaims(c.lanes, c.packs...); err == nil || err.Error() != c.want {
			t.Errorf("%s:\n got %v\nwant %s", c.name, err, c.want)
		}
	}
}

func TestClaimsFromDescriptors(t *testing.T) {
	c, err := ClaimsFromDescriptors([]string{"lint", "test"},
		protocol.Descriptor{Pack: "go", Manifest: protocol.ManifestUse{Toolchain: "go"}, Toolchains: []protocol.ToolchainKindDecl{{Kind: "go"}},
			NativeFiles: []protocol.NativeFile{{Pattern: "go.mod", Role: "truth"}}},
		protocol.Descriptor{Pack: "java", Manifest: protocol.ManifestUse{Toolchain: "jdk", Keys: []string{"dependencies"}}, Toolchains: []protocol.ToolchainKindDecl{{Kind: "jdk"}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsPack("go") || !c.IsPack("java") || c.IsPack("dependencies") {
		t.Fatal("a pack owns the table named for it, and nothing else")
	}
	if p := c.pack("java"); p.Toolchain != "jdk" || !reflect.DeepEqual(p.Keys, []string{"dependencies"}) {
		t.Fatalf("java claim %+v", p)
	}
	if got := c.hint("dependencies"); !reflect.DeepEqual(got, []string{"java"}) {
		t.Fatalf("hint %v", got)
	}
	want := []string{"format", "guards", "release", "test", "publish", "image", "graph", "run", "dev", "audit", "lint"}
	if got := c.Lanes(); !reflect.DeepEqual(got, want) {
		t.Fatalf("lanes %v", got)
	}
	if got := c.matchNative([]string{"README", "go.mod"}); len(got) != 1 || got[0].Pack != "go" {
		t.Fatalf("native %v", got)
	}
}
