package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// vueProject is testdata/vueapp (a Vue 3 component in TypeScript using an API client, through
// the tsconfig's paths, imported by a module) on the seed's Vue fixture: TypeScript 6, vue and
// vue-tsc, the project's type-check `vue-tsc --noEmit`. Skipped when the seed has no Vue fixture
// (packs/node/test-seed.sh makes it).
func vueProject(t *testing.T, seed string) string {
	t.Helper()
	fx := filepath.Join(seed, "fixtures", "vue")
	if !fileExists(filepath.Join(fx, "package-lock.json")) {
		const why = "the Node seed has no fixtures/vue (typescript, vue and vue-tsc): make it again with packs/node/test-seed.sh"
		if os.Getenv("CI") != "" {
			t.Fatal(why) // CI makes the seed with the script
		}
		t.Skip(why)
	}
	dir := fixture(t, "vueapp")
	writeFile(t, filepath.Join(dir, "package-lock.json"), strings.Replace(read(t, filepath.Join(fx, "package-lock.json")), "vue-fixture", "vueapp", -1))
	writeFile(t, filepath.Join(dir, "package.json"), strings.Replace(strings.Replace(read(t, filepath.Join(fx, "package.json")), "vue-fixture", "vueapp", 1),
		`"private": true,`, `"private": true,
  "scripts": { "typecheck": "vue-tsc --noEmit" },`, 1))
	return dir
}

// exactPasses are jkd's log's exact passes of a member: their files and diagnostics.
func exactPasses(e *env, member string) []map[string]any {
	var out []map[string]any
	for _, l := range strings.Split(e.jkdLogTail(), "\n") {
		if !strings.Contains(l, `"graph: exact pass"`) {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(l), &rec) == nil && rec["member"] == member {
			out = append(out, rec)
		}
	}
	return out
}

// A Vue project's components are in the graph at the exact tier, read through the project's own
// vue-tsc tooling: usages of the API client's method name the component's script and template
// sites, bound, and the answer is complete; the import of the component is no problem; a rename
// edits the component at those sites and its proof (vue-tsc) passes.
func TestNodeVueComponents(t *testing.T) {
	seed := tsHostSeed(t)
	dir := vueProject(t, seed)
	e := tsHostEnv(t, seed)
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	_, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "ApiClient.getRepo")
	sites := map[string]string{}
	var sum map[string]any
	for _, rec := range recs {
		switch rec["type"] {
		case "graph-site":
			sites[fmt.Sprintf("%v:%v:%v", rec["file"], rec["line"], rec["col"])] = fmt.Sprint(rec["grade"])
		case "graph-usages":
			sum = rec
		}
	}
	for _, site := range []string{
		"src/components/RepoCard.vue:2:41",  // the template
		"src/components/RepoCard.vue:10:34", // the script
		"src/components/RepoCard.vue:12:7",
		"src/main.ts:5:26",
	} {
		if sites[site] != "bound" {
			t.Errorf("site %s of ApiClient.getRepo is %q, want bound; sites: %v", site, sites[site], sites)
		}
	}
	if len(sites) != 4 || sum == nil || sum["tier"] != "exact" || sum["complete"] != true {
		t.Errorf("sites %v, summary %v\n%s", sites, sum, e.jkdLogTail())
	}
	passes := exactPasses(e, ".")
	if len(passes) == 0 {
		t.Fatalf("no exact pass in jkd's log:\n%s", e.jkdLogTail())
	}
	for _, p := range passes {
		if p["diagnostics"] != float64(0) {
			t.Errorf("an exact pass reported problems: %v\n%s", p, e.jkdLogTail())
		}
	}
	// The component's own declaration, which the module importing it uses.
	if r := e.jk(dir, "code", "usages", "ts . . . `src/components/RepoCard.vue`/default."); r.code != 0 || !strings.Contains(r.stdout, "src/main.ts:4") {
		t.Errorf("usages of the component: %s", r)
	}

	r := e.jk(dir, "code", "rename", "ApiClient.getRepo", "fetchRepo", "--no-check")
	if r.code != 0 {
		t.Fatalf("rename: %s\n%s", r, e.jkdLogTail())
	}
	// Proven by the build (its type-check is vue-tsc's) and by the facts after it.
	if !strings.Contains(r.stdout, "5 edits in 3 files") || !strings.Contains(r.stdout, "passed; the compiler finds the new name at every planned site") {
		t.Errorf("rename: %s", r)
	}
	card := read(t, filepath.Join(dir, "src", "components", "RepoCard.vue"))
	for _, want := range []string{"{{ api.fetchRepo(2) }}", "computed(() => api.fetchRepo(props.id))", "  api.fetchRepo(props.id);"} {
		if !strings.Contains(card, want) {
			t.Errorf("the component lacks %q after the rename:\n%s", want, card)
		}
	}
	if strings.Contains(card, "getRepo") || !strings.Contains(read(t, filepath.Join(dir, "src", "lib", "api.ts")), "fetchRepo(id: number)") ||
		!strings.Contains(read(t, filepath.Join(dir, "src", "main.ts")), "api.fetchRepo(1)") {
		t.Errorf("the rename left the old name:\n%s", card)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Errorf("build after the rename: %s", r)
	}
}
