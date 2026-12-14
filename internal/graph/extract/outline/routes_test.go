package outline

import (
	"slices"
	"strings"
	"testing"
)

// The requests a document or a script writes as text: curl commands (method from -X, --request,
// -I or a data option; URL with or without a scheme, quoted or not) and a method before a path
// or URL; what names no literal path, or expands a variable in it, is none.
func TestRouteWords(t *testing.T) {
	tests := []struct {
		name, path, src string
		want            []string
	}{
		{"readme curl lines", "README.md", "# Shop\n\n```sh\ncurl localhost:8080/api/orders\ncurl -X POST localhost:8080/api/orders -d '{\"a\":1}'\n" +
			"curl -XPOST 'http://localhost:8080/api/orders/1/cancel'\ncurl -sf -H 'Accept: json' \"https://shop.example.com/api/orders/1?x=1\"\n" +
			"curl -d @body.json http://h/api/carts\ncurl -I http://h/api/health | head\n```\n",
			[]string{"route? GET /api/orders 4:6-31 from file", "route? POST /api/orders 5:14-39 from file",
				"route? POST /api/orders/1/cancel 6:14-55 from file", "route? GET /api/orders/1 7:29-70 from file",
				"route? POST /api/carts 8:20-38 from file", "route? HEAD /api/health 9:9-28 from file"}},
		{"readme method and path", "docs/api.md", "# API\n\n- `GET /api/orders` lists the orders.\n- POST https://shop.example.com/api/orders/{id}/cancel, then GET /api/orders/{id}.\n",
			[]string{"route? GET /api/orders 3:4-19 from file", "route? POST /api/orders/{id}/cancel 4:3-55 from file",
				"route? GET /api/orders/{id} 4:62-82 from file"}},
		{"not requests", "README.md", "# A\n\nGET it at /docs? curl $BASE/api/x\ncurl http://h\nPOST /{id}\nGo get /x\n", nil},
		{"smoke script", "scripts/smoke.sh", "#!/bin/sh\nsmoke() {\n  curl -fsS -X DELETE \"$URL\" && curl -fsS http://localhost:8080/api/orders/7\n}\n",
			[]string{"route? GET /api/orders/7 3:43-77 from smoke"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			for _, l := range facts(t, extract(t, tt.path, tt.src)) {
				if strings.HasPrefix(l, "route? ") {
					got = append(got, l)
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}
