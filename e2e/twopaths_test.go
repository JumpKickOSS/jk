package e2e

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/action/httpcache/cachetest"
	"jumpkick.build/jk/protocol"
)

// twoPathsCase is a project whose steps are made at one path and replayed at others.
type twoPathsCase struct {
	name string
	tree func(*testing.T) string
	must []string // steps the project must have had, by the end of their names
	own  []string // steps whose output holds the paths it was made at, by the end of their names: no other path's
}

// TestSameTreeAtTwoPaths: a step's key is what it is made of, never where the tree is. Each project
// is built and tested at one path with a remote cache, then the same files at another path of the
// same home, and at a third path by a second home that has only the remote cache: every step the
// first made is cached, but for a Go executable without -trimpath, which holds its sources' directories. No record the remote cache was given names any of the paths.
func TestSameTreeAtTwoPaths(t *testing.T) {
	parallel(t, jvmSlots)
	const java25 = "[java]\ngroup = \"com.example\"\nversion = 25\n"
	files := func(m map[string]string) func(*testing.T) string {
		return func(t *testing.T) string {
			dir := t.TempDir()
			for name, text := range m {
				writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), text)
			}
			return dir
		}
	}
	at := func(name string) func(*testing.T) string {
		return func(t *testing.T) string { return fixture(t, name) }
	}
	t.Run("jvm", func(t *testing.T) {
		sameAtTwoPaths(t, func(t *testing.T) *env { return langEnv(t) }, []twoPathsCase{
			{name: "java", tree: at("javaapp"), must: []string{"java:compile", "java:compile-test", "java:test", "java:jar"}},
			{name: "processor", tree: at("javaproc"), must: []string{"java:compile"}},
			{name: "kotlin", tree: at("langkotlin"), must: []string{"java:compile-kotlin", "java:compile-test-kotlin"}},
			{name: "kotlin and java", tree: at("langmixed"), must: []string{"java:compile-kotlin", "java:compile"}},
			{name: "groovy", tree: at("langgroovy"), must: []string{"java:compile-groovy", "java:compile-test-groovy"}},
			{name: "groovy and java", tree: at("langgroovymix"), must: []string{"java:compile-groovy", "java:compile"}},
			{name: "scala", tree: at("langscala"), must: []string{"java:compile", "java:compile-test"}},
			{name: "antlr", tree: at("javaantlr"), must: []string{"java:compile"}},
			{name: "protobuf", tree: at("javaproto"), must: []string{"java:compile"}},
			{name: "spring boot", tree: at("javaboot"), must: []string{"java:compile"}},
			{name: "ksp", tree: files(map[string]string{
				"jk.toml": "name = \"app\"\nversion = \"0.1.0\"\n\n" + java25 + "kotlin = \"2.4.21\"\n\n[java.build]\nksp-version = \"2.3.12\"\n\n" +
					"[java.dependencies]\nmoshi = \"com.squareup.moshi:moshi:1.15.2\"\n\n[java.processor-dependencies]\ncodegen = \"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\"\n",
				"src/main/kotlin/app/Main.kt": "package app\n\n@com.squareup.moshi.JsonClass(generateAdapter = true)\ndata class Point(val x: Int)\n\nval adapter = PointJsonAdapter::class\n",
			}), must: []string{"java:compile-kotlin", "java:ksp"}},
		})
	})
	t.Run("node", func(t *testing.T) {
		needNode(t)
		sameAtTwoPaths(t, newEnv, []twoPathsCase{
			{name: "node", tree: files(map[string]string{
				"package.json":      `{ "name": "web", "version": "1.0.0", "private": true, "scripts": { "build": "node build.mjs", "test": "node --test" } }` + "\n",
				"package-lock.json": `{ "name": "web", "version": "1.0.0", "lockfileVersion": 3, "requires": true, "packages": { "": { "name": "web", "version": "1.0.0" } } }` + "\n",
				"build.mjs":         "import { mkdirSync, writeFileSync } from \"node:fs\";\nmkdirSync(\"dist\", { recursive: true });\nwriteFileSync(\"dist/out.js\", \"export default 1;\\n\");\n",
				"test/sum.test.mjs": "import test from \"node:test\";\nimport assert from \"node:assert\";\ntest(\"adds\", () => assert.equal(1 + 1, 2));\n",
			}), must: []string{"node:build", "node:test"}},
		})
	})
	t.Run("go", func(t *testing.T) {
		sameAtTwoPaths(t, newEnv, []twoPathsCase{
			{name: "go", tree: at("duo"), must: []string{"go:build", "go:test"}, own: []string{"app go:build"}},
			{name: "sql", tree: at("sqlschema"), must: []string{"go:build"}, own: []string{"go:build"}},
			{name: "go trimpath", tree: files(map[string]string{
				"jk.toml": "name = \"app\"\n\n[go]\ntrimpath = true\n",
				"go.mod":  "module example.com/app\n\ngo 1.24\n",
				"main.go": "package main\n\nfunc main() { println(\"hi\") }\n",
			}), must: []string{"go:build"}},
		})
	})
}

func sameAtTwoPaths(t *testing.T, newHome func(*testing.T) *env, cases []twoPathsCase) {
	srv := cachetest.New()
	defer srv.Close()
	srv.Token = "tok"
	// The homes set JAVA_TOOL_OPTIONS (privateUserEnv), and a Go test is keyed on every variable:
	// shared under a seed.
	srv.Seed, srv.SeedID = []byte(strings.Repeat("team seed ", 4)), "s1"
	user := ""
	home := func(vars ...string) *env {
		e := newHome(t)
		if user == "" {
			user = e.user
		}
		e.vars, e.user = append(e.vars, privateUserEnv(t, user)...), user
		e.vars = append(append(e.vars, "JK_CACHE_REMOTE="+srv.URL, "JK_CACHE_REMOTE_TOKEN=tok"), vars...)
		return e
	}
	steps := func(t *testing.T, e *env, dir string) map[string]string {
		t.Helper()
		r := e.jk(dir, "-O", "jsonl", "build")
		if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("the project's packages are not in the local stores (set JK_E2E_NETWORK=1):\n%s", r)
		}
		if r.code != 0 {
			t.Fatalf("jk build in %s: %s", dir, r)
		}
		return stepStatuses(t, r.stdout)
	}
	replayed := func(t *testing.T, c twoPathsCase, made, got map[string]string) {
		t.Helper()
		for _, step := range slices.Sorted(maps.Keys(made)) {
			want := "cached"
			if slices.ContainsFunc(c.own, func(s string) bool { return strings.HasSuffix(step, s) }) {
				want = "succeeded"
			}
			if got[step] != want {
				t.Errorf("%s %q, want %s (the first checkout's %s)", step, got[step], want, made[step])
			}
		}
	}
	top := t.TempDir()
	a := home("JK_CACHE_REMOTE_WRITE=1")
	made := map[string]map[string]string{}
	at := func(c twoPathsCase, where string) string { return filepath.Join(top, where, c.name, "app") }
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := c.tree(t)
			for _, where := range []string{"first", "second/deeper", "third"} {
				if err := os.MkdirAll(filepath.Dir(at(c, where)), 0o755); err != nil {
					t.Fatal(err)
				}
				copyWithTimes(t, tree, at(c, where))
			}
			got := steps(t, a, at(c, "first"))
			for _, want := range c.must {
				if !slices.ContainsFunc(slices.Collect(maps.Keys(got)), func(s string) bool { return strings.HasSuffix(s, want) }) {
					t.Errorf("the first build had no %s step: %v", want, got)
				}
			}
			replayed(t, c, got, steps(t, a, at(c, "second/deeper")))
			made[c.name] = got
		})
	}
	a.stopDaemon() // flushes the uploads
	b := home()
	for _, c := range cases {
		if made[c.name] == nil {
			continue
		}
		t.Run(c.name+" from the remote cache", func(t *testing.T) {
			// The key of a Go test and of a Node script holds every variable of the shell, home folder
			// included: these homes have two (TestRemoteCacheSharesResultsOfAlikeEnvironments).
			maps.DeleteFunc(made[c.name], func(step, _ string) bool {
				return strings.HasSuffix(step, "go:test") || strings.HasSuffix(step, "node:build") || strings.HasSuffix(step, "node:test")
			})
			replayed(t, c, made[c.name], steps(t, b, at(c, "third")))
		})
	}
	if srv.Records() == 0 {
		t.Fatalf("nothing was uploaded: %v", srv.Calls)
	}
	var paths []string
	for _, p := range []string{top, a.home, a.user} {
		paths = append(paths, p, filepath.ToSlash(p), strings.ReplaceAll(p, `\`, `\\`))
	}
	for _, k := range srv.RecordKeys() {
		if i := slices.IndexFunc(paths, func(p string) bool { return strings.Contains(srv.Record(k), p) }); i >= 0 {
			t.Errorf("an uploaded record names %s:\n%s", paths[i], srv.Record(k))
		}
	}
}
