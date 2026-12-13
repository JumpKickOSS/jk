package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/shop/server/internal/store"
)

func server(t *testing.T) *httptest.Server {
	t.Helper()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	srv := httptest.NewServer(Handler(store.New(func() time.Time { return now }), "USD"))
	t.Cleanup(srv.Close)
	return srv
}

func do(t *testing.T, method, url, body string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestOrdersAPI(t *testing.T) {
	srv := server(t)
	cases := []struct {
		method, path, body string
		status             int
		check              func(map[string]any) bool
	}{
		{"GET", "/api/health", "", 200, func(m map[string]any) bool { return m["status"] == "ok" }},
		{"POST", "/api/v2/orders", `{"customer":"ada","items":[{"sku":"tea","qty":2,"unit_cents":450}]}`, 201,
			func(m map[string]any) bool {
				return m["id"] == "1" && m["total_cents"] == 900.0 && m["currency"] == "USD"
			}},
		{"POST", "/api/v2/orders", `{"customer":""}`, 400, nil},
		{"GET", "/api/v2/orders/1", "", 200, func(m map[string]any) bool { return m["status"] == "open" }},
		{"GET", "/api/v2/orders/7", "", 404, nil},
		{"POST", "/api/v2/orders/1/cancel", "", 200,
			func(m map[string]any) bool { return m["status"] == "cancelled" && m["cancelled_at"] != nil }},
		{"POST", "/api/v2/orders/1/cancel", "", 409, nil},
	}
	for _, c := range cases {
		status, body := do(t, c.method, srv.URL+c.path, c.body)
		if status != c.status {
			t.Fatalf("%s %s: status %d, want %d (%v)", c.method, c.path, status, c.status, body)
		}
		if c.check != nil && !c.check(body) {
			t.Fatalf("%s %s: body %v", c.method, c.path, body)
		}
	}
}

func TestListIsOldestFirst(t *testing.T) {
	srv := server(t)
	for _, who := range []string{"ada", "bob", "cy"} {
		do(t, "POST", srv.URL+"/api/v2/orders", `{"customer":"`+who+`","items":[{"sku":"x","qty":1,"unit_cents":1}]}`)
	}
	resp, err := http.Get(srv.URL + "/api/v2/orders")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var list []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0]["customer"] != "ada" || list[2]["customer"] != "cy" {
		t.Fatalf("list %v", list)
	}
}
