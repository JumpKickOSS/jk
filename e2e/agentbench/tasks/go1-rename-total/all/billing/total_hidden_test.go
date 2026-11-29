package billing

import "testing"

func TestHiddenInvoiceTotalStays(t *testing.T) {
	if got := (Invoice{Lines: []int64{2, 3}}).Total(); got != 5 {
		t.Fatalf("total %d", got)
	}
}
