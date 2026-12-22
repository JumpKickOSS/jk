package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The project/* requests carry the caller's environment: jkd starts the pack's host with it (the
// toolchain it names, the release site the pack is fetched from).
func TestProjectRequestsCarryTheEnvironment(t *testing.T) {
	src := filepath.Join(t.TempDir(), "pom.xml")
	if err := os.WriteFile(src, []byte("<project/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	for method, argv := range map[string][]string{
		"project/new":       {"new", "demo"},
		"project/templates": {"template", "list"},
		"project/lint":      {"template", "lint"},
		"project/import":    {"import", src},
	} {
		h := newHarness(t, nil)
		h.d.answers = map[string]any{}
		h.c.environ = func() []string { return []string{"JK_RELEASES_URL=http://mirror.test"} }
		h.run(argv...)
		var p struct {
			Env map[string]string `json:"env"`
		}
		if err := json.Unmarshal(h.d.asked[method], &p); err != nil || p.Env["JK_RELEASES_URL"] != "http://mirror.test" {
			t.Errorf("%s: params %s (%v), stderr %q", method, h.d.asked[method], err, h.err.String())
		}
	}
}
