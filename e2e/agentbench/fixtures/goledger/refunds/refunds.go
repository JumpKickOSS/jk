// Package refunds gives money back.
package refunds

import (
	"example.com/ledger/billing"
	"example.com/ledger/ledger"
)

// Refunder pays refunds out of revenue.
type Refunder struct {
	L       *ledger.Ledger
	Journal *ledger.Journal
}

// Refund credits the customer and debits revenue, and notes it in the journal.
func (r Refunder) Refund(customer string, cents int64) error {
	if err := r.L.Post(ledger.Entry{Account: customer, Cents: cents, Memo: "refund"}); err != nil {
		return err
	}
	r.Journal.Post("refund " + customer)
	return r.L.Post(ledger.Entry{Account: billing.Revenue, Cents: -cents, Memo: "refund " + customer})
}
