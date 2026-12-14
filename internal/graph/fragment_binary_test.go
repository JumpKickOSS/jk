package graph

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
)

func binaryCases() []*Fragment {
	r := rand.New(rand.NewPCG(3, 4))
	out := []*Fragment{shopFragment(), baseFragment(), cartFragment(), cartExact()}
	for i := 0; i < 40; i++ {
		tier := Syntactic
		if i%3 == 0 {
			tier = Exact
		}
		out = append(out, richFragment(r, fmt.Sprintf("d/f%d.x", i), tier, i))
	}
	out = append(out, benchFragment(r, 5, 0))
	tagged := shopFragment()
	tagged.Decls[0].Tags = []string{"final", "Deprecated"}
	tagged.Decls[0].Doc = "A shop. With ünïcode `quotes`."
	tagged.Mentions = append(tagged.Mentions, Mention{Kind: MentionModule, Text: "a/b", Suffixes: []string{".ts", "/index.ts"},
		DeclKinds: []DeclKind{KindType}, Span: Span{Pos{2, 3}, Pos{4, 1}}},
		Mention{Kind: MentionAnchor, AnchorKind: AnchorRoute, Text: "GET /x", Literal: true, Unique: true, Span: LineSpan(9)})
	tagged.Requests = []RequestFact{{From: symShop, Text: "* /orders", Scope: "ts:src/http#HttpClient.get#0", Span: LineSpan(10)},
		{Text: "POST /orders/{}", Scope: "go:example.com/m/p.call#2", Span: LineSpan(4)}}
	mounted := shopFragment()
	mounted.Anchors = append(mounted.Anchors, AnchorFact{Kind: AnchorRoute, Name: "GET /users", Rel: RelDefines, Grade: Declared,
		Span: LineSpan(3), Scope: "web/routes/users#default"})
	mounted.Mounts = []MountFact{{Scope: "web/routes/users#default", Prefix: "/api", Span: LineSpan(5)},
		{Scope: "b", Under: "a", Unknown: true, Fallback: true, Span: LineSpan(2)},
		{Scope: "ts:src/http#HttpClient.get#0", Prefix: "/api", Method: "GET", Client: true, Span: LineSpan(7)}}
	stopped := shopFragment() // a parse a limit stopped
	stopped.Files[0].Partial, stopped.Files[0].Stopped = true, true
	return append(out, tagged, mounted, stopped)
}

// The binary form carries exactly the JSON form's facts.
func TestFragmentBinaryRoundTrip(t *testing.T) {
	for _, f := range binaryCases() {
		b, err := f.MarshalBinary()
		if err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		var back Fragment
		if err := back.UnmarshalBinary(b); err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		j1, err1 := f.MarshalJSON()
		j2, err2 := back.MarshalJSON()
		if err1 != nil || err2 != nil || !bytes.Equal(j1, j2) {
			t.Fatalf("%s: binary round trip changed the facts:\n%s\n%s", f.Unit, j1, j2)
		}
		again, _ := back.MarshalBinary()
		if !bytes.Equal(b, again) {
			t.Fatalf("%s: re-encoding differs", f.Unit)
		}
	}
}

// Equal facts are equal bytes, whatever order they were added in.
func TestFragmentBinaryDeterministic(t *testing.T) {
	f := richFragment(rand.New(rand.NewPCG(1, 1)), "a.x", Syntactic, 1)
	g := f.Clone()
	r := rand.New(rand.NewPCG(2, 2))
	r.Shuffle(len(g.Decls), func(i, j int) { g.Decls[i], g.Decls[j] = g.Decls[j], g.Decls[i] })
	r.Shuffle(len(g.Mentions), func(i, j int) { g.Mentions[i], g.Mentions[j] = g.Mentions[j], g.Mentions[i] })
	g.Refs = append(g.Refs, g.Refs...)
	a, _ := f.MarshalBinary()
	b, _ := g.MarshalBinary()
	if !bytes.Equal(a, b) {
		t.Error("reordered facts encode differently")
	}
}

// Damaged bytes fail cleanly: no panic, no huge allocation, an error.
func TestFragmentBinaryDamaged(t *testing.T) {
	b, err := cartFragment().MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var f Fragment
	for n := 0; n < len(b); n++ {
		if err := f.UnmarshalBinary(b[:n]); err == nil {
			t.Fatalf("a %d-byte prefix decoded", n)
		}
	}
	if err := f.UnmarshalBinary(append(bytes.Clone(b), 0)); err == nil {
		t.Error("trailing bytes accepted")
	}
	if err := f.UnmarshalBinary([]byte("JSON")); !errors.Is(err, ErrFragmentBinary) {
		t.Errorf("bad magic: %v", err)
	}
	r := rand.New(rand.NewPCG(5, 5))
	for i := 0; i < 2000; i++ {
		d := bytes.Clone(b)
		d[4+r.IntN(len(d)-4)] ^= byte(1 + r.IntN(255))
		_ = f.UnmarshalBinary(d) // must not panic
	}
}

func FuzzFragmentBinary(f *testing.F) {
	for _, c := range binaryCases()[:6] {
		b, _ := c.MarshalBinary()
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var fr Fragment
		if fr.UnmarshalBinary(data) != nil {
			return
		}
		b, err := fr.MarshalBinary()
		if err != nil {
			t.Fatalf("a decoded fragment does not encode: %v", err)
		}
		var again Fragment
		if err := again.UnmarshalBinary(b); err != nil {
			t.Fatalf("re-decode: %v", err)
		}
	})
}

// BenchmarkFragmentCodec compares the binary and JSON forms on the synthetic
// workspace's fragments (100 occurrences each): bytes per fragment, encode
// and decode time.
func BenchmarkFragmentCodec(b *testing.B) {
	r := rand.New(rand.NewPCG(42, 42))
	var frags []*Fragment
	for i := 0; i < 200; i++ {
		frags = append(frags, benchFragment(r, i, 0))
	}
	var bins, jsons [][]byte
	binBytes, jsonBytes := 0, 0
	for _, f := range frags {
		bb, err := f.MarshalBinary()
		if err != nil {
			b.Fatal(err)
		}
		jb, err := f.MarshalJSON()
		if err != nil {
			b.Fatal(err)
		}
		bins, jsons = append(bins, bb), append(jsons, jb)
		binBytes += len(bb)
		jsonBytes += len(jb)
	}
	for _, c := range []struct {
		name  string
		data  [][]byte
		size  int
		dec   func([]byte) error
		enc   func(*Fragment) ([]byte, error)
		bytes int
	}{
		{name: "binary", data: bins, size: binBytes, dec: func(d []byte) error { var f Fragment; return f.UnmarshalBinary(d) },
			enc: (*Fragment).MarshalBinary},
		{name: "json", data: jsons, size: jsonBytes, dec: func(d []byte) error { var f Fragment; return f.UnmarshalJSON(d) },
			enc: (*Fragment).MarshalJSON},
	} {
		b.Run("decode-"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(c.size / len(c.data)))
			i := 0
			for b.Loop() {
				if err := c.dec(c.data[i%len(c.data)]); err != nil {
					b.Fatal(err)
				}
				i++
			}
			b.ReportMetric(float64(c.size)/float64(len(c.data)), "B/frag")
		})
		b.Run("encode-"+c.name, func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				if _, err := c.enc(frags[i%len(frags)]); err != nil {
					b.Fatal(err)
				}
				i++
			}
		})
	}
}

// The JSON form carries every fact the binary cases hold too: a request through a client
// wrapper (its scope), a client mount (its method), a route's router.
func TestFragmentJSONRoundTripOfBinaryCases(t *testing.T) {
	for _, f := range binaryCases() {
		b, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		var back Fragment
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatalf("%s: %v", f.Unit, err)
		}
		want := f.Clone()
		want.Canonicalize()
		if !reflect.DeepEqual(&back, want) {
			t.Errorf("%s: JSON round trip:\n%+v\nwant\n%+v", f.Unit, back, *want)
		}
	}
}
