package ledger

// Sink hears about every posted entry.
type Sink interface {
	Accept(Entry)
}

// JournalSink writes each posted entry to a journal.
type JournalSink struct {
	J *Journal
}

// Accept writes the entry as a journal line.
func (s JournalSink) Accept(e Entry) {
	s.J.Post(e.Account + " " + e.Memo)
}
