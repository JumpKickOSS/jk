package graphsvc

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph/extract/syntactic"
	"jumpkick.build/jk/internal/graph/query"
)

// A prefix one file puts on the routes another declares (graph.Mounts): the routes answer under
// it; an edit of the mount moves them without parsing the router's file again; a daemon started
// on the same state, its snapshot lost, links them alike without parsing either; removing the mount gives the routes
// their own paths again.
func TestRouteMounts(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	app := func(prefix string) string {
		return "import express from \"express\";\nimport orders from \"./orders\";\nconst app = express();\napp.use(\"" + prefix + "\", orders);\n"
	}
	writeFile(t, root, "web/app.ts", app("/api"))
	writeFile(t, root, "web/orders.ts", "import { Router } from \"express\";\nconst r = Router();\nr.get(\"/:id\", h);\nexport default r;\n")
	// A parse deadline no loaded host (or -race) runs out of: a parse cut short loses the mount
	// (0 targets) and is not cached (the next daemon parses it again).
	syntax := syntactic.Options{Deadline: time.Minute}
	src := &fakeSource{root: root, syntax: &syntax}
	s := newService(t, state, src, nil)
	routes := func(s *Service, want map[string]int) {
		t.Helper()
		g := mustGraph(t, s, root).Graph
		for q, n := range want {
			if r := query.Usages(g, q); len(r.Targets) != n {
				t.Errorf("%s: %d targets, want %d", q, len(r.Targets), n)
			}
		}
	}
	routes(s, map[string]int{"route:GET /api/{}": 1, "route:GET /{}": 0})

	before := mustStatus(t, s, root).Extracted
	writeFile(t, root, "web/app.ts", app("/v2"))
	routes(s, map[string]int{"route:GET /v2/{}": 1, "route:GET /api/{}": 0, "route:GET /{}": 0})
	if n := mustStatus(t, s, root).Extracted - before; n != 1 {
		t.Errorf("%d files parsed after the mount's edit, want 1 (app.ts)", n)
	}
	waitPersisted(t, s)

	// The next daemon, with no snapshot and no frozen linker: the graph is linked again from the
	// cached fragments.
	var gone []string
	filepath.WalkDir(state, func(p string, d os.DirEntry, err error) error {
		for _, pat := range []string{"linker-*.frozen", "snapshot-*.bin", "delta-*.bin"} {
			if ok, _ := filepath.Match(pat, d.Name()); err == nil && ok {
				gone = append(gone, p)
			}
		}
		return nil
	})
	if len(gone) < 2 {
		t.Fatalf("no snapshot and frozen linker in the state: %q", gone)
	}
	for _, f := range gone {
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
	}
	s2 := newService(t, state, src, nil)
	routes(s2, map[string]int{"route:GET /v2/{}": 1, "route:GET /{}": 0})
	if n := mustStatus(t, s2, root).Extracted; n != 0 {
		t.Errorf("%d files parsed by the next daemon, want 0", n)
	}
	if err := os.Remove(filepath.Join(root, "web", "app.ts")); err != nil {
		t.Fatal(err)
	}
	routes(s2, map[string]int{"route:GET /{}": 1, "route:GET /v2/{}": 0})
	writeFile(t, root, "web/app.ts", app("/again"))
	routes(s2, map[string]int{"route:GET /again/{}": 1, "route:GET /{}": 0})
}
