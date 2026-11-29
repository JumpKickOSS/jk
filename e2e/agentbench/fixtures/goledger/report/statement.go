// Package report renders account statements.
package report

import (
	"embed"
	"io"
	"text/template"

	"example.com/ledger/ledger"
)

//go:embed templates/*.tmpl
var templates embed.FS

var statementTmpl = template.Must(template.ParseFS(templates, "templates/statement.tmpl"))

// Statement is one account's entries and balance.
type Statement struct {
	Account string
	Entries []ledger.Entry
}

// For builds the statement of one account.
func For(l *ledger.Ledger, account string) Statement {
	s := Statement{Account: account}
	for _, e := range l.Entries() {
		if e.Account == account {
			s.Entries = append(s.Entries, e)
		}
	}
	return s
}

// Total is the statement's closing balance.
func (s Statement) Total() int64 {
	var t int64
	for _, e := range s.Entries {
		t += e.Cents
	}
	return t
}

// Render writes the statement as text.
func (s Statement) Render(w io.Writer) error {
	return statementTmpl.Execute(w, s)
}
