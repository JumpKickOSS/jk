package protocol

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The checked-in AsyncAPI document is what the generator writes now.
func TestAsyncAPIUpToDate(t *testing.T) {
	want, err := AsyncAPI()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(AsyncAPIFile)
	if err != nil {
		t.Fatalf("%v (run: go run ./protocol/cmd/asyncapi)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("asyncapi.json is stale; run: go run ./protocol/cmd/asyncapi")
	}
}

// Every $ref in the document resolves: internal ones within it, schema ones to a definition.
func TestAsyncAPIRefsResolve(t *testing.T) {
	b, _ := AsyncAPI()
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	v := newValidator(t)
	var walk func(n any)
	count := 0
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			if r, ok := x["$ref"].(string); ok {
				count++
				switch {
				case strings.HasPrefix(r, "#/"):
					var node any = doc
					for _, tok := range strings.Split(r[2:], "/") {
						m, _ := node.(map[string]any)
						node = m[tok]
					}
					if node == nil {
						t.Errorf("%s does not resolve", r)
					}
				case strings.HasPrefix(r, "schema/"):
					if _, err := v.Schema(strings.TrimPrefix(r, "schema/")); err != nil {
						t.Errorf("%s: %v", r, err)
					}
				default:
					t.Errorf("unexpected ref %s", r)
				}
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(doc)
	if count < 50 {
		t.Errorf("only %d refs", count)
	}
	if doc["asyncapi"] != "3.0.0" {
		t.Errorf("asyncapi = %v", doc["asyncapi"])
	}
}
