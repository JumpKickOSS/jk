package report

import (
	"strings"
	"testing"

	"example.com/ledger/ledger"
)

func TestRenderShowsClosingBalance(t *testing.T) {
	l := ledger.New()
	if err := l.Transfer("x", "acme", 700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := For(l, "acme").Render(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "Closing balance: 700") {
		t.Fatalf("statement:\n%s", b.String())
	}
}
