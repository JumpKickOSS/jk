package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/shop/server/internal/api"
	"example.com/shop/server/internal/store"
)

func TestRun(t *testing.T) {
	s := store.New(time.Now)
	s.Create("ada", []store.Item{{SKU: "tea", Qty: 2, UnitCents: 450}})
	srv := httptest.NewServer(api.Handler(s, "USD"))
	defer srv.Close()
	t.Setenv("SHOP_API_URL", srv.URL)
	t.Setenv("SHOP_REQUEST_TIMEOUT_MS", "2000")
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"list"}, "1\tada\topen\t900 USD\n"},
		{[]string{"show", "1"}, "1\tada\topen\t900 USD\n"},
		{[]string{"cancel", "1"}, "cancelled 1\n"},
		{[]string{"show", "1"}, "1\tada\tcancelled\t900 USD\n"},
	}
	for _, c := range cases {
		var out strings.Builder
		if err := run(c.args, &out); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		if out.String() != c.want {
			t.Fatalf("%v: %q, want %q", c.args, out.String(), c.want)
		}
	}
	if err := run([]string{"show", "9"}, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("show 9: %v", err)
	}
}
