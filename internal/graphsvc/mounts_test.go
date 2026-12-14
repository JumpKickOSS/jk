package graphsvc

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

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
	// The default parse limit, which counts each parse's own CPU time, so a loaded host or -race
	// does not cut these files short (a cut would lose the mount: 0 targets).
	src := &fakeSource{root: root}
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

// A client wrapper one file defines (graph.MountFact with Client) puts the requests other files
// make through it (graph.Mention.Scope) under its prefix, with its method: they link to the
// server's routes; an edit of the wrapper's prefix moves them without parsing the callers'
// files again, and removing the wrapper leaves its callers' paths linked to nothing.
func TestClientWrapperRequests(t *testing.T) {
	root, state := t.TempDir(), t.TempDir()
	writeFile(t, root, "web/server.ts", "import express from \"express\";\nconst app = express();\n"+
		"app.get(\"/api/orders\", h);\napp.post(\"/api/orders/:id/cancel\", h);\napp.get(\"/v2/orders\", h);\napp.get(\"/orders\", h);\n")
	http := func(prefix string) string {
		return "const API = \"" + prefix + "\";\nexport class HttpClient {\n" +
			"  constructor(private readonly base: string) {}\n" +
			"  get(path: string) { return this.request(\"GET\", path); }\n" +
			"  post(path: string) { return this.request(\"POST\", path); }\n" +
			"  private request(method: string, path: string) { return fetch(this.base + API + path, { method }); }\n}\n"
	}
	writeFile(t, root, "web/http.ts", http("/api"))
	writeFile(t, root, "web/orders.ts", "import { HttpClient } from \"./http\";\nexport class Orders {\n"+
		"  constructor(private readonly http: HttpClient) {}\n"+
		"  list() { return this.http.get(\"/orders\"); }\n"+
		"  cancel(id: string) { return this.http.post(`/orders/${id}/cancel`); }\n}\n")
	s := newService(t, state, &fakeSource{root: root}, nil)
	uses := func(want map[string][]string) {
		t.Helper()
		g := mustGraph(t, s, root).Graph
		for q, files := range want {
			r := query.Usages(g, q)
			var got []string
			for _, u := range r.Rows {
				if u.File != "web/server.ts" {
					got = append(got, u.File)
				}
			}
			if !slices.Equal(got, files) {
				t.Errorf("%s: used in %q, want %q", q, got, files)
			}
		}
	}
	uses(map[string][]string{"route:GET /api/orders": {"web/orders.ts"}, "route:POST /api/orders/{}/cancel": {"web/orders.ts"},
		"route:GET /orders": nil, "route:GET /v2/orders": nil})

	before := mustStatus(t, s, root).Extracted
	writeFile(t, root, "web/http.ts", http("/v2"))
	uses(map[string][]string{"route:GET /v2/orders": {"web/orders.ts"}, "route:GET /api/orders": nil})
	if n := mustStatus(t, s, root).Extracted - before; n != 1 {
		t.Errorf("%d files parsed after the wrapper's edit, want 1 (http.ts)", n)
	}
	if err := os.Remove(filepath.Join(root, "web", "http.ts")); err != nil {
		t.Fatal(err)
	}
	uses(map[string][]string{"route:GET /v2/orders": nil, "route:GET /orders": nil, "route:GET /api/orders": nil})
}
