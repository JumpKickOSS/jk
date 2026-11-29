package ledger

import "testing"

func TestTransferBalances(t *testing.T) {
	l := New()
	if err := l.Transfer("a", "b", 50); err != nil {
		t.Fatal(err)
	}
	if l.Balance("a") != -50 || l.Balance("b") != 50 {
		t.Fatalf("balances %d %d", l.Balance("a"), l.Balance("b"))
	}
}

func TestSinkHearsEachEntry(t *testing.T) {
	j := &Journal{}
	l := New(JournalSink{J: j})
	if err := l.Transfer("a", "b", 1); err != nil {
		t.Fatal(err)
	}
	if len(j.Lines()) != 2 {
		t.Fatalf("journal lines %v", j.Lines())
	}
}
