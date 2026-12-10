package graph

import "testing"

// Ported from the Java AnchorsTest: each kind keys the spellings its surface
// treats as one.
func TestAnchorKeys(t *testing.T) {
	tests := []struct {
		kind, name, id string
	}{
		{"config", "shop.maxItems", "config:shop.maxitems"},
		{"config", "shop.max-items", "config:shop.maxitems"},
		{"config", "SHOP.MAX_ITEMS", "config:shop.maxitems"},
		{"env", "DATABASE_URL", "env:DATABASE_URL"},
		{"env", "database_url", "env:database_url"},
		{"route", "get /orders/{id}", "route:GET /orders/{}"},
		{"route", `GET orders/{orderId:\d+}/`, "route:GET /orders/{}"},
		{"route", "GET //orders/:id?x=1", "route:GET /orders/{}"},
		{"route", "GET /orders/<id>", "route:GET /orders/{}"},
		{"route", "/health", "route:* /health"},
		{"route", "POST /", "route:POST /"},
		{"table", "Billing.ORDERS", "table:billing.orders"},
		{"table", "public.orders", "table:orders"},
		{"column", "dbo.orders.status", "column:orders.status"},
		{"table", `"Orders"`, "table:Orders"},
		{"column", "`orders`.[Status]", "column:orders.Status"},
		{"column", "orders.STATUS", "column:orders.status"},
		{"port", "08080/tcp", "port:8080"},
		{"port", "0", "port:0"},
		{"ci.job", "  build  ", "ci.job:build"},
		{"image", "nginx:1.25", "image:nginx"},
		{"image", "docker.io/library/nginx@sha256:abc", "image:nginx"},
		{"image", "ghcr.io/Acme/shop:2.0", "image:ghcr.io/acme/shop"},
		{"image", "localhost:5000/shop", "image:localhost:5000/shop"},
		{"image", "localhost:5000/shop:1", "image:localhost:5000/shop"},
		{"service", "Postgres", "service:postgres"},
		{"job", " build ", "job:build"},
	}
	for _, tt := range tests {
		got, err := AnchorID(tt.kind, tt.name)
		if err != nil || got != tt.id {
			t.Errorf("AnchorID(%q, %q) = %q, %v; want %q", tt.kind, tt.name, got, err, tt.id)
		}
		if TypeOf(got) != AnchorNode || AnchorKindOf(got) != tt.kind {
			t.Errorf("%q: TypeOf %v, kind %q", got, TypeOf(got), AnchorKindOf(got))
		}
	}
	for _, bad := range []string{"Java", "", "file", "1x", "a b"} {
		if _, err := AnchorID(bad, "x"); err == nil {
			t.Errorf("AnchorID(%q) accepted", bad)
		}
	}
	if got := AnchorDisplay("config", "shop.maxItems"); got != "shop.max-items" {
		t.Errorf("display = %q", got)
	}
	if got := AnchorDisplay("config", "shop.max_items"); got != "shop.max-items" {
		t.Errorf("display = %q", got)
	}
}

func TestParseAnchor(t *testing.T) {
	tests := []struct {
		text string
		id   string
		ok   bool
	}{
		{"route:GET /orders/{id}", "route:GET /orders/{}", true},
		{"config:server.port", "config:server.port", true},
		{"OrderService:total", "", false},
		{"src/main/App.java:12", "", false},
		{"ci.job:build", "", false},
		{"cli:shop serve --port", "", false},
		{"route:", "", false},
	}
	for _, tt := range tests {
		id, ok := ParseAnchor(tt.text)
		if id != tt.id || ok != tt.ok {
			t.Errorf("ParseAnchor(%q) = %q, %v; want %q, %v", tt.text, id, ok, tt.id, tt.ok)
		}
	}
}

func TestRouteFits(t *testing.T) {
	tests := []struct {
		route, method, path string
		fits                bool
	}{
		{"route:GET /orders/{}", "GET", "/orders/42", true},
		{"route:GET /orders/{}", "POST", "/orders/42", false},
		{"route:* /orders/{}", "POST", "/orders/42", true},
		{"route:GET /orders/{}", "*", "/orders/42", true},
		{"route:GET /orders/**", "GET", "/orders/1/items/2", true},
		{"route:GET /orders", "GET", "/orders/1", false},
		{"route:GET /orders/{}/items", "GET", "/orders/1", false},
		{"route:GET /orders/new", "GET", "/orders/{}", false},
	}
	for _, tt := range tests {
		if got := parseRoute(tt.route).fits(tt.method, routeSegments(tt.path)); got != tt.fits {
			t.Errorf("%s fits %s %s = %v", tt.route, tt.method, tt.path, got)
		}
	}
}
