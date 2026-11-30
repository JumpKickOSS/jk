//go:build linux

package e2e

// The no-op build of jk-examples' Spring Boot workspaces with a front end (e2e/BENCH.md "Node front
// ends in Java builds": vite-react, spring-boot-spa, two-frontends), on jkd or on the Java-only jk,
// each in a fresh private home (jvmTreeJkd, jvmTreeOldWith):
//
//	JK_E2E_SPRINGNOOP=jkd JK_SPRINGNOOP_SRC=<jk-examples checkout> JK_E2E_NETWORK=1 go test ./e2e -run 'TestSpringNoop$' -v -count=1
//	JK_E2E_SPRINGNOOP=old JK_JVMTREE_OLD=<build-home.sh dir> JK_SPRINGNOOP_SRC=... (the same)
//
// Per scenario: a cold build, a second build (what the first run's tests read is keyed from it on),
// then JK_SPRINGNOOP_RUNS (default 3) no-op builds, each timed; then a front-end edit (a statement
// appended to one source, so the bundle changes), timed. JK_SPRINGNOOP_ONLY=<name,...> runs those scenarios alone;
// JK_SPRINGNOOP_OUT=<dir> keeps every step's output.

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var springNoopScenarios = []struct{ rel, edit string }{
	{"03-fullstack/vite-react", "web/src/api.ts"},
	{"03-fullstack/spring-boot-spa", "web/src/api.ts"},
	{"03-fullstack/two-frontends", "storefront/app/page.tsx"},
}

func TestSpringNoop(t *testing.T) {
	which := os.Getenv("JK_E2E_SPRINGNOOP")
	if which != "jkd" && which != "old" {
		t.Skip("measurement: set JK_E2E_SPRINGNOOP=jkd or old")
	}
	src := os.Getenv("JK_SPRINGNOOP_SRC")
	if src == "" {
		t.Skip("set JK_SPRINGNOOP_SRC to a jk-examples checkout")
	}
	runs := 3
	if n, err := strconv.Atoi(os.Getenv("JK_SPRINGNOOP_RUNS")); err == nil && n > 0 {
		runs = n
	}
	out := os.Getenv("JK_SPRINGNOOP_OUT")
	var only []string
	if o := os.Getenv("JK_SPRINGNOOP_ONLY"); o != "" {
		only = strings.Split(o, ",")
	}
	var rows []string
	for _, sc := range springNoopScenarios {
		name := filepath.Base(sc.rel)
		if only != nil && !slices.Contains(only, name) {
			continue
		}
		t.Run(name, func(t *testing.T) {
			tree := filepath.Join(shortTempDir(t), "tree")
			var sys *jtSystem
			var build []string
			if which == "jkd" {
				sys = jvmTreeJkd(t, filepath.Join(src, sc.rel), tree, "spring")
				build = []string{"build"}
			} else {
				sys = jvmTreeOldWith(t, filepath.Join(src, sc.rel), tree, [][]string{{"-x", "-u", "update"}})
				build = []string{"-x", "-u", "build"}
			}
			defer sys.stop()
			step := func(label string) float64 {
				t.Helper()
				c := exec.Command(sys.jk, build...)
				c.Dir, c.Env = tree, sys.vars
				var o bytes.Buffer
				c.Stdout, c.Stderr = &o, &o
				t0 := time.Now()
				err := c.Run()
				wall := time.Since(t0).Seconds()
				if out != "" {
					_ = os.MkdirAll(out, 0o755)
					_ = os.WriteFile(filepath.Join(out, which+"-"+name+"-"+strings.ReplaceAll(label, " ", "-")+".out"), o.Bytes(), 0o644)
				}
				if err != nil {
					t.Fatalf("%s: %v\n%s", label, err, tail(o.String(), 40))
				}
				t.Logf("%s %s: %.2f s, load %s\n%s", name, label, wall, loadAvg(), tail(o.String(), 8))
				return wall
			}
			cold := step("cold")
			step("second")
			var noops []string
			for i := 1; i <= runs; i++ {
				noops = append(noops, fmt.Sprintf("%.2f", step(fmt.Sprintf("no-op %d", i))))
			}
			f := filepath.Join(tree, filepath.FromSlash(sc.edit))
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, append(b, []byte("\nconsole.log(\"an edit\");\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
			edit := step("edit")
			rows = append(rows, fmt.Sprintf("| %s | %s | %.1f s | %s s | %.2f s | %s |", which, name, cold, strings.Join(noops, " / "), edit, loadAvg()))
		})
	}
	t.Logf("\n| system | scenario | cold | no-ops | edit | load |\n|---|---|---|---|---|---|\n%s", strings.Join(rows, "\n"))
}
