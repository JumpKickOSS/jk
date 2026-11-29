// Package ledger keeps balances as a list of posted entries.
package ledger

import (
	"errors"
	"fmt"
)

// Entry moves Cents into (positive) or out of (negative) one account.
type Entry struct {
	Account string
	Cents   int64
	Memo    string
}

// ErrEmptyAccount is returned for an entry without an account.
var ErrEmptyAccount = errors.New("ledger: entry has no account")

// Ledger holds the posted entries and the sinks that hear about each one.
type Ledger struct {
	entries []Entry
	sinks   []Sink
}

// New returns an empty ledger that tells every sink about each posted entry.
func New(sinks ...Sink) *Ledger {
	return &Ledger{sinks: sinks}
}

// Post records one entry and tells the sinks.
func (l *Ledger) Post(e Entry) error {
	if e.Account == "" {
		return ErrEmptyAccount
	}
	l.entries = append(l.entries, e)
	for _, s := range l.sinks {
		s.Accept(e)
	}
	return nil
}

// Transfer moves cents from one account to another as two entries.
func (l *Ledger) Transfer(from, to string, cents int64) error {
	if err := l.Post(Entry{Account: from, Cents: -cents, Memo: "transfer to " + to}); err != nil {
		return err
	}
	return l.Post(Entry{Account: to, Cents: cents, Memo: "transfer from " + from})
}

// Balance sums an account's entries.
func (l *Ledger) Balance(account string) int64 {
	var sum int64
	for _, e := range l.entries {
		if e.Account == account {
			sum += e.Cents
		}
	}
	return sum
}

// Entries returns a copy of the posted entries, oldest first.
func (l *Ledger) Entries() []Entry {
	return append([]Entry(nil), l.entries...)
}

// String describes the ledger for logs.
func (l *Ledger) String() string {
	return fmt.Sprintf("ledger(%d entries)", len(l.entries))
}
