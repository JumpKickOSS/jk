package nodepack

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// vueFixture is a Vue 3 project's sources: an API client in TypeScript, a component using it in
// its script setup and its template, reached through the tsconfig's paths, and a module importing
// the component.
var vueFixture = map[string]string{
	"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"ESNext","moduleResolution":"bundler","noEmit":true,"skipLibCheck":true,"types":[],"paths":{"~/*":["./src/*"]}},"include":["src/**/*.ts","src/**/*.vue"]}`,
	"src/lib/api.ts": `export class ApiClient {
  getRepo(id: number): string {
    return "repo " + id;
  }
}
export const api = new ApiClient();
`,
	"src/components/RepoCard.vue": `<template>
  <div @click="load">{{ title }} {{ api.getRepo(2) }}</div>
</template>

<script setup lang="ts">
import { computed } from 'vue';
import { api } from '~/lib/api';

const props = defineProps<{ id: number }>();
const title = computed(() => api.getRepo(props.id));
function load(): void {
  api.getRepo(props.id);
}
</script>
`,
	"src/main.ts": `import RepoCard from './components/RepoCard.vue';
import { api } from './lib/api';
export const card = RepoCard;
export const r = api.getRepo(1);
`,
}

const (
	symAPI  = "ts . . . `src/lib/api`/"
	symCard = "ts . . . `src/components/RepoCard.vue`/"
)

// vueProject is a project on the seed's Vue fixture (TypeScript 6, vue and vue-tsc) with files
// laid over it; skipped when the seed has none (packs/node/test-seed.sh makes it).
func vueProject(t *testing.T, files map[string]string) string {
	t.Helper()
	return vueProjectOn(t, "vue", files)
}

// vueProjectOn is vueProject on another of the seed's Vue fixtures (vueToolings).
func vueProjectOn(t *testing.T, fixture string, files map[string]string) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join(os.Getenv("JK_E2E_NODE_SEED"), "fixtures", fixture, "package-lock.json")); err != nil {
		why := "the Node seed has no fixtures/" + fixture + " (typescript, vue and vue-tsc): make it again with packs/node/test-seed.sh"
		if os.Getenv("CI") != "" {
			t.Fatal(why) // CI makes the seed with the script
		}
		t.Skip(why)
	}
	dir := seededProject(t, fixture, 1, false)
	if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, files)
	return dir
}

// With the project's Vue tooling the host reads a component as its vue-tsc does: the script's and
// the template's uses are bound by the checker at their places in the component, generated code
// adds nothing, the ids are the syntactic tier's, and importing the component is no error. CRLF
// line ends keep every span on its line.
func TestTSHostVueFacts(t *testing.T) {
	t.Parallel()
	for _, eol := range []string{"\n", "\r\n"} {
		t.Run(map[string]string{"\n": "LF", "\r\n": "CRLF"}[eol], func(t *testing.T) {
			files := maps.Clone(vueFixture)
			files["src/components/RepoCard.vue"] = strings.ReplaceAll(files["src/components/RepoCard.vue"], "\n", eol)
			dir := vueProject(t, files)
			h := startTSHost(t, 1024)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := h.extract(ctx, dir, "src/lib/api.ts", "src/components/RepoCard.vue", "src/main.ts")
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Diagnostics) > 0 {
				t.Fatalf("diagnostics: %+v", res.Diagnostics)
			}
			frags := decodeFacts(t, res)
			card := frags["src/components/RepoCard.vue"]
			if card == nil || frags["src/main.ts"] == nil {
				t.Fatalf("fragments for %q", slices.Sorted(mapKeys(frags)))
			}
			b, _ := os.ReadFile(filepath.Join(dir, "src/components/RepoCard.vue"))
			if card.Tier != graph.Exact || card.Files[0].Digest != graph.Digest(b) || card.Files[0].Gaps != nil {
				t.Errorf("component: tier %v, digest %s, gaps %+v", card.Tier, card.Files[0].Digest, card.Files[0].Gaps)
			}
			// The script's two calls and the template's one.
			if got := refsTo(card, symAPI+"ApiClient#getRepo()."); !slices.Equal(got, []string{"call@10:34", "call@12:7", "call@2:41"}) {
				t.Errorf("getRepo in the component: %q", got)
			}
			if got := refsTo(card, symAPI+"api."); !slices.Contains(got, "reference@2:37") || !slices.Contains(got, "import@7:10") {
				t.Errorf("api in the component: %q", got)
			}
			load, title := declOf(card, symCard+"load()."), declOf(card, symCard+"title.")
			if load == nil || load.Span != graph.SpanOn(11, 10, 14) || title == nil || title.Span != graph.SpanOn(10, 7, 12) {
				t.Fatalf("load %+v, title %+v", load, title)
			}
			if got := refsTo(card, symCard+"load()."); !slices.Equal(got, []string{"reference@2:16"}) {
				t.Errorf("load in the template: %q", got)
			}
			if got := refsTo(card, symCard+"title."); !slices.Equal(got, []string{"read@2:25"}) {
				t.Errorf("title in the template: %q", got)
			}
			// The component declares itself, its module's default export, at its first tag; the
			// module importing it uses that.
			if d := declOf(card, symCard+"default."); d == nil || d.Kind != "constant" || d.Subkind != "component" || d.Span != graph.SpanOn(1, 2, 10) {
				t.Errorf("the component's declaration: %+v", d)
			}
			if got := refsTo(frags["src/main.ts"], symCard+"default."); !slices.Equal(got, []string{"import@1:8", "reference@3:21"}) {
				t.Errorf("the component in main.ts: %q", got)
			}
			for _, d := range card.Decls {
				if strings.Contains(d.Symbol, "__VLS") || strings.Contains(d.Name, "__VLS") {
					t.Errorf("a declaration of generated code: %+v", d)
				}
			}
			for _, r := range card.Refs {
				if strings.Contains(r.To, "__VLS") || r.Span.Start.Line > 14 {
					t.Errorf("a reference of generated code: %+v", r)
				}
			}
			// An edit of the template is read again at its new places.
			edited := strings.Replace(files["src/components/RepoCard.vue"], "<template>"+eol, "<template>"+eol+"  <p>{{ api.getRepo(3) }}</p>"+eol, 1)
			write(t, dir, map[string]string{"src/components/RepoCard.vue": edited})
			res, err = h.extract(ctx, dir, "src/lib/api.ts", "src/components/RepoCard.vue", "src/main.ts")
			if err != nil {
				t.Fatal(err)
			}
			again := decodeFacts(t, res)["src/components/RepoCard.vue"]
			if again == nil || len(res.Diagnostics) > 0 {
				t.Fatalf("after the edit: %+v", res)
			}
			if got := refsTo(again, symAPI+"ApiClient#getRepo()."); !slices.Equal(got, []string{"call@11:34", "call@13:7", "call@2:13", "call@3:41"}) {
				t.Errorf("getRepo in the edited component: %q", got)
			}
			write(t, dir, map[string]string{"src/components/RepoCard.vue": files["src/components/RepoCard.vue"]})

			// The syntactic tier names the component's declarations alike.
			var reg graph.Registry
			if err := syntactic.Register(&reg, syntactic.Options{}); err != nil {
				t.Fatal(err)
			}
			syn, err := reg.For("src/components/RepoCard.vue")[0].Extract("src/components/RepoCard.vue", b)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range syn.Decls {
				if !strings.HasPrefix(d.Symbol, "local ") && declOf(card, d.Symbol) == nil {
					t.Errorf("the syntactic tier's %s is not among the exact declarations", d.Symbol)
				}
			}
		})
	}
}

// Without the project's Vue tooling, an import of a component that is there is no error of the
// pass, the component keeps the syntactic tier's facts, and the answer says why.
func TestTSHostVueWithoutTooling(t *testing.T) {
	t.Parallel()
	for _, c := range tsCompilers {
		t.Run(c.name, func(t *testing.T) {
			dir := seededProject(t, c.fixture, 1, false)
			if major, _ := compilerOf(t, dir); major < 5 {
				t.Skip("vueFixture's moduleResolution is TypeScript 5's")
			}
			files := maps.Clone(vueFixture)
			files["src/main.ts"] += "import Gone from './components/Gone.vue';\nexport const gone = Gone;\n"
			write(t, dir, files)
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := h.extract(ctx, dir, "src/lib/api.ts", "src/components/RepoCard.vue", "src/main.ts")
			if err != nil {
				t.Fatal(err)
			}
			frags := decodeFacts(t, res)
			if frags["src/components/RepoCard.vue"] != nil || frags["src/main.ts"] == nil {
				t.Fatalf("fragments for %q", slices.Sorted(mapKeys(frags)))
			}
			var errs, notes []string
			for _, d := range res.Diagnostics {
				if d.Severity == "error" {
					errs = append(errs, d.Message)
				} else {
					notes = append(notes, d.Message)
				}
			}
			if len(errs) != 1 || !strings.Contains(errs[0], "Gone.vue") {
				t.Errorf("errors %q: want the missing component's alone", errs)
			}
			if len(notes) != 1 || !strings.Contains(notes[0], "1 of 1 Vue components of . keep syntactic facts") {
				t.Errorf("notes %q", notes)
			}
		})
	}
}
