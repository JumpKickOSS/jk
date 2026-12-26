package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// services answers as osv.dev, npm, Maven Central, the Go proxy, GitHub and go.dev do, for the
// packages of the planted tree.
func services(t *testing.T) *watch {
	t.Helper()
	advisories := map[string]string{ // package@version -> id
		"example.org/old@1.0.0":   "GO-1",
		"com.acme:old@1.0":        "GHSA-java",
		"com.acme:tested@1.0":     "GHSA-java-test",
		"old-in-page@1.0.0":       "GHSA-npm",
		"@scope/old-tool@1.0.0":   "GHSA-npm-dev",
		"deploys@1.0.0":           "GHSA-npm-deploy",
		"com.acme:withdrawn@1.0":  "GHSA-withdrawn",
		"com.acme:not-asked@99.0": "GHSA-never",
	}
	answers := map[string]string{
		"/npm/old-in-page":                               `{"dist-tags":{"latest":"2.0.0"}}`,
		"/npm/@scope%2fold-tool":                         `{"dist-tags":{"latest":"1.0.0"}}`,
		"/npm/deploys":                                   `{"dist-tags":{"latest":"1.0.1"}}`,
		"/npm/pinned":                                    `{"dist-tags":{"latest":"3.0.0"}}`,
		"/proxy/example.org/old/@latest":                 `{"Version":"v1.2.0"}`,
		"/proxy/example.org/!fresh/@latest":              `{"Version":"v1.0.0"}`,
		"/github/repos/acme/action/releases/latest":      `{"tag_name":"v7.0.1"}`,
		"/godev/dl/":                                     `[{"version":"go1.99.1"},{"version":"go1.98.4"}]`,
		"/central/com/acme/old/maven-metadata.xml":       metadata("1.0", "1.4", "2.0-rc1", "1.10", "20010101"),
		"/central/com/acme/tested/maven-metadata.xml":    metadata("1.0", "2.0-M1"),
		"/central/com/acme/withdrawn/maven-metadata.xml": metadata("1.0"),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" && !strings.HasPrefix(r.URL.Path, "/github/") {
			t.Errorf("the token went to %s", r.URL)
		}
		switch path := r.URL.EscapedPath(); {
		case path == "/osv/v1/querybatch":
			var ask struct {
				Queries []struct {
					Package struct{ Name string }
					Version string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&ask); err != nil {
				t.Error(err)
			}
			var out []string
			for _, q := range ask.Queries {
				if id := advisories[q.Package.Name+"@"+q.Version]; id != "" {
					out = append(out, fmt.Sprintf(`{"vulns":[{"id":%q}]}`, id))
				} else {
					out = append(out, `{}`)
				}
			}
			fmt.Fprintf(rw, `{"results":[%s]}`, strings.Join(out, ","))
		case strings.HasPrefix(path, "/osv/v1/vulns/"):
			id := strings.TrimPrefix(path, "/osv/v1/vulns/")
			withdrawn := ""
			if id == "GHSA-withdrawn" {
				withdrawn = `"withdrawn":"2026-01-01T00:00:00Z",`
			}
			fmt.Fprintf(rw, `{"id":%q,%s"summary":"a hole | in it","affected":[{"package":{"name":"com.acme:old"},"ranges":[{"events":[{"introduced":"0"},{"fixed":"0.9"},{"fixed":"1.3"}]}]}]}`, id, withdrawn)
		case answers[path] != "":
			fmt.Fprint(rw, answers[path])
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(srv.Close)
	u := srv.URL
	return &watch{client: srv.Client(), token: "t", sites: sites{osv: u + "/osv", npm: u + "/npm", central: u + "/central", google: u + "/google", proxy: u + "/proxy", github: u + "/github", godev: u + "/godev"}}
}

func metadata(versions ...string) string {
	return "<metadata><versioning><latest>" + versions[0] + "</latest><versions><version>" + strings.Join(versions, "</version><version>") + "</version></versions></versioning></metadata>"
}

// planted is a tree with an old dependency in each ecosystem, shipped and not, and old pins.
func planted(t *testing.T, edit map[string][2]string) string {
	t.Helper()
	const sha = "0123456789012345678901234567890123456789"
	artifact := func(name, scopes string) string {
		return fmt.Sprintf("[[pack.java.artifact]]\nname = \"com.acme:%s:jar:\"\nversion = \"1.0\"\n[pack.java.artifact.members]\n\"a/b\" = [%s]\n", name, scopes)
	}
	files := map[string]string{
		goMod:                                  "module x\n\ngo 1.98.4\n\nrequire (\n\texample.org/old v1.0.0\n\texample.org/Fresh v1.0.0 // indirect\n)\n",
		javaLock:                               artifact("old", `"main", "test"`) + artifact("tested", `"test"`) + artifact("withdrawn", `"main"`),
		javaTree + "/jk.toml":                  "name = \"x\"\n[java.managed-dependencies]\ntested = { group = \"com.acme\", version = \"1.0\" }\n",
		javaTree + "/a/b/jk.toml":              "[java.dependencies]\nold = \"1.0\"\nsibling.workspace = true\n[java.test-dependencies]\nw = { group = \"com.acme\", name = \"withdrawn\", version = \"1.0\" }\n",
		webLock:                                `{"packages":{"":{"name":"web"},"node_modules/old-in-page":{"version":"1.0.0"},"node_modules/x/node_modules/@scope/old-tool":{"version":"1.0.0","dev":true}}}`,
		hostingLock:                            `{"packages":{"node_modules/deploys":{"version":"1.0.0"}}}`,
		"web/package.json":                     `{"dependencies":{"old-in-page":"1.0.0"},"devDependencies":{"@scope/old-tool":"1.0.0","alias":"npm:pinned@2.0.0"}}`,
		"scripts/release/hosting/package.json": `{"dependencies":{"deploys":"1.0.0"}}`,
		".github/workflows/ci.yml":             "steps:\n  - uses: acme/action/sub@" + sha + " # v7.0.0\n  - uses: acme/action@" + sha + " # v7.0.0\n",
		"tool.sh":                              "tool_v=1.0.0\n",
		pinsFile:                               "[[pin]]\nfile = \"go.mod\"\nmatch = '(?m)^go (\\S+)$'\nfrom = \"go\"\n[[pin]]\nfile = \"tool.sh\"\nmatch = 'tool_v=(\\S+)'\nfrom = \"npm:pinned\"\nheld = \"on purpose\"\n",
	}
	root := t.TempDir()
	for name, text := range files {
		if e, ok := edit[name]; ok {
			if !strings.Contains(text, e[0]) {
				t.Fatalf("%s has no %q", name, e[0])
			}
			text = strings.ReplaceAll(text, e[0], e[1])
		}
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A planted old dependency of each ecosystem is reported, with its advisory and as behind; only
// those that ship are counted; and a pin that is current or a candidate for release is not named.
func TestReport(t *testing.T) {
	w := services(t)
	w.root = planted(t, nil)
	var out strings.Builder
	shipped, err := w.report(&out, false)
	if err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if shipped != 2 {
		t.Errorf("%d shipped packages with an advisory, want the jar and the page's", shipped)
	}
	for _, want := range []string{
		"8 packages looked up (Go 2, Maven 3, npm 3)",
		"| example.org/old 1.0.0 | vuln.sh says | GO-1 a hole \\| in it | - | go.mod |",
		"| com.acme:old 1.0 | **yes** | GHSA-java a hole \\| in it | 1.3 | " + javaLock + " |",
		"| com.acme:tested 1.0 | no | GHSA-java-test",
		"| old-in-page 1.0.0 | **yes** | GHSA-npm ",
		"| @scope/old-tool 1.0.0 | no | GHSA-npm-dev",
		"| deploys 1.0.0 | no | GHSA-npm-deploy",
		"| go | 1.98.4 | 1.99.1 | go.mod |  |",
		"| gomod:example.org/old | 1.0.0 | 1.2.0 | go.mod |  |",
		"| maven:com.acme:old | 1.0 | 1.10 | " + javaTree + "/a/b/jk.toml |  |",
		"| npm:old-in-page | 1.0.0 | 2.0.0 | web/package.json |  |",
		"| npm:pinned | 1.0.0 | 3.0.0 | tool.sh | on purpose |",
		"| npm:pinned | 2.0.0 | 3.0.0 | web/package.json | beside the latest, as alias |",
		"| github:acme/action | 7.0.0 | 7.0.1 | .github/workflows/ci.yml |  |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q", want)
		}
	}
	for _, not := range []string{"withdrawn", "Fresh", "maven:com.acme:tested", "npm:@scope/old-tool"} {
		if strings.Contains(got, not) {
			t.Errorf("%q is named", not)
		}
	}
	if n := strings.Count(got, "github:acme/action"); n != 1 {
		t.Errorf("the action is named %d times", n)
	}
	if t.Failed() {
		t.Log(got)
	}
}

func TestAdvisoriesAlone(t *testing.T) {
	w := services(t)
	w.root = planted(t, map[string][2]string{
		javaLock: {`"main", "test"`, `"test"`},
		webLock:  {`"version":"1.0.0"}`, `"version":"1.0.1"}`},
	})
	var out strings.Builder
	shipped, err := w.report(&out, true)
	if err != nil || shipped != 0 || strings.Contains(out.String(), "Behind") || !strings.Contains(out.String(), "GHSA-java ") {
		t.Errorf("%d shipped, %v\n%s", shipped, err, out.String())
	}
}

// A service that does not answer, and a file that no longer says what it did, are failures: neither
// is a clean report.
func TestNoAnswerIsNoReport(t *testing.T) {
	for name, edit := range map[string]map[string][2]string{
		"a pattern that matches nothing": {"tool.sh": {"tool_v", "renamed"}},
		"a package nobody serves":        {"web/package.json": {"old-in-page", "unknown"}},
		"an empty go.mod":                {goMod: {"example.org", "example"}},
		"a lock of another form":         {javaLock: {"[[pack.java.artifact]]", "[[pack.java.other]]"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := services(t)
			w.root = planted(t, edit)
			if _, err := w.report(&strings.Builder{}, false); err == nil {
				t.Error("reported")
			}
		})
	}
	w := services(t)
	w.root = planted(t, nil)
	w.sites.osv += "/gone"
	if _, err := w.report(&strings.Builder{}, true); err == nil {
		t.Error("reported with no answer from osv.dev")
	}
}

// This repository's own files are read whole: each pin of pins.toml still matches.
func TestThisTree(t *testing.T) {
	w := watch{root: filepath.Join("..", "..", "..")}
	if _, err := os.Stat(filepath.Join(w.root, filepath.FromSlash(javaLock))); os.IsNotExist(err) {
		t.Skip("no Java tree here: remote-windows.sh copies none")
	}
	deps, err := w.packages()
	if err != nil {
		t.Fatal(err)
	}
	shipped := map[string]int{}
	for _, d := range deps {
		if d.shipped {
			shipped[d.ecosystem]++
		}
	}
	if len(deps) < 500 || shipped["Maven"] < 20 || shipped["npm"] < 20 {
		t.Errorf("%d packages, shipped %v", len(deps), shipped)
	}
	pins, err := w.pins()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pins {
		if n, _ := numbers(p.version); len(n) == 0 {
			t.Errorf("%s: %s names version %q", p.File, p.From, p.version)
		}
	}
	if len(pins) < 100 {
		t.Errorf("%d pins", len(pins))
	}
}

func TestNewestLike(t *testing.T) {
	for _, c := range []struct{ at, among, want string }{
		{"1.9", "1.9 1.10 1.2", "1.10"},
		{"1.0", "2.0-rc1 1.1-beta", "1.0"},
		{"33.8.0-jre", "33.9.0-android 33.9.0-jre", "33.9.0-jre"},
		{"7.0.0.Final", "7.1.0.Alpha1 7.0.1.Final", "7.0.1.Final"},
		{"2.6", "20030203.000550 2.7", "2.7"},
		{"1.0", "1.0.0", "1.0"},
	} {
		if got := newestLike(c.at, strings.Fields(c.among)); got != c.want {
			t.Errorf("%s among %s: %s, want %s", c.at, c.among, got, c.want)
		}
	}
}
