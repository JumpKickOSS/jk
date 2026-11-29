// Command ledgerd runs a day of the ledger and prints a statement.
package main

import (
	"fmt"
	"os"

	"example.com/ledger/billing"
	"example.com/ledger/ledger"
	"example.com/ledger/payroll"
	"example.com/ledger/refunds"
	"example.com/ledger/report"
)

func main() {
	j := &ledger.Journal{}
	l := ledger.New(ledger.JournalSink{J: j})
	must(l.Post(ledger.Entry{Account: "payroll", Cents: 100000, Memo: "funding"}))
	must(billing.Bill(l, billing.Invoice{Customer: "acme", Lines: []int64{1200, 800}}))
	must(refunds.Refunder{L: l, Journal: j}.Refund("acme", 300))
	must(payroll.Pay(l, j, map[string]int64{"ana": 5000}))
	must(report.For(l, "acme").Render(os.Stdout))
	fmt.Println(len(j.Lines()), "journal lines")
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
