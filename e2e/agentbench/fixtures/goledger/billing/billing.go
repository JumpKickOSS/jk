// Package billing charges customers.
package billing

import (
	"fmt"

	"example.com/ledger/ledger"
)

// Revenue is the account charges are credited to.
const Revenue = "revenue"

// Charge debits the customer and credits revenue.
func Charge(l *ledger.Ledger, customer string, cents int64) error {
	if cents <= 0 {
		return fmt.Errorf("billing: charge of %d cents", cents)
	}
	if err := l.Post(ledger.Entry{Account: customer, Cents: -cents, Memo: "charge"}); err != nil {
		return err
	}
	return l.Post(ledger.Entry{Account: Revenue, Cents: cents, Memo: "charge " + customer})
}

// Invoice is what a customer owes.
type Invoice struct {
	Customer string
	Lines    []int64
}

// Total sums the invoice lines.
func (i Invoice) Total() int64 {
	var t int64
	for _, c := range i.Lines {
		t += c
	}
	return t
}

// Bill charges an invoice's total.
func Bill(l *ledger.Ledger, inv Invoice) error {
	return Charge(l, inv.Customer, inv.Total())
}
