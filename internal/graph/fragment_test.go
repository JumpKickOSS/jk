package graph

import (
	"bytes"
	"encoding/json"
	"math/rand/v2"
	"os"
	"reflect"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestFragmentJSONGolden(t *testing.T) {
	f := &Fragment{
		Unit: "a.x", Tier: Syntactic, Extractor: "scan", Version: "2",
		Files: []File{{Path: "a.x", Digest: "sha256:ab", Kind: "code"}},
		Decls: []Decl{
			{Symbol: "lang . . . A#f(+1).", Kind: KindMethod, Name: "f", Parent: "lang . . . A#", Span: SpanOn(2, 3, 4), Tags: []string{"static", "final", "static"}},
			{Symbol: "lang . . . A#", Kind: KindType, Subkind: "class", Name: "A", Visibility: VisPublic, Span: SpanOn(1, 7, 8), Extent: Span{Pos{1, 1}, Pos{3, 2}}},
		},
		Refs:     []Ref{{From: "lang . . . A#f(+1).", To: "lang . . . A#", Rel: RelTypeRef, Span: SpanOn(2, 9, 10)}},
		Mentions: []Mention{{Kind: MentionAnchor, AnchorKind: AnchorEnv, Text: "HOME_DIR", Span: LineSpan(3)}},
		Anchors:  []AnchorFact{{Kind: AnchorConfig, Name: "a.b", Rel: RelDefines, Grade: Declared, Span: SpanOn(1, 1, 4)}},
	}
	got, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"unit":"a.x","tier":"syntactic","extractor":"scan","version":"2","files":[{"path":"a.x","digest":"sha256:ab","kind":"code"}],` +
		`"symbols":["lang . . . A#","lang . . . A#f(+1)."],` +
		`"decls":[{"sym":0,"kind":"type","sub":"class","name":"A","vis":"public","span":[1,7,8],"extent":[1,1,3,2]},` +
		`{"sym":1,"kind":"method","name":"f","span":[2,3,4],"parent":0,"tags":["final","static"]}],` +
		`"refs":[{"from":1,"to":0,"rel":"type","span":[2,9,10]}],` +
		`"mentions":[{"kind":"anchor","anchor":"env","text":"HOME_DIR","span":[3]}],` +
		`"anchors":[{"kind":"config","name":"a.b","rel":"defines","grade":"declared","span":[1,1,4]}]}`
	if string(got) != want {
		t.Errorf("JSON:\n%s\nwant:\n%s", got, want)
	}
	if f.Decls[0].Name != "f" {
		t.Error("MarshalJSON reordered its receiver")
	}
}

func TestFragmentRoundTripAndDeterminism(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	for _, f := range []*Fragment{shopFragment(), baseFragment(), cartFragment(), cartExact(), multiFileFragment()} {
		b1, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		var back Fragment
		if err := json.Unmarshal(b1, &back); err != nil {
			t.Fatalf("%s: %v\n%s", f.Unit, err, b1)
		}
		want := f.Clone()
		want.Canonicalize()
		if !reflect.DeepEqual(&back, want) {
			t.Errorf("%s: round trip:\n%+v\nwant\n%+v", f.Unit, back, *want)
		}
		shuffled := f.Clone()
		r.Shuffle(len(shuffled.Decls), func(i, j int) { shuffled.Decls[i], shuffled.Decls[j] = shuffled.Decls[j], shuffled.Decls[i] })
		r.Shuffle(len(shuffled.Mentions), func(i, j int) {
			shuffled.Mentions[i], shuffled.Mentions[j] = shuffled.Mentions[j], shuffled.Mentions[i]
		})
		shuffled.Refs = append(shuffled.Refs, shuffled.Refs...)
		b2, err := json.Marshal(shuffled)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(b1, b2) {
			t.Errorf("%s: order or duplicates changed the bytes:\n%s\n%s", f.Unit, b1, b2)
		}
	}
}

// multiFileFragment is an exact unit over two files, listed out of order.
func multiFileFragment() *Fragment {
	return &Fragment{
		Unit: "core/src/main", Tier: Exact, Extractor: "compiler", Version: "1",
		Files: []File{{Path: "z.x", Digest: "sha256:z"}, {Path: "a.x", Digest: "sha256:a"}},
		Decls: []Decl{
			{Symbol: symShop, Kind: KindType, Name: "Shop", File: 0, Span: SpanOn(1, 1, 5)},
			{Symbol: symBase, Kind: KindType, Name: "Base", File: 1, Span: SpanOn(1, 1, 5)},
		},
		Refs: []Ref{{From: symShop, To: symBase, Rel: RelInherits, File: 0, Span: SpanOn(1, 20, 24), Grade: Bound}},
	}
}

func TestFragmentCanonicalRemapsFiles(t *testing.T) {
	f := multiFileFragment()
	f.Canonicalize()
	if f.Files[0].Path != "a.x" || f.Decls[0].Symbol != symBase || f.Decls[0].File != 0 || f.Decls[1].File != 1 || f.Refs[0].File != 1 {
		t.Errorf("canonical: %+v", f)
	}
}

func TestFragmentSchema(t *testing.T) {
	c := jsonschema.NewCompiler()
	doc, err := os.ReadFile("fragment.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	schemaDoc, err := jsonschema.UnmarshalJSON(bytes.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.AddResource("fragment.schema.json", schemaDoc); err != nil {
		t.Fatal(err)
	}
	sch, err := c.Compile("fragment.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []*Fragment{shopFragment(), cartFragment(), cartExact(), multiFileFragment()} {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if err := sch.Validate(v); err != nil {
			t.Errorf("%s: %v\n%s", f.Unit, err, b)
		}
	}
	for name, bad := range map[string]string{
		"no files":       `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[]}`,
		"bad tier":       `{"unit":"a","tier":"fuzzy","extractor":"x","version":"1","files":[{"path":"a"}]}`,
		"absolute path":  `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"/a"}]}`,
		"bad span":       `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"symbols":["l . . . A#"],"decls":[{"sym":0,"kind":"type","name":"A","span":[1,2]}]}`,
		"bad symbol":     `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"symbols":["A#"]}`,
		"anchor no kind": `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"mentions":[{"kind":"anchor","text":"X"}]}`,
		"unknown field":  `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"nodes":[]}`,
	} {
		v, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(bad)))
		if err != nil {
			t.Fatal(err)
		}
		if sch.Validate(v) == nil {
			t.Errorf("schema accepted %s", name)
		}
		var f Fragment
		if json.Unmarshal([]byte(bad), &f) == nil {
			t.Errorf("UnmarshalJSON accepted %s", name)
		}
	}
}

func TestFragmentUnmarshalRejectsBadIndices(t *testing.T) {
	for name, bad := range map[string]string{
		"symbol index": `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"symbols":["l . . . A#"],"refs":[{"to":3,"rel":"call"}]}`,
		"file index":   `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"symbols":["l . . . A#"],"refs":[{"to":0,"rel":"call","file":1}]}`,
		"no rel":       `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"symbols":["l . . . A#"],"refs":[{"to":0,"rel":""}]}`,
		"bad grade":    `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"}],"anchors":[{"kind":"env","name":"X","rel":"uses","grade":"sure"}]}`,
		"dup file":     `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a"},{"path":"a"}]}`,
		"backslash":    `{"unit":"a","tier":"exact","extractor":"x","version":"1","files":[{"path":"a\\b"}]}`,
	} {
		var f Fragment
		if err := json.Unmarshal([]byte(bad), &f); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestGradesAndTiers(t *testing.T) {
	for _, g := range []Grade{Bound, Declared, Inferred, Ambiguous} {
		b, _ := json.Marshal(g)
		var back Grade
		if err := json.Unmarshal(b, &back); err != nil || back != g {
			t.Errorf("%v round trip: %s %v", g, b, err)
		}
	}
	if !Bound.Grounded() || !Declared.Grounded() || Inferred.Grounded() || Ambiguous.Grounded() {
		t.Error("Grounded")
	}
	if !Bound.Stronger(Declared) || Inferred.Stronger(Declared) || !Ambiguous.Stronger(0) {
		t.Error("Stronger")
	}
	var tally Tally
	if tally.Complete() {
		t.Error("an empty tally is complete")
	}
	tally.Add(Bound)
	tally.Add(Declared)
	if !tally.Complete() || tally.Total() != 2 {
		t.Error("bound+declared is complete")
	}
	tally.Add(Inferred)
	if tally.Complete() {
		t.Error("an inferred edge makes an answer incomplete")
	}
	if Exact.DefaultGrade() != Bound || Syntactic.DefaultGrade() != Declared {
		t.Error("DefaultGrade")
	}
	if _, err := json.Marshal(Grade(0)); err == nil {
		t.Error("the zero grade encoded")
	}
}
