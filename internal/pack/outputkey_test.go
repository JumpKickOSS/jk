package pack

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOutputPathsAreKeyed: an action's key covers where its outputs go. Two plans that name an
// output differently (a harness's release build and its snapshot build) never share a record, so
// a hit never lays a file down under a name the plan did not declare, and each name's record is
// still there for the plan that names it again.
func TestOutputPathsAreKeyed(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	const id = "lib:toy:compile"
	plan := func(api string) (*Plan, *PlannedAction) {
		p := w.plan(lib)
		pa := p.Graph.Node(id).Data.(*PlannedAction)
		for i := range pa.Outputs {
			if pa.Outputs[i].Name == "api" {
				pa.Outputs[i].Path = api
			}
		}
		return p, pa
	}
	steps := []struct{ what, api, want string }{
		{"first run", "api.txt", "succeeded"},
		{"the same names", "api.txt", "cache-hit"},
		{"the output renamed", "api-SNAPSHOT.txt", "succeeded"},
		{"renamed again", "api-SNAPSHOT.txt", "cache-hit"},
		{"the first name back", "api.txt", "cache-hit"},
	}
	for i, s := range steps {
		p, pa := plan(s.api)
		if s.want == "cache-hit" {
			// Restored from the record, not found current on disk.
			if err := os.RemoveAll(pa.OutDir); err != nil {
				t.Fatal(err)
			}
		}
		r := w.runWith(p, nil)
		if !r.Success {
			t.Fatalf("run %d (%s): %v", i+1, s.what, statuses(r))
		}
		if got := statuses(r)[id]; got != s.want {
			t.Errorf("run %d (%s): %s %s, want %s", i+1, s.what, id, got, s.want)
		}
		if _, err := os.Stat(filepath.Join(pa.OutDir, s.api)); err != nil {
			t.Errorf("run %d (%s): the declared output is not there: %v", i+1, s.what, err)
		}
	}
}
