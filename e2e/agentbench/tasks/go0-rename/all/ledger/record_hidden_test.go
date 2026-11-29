package ledger

import (
	"reflect"
	"testing"
)

func TestHiddenPostRenamedToRecord(t *testing.T) {
	j := &Journal{}
	l := New(JournalSink{J: j})
	if err := l.Record(Entry{Account: "a", Cents: 1, Memo: "m"}); err != nil {
		t.Fatal(err)
	}
	j.Post("kept")
	if l.Balance("a") != 1 || len(j.Lines()) != 2 {
		t.Fatalf("balance %d, journal %v", l.Balance("a"), j.Lines())
	}
	if _, ok := reflect.TypeOf(l).MethodByName("Post"); ok {
		t.Fatal("Ledger still has a Post method")
	}
}
