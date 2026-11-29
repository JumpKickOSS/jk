package graph

import "testing"

func TestSplitByFile(t *testing.T) {
	sym := "go gomod m . `m/p`/"
	f := &Fragment{Unit: "m/p", Tier: Exact, Extractor: "x", Version: "1",
		Files: []File{{Path: "p/a.go", Digest: "sha256:a"}, {Path: "p/b.go", Digest: "sha256:b"}},
		Decls: []Decl{
			{Symbol: sym + "A().", Kind: KindFunction, Name: "A", File: 0, Span: SpanOn(3, 6, 7)},
			{Symbol: sym + "B().", Kind: KindFunction, Name: "B", File: 1, Span: SpanOn(3, 6, 7)},
		},
		Refs:     []Ref{{From: sym + "B().", To: sym + "A().", Rel: RelCall, File: 1, Span: SpanOn(4, 2, 3)}},
		Mentions: []Mention{{Kind: MentionName, Text: "C", File: 0, Span: SpanOn(5, 2, 3)}},
		Anchors:  []AnchorFact{{Kind: "env", Name: "HOME", Rel: "read", Grade: Declared, File: 1, Span: SpanOn(6, 2, 3)}},
	}
	parts := f.SplitByFile()
	tests := []struct {
		path                           string
		decls, refs, mentions, anchors int
	}{
		{"p/a.go", 1, 0, 1, 0},
		{"p/b.go", 1, 1, 0, 1},
	}
	if len(parts) != len(tests) {
		t.Fatalf("%d parts", len(parts))
	}
	for i, tt := range tests {
		p := parts[i]
		if p.Files[0].Path != tt.path || len(p.Files) != 1 || p.Unit != f.Unit || p.Tier != Exact {
			t.Errorf("part %d: %+v", i, p.Files)
		}
		if len(p.Decls) != tt.decls || len(p.Refs) != tt.refs || len(p.Mentions) != tt.mentions || len(p.Anchors) != tt.anchors {
			t.Errorf("%s: %d decls %d refs %d mentions %d anchors", tt.path, len(p.Decls), len(p.Refs), len(p.Mentions), len(p.Anchors))
		}
		if err := p.Validate(); err != nil {
			t.Errorf("%s: %v", tt.path, err)
		}
	}
	one := &Fragment{Unit: "u", Tier: Syntactic, Files: []File{{Path: "a"}}}
	if got := one.SplitByFile(); len(got) != 1 || got[0] != one {
		t.Errorf("a one-file fragment is returned as is")
	}
}
