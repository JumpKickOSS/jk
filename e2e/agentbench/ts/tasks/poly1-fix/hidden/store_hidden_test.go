package store

import (
	"testing"
	"time"
)

func TestHiddenCancelRecordsTheTime(t *testing.T) {
	at := time.Date(2026, 5, 6, 7, 8, 9, 0, time.UTC)
	s := New(func() time.Time { return at })
	o := s.Create("ada", []Item{{SKU: "tea", Qty: 1, UnitCents: 1}})
	c, err := s.Cancel(o.ID)
	if err != nil || c.CancelledAt == nil || !c.CancelledAt.Equal(at) || c.Status != Cancelled {
		t.Fatalf("Cancel: %+v %v", c, err)
	}
	g, _ := s.Get(o.ID)
	if g.CancelledAt == nil || !g.CancelledAt.Equal(at) {
		t.Fatalf("Get after Cancel: %+v", g)
	}
}
