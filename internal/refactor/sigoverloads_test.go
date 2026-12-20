package refactor

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// A language that tells overloads apart by their parameter types: the fixture's ids name them, as
// the exact tier's do, so the proof finds the changed method under its new id.
const (
	olStore     = "lang . . . p/Store#"
	olHold2     = "lang . . . p/Store#hold(`String,int`)."
	olHold1     = "lang . . . p/Store#hold(String)."
	olShelf     = "lang . . . p/Shelf#"
	olShelfH2   = "lang . . . p/Shelf#hold(`String,int`)."
	olShelfH1   = "lang . . . p/Shelf#hold(String)."
	olShelfCtor = "lang . . . p/Shelf#`<init>`(int)."
	olDesk      = "lang . . . p/Desk#"
	olOrder     = "lang . . . p/Desk#order(`Store,String`)."
)

const olStoreSrc = `package p;

public interface Store {
  /** Holds qty of sku; see {@link #hold(String, int)} and {@link Store#hold}. */
  void hold(final String sku, final int qty);

  void hold(final String sku);
}
`

const olShelfSrc = `package p;

class Shelf implements Store {
  Shelf(int size) {}

  @Override
  public void hold(final String sku, final int qty) {}

  @Override
  public void hold(final String sku) {
    hold(sku, 1);
  }
}
`

const olDeskSrc = `package p;

class Desk {
  void order(Store s, String why) {
    s.hold("a", 2);
    s.hold("b");
    Runnable r = () -> s.hold("c", 3);
    Consumer<String> c = s::hold;
  }
}
`

// olTree is the fixture: an interface with two overloads, a class implementing both (one calling
// the other), and a class calling them, through a lambda and a method reference too.
func olTree(t *testing.T) (*tree, *graph.Graph) {
	tr := &tree{t: t, root: t.TempDir()}
	f := tr.file("src/p/Store.java", olStoreSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: olStore, Kind: graph.KindInterface, Name: "Store", Span: span(olStoreSrc, 3, "Store", 0)},
		{Symbol: olHold2, Kind: graph.KindMethod, Name: "hold", Parent: olStore, Span: span(olStoreSrc, 5, "hold", 0)},
		{Symbol: olHold1, Kind: graph.KindMethod, Name: "hold", Parent: olStore, Span: span(olStoreSrc, 7, "hold", 0)},
	}
	f.Refs = []graph.Ref{
		{From: olStore, To: olHold2, Rel: graph.RelReference, Span: span(olStoreSrc, 4, "hold", 0)},
		{From: olStore, To: olStore, Rel: graph.RelReference, Span: span(olStoreSrc, 4, "Store", 0)},
		{From: olStore, To: olHold2, Rel: graph.RelReference, Span: span(olStoreSrc, 4, "hold", 1)},
	}
	f = tr.file("src/p/Shelf.java", olShelfSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: olShelf, Kind: graph.KindType, Subkind: "class", Name: "Shelf", Span: span(olShelfSrc, 3, "Shelf", 0)},
		{Symbol: olShelfCtor, Kind: graph.KindConstructor, Name: "Shelf", Parent: olShelf, Span: span(olShelfSrc, 4, "Shelf", 0)},
		{Symbol: olShelfH2, Kind: graph.KindMethod, Name: "hold", Parent: olShelf, Span: span(olShelfSrc, 7, "hold", 0)},
		{Symbol: olShelfH1, Kind: graph.KindMethod, Name: "hold", Parent: olShelf, Span: span(olShelfSrc, 10, "hold", 0)},
	}
	f.Refs = []graph.Ref{
		{From: olShelf, To: olStore, Rel: graph.RelImplements, Span: span(olShelfSrc, 3, "Store", 0)},
		{From: olShelfH2, To: olHold2, Rel: graph.RelOverrides, Span: span(olShelfSrc, 7, "hold", 0)},
		{From: olShelfH1, To: olHold1, Rel: graph.RelOverrides, Span: span(olShelfSrc, 10, "hold", 0)},
		{From: olShelfH1, To: olShelfH2, Rel: graph.RelCall, Span: span(olShelfSrc, 11, "hold", 0)},
	}
	f = tr.file("src/p/Desk.java", olDeskSrc, graph.Exact)
	f.Decls = []graph.Decl{
		{Symbol: olDesk, Kind: graph.KindType, Subkind: "class", Name: "Desk", Span: span(olDeskSrc, 3, "Desk", 0)},
		{Symbol: olOrder, Kind: graph.KindMethod, Name: "order", Parent: olDesk, Span: span(olDeskSrc, 4, "order", 0)},
	}
	f.Refs = []graph.Ref{
		{From: olOrder, To: olHold2, Rel: graph.RelCall, Span: span(olDeskSrc, 5, "hold", 0)},
		{From: olOrder, To: olHold1, Rel: graph.RelCall, Span: span(olDeskSrc, 6, "hold", 0)},
		{From: olOrder, To: olHold2, Rel: graph.RelCall, Span: span(olDeskSrc, 7, "hold", 0)},
		{From: olOrder, To: olHold1, Rel: graph.RelCall, Span: span(olDeskSrc, 8, "hold", 0)},
	}
	return tr, tr.graph()
}

func TestPlanSignatureOverloads(t *testing.T) {
	tests := []struct {
		name, address string
		params        []string
		after         map[string]string // the files after, by path; those absent unedited
		notDone       []string
		summary       string
		refused       string
	}{
		{name: "a new last parameter: final where every parameter is (and quoted so), the documentation link, the lambda, the overload left",
			address: "Store.hold(String,int)", params: []string{"...", `String reason <- why else "auto"`},
			after: map[string]string{
				"src/p/Store.java": strings.NewReplacer("{@link #hold(String, int)}", "{@link #hold(String, int, String)}",
					"void hold(final String sku, final int qty);", "void hold(final String sku, final int qty, final String reason);").Replace(olStoreSrc),
				"src/p/Shelf.java": strings.NewReplacer("public void hold(final String sku, final int qty) {}", "public void hold(final String sku, final int qty, final String reason) {}",
					"hold(sku, 1);", `hold(sku, 1, "auto");`).Replace(olShelfSrc),
				"src/p/Desk.java": strings.NewReplacer(`s.hold("a", 2);`, `s.hold("a", 2, why);`, `s.hold("c", 3);`, `s.hold("c", 3, why);`).Replace(olDeskSrc),
			},
			summary: "Changed the parameters of Store.hold(String,int) to (final String sku, final int qty, final String reason): 2 declarations, 1 documentation link and 3 calls in 3 files."},
		{name: "a new last parameter in TypeScript's form, read as this language's",
			address: "Store.hold(String,int)", params: []string{"...", `reason: String <- why else "auto"`},
			after: map[string]string{
				"src/p/Store.java": strings.NewReplacer("{@link #hold(String, int)}", "{@link #hold(String, int, String)}",
					"void hold(final String sku, final int qty);", "void hold(final String sku, final int qty, final String reason);").Replace(olStoreSrc),
				"src/p/Shelf.java": strings.NewReplacer("public void hold(final String sku, final int qty) {}", "public void hold(final String sku, final int qty, final String reason) {}",
					"hold(sku, 1);", `hold(sku, 1, "auto");`).Replace(olShelfSrc),
				"src/p/Desk.java": strings.NewReplacer(`s.hold("a", 2);`, `s.hold("a", 2, why);`, `s.hold("c", 3);`, `s.hold("c", 3, why);`).Replace(olDeskSrc),
			},
			summary: `Read "reason: String" as "String reason", this language's declaration.`},
		{name: "an old parameter retyped in Go's form",
			address: "Store.hold(String,int)", params: []string{"sku", "qty long"},
			after: map[string]string{
				"src/p/Store.java": strings.NewReplacer("{@link #hold(String, int)}", "{@link #hold(String, long)}",
					"void hold(final String sku, final int qty);", "void hold(final String sku, final long qty);").Replace(olStoreSrc),
				"src/p/Shelf.java": strings.NewReplacer("public void hold(final String sku, final int qty) {}", "public void hold(final String sku, final long qty) {}").Replace(olShelfSrc),
			},
			summary: `Read "qty long" as "long qty", this language's declaration.`},
		{name: "a parameter removed and the other moved first",
			address: "Store.hold(String,int)", params: []string{"qty"},
			after: map[string]string{
				"src/p/Store.java": strings.NewReplacer("{@link #hold(String, int)}", "{@link #hold(int)}",
					"void hold(final String sku, final int qty);", "void hold(final int qty);").Replace(olStoreSrc),
				"src/p/Shelf.java": strings.NewReplacer("public void hold(final String sku, final int qty) {}", "public void hold(final int qty) {}",
					"hold(sku, 1);", "hold(1);").Replace(olShelfSrc),
				"src/p/Desk.java": strings.NewReplacer(`s.hold("a", 2);`, `s.hold(2);`, `s.hold("c", 3);`, `s.hold(3);`).Replace(olDeskSrc),
			}},
		// The Try: line keeps the new parameter, declared in Java's form (JK-8BDKN).
		{name: "a new parameter by its name alone: Try declares it with the type of its argument",
			address: "Store.hold(String,int)", params: []string{"...", `reason <- "auto"`},
			refused: `Try: signature(address="Store.hold(String,int)", params=["...", "String reason <- \"auto\""])`},
		{name: "a new parameter with no argument: Try offers its type's zero",
			address: "Store.hold(String,int)", params: []string{"...", "boolean force"},
			refused: `Try: signature(address="Store.hold(String,int)", params=["...", "boolean force <- false"])`},
		{name: "a method reference fixes the parameters a change moves",
			address: "Store.hold(String)", params: []string{"sku", "int n <- 1"},
			refused: "Nothing was edited: 1 use of Store.hold(String) cannot follow a change of its parameters: a method reference, whose functional interface fixes its parameters. " +
				"Only a change that keeps each parameter in its place (a new type or name) can keep it; write it as a call (a lambda that calls Store.hold(String)), then ask again.\n" +
				"  src/p/Desk.java:8  Consumer<String> c = s::hold;\nTry: usages(address=\"Store.hold(String)\")"},
		{name: "a retype keeps a method reference, listed as not edited",
			address: "Store.hold(String)", params: []string{"CharSequence sku"},
			after: map[string]string{
				"src/p/Store.java": strings.Replace(olStoreSrc, "void hold(final String sku);", "void hold(final CharSequence sku);", 1),
				"src/p/Shelf.java": strings.Replace(olShelfSrc, "public void hold(final String sku) {", "public void hold(final CharSequence sku) {", 1),
			},
			notDone: []string{"src/p/Desk.java:8 a method reference, whose functional interface fixes its parameters"}},
		{name: "a constructor is refused with the call that lists its uses",
			address: "Shelf.Shelf", params: []string{"size", "int depth <- 0"},
			refused: "Nothing was edited: Shelf.Shelf is the constructor of a class, and jkd changes the parameters of functions and methods only: " +
				"a constructor is also called where its name is not written (a subclass's constructor, an enum constant, a record's header). Change it by hand at each use:\n" +
				`Try: usages(address="Shelf.Shelf")`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tr, g := olTree(t)
			p, err := planSignature(g, tr.root, tc.address, tc.params, noneBuilt, nil, callform.MCP)
			if tc.refused != "" {
				var ref *refusal
				if !errors.As(err, &ref) || !strings.Contains(ref.msg, tc.refused) {
					t.Fatalf("got %v, want a refusal saying %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := sigApplied(t, tr.root, p)
			srcs := map[string]string{"src/p/Store.java": olStoreSrc, "src/p/Shelf.java": olShelfSrc, "src/p/Desk.java": olDeskSrc}
			for path, was := range srcs {
				want, ok := tc.after[path]
				if !ok {
					want = was
				}
				g, ok := got[path]
				if !ok {
					g = was
				}
				if g != want {
					t.Errorf("%s:\n%s\nwant:\n%s", path, g, want)
				}
			}
			var nd []string
			for _, s := range p.notDone {
				nd = append(nd, s.path+":"+strconv.Itoa(s.line)+" "+s.why)
			}
			if !slices.Equal(nd, tc.notDone) {
				t.Errorf("not done %q, want %q", nd, tc.notDone)
			}
			if tc.summary != "" && !slices.Contains(p.summaryLines(nil), tc.summary) {
				t.Errorf("summary %q, want a line %q", p.summaryLines(nil), tc.summary)
			}
			if len(p.siblings) != 2 {
				t.Errorf("overloads counted for the proof: %v", p.siblings)
			}
		})
	}
}

// The proof finds each changed method under the id its new parameters give it, and holds the
// overloads the change leaves to their uses.
func TestSignatureProofNewIDs(t *testing.T) {
	tr, g := olTree(t)
	p, err := planSignature(g, tr.root, "Store.hold(String,int)", []string{"...", `String reason <- "auto"`}, noneBuilt, nil, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	renamed := func(drop func(graph.Ref) bool) *graph.Graph {
		r := strings.NewReplacer(olHold2, "lang . . . p/Store#hold(`String,int,String`).", olShelfH2, "lang . . . p/Shelf#hold(`String,int,String`).")
		for _, f := range tr.frags {
			for i := range f.Decls {
				f.Decls[i].Symbol = r.Replace(f.Decls[i].Symbol)
			}
			f.Refs = slices.DeleteFunc(f.Refs, drop)
			for i := range f.Refs {
				f.Refs[i].From, f.Refs[i].To = r.Replace(f.Refs[i].From), r.Replace(f.Refs[i].To)
			}
		}
		return tr.graph()
	}
	if ok, why := p.prove(renamed(func(graph.Ref) bool { return false })); !ok {
		t.Fatalf("the change under its new ids does not prove: %s", why)
	}
	// A call of the overload left that the change took away: not proven.
	tr, g = olTree(t)
	p, err = planSignature(g, tr.root, "Store.hold(String,int)", []string{"...", `String reason <- "auto"`}, noneBuilt, nil, callform.MCP)
	if err != nil {
		t.Fatal(err)
	}
	after := renamed(func(r graph.Ref) bool { return r.To == olHold1 && r.Span.Start.Line == 6 })
	if ok, why := p.prove(after); ok || !strings.Contains(why, "an overload the change leaves, has other uses after it") {
		t.Errorf("a lost call of the overload proves: %v %s", ok, why)
	}
}

// A refused change names a declaration a lambda may implement unnamed, with the call that lists
// its type's uses.
func TestSignatureUnnamedLines(t *testing.T) {
	tr, g := olTree(t)
	p, err := planSignature(g, tr.root, "Store.hold(String,int)", []string{"...", `String reason <- "auto"`}, noneBuilt, nil, callform.CLI)
	if err != nil {
		t.Fatal(err)
	}
	// The interface's abstract method, read as one a lambda may implement: the first named.
	got := p.unnamedLines()
	if !strings.Contains(got, "\nMaybe why: src/p/Store.java:5: it is an abstract method of an interface") ||
		!strings.Contains(got, "; those keep the old parameters") || !strings.HasSuffix(got, "\nTry: jk code usages p.Store") {
		t.Errorf("unnamed lines: %q", got)
	}
	p.unnamed = nil
	if got := p.unnamedLines(); got != "" {
		t.Errorf("no unnamed implementation, and yet: %q", got)
	}
}

func TestListWhy(t *testing.T) {
	tests := []struct {
		args []syntactic.Arg
		want string
	}{
		{[]syntactic.Arg{{}, {Spread: true}}, "spreads a list into xs"},
		{[]syntactic.Arg{{}}, "passes one argument for xs, which may be its list or one value of it"},
		{[]syntactic.Arg{{}, {}}, "passes arguments for xs, whose list of its type cannot be written"},
	}
	for _, tc := range tests {
		if got := listWhy(tc.args, "xs"); got != tc.want {
			t.Errorf("listWhy(%v) = %q, want %q", tc.args, got, tc.want)
		}
	}
}
