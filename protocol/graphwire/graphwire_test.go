package graphwire

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// exFragment is the compiler's view of one file: a type with a method, a call it bound, a
// supertype it named, and an environment variable it reads.
var exFragment = &graph.Fragment{
	Unit: "app", Tier: graph.Exact, Extractor: "javac", Version: "25",
	Files: []graph.File{{Path: "src/main/java/app/Main.java", Digest: "sha256:9f2c", Kind: "code"}},
	Decls: []graph.Decl{
		{Symbol: "java maven app 1.0 app/Main#", Kind: graph.KindType, Subkind: "class", Name: "Main", Visibility: graph.VisPublic,
			Span: graph.SpanOn(3, 14, 18), Extent: graph.Span{Start: graph.Pos{Line: 3, Col: 1}, End: graph.Pos{Line: 20, Col: 2}}},
		{Symbol: "java maven app 1.0 app/Main#run().", Kind: graph.KindMethod, Name: "run", Visibility: graph.VisPublic,
			Parent: "java maven app 1.0 app/Main#", Span: graph.SpanOn(12, 15, 18), Signature: "public void run()", Tags: []string{"Override"}},
	},
	Refs: []graph.Ref{{From: "java maven app 1.0 app/Main#run().", To: "java maven lib 2.1 lib/Shop#total(+1).", Rel: graph.RelCall, Span: graph.SpanOn(13, 9, 14)}},
	Mentions: []graph.Mention{
		{From: "java maven app 1.0 app/Main#", Kind: graph.MentionQualified, Text: "app.Base", Rel: graph.RelInherits, Span: graph.SpanOn(3, 27, 31)},
	},
	Anchors: []graph.AnchorFact{{From: "java maven app 1.0 app/Main#run().", Kind: graph.AnchorEnv, Name: "APP_HOME", Rel: graph.RelUses, Grade: graph.Declared, Span: graph.SpanOn(14, 30, 40)}},
}

// The fragment schema has one source, internal/graph/fragment.schema.json; the protocol's
// copy must be byte-identical (go run ./protocol/cmd/asyncapi writes it).
func TestFragmentSchemaIsGraphs(t *testing.T) {
	copyBytes, err := fs.ReadFile(protocol.SchemaFS(), protocol.FragmentSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copyBytes, graph.FragmentSchema()) {
		t.Fatalf("schema/%s differs from internal/graph/fragment.schema.json; run: go run ./protocol/cmd/asyncapi", protocol.FragmentSchemaFile)
	}
}

// A fragment the graph writes satisfies the protocol's schema and round-trips through an
// ExtractResult; one that breaks the model does not decode.
func TestFragmentThroughProtocol(t *testing.T) {
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	r, err := Result([]*graph.Fragment{exFragment}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.ValidateJSON(protocol.FragmentSchemaFile, r.Fragments[0]); err != nil {
		t.Fatalf("%s\n%v", r.Fragments[0], err)
	}
	if err := v.Validate("pack-graph.schema.json#/$defs/ExtractResult", r); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(r)
	var back protocol.ExtractResult
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	fs, err := Fragments(back)
	if err != nil || len(fs) != 1 || fs[0].Unit != "app" || len(fs[0].Decls) != 2 {
		t.Fatalf("decoded %v, %v", fs, err)
	}
	bad := protocol.ExtractResult{Fragments: []json.RawMessage{json.RawMessage(`{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a.x"}],"symbols":["not a symbol"],"decls":[{"sym":0,"kind":"type","name":"A"}]}`)}}
	if _, err := Fragments(bad); err == nil {
		t.Error("a fragment with a malformed symbol decoded")
	}
}
