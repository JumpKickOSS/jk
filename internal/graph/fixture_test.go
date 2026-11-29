package graph

import (
	"slices"
	"strings"
	"testing"
)

// A small two-file workspace in a made-up language "lang":
//
//	shop/Shop.x   type Shop inherits Base (by name), total(+1), total(+2)
//	shop/Base.x   type Base, run()
//	shop/Cart.x   type Cart, checkout() calling Shop#total and Shop#run
const (
	symShop     = "lang . . . shop/Shop#"
	symTotal1   = "lang . . . shop/Shop#total(+1)."
	symTotal2   = "lang . . . shop/Shop#total(+2)."
	symBase     = "lang . . . shop/Base#"
	symRun      = "lang . . . shop/Base#run()."
	symCart     = "lang . . . shop/Cart#"
	symCheckout = "lang . . . shop/Cart#checkout()."
	symLib      = "lang maven lib 1.0 lib/Money#"
)

func file(path string) []File {
	return []File{{Path: path, Digest: "sha256:" + strings.ReplaceAll(path, "/", "_"), Kind: "code"}}
}

func shopFragment() *Fragment {
	return &Fragment{
		Unit: "shop/Shop.x", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("shop/Shop.x"),
		Decls: []Decl{
			{Symbol: symShop, Kind: KindType, Subkind: "class", Name: "Shop", Visibility: VisPublic, Span: SpanOn(1, 7, 11), Extent: Span{Pos{1, 1}, Pos{9, 2}}},
			{Symbol: symTotal1, Kind: KindMethod, Name: "total", Parent: symShop, Span: SpanOn(3, 7, 12)},
			{Symbol: symTotal2, Kind: KindMethod, Name: "total", Parent: symShop, Span: SpanOn(6, 7, 12)},
		},
		Mentions: []Mention{
			{From: symShop, Kind: MentionQualified, Text: "shop.Base", Rel: RelInherits, Span: SpanOn(1, 20, 24)},
		},
		Refs: []Ref{
			{From: symTotal1, To: symLib, Rel: RelTypeRef, Span: SpanOn(3, 1, 6)},
		},
	}
}

func baseFragment() *Fragment {
	return &Fragment{
		Unit: "shop/Base.x", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("shop/Base.x"),
		Decls: []Decl{
			{Symbol: symBase, Kind: KindType, Name: "Base", Span: SpanOn(1, 7, 11)},
			{Symbol: symRun, Kind: KindMethod, Name: "run", Parent: symBase, Span: SpanOn(2, 7, 10)},
		},
	}
}

func cartFragment() *Fragment {
	return &Fragment{
		Unit: "shop/Cart.x", Tier: Syntactic, Extractor: "scan", Version: "1", Files: file("shop/Cart.x"),
		Decls: []Decl{
			{Symbol: symCart, Kind: KindType, Name: "Cart", Span: SpanOn(1, 7, 11)},
			{Symbol: symCheckout, Kind: KindMethod, Name: "checkout", Parent: symCart, Span: SpanOn(2, 7, 15)},
		},
		Mentions: []Mention{
			{From: symCheckout, Kind: MentionMember, Text: "shop.Shop#total", Span: SpanOn(3, 10, 15)},
			{From: symCheckout, Kind: MentionMember, Text: "shop.Shop#total", Disambiguator: "+2", Span: SpanOn(4, 10, 15)},
			{From: symCheckout, Kind: MentionMember, Text: "shop.Shop#run", Span: SpanOn(5, 10, 13)},
			{From: symCheckout, Kind: MentionName, Text: "shop", Span: SpanOn(6, 1, 5)},
			{From: symCheckout, Kind: MentionName, Text: "total", Span: SpanOn(7, 1, 6)},
			{From: symCheckout, Kind: MentionName, Text: "total", Unique: true, Span: SpanOn(8, 1, 6)},
			{From: symCheckout, Kind: MentionQualified, Text: "shop.Nope", Span: SpanOn(9, 1, 5)},
			{Kind: MentionFile, Text: "Shop.x", Span: SpanOn(10, 1, 7)},
			{Kind: MentionModule, Text: "shop/Base", Suffixes: []string{".y", ".x"}, Span: SpanOn(11, 1, 7)},
			{Kind: MentionFile, Text: "../nowhere.x", Span: SpanOn(12, 1, 7)},
		},
	}
}

// cartExact is the compiler's view of Cart: the first total call bound to
// overload +1 at the same span the scanner saw it.
func cartExact() *Fragment {
	return &Fragment{
		Unit: "shop", Tier: Exact, Extractor: "compiler", Version: "1", Files: file("shop/Cart.x"),
		Decls: []Decl{
			{Symbol: symCart, Kind: KindType, Subkind: "class", Name: "Cart", Span: SpanOn(1, 7, 11)},
			{Symbol: symCheckout, Kind: KindMethod, Name: "checkout", Parent: symCart, Span: SpanOn(2, 7, 15), Signature: "void checkout()"},
		},
		Refs: []Ref{
			{From: symCheckout, To: symTotal1, Rel: RelCall, Span: SpanOn(3, 10, 15)},
		},
	}
}

func link(t *testing.T, frags ...*Fragment) *Graph {
	t.Helper()
	l := NewLinker("test")
	for _, f := range frags {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Graph()
}

// edgeLines renders edges one per line for comparison.
func edgeLines(edges []Edge) []string {
	var out []string
	for _, e := range edges {
		s := e.From + " -" + e.Rel + "-> " + e.To + " " + e.Grade.String() + " " + e.File + ":" + e.Span.String()
		if e.Context != "" {
			s += " ctx=" + e.Context
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func allEdges(g *Graph) []string {
	var es []Edge
	g.Edges(func(e Edge) bool { es = append(es, e); return true })
	return edgeLines(es)
}

func allNodes(g *Graph) []string {
	var out []string
	g.Nodes(func(n Node) bool {
		out = append(out, strings.Join([]string{n.ID, n.Type.String(), n.Name, string(n.Kind), n.File, n.Span.String(), n.Parent, n.Signature}, "|"))
		return true
	})
	return out
}
