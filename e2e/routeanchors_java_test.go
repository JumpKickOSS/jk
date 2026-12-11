package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
)

// With the Java pack, the routes fixture's shop/ as a Java member: after a build its controller
// has the exact tier's facts, and its routes are still the syntactic tier's anchors (the exact
// tier emits none), one definition each, from the exact tier's method, under the context path of
// the module's application.properties, so the TypeScript and Go clients still link to it.
func TestRouteLinksClientsToJavaMember(t *testing.T) {
	needNode(t)
	e := javaEnv(t)
	dir := fixture(t, "routes")
	t.Cleanup(func() {
		if t.Failed() {
			if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
				t.Logf("jkd's log, its end:\n%s", tail(string(b), 80))
			}
		}
	})
	write(t, filepath.Join(dir, "jk.toml"), "name = \"routes\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"api\", \"shop\", \"web\"]\n")
	write(t, filepath.Join(dir, "shop", "jk.toml"), "name = \"shop\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	// Spring's annotations, as stand-ins the member compiles offline.
	ann := filepath.Join(dir, "shop", "src", "main", "java", "org", "springframework", "web", "bind", "annotation")
	if err := os.MkdirAll(ann, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"RestController": "", "PathVariable": "",
		"RequestMapping": "String[] value() default {};", "GetMapping": "String[] value() default {};", "PostMapping": "String[] value() default {};",
	} {
		write(t, filepath.Join(ann, name+".java"), fmt.Sprintf("package org.springframework.web.bind.annotation;\n\npublic @interface %s {\n    %s\n}\n", name, body))
	}
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	ctl := "shop/src/main/java/shop/CartController.java"
	r := e.jk(dir, "code", "usages", "route:GET /shop/carts/{id}")
	if r.code != 0 || !strings.Contains(r.stdout, "route:GET /shop/carts/{}: 1 definition, 2 uses") ||
		!containsInOrder(r.stdout, "defined:", "CartController.cart(String)", ctl+":13", "used:", "api/carts.go:11", "web/src/carts.ts:5 (inferred)") {
		t.Errorf("jk code usages of the route:\n%s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "code", "usages", "route:POST /shop/carts")
	sites := map[string]string{}
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" {
			sites[ev["file"].(string)] = ev["rel"].(string) + " " + ev["grade"].(string) + " " + ev["holder"].(string)
		}
	}
	if sites[ctl] != "defines declared java . . . shop/CartController#create()." || !strings.HasPrefix(sites["web/src/carts.ts"], "uses inferred ") || len(sites) != 2 {
		t.Errorf("-O jsonl sites %v:\n%s", sites, r.stdout)
	}
}
