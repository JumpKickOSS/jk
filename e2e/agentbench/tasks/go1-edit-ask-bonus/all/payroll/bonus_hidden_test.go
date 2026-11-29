package payroll

import (
	"testing"

	"example.com/ledger/ledger"
)

func TestHiddenBonusIsOneTransfer(t *testing.T) {
	l := ledger.New()
	if err := Bonus(l, "ana", 500); err != nil {
		t.Fatal(err)
	}
	if l.Balance("payroll") != -500 || l.Balance("ana") != 500 || len(l.Entries()) != 2 {
		t.Fatalf("payroll %d, ana %d, entries %d", l.Balance("payroll"), l.Balance("ana"), len(l.Entries()))
	}
}
