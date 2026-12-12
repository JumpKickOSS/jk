package workspace

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadMembers(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		ids   []string
	}{
		{
			name: "globs expand sorted, literals keep their order, duplicates collapse",
			files: map[string]string{
				"jk.toml":           "name = \"ws\"\n[workspace]\nmembers = [\"libs/*\", \"app\", \"libs/one\"]\n[java]\nversion = 25\n",
				"libs/two/jk.toml":  "name = \"two\"\n",
				"libs/one/jk.toml":  "name = \"one\"\n",
				"libs/notes/README": "no manifest: no member",
				"app/jk.toml":       "name = \"app\"\n",
			},
			ids: []string{"libs/one", "libs/two", "app"},
		},
		{
			name: "a native file makes a member without a jk.toml",
			files: map[string]string{
				"jk.toml":              "name = \"ws\"\n[workspace]\nmembers = [\"svc/*\"]\n",
				"svc/api/go.mod":       "module x\n",
				"svc/web/package.json": "{}",
				"svc/lib/pom.xml":      "<project/>", // import role: not a member
			},
			ids: []string{"svc/api", "svc/web"},
		},
		{
			name: "** spans directories and skips prunes, hidden dirs and nested checkouts",
			files: map[string]string{
				"jk.toml":                           "name = \"ws\"\n[workspace]\nmembers = [\"**\"]\nexclude = [\"legacy\"]\n",
				"a/go.mod":                          "module a\n",
				"a/b/c/go.mod":                      "module c\n",
				"web/package.json":                  "{}",
				"web/node_modules/dep/package.json": "{}",
				"target/x/go.mod":                   "module t\n",
				".cache/go.mod":                     "module h\n",
				"vendor-checkout/.git":              "gitdir: elsewhere",
				"vendor-checkout/go.mod":            "module v\n",
				"legacy/old/go.mod":                 "module old\n",
			},
			ids: []string{"a", "a/b/c", "web"},
		},
		{
			name: "exclude with negation and anchoring",
			files: map[string]string{
				"jk.toml":              "name = \"ws\"\n[workspace]\nmembers = [\"*/*\"]\nexclude = [\"examples/\", \"!examples/keep\", \"/libs/x*\"]\n",
				"examples/keep/go.mod": "module k\n",
				"examples/drop/go.mod": "module d\n",
				"libs/xa/go.mod":       "module xa\n",
				"libs/y/go.mod":        "module y\n",
			},
			ids: []string{"examples/keep", "libs/y"},
		},
		{
			name: "the root is a member only when listed",
			files: map[string]string{
				"jk.toml":      "name = \"ws\"\n[workspace]\nmembers = [\".\", \"tools\"]\n",
				"go.mod":       "module root\n",
				"tools/go.mod": "module tools\n",
			},
			ids: []string{".", "tools"},
		},
		{
			name:  "without [workspace] the root is the one member",
			files: map[string]string{"jk.toml": "name = \"solo\"\n[java]\nversion = 25\n"},
			ids:   []string{"."},
		},
		{
			name:  "a directory with only go.mod is a workspace of one",
			files: map[string]string{"go.mod": "module x\n"},
			ids:   []string{"."},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, c.files)
			w := load(t, root)
			if got := w.IDs(); !reflect.DeepEqual(got, c.ids) {
				t.Fatalf("ids %v, want %v", got, c.ids)
			}
		})
	}
}

func TestLoadErrors(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"a glob that matches nothing",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"libs/*\", \"app\"]\n", "app/jk.toml": "name = \"app\"\n", "libs/notes/": ""},
			"<dir>/jk.toml:3:12: [workspace] members entry `libs/*` matches no directory with a jk.toml or a file a pack recognises"},
		{"a literal with no project",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"gone\"]\n"},
			"<dir>/jk.toml:3:12: [workspace] members entry `gone`: gone holds no jk.toml and no file a pack recognises"},
		{"a bad glob",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"a**/x\"]\n"},
			"<dir>/jk.toml:3:12: [workspace] members entry `a**/x`: `**` must be a whole segment (a/**/b)"},
		{"a member that is a workspace",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"a\"]\n", "a/jk.toml": "name = \"a\"\n[workspace]\nmembers = []\n"},
			"<dir>/a/jk.toml:2:2: member a declares [workspace]; a workspace's member cannot be a workspace itself"},
		{"a member without a name",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"a\"]\n", "a/jk.toml": "[java]\nversion = 25\n"},
			"<dir>/a/jk.toml: jk.toml is missing required key `name`"},
		{"a group root read as a project",
			map[string]string{"jk.toml": "[workspaces]\nmembers = [\"cache\", \"insights\"]\n", "cache/jk.toml": "name = \"c\"\n"},
			"<dir>/jk.toml:1:2: this jk.toml groups workspaces (cache, insights) and is not a project: run this command in a member (jk -C cache …)"},
		{"two packs claim one manifest",
			map[string]string{"jk.toml": "name = \"x\"\n[java]\nversion = 25\n[node]\nversion = 24\n"},
			"<dir>/jk.toml: jk.toml is claimed by several packs (java, node); write pack = \"java\" (or another) to choose the one that builds it"},
		{"two truth files",
			map[string]string{"go.mod": "module x\n", "app.csproj": "<Project/>"},
			"<dir>: files of several packs: app.csproj (dotnet), go.mod (go); add a jk.toml with pack = \"dotnet\" (or another) to choose the one that builds it"},
		{"an unknown pack",
			map[string]string{"jk.toml": "name = \"x\"\npack = \"gp\"\n"},
			"<dir>/jk.toml:2:1: pack = \"gp\": no such pack; did you mean \"go\"?"},
		{"a [uses] cycle",
			map[string]string{
				"jk.toml":   "name = \"ws\"\n[workspace]\nmembers = [\"a\", \"b\"]\n",
				"a/jk.toml": "name = \"a\"\n[uses]\nb = \"x\"\n",
				"b/jk.toml": "name = \"b\"\n[uses]\na = \"y\"\n",
			},
			"<dir>/a/jk.toml:3:1: dependency cycle: a → b → a"},
		{"a [uses] to nothing",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"a\"]\n", "a/jk.toml": "name = \"a\"\n[uses]\nweb = \"assets\"\n"},
			"<dir>/a/jk.toml:3:1: [uses] web: no member has this path or name"},
		{"an empty root",
			map[string]string{"README": "x"},
			"<dir>: no jk.toml and no file a pack recognises"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, c.files)
			_, err := Load(root, LoadOptions{Claims: testClaims(t)})
			if got := errText(err, root); got != c.want {
				t.Fatalf("\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

func TestPrimaryPackRule(t *testing.T) {
	cases := []struct {
		name    string
		files   map[string]string
		member  string
		primary string
		packs   []string
	}{
		{"manifest claim beats a native marker (node build inside a JVM module)",
			map[string]string{"jk.toml": "name = \"web\"\n[java]\nversion = 25\n", "package.json": "{}"},
			".", "java", []string{"java", "node"}},
		{"explicit pack beats claims",
			map[string]string{"jk.toml": "name = \"x\"\npack = \"node\"\n[java]\nversion = 25\n[node]\nversion = 24\n", "package.json": "{}"},
			".", "node", []string{"node", "java"}},
		{"a pack's subtree under a core table claims the member",
			map[string]string{"jk.toml": "name = \"x\"\n[profiles.ci.java]\njavac = [\"-Werror\"]\n", "package.json": "{}"},
			".", "java", []string{"java", "node"}},
		{"truth beats marker",
			map[string]string{"go.mod": "module x\n", "package.json": "{}"},
			".", "go", []string{"go", "node"}},
		{"a jk.toml with only config keeps the native pack",
			map[string]string{"jk.toml": "[config]\nquiet = true\n", "go.mod": "module x\n"},
			".", "go", []string{"go"}},
		{"a member with nothing of its own takes the root's pack",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"core\"]\n[java]\nversion = 25\n", "core/jk.toml": "name = \"core\"\n"},
			"core", "java", []string{"java"}},
		{"a native member under a JVM root keeps its own pack",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"cli\"]\n[java]\nversion = 25\n", "cli/go.mod": "module cli\n"},
			"cli", "go", []string{"go"}},
		{"a build file alone makes its pack's member",
			map[string]string{"pom.xml": "<project/>"},
			".", "maven", []string{"maven"}},
		{"beside a jk.toml a build file makes nothing (the project chose jk)",
			map[string]string{"jk.toml": "name = \"x\"\n[java]\nversion = 25\n", "pom.xml": "<project/>"},
			".", "java", []string{"java"}},
		{"beside a jk.toml of only a name and version a build file makes nothing (jk import's output)",
			map[string]string{"jk.toml": "name = \"both\"\nversion = \"1.0.0\"\n", "pom.xml": "<project/>"},
			".", "", nil},
		{"a member's jk.toml with nothing of its own takes the root's pack, not its build file's",
			map[string]string{"jk.toml": "name = \"ws\"\n[workspace]\nmembers = [\"core\"]\n[java]\nversion = 25\n", "core/jk.toml": "name = \"core\"\n", "core/pom.xml": "<project/>"},
			"core", "java", []string{"java"}},
		{"a jk.toml choosing a build file's pack needs no name",
			map[string]string{"jk.toml": "pack = \"maven\"\n", "pom.xml": "<project/>", "settings.gradle": ""},
			".", "maven", []string{"maven"}},
		{"build files of two tools: the one with its wrapper wins",
			map[string]string{"pom.xml": "<project/>", "build.gradle": "", "gradlew": ""},
			".", "gradle", []string{"gradle"}},
		{"build files of two tools: the other wrapper wins too",
			map[string]string{"pom.xml": "<project/>", "settings.gradle.kts": "", "mvnw.cmd": ""},
			".", "maven", []string{"maven"}},
		{"a wrapper alone makes nothing",
			map[string]string{"go.mod": "module x\n", "gradlew": ""},
			".", "go", []string{"go"}},
		{"lock files never confer membership",
			map[string]string{"go.mod": "module x\n", "package-lock.json": "{}"},
			".", "go", []string{"go"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, c.files)
			w, err := Load(root, LoadOptions{Claims: buildToolClaims(t)})
			if err != nil {
				t.Fatal(err)
			}
			m := w.Member(c.member)
			if m == nil {
				t.Fatalf("no member %s", c.member)
			}
			if m.Primary != c.primary || !reflect.DeepEqual(m.Packs, c.packs) {
				t.Fatalf("primary %q packs %v, want %q %v", m.Primary, m.Packs, c.primary, c.packs)
			}
		})
	}
}

// buildToolClaims is testClaims's packs and two delegate packs (maven, gradle) that drive the
// build files the JVM pack imports, unmodified, each with its wrapper.
func buildToolClaims(t *testing.T) *Claims {
	t.Helper()
	c, err := NewClaims([]string{"lint"}, append(testClaims(t).Packs(),
		PackClaim{Pack: "maven", NativeFiles: []NativeFile{{Pattern: "pom.xml", Role: RoleBuild}, {Pattern: "mvnw", Role: RoleWrapper}, {Pattern: "mvnw.cmd", Role: RoleWrapper}}},
		PackClaim{Pack: "gradle", NativeFiles: []NativeFile{{Pattern: "settings.gradle*", Role: RoleBuild}, {Pattern: "build.gradle*", Role: RoleBuild}, {Pattern: "gradlew", Role: RoleWrapper}, {Pattern: "gradlew.bat", Role: RoleWrapper}}})...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestBuildToolsRefused: build files of two tools with both wrappers or neither are refused, the
// error naming both files and how to choose.
func TestBuildToolsRefused(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"neither wrapper", map[string]string{"pom.xml": "<project/>", "settings.gradle": ""},
			[]string{"no wrapper of any", "pom.xml (maven)", "settings.gradle (gradle)", `pack = "gradle" (or "maven")`, "add that tool's wrapper"}},
		{"both wrappers", map[string]string{"pom.xml": "<project/>", "build.gradle.kts": "", "mvnw": "", "gradlew": ""},
			[]string{"each with its wrapper", "pom.xml (maven)", "build.gradle.kts (gradle)", "gradlew", "mvnw", `pack = "gradle" (or "maven")`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeTree(t, root, c.files)
			_, err := Load(root, LoadOptions{Claims: buildToolClaims(t)})
			if err == nil {
				t.Fatal("loaded")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q lacks %q", err, w)
				}
			}
		})
	}
}

// TestBuildTool: the tool a directory builds with by its build files alone, the rule jk import
// reads to choose a file; the refusal is a *ToolChoiceError carrying each tool's files.
func TestBuildTool(t *testing.T) {
	cases := []struct {
		name      string
		files     []string
		pack      string
		want      []string
		found     string // the refusal's Found, or "" when a tool is chosen
		choiceFor map[string][]string
	}{
		{"nothing", []string{"README.md"}, "", nil, "", nil},
		{"one tool", []string{"pom.xml"}, "maven", []string{"pom.xml"}, "", nil},
		{"one tool, its files", []string{"settings.gradle.kts", "build.gradle.kts"}, "gradle", []string{"settings.gradle.kts", "build.gradle.kts"}, "", nil},
		{"maven wrapper", []string{"pom.xml", "build.gradle", "mvnw"}, "maven", []string{"pom.xml"}, "", nil},
		{"gradle wrapper", []string{"pom.xml", "build.gradle", "gradlew.bat"}, "gradle", []string{"build.gradle"}, "", nil},
		{"both wrappers", []string{"pom.xml", "build.gradle", "mvnw", "gradlew"}, "", nil, "each with its wrapper",
			map[string][]string{"maven": {"pom.xml"}, "gradle": {"build.gradle"}}},
		{"neither wrapper", []string{"pom.xml", "settings.gradle", "build.gradle"}, "", nil, "no wrapper of any",
			map[string][]string{"maven": {"pom.xml"}, "gradle": {"settings.gradle", "build.gradle"}}},
	}
	claims := buildToolClaims(t)
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{}
			for _, f := range c.files {
				files[f] = ""
			}
			writeTree(t, dir, files)
			pack, got, err := claims.BuildTool(dir)
			if c.found != "" {
				var tc *ToolChoiceError
				if !errors.As(err, &tc) {
					t.Fatalf("got %q %v, %v; want a *ToolChoiceError", pack, got, err)
				}
				var we *Error
				if !strings.Contains(tc.Found, c.found) || strings.Contains(tc.Found, ManifestName) || !errors.As(err, &we) || !strings.Contains(err.Error(), `pack = "`) {
					t.Errorf("refusal: found %q, error %q", tc.Found, err)
				}
				if !reflect.DeepEqual(tc.Files, c.choiceFor) {
					t.Errorf("files by tool %v, want %v", tc.Files, c.choiceFor)
				}
				return
			}
			if err != nil || pack != c.pack || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %q %v, %v; want %q %v", pack, got, err, c.pack, c.want)
			}
		})
	}
}

func TestInheritanceAndMemberRead(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"jk.toml":      "name = \"jk\"\nversion = \"0.6.1\"\n[workspace]\nmembers = [\"core\", \"cli\", \"web\"]\n[java]\nversion = 25\n[go]\nversion = \"1.25\"\n",
		"core/jk.toml": "name = \"jk-core\"\n[java.dependencies]\nguava = \"33\"\n[java]\nversion = 21\n",
		"cli/go.mod":   "module cli\n",
		"cli/go.sum":   "x h1:abc\n",
		"web/jk.toml":  "name = \"web\"\nversion = \"2.0\"\n[java.application]\nmain = \"M\"\n[uses]\njk-core = \"assets\"\n",
	})
	w := load(t, root)
	core, cli, web := w.Member("core"), w.Member("cli"), w.Member("web")
	if core.Version != "0.6.1" || web.Version != "2.0" || cli.Version != "0.6.1" {
		t.Fatalf("versions %q %q %q", core.Version, web.Version, cli.Version)
	}
	if len(core.Toolchains) != 1 || core.Toolchains[0].Request != "21" || core.Toolchains[0].Inherited {
		t.Fatalf("core toolchains %+v", core.Toolchains)
	}
	if len(cli.Toolchains) != 1 || cli.Toolchains[0].Kind != "go" || cli.Toolchains[0].Request != "1.25" || !cli.Toolchains[0].Inherited {
		t.Fatalf("cli toolchains %+v", cli.Toolchains)
	}
	if len(web.Toolchains) != 1 || web.Toolchains[0].Kind != "jdk" || !web.Toolchains[0].Inherited {
		t.Fatalf("web toolchains %+v", web.Toolchains)
	}
	if len(web.Uses) != 1 || web.Uses[0].Member != "core" {
		t.Fatalf("uses %+v", web.Uses)
	}
	if got := w.Graph().Deps("web"); !reflect.DeepEqual(got, []string{"core"}) {
		t.Fatalf("graph %v", got)
	}
	if got := w.Graph().Order(); !reflect.DeepEqual(got, []string{"core", "cli", "web"}) {
		t.Fatalf("order %v", got)
	}
	req, err := w.MemberRead("core", "java")
	if err != nil {
		t.Fatal(err)
	}
	if req.Member != "core" || req.Dir != filepath.Join(root, "core") || string(req.Tables) != `{"java":{"dependencies":{"guava":"33"},"version":21}}` || string(req.RootTables) != `{"java":{"version":25}}` {
		t.Fatalf("member/read %+v %s", req, req.Tables)
	}
	req, _ = w.MemberRead("cli", "go")
	if req.Tables != nil || !reflect.DeepEqual(req.NativeFiles, []string{"go.mod", "go.sum"}) {
		t.Fatalf("native member/read %+v", req)
	}
	if !strings.HasPrefix(cli.Native[0].Digest, "sha256:") || cli.Native[0].File != "go.mod" {
		t.Fatalf("native digest %+v", cli.Native)
	}
	infos := w.MemberInfos()
	b, _ := json.Marshal(infos)
	const want = `[{"member":"core","name":"jk-core","version":"0.6.1","packs":["java"]},{"member":"cli","name":"cli","version":"0.6.1","packs":["go"]},{"member":"web","name":"web","version":"2.0","packs":["java"],"dependsOn":["core"]}]`
	if string(b) != want {
		t.Fatalf("infos\n got %s\nwant %s", b, want)
	}
	g, err := w.GraphWith(map[string][]string{"core": {"web"}})
	var ce *CycleError
	if !errors.As(err, &ce) || g != nil || err.Error() != "dependency cycle: core → web → core" {
		t.Fatalf("pack edge cycle: %v", err)
	}
}
