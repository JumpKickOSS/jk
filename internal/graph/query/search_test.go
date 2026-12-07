package query

import (
	"slices"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

func TestNameWords(t *testing.T) {
	for in, want := range map[string][]string{
		"claimFreeRoom":   {"claim", "free", "room"},
		"WEEKEND_PERCENT": {"weekend", "percent"},
		"HTTPServer":      {"http", "server"},
		"ApiErrors":       {"api", "errors"},
		"price":           {"price"},
		"v2Client":        {"v", "2", "client"},
		"":                nil,
	} {
		if got := nameWords(in); !slices.Equal(got, want) {
			t.Errorf("nameWords(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStem(t *testing.T) {
	for in, want := range map[string]string{
		"errors": "error", "passwords": "password", "queries": "query", "booked": "book", "classes": "class",
		"matches": "match", "status": "status", "pass": "pass", "bus": "bus", "rate": "rate", "used": "used",
	} {
		if got := stem(in); got != want {
			t.Errorf("stem(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTerms(t *testing.T) {
	aliases := map[string][]string{"PricingPolicy": {"tariff", "nightly rate"}, "FrontDesk": {"check-in"}}
	for _, c := range []struct {
		question string
		want     []string
	}{
		{"where is the weekend uplift applied", []string{"weekend", "uplift", "applied"}},
		{"what is the tariff", []string{"tariff", "pricingpolicy"}},
		{"which nightly rate applies", []string{"nightly", "rate", "applies", "pricingpolicy"}},
		{"is the rate nightly", []string{"rate", "nightly"}}, // a phrase alias needs its words in order
		{"who handles check-in", []string{"handles", "check", "frontdesk"}},
		{"how is it", []string{"how"}}, // stop words only: kept, so the question still searches
		{"Shop.total and Cart", []string{"shop", "total", "cart"}},
	} {
		if got := Terms(c.question, aliases); !slices.Equal(got, c.want) {
			t.Errorf("Terms(%q) = %q, want %q", c.question, got, c.want)
		}
	}
}

// A graph's index is built once per contents; each question gets its own view.
func TestSearchOfIsPerGraph(t *testing.T) {
	a, b := graph.NewLinker("a").Graph(), graph.NewLinker("b").Graph()
	if SearchOf(a).searchIndex != SearchOf(a).searchIndex {
		t.Error("a second SearchOf built the index again")
	}
	if SearchOf(a) == SearchOf(a) {
		t.Error("two questions share one view")
	}
	if SearchOf(b).g != b {
		t.Error("the view is not of its graph")
	}
}
