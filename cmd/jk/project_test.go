package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// The requests that are no job (project/*, deps/*, ide/model) carry the caller's environment: jkd starts the pack's host with it (the
// toolchain it names, the release site the pack is fetched from).
func TestRequestsCarryTheEnvironment(t *testing.T) {
	src := filepath.Join(t.TempDir(), "pom.xml")
	if err := os.WriteFile(src, []byte("<project/>"), 0o644); err != nil {
		t.Fatal(err)
	}
	for method, argv := range map[string][]string{
		"project/new":       {"new", "demo"},
		"project/templates": {"template", "list"},
		"project/lint":      {"template", "lint"},
		"project/import":    {"import", src},
		"project/export":    {"export", "maven"},
		"deps/outdated":     {"outdated"},
		"deps/edit":         {"add", "x"},
		"deps/sync":         {"sync"},
		"ide/model":         {"ide"},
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
	for _, argv := range [][]string{{"deps"}, {"why", "x"}} { // the harness answers these two itself
		h := newHarness(t, nil)
		h.c.environ = func() []string { return []string{"JK_RELEASES_URL=http://mirror.test"} }
		h.run(argv...)
		if len(h.d.deps) != 1 || h.d.deps[0].Env["JK_RELEASES_URL"] != "http://mirror.test" {
			t.Errorf("%v: params %+v, stderr %q", argv, h.d.deps, h.err.String())
		}
	}
}
