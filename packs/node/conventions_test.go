package nodepack

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
)

// conventionalMembers are, by the case of TestTSHostConventions, the values whose members the framework
// reads by their names: not what Nuxt hands to the project's own code (PALETTE).
var conventionalMembers = map[string][]string{
	"next":           {"next conf.", "next config.", "next dynamic.", "next metadata."},
	"SvelteKit":      {"@sveltejs/kit actions.", "@sveltejs/kit handle.", "@sveltejs/kit load.", "@sveltejs/kit prerender."},
	"Nuxt":           {"nuxt plug."},
	"Astro":          {"astro GET.", "astro collections.", "astro onRequest.", "astro prerender."},
	"Storybook":      {"storybook Primary.", "storybook meta."},
	"configurations": {"jest jest.", "next local 1", "vite conf.", "vitest unit."},
}

// What a framework uses of a file by its place is no unused code: the exports it takes by their names,
// the default one by its place, and nothing of a file that is elsewhere, or of a package without it.
func TestTSHostConventions(t *testing.T) {
	t.Parallel()
	handler := "export async function GET() { return new Response('ok'); }\nexport function helper() { return 1; }\nfunction post() { return 1; }\nexport { post as POST };\n"
	page := "export const metadata = { title: 'x' };\nexport const dynamic = 'force-static';\nexport async function generateMetadata() { return {}; }\nexport function generateStaticParams() { return []; }\nexport default function Page() { return null; }\nexport const other = 1;\n"
	for _, c := range []struct {
		name, deps string
		files      map[string]string
		want       []string // symbol, how, by
	}{
		{"next", `"next":"15.0.0"`, map[string]string{
			"app/api/health/route.ts":      handler,
			"src/app/p/[id]/page.tsx":      page,
			"app/api/health/other.ts":      handler,
			"pages/about.tsx":              "export async function getServerSideProps() { return {}; }\nexport default function About() { return null; }\n",
			"middleware.ts":                "export function middleware() {}\nexport const config = {};\n",
			"next.config.mjs":              "const conf = {};\nexport default conf;\n",
			"node_modules/x/app/a/page.ts": page,
		}, []string{
			"next.config/conf. place next", "app/api/health/route/GET(). name next", "app/api/health/route/post(). place next", "middleware/config. name next", "middleware/middleware(). name next",
			"pages/about/About(). place next", "pages/about/getServerSideProps(). name next",
			"src/app/p/[id]/page/Page(). place next", "src/app/p/[id]/page/dynamic. name next", "src/app/p/[id]/page/generateMetadata(). name next",
			"src/app/p/[id]/page/generateStaticParams(). name next", "src/app/p/[id]/page/metadata. name next",
		}},
		{"SvelteKit", `"@sveltejs/kit":"2.0.0"`, map[string]string{
			"src/routes/item/+page.ts":          "export const prerender = true;\nexport async function load() { return {}; }\nexport const helper = 1;\n",
			"src/routes/+layout.server.ts":      "export const load = () => ({});\n",
			"src/routes/a/+page.server.ts":      "export const actions = { default: () => {} };\n",
			"src/routes/api/+server.ts":         handler,
			"src/hooks.server.ts":               "export const handle = () => {};\n",
			"src/lib/load.ts":                   "export function load() {}\n",
			"packages/ui/package.json":          `{"name":"ui"}`,
			"packages/ui/src/routes/+server.ts": handler,
		}, []string{
			"src/hooks.server/handle. name @sveltejs/kit", "src/routes/+layout.server/load. name @sveltejs/kit", "src/routes/a/+page.server/actions. name @sveltejs/kit",
			"src/routes/api/+server/GET(). name @sveltejs/kit", "src/routes/api/+server/post(). place @sveltejs/kit",
			"src/routes/item/+page/load(). name @sveltejs/kit", "src/routes/item/+page/prerender. name @sveltejs/kit",
		}},
		{"Nuxt", `"nuxt":"4.0.0"`, map[string]string{
			"composables/useX.ts": "export function useX() {}\n", "app/utils/palette.ts": "export const PALETTE = { red: 1 };\n", "app/plugins/a.ts": "const plug = {};\nexport default plug;\n", "server/api/hi.get.ts": "export default function hi() {}\n",
		}, []string{"app/plugins/a/plug. place nuxt", "app/utils/palette/PALETTE. name nuxt", "composables/useX/useX(). name nuxt", "server/api/hi.get/hi(). place nuxt"}},
		{"React Router", `"@react-router/dev":"7.0.0"`, map[string]string{
			"app/routes/home.tsx": "export async function loader() {}\nexport function meta() { return []; }\nexport default function Home() { return null; }\n",
			"app/root.tsx":        "export function Layout() { return null; }\nexport default function App() { return null; }\n",
			"app/team/list.tsx":   "export function action() {}\nexport function sort() {}\n",
			"src/x.ts":            "export function loader() {}\n",
		}, []string{"app/root/App(). place @react-router/dev", "app/root/Layout(). name @react-router/dev", "app/routes/home/Home(). place @react-router/dev",
			"app/routes/home/loader(). name @react-router/dev", "app/routes/home/meta(). name @react-router/dev", "app/team/list/action(). name @react-router/dev"}},
		{"Astro", `"astro":"5.0.0"`, map[string]string{
			"src/pages/feed.xml.ts": "export const GET = () => new Response('');\nexport const prerender = false;\n", "src/middleware.ts": "export const onRequest = () => {};\n", "src/content.config.ts": "export const collections = {};\n",
		}, []string{"src/content.config/collections. name astro", "src/middleware/onRequest. name astro", "src/pages/feed.xml/GET. name astro", "src/pages/feed.xml/prerender. name astro"}},
		{"Storybook", `"storybook":"9.0.0"`, map[string]string{"src/Card.stories.ts": "const meta = {};\nexport default meta;\nexport const Primary = {};\n"},
			[]string{"src/Card.stories/Primary. place storybook", "src/Card.stories/meta. place storybook"}},
		{"configurations", ``, map[string]string{
			"vite.config.ts": "const conf = {};\nexport default conf;\nexport const extra = 1;\n", "next.config.js": "export default { port: 1 };\n", "vitest.config.unit.ts": "const unit = {};\nexport default unit;\n", "jest.config.js": "const jest = {};\nexport default jest;\n",
			"src/app.config.ts": "export const appConfig = {};\n", "app/api/route.ts": handler,
		}, []string{"jest.config/jest. place jest", "local 1 place next", "vite.config/conf. place vite", "vitest.config.unit/unit. place vitest"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := seededProject(t, tsCompilers[len(tsCompilers)-1].fixture, 1, false)
			files := map[string]string{
				"package.json":  `{"name":"app","type":"module","dependencies":{` + c.deps + `}}`,
				"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"ESNext","moduleResolution":"bundler","noEmit":true,"skipLibCheck":true,"allowJs":true,"jsx":"preserve","types":[]},"include":["**/*"],"exclude":["node_modules"]}`,
			}
			var code []string
			for f, b := range c.files {
				files[f] = b
				if !strings.HasPrefix(f, "node_modules/") && !strings.HasSuffix(f, ".json") {
					code = append(code, f)
				}
			}
			write(t, dir, files)
			h := startTSHost(t, 512)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			res, err := h.extract(ctx, dir, code...)
			if err != nil {
				t.Fatal(err)
			}
			var got, members []string
			for _, frag := range decodeFacts(t, res) {
				for _, r := range frag.Refs {
					if by, ok := strings.CutPrefix(r.Context, graph.MayMembers); ok && r.Rel == graph.RelMayUse {
						members = append(members, by+" "+r.To[strings.LastIndex(strings.TrimSuffix(r.To, "."), "/")+1:])
						continue
					}
					if r.Rel != graph.RelMayUse || !strings.HasPrefix(r.Context, graph.MayName) && !strings.HasPrefix(r.Context, graph.MayPlace) {
						continue
					}
					to, err := graph.ParseSymbol(r.To)
					if err != nil {
						t.Fatal(err)
					}
					got = append(got, fmt.Sprintf("%s %s", strings.ReplaceAll(strings.TrimPrefix(to.String(), "ts . . . "), "`", ""), strings.Replace(r.Context, ":", " ", 1)))
				}
			}
			slices.Sort(got)
			slices.Sort(c.want)
			slices.Sort(members)
			if want := conventionalMembers[c.name]; !slices.Equal(members, want) {
				t.Errorf("reads the members of %q, want %q", members, want)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}
