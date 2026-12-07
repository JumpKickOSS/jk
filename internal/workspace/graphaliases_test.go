package workspace

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGraphAliases(t *testing.T) {
	for _, c := range []struct {
		name, manifest string
		want           map[string][]string
		err            string
	}{
		{"aliases", "[graph.aliases]\nPricingPolicy = [\"price\", \"nightly rate\"]\nFrontDesk = [\"desk\"]\n",
			map[string][]string{"PricingPolicy": {"price", "nightly rate"}, "FrontDesk": {"desk"}}, ""},
		{"no graph table", "name = \"p\"\n", nil, ""},
		{"graph without aliases", "[graph]\nanchor-tail = 3\n", nil, ""},
		{"no manifest", "", nil, ""},
		{"not a table", "[graph]\naliases = [\"x\"]\n", nil, "[graph.aliases] is a table of terms"},
		{"not a list", "[graph.aliases]\nPricingPolicy = \"price\"\n", nil, "[graph.aliases] PricingPolicy is a list"},
		{"not a word", "[graph.aliases]\nPricingPolicy = [1]\n", nil, "lists 1, not a word"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.manifest != "" {
				if err := os.WriteFile(filepath.Join(dir, ManifestName), []byte(c.manifest), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			got, err := GraphAliases(dir)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !maps.EqualFunc(got, c.want, func(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}
