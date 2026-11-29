package report

import (
	"reflect"
	"strings"
	"testing"

	"example.com/ledger/ledger"
)

func TestHiddenTotalRenamedToBalance(t *testing.T) {
	l := ledger.New()
	if err := l.Transfer("x", "acme", 700); err != nil {
		t.Fatal(err)
	}
	s := For(l, "acme")
	if s.Balance() != 700 {
		t.Fatalf("balance %d", s.Balance())
	}
	var b strings.Builder
	if err := s.Render(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "Closing balance: 700") {
		t.Fatalf("statement:\n%s", b.String())
	}
	if _, ok := reflect.TypeOf(s).MethodByName("Total"); ok {
		t.Fatal("Statement still has a Total method")
	}
}
