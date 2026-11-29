// Package payroll pays staff.
package payroll

import "example.com/ledger/ledger"

// Pay moves each salary from the payroll account, and notes the run in the journal.
func Pay(l *ledger.Ledger, j *ledger.Journal, salaries map[string]int64) error {
	for who, cents := range salaries {
		if err := l.Transfer("payroll", who, cents); err != nil {
			return err
		}
	}
	j.Post("payroll run")
	return nil
}
