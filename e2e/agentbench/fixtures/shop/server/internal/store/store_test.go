package store

import (
	"errors"
	"testing"
	"time"
)

func clock() func() time.Time {
	t := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return func() time.Time { t = t.Add(time.Minute); return t }
}

func TestCreateListCancel(t *testing.T) {
	s := New(clock())
	a := s.Create("ada", []Item{{SKU: "tea", Qty: 2, UnitCents: 450}})
	b := s.Create("bob", []Item{{SKU: "cup", Qty: 1, UnitCents: 1200}, {SKU: "tea", Qty: 1, UnitCents: 450}})
	if got := len(s.List()); got != 2 {
		t.Fatalf("List: %d orders", got)
	}
	if a.TotalCents() != 900 || b.TotalCents() != 1650 {
		t.Fatalf("totals %d %d", a.TotalCents(), b.TotalCents())
	}
	c, err := s.Cancel(a.ID)
	if err != nil || c.Status != Cancelled || c.CancelledAt == nil {
		t.Fatalf("Cancel: %+v %v", c, err)
	}
	if _, err := s.Cancel(a.ID); !errors.Is(err, ErrCancelled) {
		t.Fatalf("second Cancel: %v", err)
	}
	if _, err := s.Get("99"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
}
