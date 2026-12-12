package workspace

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func parse(t *testing.T, src string) *Manifest {
	t.Helper()
	m, err := ParseManifest("jk.toml", []byte(src), testClaims(t))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestManifestCoreAndPackTables(t *testing.T) {
	m := parse(t, `name = "app"
version = "1.2.0"
description = "an app"

[java]
version = 25
group = "com.acme"

[workspace]
members = ["libs/*", "app"]
exclude = ["libs/legacy"]

[workspace.java.dependencies]
guava = "33.0"

[java.dependencies]
guava.workspace = true
jackson = { group = "com.fasterxml", version = "2.0" }

[test.suites.it]
tags = ["slow", "net"]

[format]
enforce = true

[uses]
web = "assets"
"libs/proto" = { output = "descriptor" }
`)
	if m.Name != "app" || m.Version != "1.2.0" || m.Description != "an app" {
		t.Fatalf("identity: %q %q %q", m.Name, m.Version, m.Description)
	}
	if got := entryValues(m.Workspace.Members); !reflect.DeepEqual(got, []string{"libs/*", "app"}) {
		t.Fatalf("members %v", got)
	}
	if got := m.Workspace.Exclude[0].Pos.String(); got != "jk.toml:11:12" {
		t.Fatalf("exclude pos %s", got)
	}
	if len(m.Toolchains) != 1 || m.Toolchains[0] != (ToolchainReq{Key: "java", Kind: "jdk", Pack: "java", Request: "25", Pos: Pos{"jk.toml", 6, 1}}) {
		t.Fatalf("toolchains %+v", m.Toolchains)
	}
	var names []string
	for _, tb := range m.Tables {
		names = append(names, tb.Pack+":"+tb.Name)
	}
	want := []string{"java:java", "java:workspace.java"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("tables %v, want %v", names, want)
	}
	b, err := json.Marshal(m.PackTables("java"))
	if err != nil {
		t.Fatal(err)
	}
	// The neutral halves of the split lanes reach the pack, [format] included (N5).
	const wantJSON = `{"format":{"enforce":true},"java":{"dependencies":{"guava":{"workspace":true},"jackson":{"group":"com.fasterxml","version":"2.0"}},"group":"com.acme","version":25},"test":{"suites":{"it":{"tags":["slow","net"]}}},"workspace.java":{"dependencies":{"guava":"33.0"}}}`
	if string(b) != wantJSON {
		t.Fatalf("pack tables\n got %s\nwant %s", b, wantJSON)
	}
	java, _ := m.Table("java")
	for rel, want := range map[string]string{
		"dependencies":                    "jk.toml:16:7",
		"dependencies.guava.workspace":    "jk.toml:17:7",
		"dependencies.jackson.version":    "jk.toml:18:38",
		"dependencies.jackson.nope":       "jk.toml:18:1",
		"dependencies.jackson.nope.deep":  "jk.toml:18:1",
		"dependencies.guava":              "jk.toml:17:1",
		"dependencies.guava.workspace.no": "jk.toml:17:7",
		"group":                           "jk.toml:7:1",
	} {
		if got := java.At(rel).String(); got != want {
			t.Errorf("dependencies.At(%q) = %s, want %s", rel, got, want)
		}
	}
	test, _ := m.Table("test")
	if got := test.At("suites.it.tags[1]").String(); got != "jk.toml:21:17" {
		t.Errorf("suites.it.tags[1] at %s", got)
	}
	if len(m.Lanes) != 2 || m.Lanes[0].Name != "test" || m.Lanes[1].Name != "format" {
		t.Fatalf("lanes %+v", m.Lanes)
	}
	if len(m.Uses) != 2 || m.Uses[1] != (Use{Target: "libs/proto", Output: "descriptor", Pos: Pos{"jk.toml", 28, 1}}) {
		t.Fatalf("uses %+v", m.Uses)
	}
	if got := m.Claimed(); !reflect.DeepEqual(got, []string{"java"}) {
		t.Fatalf("claimed %v", got)
	}
}

func TestManifestToolchainForms(t *testing.T) {
	m := parse(t, `name = "x"
go.version = 1.20

[node]
version = 24
registry = "r"

[dotnet]
sdk = "x"
`)
	want := []ToolchainReq{
		{Key: "go", Kind: "go", Pack: "go", Request: "1.20", Pos: Pos{"jk.toml", 2, 4}},
		{Key: "node", Kind: "node", Pack: "node", Request: "24", Pos: Pos{"jk.toml", 5, 1}},
	}
	if !reflect.DeepEqual(m.Toolchains, want) {
		t.Fatalf("got %+v", m.Toolchains)
	}
	if got := m.PackTables("node")["node"]; !reflect.DeepEqual(got, map[string]any{"version": int64(24), "registry": "r"}) {
		t.Fatalf("node table %v", got)
	}
	if got := m.Claimed(); !reflect.DeepEqual(got, []string{"dotnet", "go", "node"}) {
		t.Fatalf("claimed %v", got)
	}
	inherit := parse(t, "name = \"m\"\n[java]\nversion = { workspace = true }\n")
	if len(inherit.Toolchains) != 0 || !reflect.DeepEqual(inherit.Claimed(), []string{"java"}) {
		t.Fatalf("{ workspace = true } is no request of its own: %+v", inherit.Toolchains)
	}
}

func TestManifestErrors(t *testing.T) {
	cases := []struct {
		name, src, want string
	}{
		{"misspelt table", "name = \"a\"\n\n[dependncies]\nx = \"1\"\n",
			"jk.toml:3:2: [dependncies]: not a jk.toml table; did you mean [java.dependencies]?"},
		{"a pack's table at the top", "name = \"a\"\n\n[dependencies]\nx = \"1\"\n[java]\nversion = 25\n",
			"jk.toml:3:2: [dependencies]: not a jk.toml table; a language's settings live under its pack's table: did you mean [java.dependencies]?"},
		{"a pack's key at the top", "name = \"a\"\ngroup = \"g\"\n[java]\nversion = 25\n",
			"jk.toml:2:1: `group`: not a jk.toml key; a language's settings live under its pack's table: did you mean `group` under [java]?"},
		{"unknown table far from any", "name = \"a\"\n[shiny-new-table]\na = 1\n",
			"jk.toml:2:2: [shiny-new-table]: not a jk.toml table (a language's settings live under its pack's table: [dotnet], [go], [java], [node])"},
		{"unknown key", "name = \"a\"\nfrobnicate = 3\n",
			"jk.toml:2:1: `frobnicate`: not a jk.toml key (a language's settings live under its pack's table: [dotnet], [go], [java], [node])"},
		{"misspelt key", "name = \"a\"\nversoin = \"1\"\n",
			"jk.toml:2:1: `versoin`: not a jk.toml key; did you mean `version`?"},
		{"misspelt pack", "name = \"a\"\n[jav]\nversion = 25\n",
			"jk.toml:2:2: [jav]: not a jk.toml table; did you mean [java]?"},
		{"toolchain scalar", "name = \"a\"\njava = 25\n[go]\nversion = \"1.25\"\n",
			"jk.toml:2:1: `java = 25`: the java pack's settings are its table; write [java] with version = 25"},
		{"toolchain string scalar", "name = \"a\"\ngo = \"1.25\"\n[java]\nversion = 25\n",
			"jk.toml:2:1: `go = \"1.25\"`: the go pack's settings are its table; write [go] with version = \"1.25\""},
		{"toolchain bad type", "name = \"a\"\njava = true\n", "jk.toml:2:1: `java` is the java pack's table; write [java]"},
		{"toolchain version type", "name = \"a\"\n[java]\nversion = true\n", "jk.toml:3:1: [java] version must be a version (a string or a number) or { workspace = true }, not a boolean"},
		{"toolchain version table", "name = \"a\"\n[java]\nversion = { workspace = false }\n", "jk.toml:3:1: [java] version must be a version (a string or a number) or { workspace = true }"},
		{"test language key", "[test]\njvm-args = [\"-ea\"]\n[java]\nversion = 25\n",
			"jk.toml:2:1: [test] holds what every language has (suites, guard-suites, fast-method-budget, cache, idle-timeout, network, quarantine, failures, env, workers, serial-tags, tools, locale, timezone, coverage); `jvm-args` is a language's setting: write it under [dotnet.test] or [go.test] or [java.test] or [node.test]"},
		{"test misspelt key", "[test]\nguard-suits = []\n", "jk.toml:2:1: [test] unknown key `guard-suits`; did you mean `guard-suites`?"},
		{"suite language key", "[test.suites.it]\ntags = [\"it\"]\nclasses = [\"*IT\"]\n[java]\nversion = 25\n",
			"jk.toml:3:1: [test.suites.it] holds what every language has (tags, exclude-tags, env, timeout, explicit); `classes` is a language's setting: write it under [dotnet.test.suites.it] or [go.test.suites.it] or [java.test.suites.it] or [node.test.suites.it]"},
		{"publish language key", "[publish]\nsign = true\nlicenses = []\n[java]\nversion = 25\n",
			"jk.toml:3:1: [publish] holds what every language has (sign, key-file, sbom, provenance, skip); `licenses` is a language's setting: write it under [dotnet.publish] or [go.publish] or [java.publish] or [node.publish]"},
		{"format language key", "[format]\nenforce = true\noptimize-imports = false\n[java]\nversion = 25\n",
			"jk.toml:3:1: [format] holds what every language has (style, enforce, ratchet-from, exclude); `optimize-imports` is a language's setting: write it under [dotnet.format] or [go.format] or [java.format] or [node.format]"},
		{"name not a string", "name = 3\n", "jk.toml:1:1: `name` must be a string, not an integer"},
		{"duplicate key", "name = \"a\"\nname = \"b\"\n", "jk.toml:2:1: "},
		{"syntax", "name = \"a\nversion = 1\n", "jk.toml:1:"},
		{"workspace key", "[workspace]\nmembrs = [\"a\"]\n", "jk.toml:2:1: [workspace] unknown key `membrs`; did you mean `members`?"},
		{"workspace unknown far", "[workspace]\nzzzzzzzz = 1\n", "jk.toml:2:1: [workspace] unknown key `zzzzzzzz` — expected one of: members, exclude, dotnet, go, java, node"},
		{"modules", "[workspace]\nmodules = [\"b\"]\n[java]\nversion = 25\n", "jk.toml:2:1: [workspace] lists its members as members: write members = [\"…\"] in place of modules"},
		{"workspace pack key", "[workspace.dependencies]\nguava = \"33\"\n[java]\nversion = 25\n", "jk.toml:1:12: [workspace] unknown key `dependencies`; a language's settings live under its pack's table: did you mean [workspace.java.dependencies]?"},
		{"workspace pack scalar", "[workspace]\njava = 25\n", "jk.toml:2:1: [workspace] `java` is the java pack's table; write [workspace.java]"},
		{"members not strings", "[workspace]\nmembers = [\"a\", 2]\n", "jk.toml:2:17: [workspace] members must be an array of strings"},
		{"member outside root", "[workspace]\nmembers = [\"../x\"]\n", "jk.toml:2:12: [workspace] members entry `../x`: a member is a directory below the root"},
		{"env unknown", "[env]\nTZ = \"UTC\"\n", "jk.toml:2:1: [env] unknown key `TZ`; to set a variable use vars = [{ TZ = \"…\" }]"},
		{"env inherit type", "[env]\ninherit = \"yes\"\n", "jk.toml:2:1: [env] inherit must be true or false"},
		{"env twice", "[env]\nrequire = [\"A\"]\noptional = [\"A\"]\n", "jk.toml:3:13: [env] A is declared twice; keep one declaration"},
		{"env name with value", "[env]\nrequire = [\"A=1\"]\n", "jk.toml:2:12: [env].require[0]: \"A=1\" is not a name; to set a value write { A = \"1\" }"},
		{"env var forward", "[env]\nvars = [\"CI\"]\n", "jk.toml:2:9: [env] vars: \"CI\" is a name, not a value; declare it with optional = [\"CI\"] (or require)"},
		{"env declared and set", "[env]\nrequire = [\"A\"]\nvars = [{ A = \"1\" }]\n", "jk.toml:3:11: [env] A is declared and also set in vars; keep the declaration or the value"},
		{"env scope", "[env]\nscope = [\"A*B\"]\n", "jk.toml:2:10: [env].scope[0]: \"A*B\" is not a name pattern; write a name or a prefix ending in *, e.g. \"SPRING_*\""},
		{"config table value", "[config]\ncolor = [1]\n", "jk.toml:2:1: [config] color must be a string, number or boolean, not an array"},
		{"profile unknown key", "[profiles.strict]\njavca = [\"-Werror\"]\n", "jk.toml:2:1: [profiles.strict] unknown key `javca`; did you mean `java`?"},
		{"profile unknown far", "[profiles.strict]\nzzzzzz = 1\n", "jk.toml:2:1: [profiles.strict] unknown key `zzzzzz` — expected one of: inherits, env, dotnet, go, java, node"},
		{"profile pack key", "[profiles.strict]\njavac = [\"-Werror\"]\n[java]\nversion = 25\n", "jk.toml:2:1: [profiles.strict] unknown key `javac`; a language's settings live under its pack's table: did you mean `javac` under [profiles.strict.java]?"},
		{"profile inherits self", "[profiles.a]\ninherits = \"a\"\n", "jk.toml:2:1: [profiles.a] inherits itself"},
		{"uses no output", "name = \"a\"\n[uses]\nweb = {}\n", "jk.toml:3:1: [uses] web must name an output kind: web = \"assets\" or web = { output = \"assets\" }"},
		{"lane not a table", "name = \"a\"\nformat = true\n", "jk.toml:2:1: `format` must be a table; use [format]"},
		{"group root holds a project key", "java.version = 25\n[workspaces]\nmembers = [\"a\"]\n",
			"jk.toml:1:1: a group root lists workspaces and nothing else: `java` belongs in a member's jk.toml, since the root contributes nothing a member inherits"},
		{"group profile holds a build key", "[workspaces]\nmembers = [\"a\"]\n[profiles.strict]\njavac = [\"-Werror\"]\n",
			"jk.toml:4:1: [profiles.strict] `javac`: a group root's profile only adds members back, under [profiles.strict.workspaces] include; `javac` belongs in a member's jk.toml"},
		{"group exclude reason", "[workspaces]\nmembers = [\"a\"]\nexclude = [{ path = \"a\" }]\n",
			"jk.toml:3:12: [workspaces] exclude `a` needs a reason: jk prints it whenever it skips the member"},
		{"group no members", "[workspaces]\nmembers = []\n", "jk.toml:2:1: [workspaces] members must list at least one workspace"},
		{"group members missing", "[workspaces]\nexclude = []\n", "jk.toml:1:2: [workspaces] members is required: a list of directories"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseManifest("jk.toml", []byte(c.src), testClaims(t))
			if err == nil {
				t.Fatalf("no error, want %q", c.want)
			}
			if !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("\n got %q\nwant %q", err.Error(), c.want)
			}
		})
	}
}

// A name no pack claims but WithAbsent knows (a pack this jk's release ships, missing from the
// home, or one installed after the daemon started) says that, at the table, in place of "not a
// jk.toml table"; a name it does not know, and a loaded pack's table, read as before.
func TestManifestAbsentPack(t *testing.T) {
	claims := testClaims(t).WithAbsent(func(name string) string {
		if name == "sql" || name == "java" {
			return "the " + name + " pack is not installed; `jk self update 9.9.9` installs it"
		}
		return ""
	})
	cases := []struct {
		name, src, want string // want "" reads
	}{
		{"absent pack's table", "name = \"a\"\n\n[sql]\ndialect = \"postgres\"\n",
			"jk.toml:3:2: [sql]: the sql pack is not installed; `jk self update 9.9.9` installs it"},
		{"absent pack's key", "name = \"a\"\nsql.dialect = \"postgres\"\n",
			"jk.toml:2:1: [sql]: the sql pack is not installed; `jk self update 9.9.9` installs it"},
		{"absent pack under workspace", "[workspace]\nmembers = []\n[workspace.sql]\ndialect = \"postgres\"\n",
			"jk.toml:3:12: [workspace.sql]: the sql pack is not installed; `jk self update 9.9.9` installs it"},
		{"a name it does not know", "name = \"a\"\n[shiny-new-table]\na = 1\n",
			"jk.toml:2:2: [shiny-new-table]: not a jk.toml table (a language's settings live under its pack's table: [dotnet], [go], [java], [node])"},
		{"a loaded pack", "name = \"a\"\n[java]\nversion = 25\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ParseManifest("jk.toml", []byte(c.src), claims)
			switch {
			case c.want == "" && err != nil:
				t.Fatalf("got %v, want it read", err)
			case c.want != "" && (err == nil || err.Error() != c.want):
				t.Fatalf("\n got %v\nwant %q", err, c.want)
			}
		})
	}
}

func TestManifestEnvAndProfiles(t *testing.T) {
	m := parse(t, `name = "a"
[env]
inherit = false
require = ["TOKEN"]
optional = [" FEATURE "]
vars = [{ TZ = "UTC", N = 3 }]
scope = ["SPRING_*"]

[profiles.strict]
java.javac = ["-Werror"]
env = { A = "1", B = "2" }

[profiles.probe]
inherits = "strict"
env = { B = "3" }

[profiles.probe.java]
jvm-args = ["-Xmx1g"]
`)
	e := m.Env
	if e.Inherit == nil || *e.Inherit || e.Require[0].Value != "TOKEN" || e.Optional[0].Value != "FEATURE" || e.Scope[0].Value != "SPRING_*" {
		t.Fatalf("env %+v", e)
	}
	if len(e.Vars) != 2 || e.Vars[1].Name != "N" || e.Vars[1].Value != "3" {
		t.Fatalf("vars %+v", e.Vars)
	}
	p, err := m.Profile("probe")
	if err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, v := range p.Env {
		env = append(env, v.Name+"="+v.Value)
	}
	if !reflect.DeepEqual(env, []string{"A=1", "B=3"}) {
		t.Fatalf("probe env %v", env)
	}
	if got := m.PackTables("java"); !reflect.DeepEqual(got, map[string]any{
		"profiles.strict.java": map[string]any{"javac": []any{"-Werror"}},
		"profiles.probe.java":  map[string]any{"jvm-args": []any{"-Xmx1g"}},
	}) {
		t.Fatalf("profile pack tables %v", got)
	}
	if _, err := m.Profile("nope"); err == nil || !strings.Contains(err.Error(), "declares no profile `nope`") {
		t.Fatalf("unknown profile: %v", err)
	}
	cyc := parse(t, "[profiles.a]\ninherits = \"b\"\n[profiles.b]\ninherits = \"a\"\n")
	if _, err := cyc.Profile("a"); err == nil || err.Error() != "jk.toml:2:1: profile inherits cycle: a → b → a" {
		t.Fatalf("cycle: %v", err)
	}
	missing := parse(t, "[profiles.a]\ninherits = \"zz\"\n")
	if _, err := missing.Profile("a"); err == nil || err.Error() != "jk.toml:2:1: [profiles.a] inherits `zz`, which is not declared" {
		t.Fatalf("missing parent: %v", err)
	}
}

func TestManifestGroupRoot(t *testing.T) {
	m := parse(t, `[workspaces]
members = ["cache", "examples/*"]
exclude = [{ path = "examples/android", reason = "downloads the SDK" }]

[profiles.all.workspaces]
include = ["examples/*"]
`)
	if !m.IsGroup() || len(m.Group.Members) != 2 || m.Group.Exclude[0].Reason != "downloads the SDK" || m.Group.Profiles[0].Name != "all" {
		t.Fatalf("group %+v", m.Group)
	}
}

func TestManifestDatesAndFloats(t *testing.T) {
	m := parse(t, "name = \"a\"\n[java.application]\nwhen = 2026-01-02\nat = 1979-05-27T07:32:00Z\nratio = 0.5\nbig = inf\n")
	got := m.PackTables("java")["java"].(map[string]any)["application"].(map[string]any)
	if got["when"] != "2026-01-02" || got["at"] != "1979-05-27T07:32:00Z" || got["ratio"] != 0.5 || got["big"] != "+Inf" {
		t.Fatalf("normalised %#v", got)
	}
	if _, err := json.Marshal(got); err != nil {
		t.Fatal(err)
	}
}
