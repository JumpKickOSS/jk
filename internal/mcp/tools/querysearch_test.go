package tools

import (
	"jumpkick.build/jk/internal/callform"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// A small hotel's code, shaped like the places plain-language questions missed when a question's
// words were matched only against whole names (JK-82FY2): each answer's words sit in a constant's
// words, a doc summary, an annotation, an alias or two hops away, while a distractor has a field
// whose name is the question's word exactly.
func searchFixture(t *testing.T) *graph.Graph {
	t.Helper()
	const (
		pricing  = "lang . . . core/PricingPolicy#"
		weekend  = "lang . . . core/PricingPolicy#WEEKEND_PERCENT."
		longStay = "lang . . . core/PricingPolicy#LONG_STAY_DISCOUNT_PERCENT."
		quote    = "lang . . . core/Quote#"
		discount = "lang . . . core/Quote#discount."
		price    = "lang . . . core/Quote#price."
		status   = "lang . . . core/ReservationStatus#"
		booked   = "lang . . . core/ReservationStatus#BOOKED."
		booking  = "lang . . . svc/BookingService#"
		book     = "lang . . . svc/BookingService#book()."
		avail    = "lang . . . svc/AvailabilityQueries#"
		claim    = "lang . . . svc/AvailabilityQueries#claimFreeRoom()."
		security = "lang . . . rest/SecurityConfiguration#"
		users    = "lang . . . rest/SecurityConfiguration#staffUsers()."
		desk     = "lang . . . rest/DeskController#"
		deskF    = "lang . . . rest/DeskController#desk."
		errs     = "lang . . . rest/ApiErrors#"
		notFound = "lang . . . rest/ApiErrors#notFound()."
		handler  = "lang . . . lib/ExceptionHandler#"
		page     = "lang . . . web/Book#"
		pageErr  = "lang . . . web/Book#error."
		cfgTest  = "lang . . . rest/SecurityConfigurationTest#"
		signTest = "lang . . . rest/SecurityConfigurationTest#staffSignsIn()."
	)
	decl := func(sym string, kind graph.DeclKind, name, parent string, line int, doc string) graph.Decl {
		return graph.Decl{Symbol: sym, Kind: kind, Name: name, Parent: parent, Span: graph.SpanOn(line, 1, 1+len(name)), Doc: doc}
	}
	core := frag("core/PricingPolicy.x", graph.Exact, "code")
	core.Decls = []graph.Decl{
		decl(pricing, graph.KindType, "PricingPolicy", "", 1, "The chain's rate rules."),
		decl(weekend, graph.KindConstant, "WEEKEND_PERCENT", pricing, 2, ""),
		decl(longStay, graph.KindConstant, "LONG_STAY_DISCOUNT_PERCENT", pricing, 3, ""),
	}
	q := frag("core/Quote.x", graph.Exact, "code")
	q.Decls = []graph.Decl{decl(quote, graph.KindType, "Quote", "", 1, ""),
		decl(discount, graph.KindField, "discount", quote, 2, ""), decl(price, graph.KindField, "price", quote, 3, "")}
	st := frag("core/ReservationStatus.x", graph.Exact, "code")
	st.Decls = []graph.Decl{decl(status, graph.KindEnum, "ReservationStatus", "", 1, ""), decl(booked, graph.KindConstant, "BOOKED", status, 2, "")}
	svc := frag("svc/BookingService.x", graph.Exact, "code")
	svc.Decls = []graph.Decl{decl(booking, graph.KindType, "BookingService", "", 1, ""), decl(book, graph.KindMethod, "book", booking, 2, "")}
	svc.Refs = []graph.Ref{{From: book, To: booked, Rel: graph.RelRead, Span: graph.SpanOn(3, 5, 11)},
		{From: book, To: claim, Rel: graph.RelCall, Span: graph.SpanOn(4, 5, 18)}}
	av := frag("svc/AvailabilityQueries.x", graph.Exact, "code")
	av.Decls = []graph.Decl{decl(avail, graph.KindType, "AvailabilityQueries", "", 1, "Which rooms are free for a stay."),
		decl(claim, graph.KindMethod, "claimFreeRoom", avail, 2, "")}
	sec := frag("rest/SecurityConfiguration.x", graph.Exact, "code")
	sec.Decls = []graph.Decl{decl(security, graph.KindType, "SecurityConfiguration", "", 1, "Guests are anonymous; the front desk signs in with a session cookie."),
		decl(users, graph.KindMethod, "staffUsers", security, 2, "")}
	dk := frag("rest/DeskController.x", graph.Exact, "code")
	dk.Decls = []graph.Decl{decl(desk, graph.KindType, "DeskController", "", 1, ""), decl(deskF, graph.KindField, "desk", desk, 2, "")}
	er := frag("rest/ApiErrors.x", graph.Exact, "code")
	er.Decls = []graph.Decl{decl(errs, graph.KindType, "ApiErrors", "", 1, ""), decl(notFound, graph.KindMethod, "notFound", errs, 3, "")}
	er.Refs = []graph.Ref{{From: notFound, To: handler, Rel: graph.RelReference, Context: "annotation", Span: graph.SpanOn(2, 2, 18)}}
	web := frag("web/Book.x", graph.Syntactic, "code")
	web.Decls = []graph.Decl{decl(page, graph.KindType, "Book", "", 1, ""), decl(pageErr, graph.KindField, "error", page, 2, "")}
	tst := frag("rest/SecurityConfigurationTest.x", graph.Exact, "code")
	tst.Decls = []graph.Decl{decl(cfgTest, graph.KindType, "SecurityConfigurationTest", "", 1, ""), decl(signTest, graph.KindMethod, "staffSignsIn", cfgTest, 2, "")}
	l := graph.NewLinker("search-test")
	for _, f := range []*graph.Fragment{core, q, st, svc, av, sec, dk, er, web, tst} {
		if err := l.Put(f); err != nil {
			t.Fatal(err)
		}
	}
	return l.Graph()
}

func TestQueryFindsAnswersByTheirWords(t *testing.T) {
	g := searchFixture(t)
	for _, c := range []struct {
		name, question string
		aliases        map[string][]string
		want, not      string
	}{
		// weekend-uplift: a project's alias names the type the outside word means.
		{"alias", "which rule sets the tariff of a night", map[string][]string{"PricingPolicy": {"tariff"}}, "core/PricingPolicy.x", ""},
		// weekend-uplift: a question's word is one word of a constant's name.
		{"constant word", "how much more does a weekend night cost", nil, "core/PricingPolicy.x:2", ""},
		// long-stay-discount: a constant that has every word of the question wins over a field named one of them.
		{"word share", "what discount does a long stay get", nil, "LONG_STAY_DISCOUNT_PERCENT", ""},
		// double-booking: the answer is two hops from what the question names.
		{"walk", "what happens once a reservation is booked", nil, "svc/AvailabilityQueries.x", ""},
		// staff-sign-in: the doc summary says it; the test that signs in is no seed.
		{"doc words", "where does the front desk sign in", nil, "rest/SecurityConfiguration.x:1", "SecurityConfigurationTest"},
		// problem-details: the annotation on a handler says it.
		{"annotation words", "which code handles exceptions", nil, "rest/ApiErrors.x", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			text, _ := queryText(g, query.SearchOf(g), c.question, c.aliases, 1500, callform.MCP)
			if !strings.Contains(text, c.want) {
				t.Errorf("%q: no %q in\n%s", c.question, c.want, text)
			}
			if c.not != "" && strings.Contains(text, c.not) {
				t.Errorf("%q: %q in\n%s", c.question, c.not, text)
			}
		})
	}
}

// A question that names code in its own spelling resolves it as before: Type.member.
func TestQueryResolvesCodeNames(t *testing.T) {
	g := searchFixture(t)
	text, _ := queryText(g, query.SearchOf(g), "who calls AvailabilityQueries.claimFreeRoom", nil, 1500, callform.MCP)
	if !strings.Contains(text, "BookingService.book() -call-> AvailabilityQueries.claimFreeRoom()") {
		t.Errorf("no call edge in\n%s", text)
	}
}

// Reading a type by its name shows its structure once: its constructor, which shares the name, is
// inside it, not a second answer (JK-82FY2: FrontDeskService's constructor was printed again
// after the type).
func TestReadTypeOmitsItsOwnConstructor(t *testing.T) {
	const (
		typ  = "lang . . . svc/Desk#"
		ctor = "lang . . . svc/Desk#`<init>`()."
	)
	f := frag("svc/Desk.x", graph.Exact, "code")
	f.Decls = []graph.Decl{
		{Symbol: typ, Kind: graph.KindType, Name: "Desk", Span: graph.SpanOn(1, 7, 11),
			Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: graph.Pos{Line: 4, Col: 2}}, Signature: "class Desk"},
		{Symbol: ctor, Kind: graph.KindConstructor, Name: "Desk", Parent: typ, Span: graph.SpanOn(2, 3, 7), Signature: "Desk()"},
	}
	l := graph.NewLinker("read-test")
	if err := l.Put(f); err != nil {
		t.Fatal(err)
	}
	text := readText(GraphView{Graph: l.Graph(), Root: t.TempDir()}, "Desk", "structure", 1500)
	if n := strings.Count(text, "Desk()"); n != 1 {
		t.Errorf("the constructor %d times in\n%s", n, text)
	}
}

// Reading a file the graph did not read says so instead of "no node matching", and still shows
// its lines when they are asked for.
func TestReadFileTheGraphDidNotRead(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := graph.NewLinker("read-unread")
	g := l.Graph().WithUnread([]graph.UnreadFile{{Path: "notes.txt", Reason: "no graph extractor reads its kind", Unsearched: true}})
	v := GraphView{Graph: g, Root: root}
	const lead = "Not complete: notes.txt was not read by the graph (no graph extractor reads its kind), so its declarations are unknown"
	if text := readText(v, "notes.txt", "", 1500); !strings.HasPrefix(text, lead) {
		t.Errorf("structure:\n%s", text)
	}
	if text := readText(v, "notes.txt#line=2,3", "", 1500); !strings.HasPrefix(text, lead) || !strings.Contains(text, "notes.txt:2-3\n2| two\n3| three") {
		t.Errorf("a range:\n%s", text)
	}
	if text := readText(v, "file:notes.txt", "content", 1500); !strings.Contains(text, "notes.txt\n  1| one\n  2| two\n  3| three") {
		t.Errorf("content:\n%s", text)
	}
}
