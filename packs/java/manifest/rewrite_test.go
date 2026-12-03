package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRewrite(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"the example: group and java = 25 open [java]",
			`group = "com.example"
name = "app"
version = "0.1.0"
java = 25

[dependencies]
commons-lang3 = "3.21.0"

[test-dependencies]
junit-jupiter = "6.1.3"
`, `name = "app"
version = "0.1.0"

[java]
group = "com.example"
version = 25

[java.dependencies]
commons-lang3 = "3.21.0"

[java.test-dependencies]
junit-jupiter = "6.1.3"
`},
		{"java as a string, comments and alignment kept",
			"name    = \"a\"\n# the release\njava    = \"21\"   # LTS\n",
			"name    = \"a\"\n\n[java]\n# the release\nversion = \"21\"   # LTS\n"},
		{"java = { workspace = true } inherits as [java] version",
			"name = \"m\"\njava = { workspace = true }\ngroup = { workspace = true }\n",
			"name = \"m\"\n\n[java]\nversion = { workspace = true }\ngroup = { workspace = true }\n"},
		{"root keys of the pack join a [java] table before the first header",
			"name = \"a\"\njavadoc = false   # no API\nnode = 24\nlayout = \"simple\"\n\n# lanes\n[format]\nenforce = true\n",
			"name = \"a\"\n\n[java]\njavadoc = false   # no API\nnode = 24\nlayout = \"simple\"\n\n# lanes\n[format]\nenforce = true\n"},
		{"modules become members, comments inside the array kept",
			"name = \"ws\"\n\n[workspace]\nmodules = [\n  # libraries\n  \"shared/host\",\n  \"app\",\n]\n",
			"name = \"ws\"\n\n[workspace]\nmembers = [\n  # libraries\n  \"shared/host\",\n  \"app\",\n]\n"},
		{"the workspace catalog moves under [workspace.java]",
			"[workspace]\nmembers = [\"a\"]\n\n# shared pins\n[workspace.dependencies]\nguava = \"33\"\n",
			"[workspace]\nmembers = [\"a\"]\n\n# shared pins\n[workspace.java.dependencies]\nguava = \"33\"\n"},
		{"an inline catalog in [workspace] stays in place as a dotted key",
			"[workspace]\nmodules = [\"a\"]\ndependencies = { guava = \"33\" }\n",
			"[workspace]\nmembers = [\"a\"]\njava.dependencies = { guava = \"33\" }\n"},
		{"profiles keep inherits and env; the pack's keys go under java in place",
			"[profiles.strict]\ninherits = \"base\"\n# fail on warnings\njavac = [\"-Werror\"]\nenv = { A = \"1\" }\n",
			"[profiles.strict]\ninherits = \"base\"\n# fail on warnings\njava.javac = [\"-Werror\"]\nenv = { A = \"1\" }\n"},
		{"a profile's pack table",
			"[profiles.ci.jvm]\ngc = \"serial\"\n",
			"[profiles.ci.java.jvm]\ngc = \"serial\"\n"},
		{"[test] splits: the neutral keys stay, the JVM keys open [java.test] after it",
			`[test]
guard-suites = ["test", "it"]
# the harness
fixtures = true
cache = "cone"
jvm-args = ["-ea"]

[format]
enforce = true
`, `[test]
guard-suites = ["test", "it"]
cache = "cone"

[java.test]
# the harness
fixtures = true
jvm-args = ["-ea"]

[format]
enforce = true
`},
		{"a [test] of JVM keys only becomes [java.test] in place",
			"# the harness\n[test]  # tests\nfixtures = true\njvm-args = [\"-ea\"]\n",
			"# the harness\n[java.test]  # tests\nfixtures = true\njvm-args = [\"-ea\"]\n"},
		{"a suite splits: tags stay, class patterns and JVM flags move",
			"[test.suites.it]\ntags = [\"it\"]\nclasses = [\"*IT\"]\ntimeout = \"5m\"\nsystem-properties = { a = \"b\" }\n",
			"[test.suites.it]\ntags = [\"it\"]\ntimeout = \"5m\"\n\n[java.test.suites.it]\nclasses = [\"*IT\"]\nsystem-properties = { a = \"b\" }\n"},
		{"a suite's environment table stays",
			"[test.suites.it.env]\nA = \"1\"\n",
			"[test.suites.it.env]\nA = \"1\"\n"},
		{"[publish] splits: signing stays, POM metadata moves",
			`[publish]
url = "https://x"
key-file = "k.asc"
scm = { url = "https://g" }
skip = false
`, `[publish]
key-file = "k.asc"
skip = false

[java.publish]
url = "https://x"
scm = { url = "https://g" }
`},
		{"a publish sub-table moves whole",
			"[publish.scm]\nurl = \"https://g\"\n",
			"[java.publish.scm]\nurl = \"https://g\"\n"},
		{"[format] splits: the Java style moves",
			"[format]\nenforce = true\njava = \"palantir\"\noptimize-imports = false\n",
			"[format]\nenforce = true\n\n[java.format]\njava = \"palantir\"\noptimize-imports = false\n"},
		{"an inline [test] is split key by key",
			"name = \"a\"\ntest = { guard-suites = [\"it\"], jvm-args = [\"-ea\"] }  # both\n",
			"name = \"a\"\ntest.guard-suites = [\"it\"]\n\n[java]\ntest.jvm-args = [\"-ea\"]  # both\n"},
		{"dotted keys at the top",
			"name = \"a\"\ndependencies.guava = \"33\"\napplication.main = \"M\"\nrelease.tag = \"v{version}\"\n",
			"name = \"a\"\nrelease.tag = \"v{version}\"\n\n[java]\ndependencies.guava = \"33\"\napplication.main = \"M\"\n"},
		{"a battery's table goes under [java]",
			"[intellij]\nversion = \"262\"\n\n[spring-boot]\nlayers = true\n",
			"[java.intellij]\nversion = \"262\"\n\n[java.spring-boot]\nlayers = true\n"},
		{"quoted keys keep their quoting",
			"[dependencies]\n\"weird.name\" = \"1\"\n\n[repositories.'my repo']\nurl = \"u\"\n",
			"[java.dependencies]\n\"weird.name\" = \"1\"\n\n[java.repositories.'my repo']\nurl = \"u\"\n"},
		{"multi-line strings and arrays of tables pass through",
			"description = \"\"\"\na [test]\njava = 25\n\"\"\"\n\n[[plugins]]\nid = \"x\"\n",
			"description = \"\"\"\na [test]\njava = 25\n\"\"\"\n\n[[java.plugins]]\nid = \"x\"\n"},
		{"core tables stay", "[env]\ninherit = false\n\n[release]\ntag = \"v1\"\n\n[guards]\non-build = true\n\n[config]\nquiet = true\n\n[uses]\nweb = \"assets\"\n",
			"[env]\ninherit = false\n\n[release]\ntag = \"v1\"\n\n[guards]\non-build = true\n\n[config]\nquiet = true\n\n[uses]\nweb = \"assets\"\n"},
		{"a renamed key keeps the = column of an aligned block",
			"name     = \"a\"\ngroup    = \"g\"\njava     = 25\n",
			"name     = \"a\"\n\n[java]\ngroup    = \"g\"\nversion  = 25\n"},
		{"a renamed key never loses its last space", "java = 25\n", "[java]\nversion = 25\n"},
		{"line endings kept", "name = \"a\"\r\njava = 25\r\n[javac]\r\nargs = []\r\n",
			"name = \"a\"\r\n\r\n[java]\r\nversion = 25\r\n\r\n[java.javac]\r\nargs = []\r\n"},
		{"[env] strict is dropped, the rest of [env] kept",
			"name = \"a\"\n\n[env]\nstrict = true\nscope = [\"SPRING_*\"]\n",
			"name = \"a\"\n\n[env]\nscope = [\"SPRING_*\"]\n"},
		{"an [env] holding only strict goes", "name = \"a\"\n\n[env]\nstrict = true\n", "name = \"a\"\n\n"},
		{"a dotted env.strict is dropped", "name = \"a\"\nenv.strict = false\n", "name = \"a\"\n"},
		{"empty", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Rewrite([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != c.want {
				t.Fatalf("\n--- got\n%s--- want\n%s", got, c.want)
			}
			again, err := Rewrite(got)
			if err != nil || string(again) != string(got) {
				t.Fatalf("not idempotent (%v):\n%s", err, again)
			}
		})
	}
}

func TestRewriteRefusals(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"not TOML", "name = \n", "line 1: expected a value"},
		{"a duplicate key", "name = \"a\"\nname = \"b\"\n", "not valid TOML"},
	}
	for _, c := range cases {
		if _, err := Rewrite([]byte(c.in)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// The check behind every rewrite refuses an output that means something else.
	if err := verify([]byte("java = 25\n"), []byte("[java]\nversion = 21\n")); err == nil || !strings.Contains(err.Error(), "at java.version") {
		t.Errorf("verify: %v", err)
	}
}

func TestMap(t *testing.T) {
	cases := []struct{ in, want string }{
		{"name", "name"},
		{"java", "java.version"},
		{"java.version", "java.version"},
		{"java.dependencies.guava", "java.dependencies.guava"},
		{"group", "java.group"},
		{"dependencies.guava.version", "java.dependencies.guava.version"},
		{"workspace.modules", "workspace.members"},
		{"workspace.exclude", "workspace.exclude"},
		{"workspace.dependencies.guava", "workspace.java.dependencies.guava"},
		{"workspace.java.dependencies", "workspace.java.dependencies"},
		{"profiles.ci.inherits", "profiles.ci.inherits"},
		{"profiles.ci.javac", "profiles.ci.java.javac"},
		{"test.env", "test.env"},
		{"test.fixtures", "java.test.fixtures"},
		{"test.suites.it.tags", "test.suites.it.tags"},
		{"test.suites.it.classes", "java.test.suites.it.classes"},
		{"publish.sign", "publish.sign"},
		{"publish.licenses", "java.publish.licenses"},
		{"format.exclude", "format.exclude"},
		{"format.kotlin", "java.format.kotlin"},
		{"release.files", "release.files"},
		{"graph.aliases", "graph.aliases"},
		{"intellij.version", "java.intellij.version"},
	}
	for _, c := range cases {
		got := strings.Join(Map(strings.Split(c.in, ".")), ".")
		if got != c.want {
			t.Errorf("Map(%s) = %s, want %s", c.in, got, c.want)
		}
		if again := strings.Join(Map(strings.Split(got, ".")), "."); again != got {
			t.Errorf("Map is not idempotent at %s: %s", got, again)
		}
	}
}

func TestWorkspaceFilesAndCheck(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"jk.toml":               "name = \"ws\"\njava = 25\n[workspace]\nmodules = [\"libs/*\", \"app\", \"tools/**/cli\"]\n",
		"libs/a/jk.toml":        "name = \"a\"\n[dependencies]\nx = \"1\"\n",
		"libs/b/jk.toml":        "name = \"b\"\n",
		"libs/.hidden/jk.toml":  "name = \"h\"\n",
		"libs/target/jk.toml":   "name = \"t\"\n",
		"app/jk.toml":           "name = \"app\"\n[application]\nmain = \"M\"\n",
		"tools/x/y/cli/jk.toml": "name = \"cli\"\n",
		"other/jk.toml":         "name = \"o\"\n[dependencies]\nx = \"1\"\n",
	}
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	got, err := WorkspaceFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rels []string
	for _, f := range got {
		r, _ := filepath.Rel(dir, f)
		rels = append(rels, filepath.ToSlash(r))
	}
	want := []string{"jk.toml", "libs/a/jk.toml", "libs/b/jk.toml", "app/jk.toml", "tools/x/y/cli/jk.toml"}
	if !reflect.DeepEqual(rels, want) {
		t.Fatalf("files %v, want %v", rels, want)
	}
	changed, err := RewriteWorkspace(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 3 {
		t.Fatalf("check: %v", changed)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "jk.toml")); !strings.Contains(string(b), "modules") {
		t.Fatal("a check wrote the file")
	}
	if changed, err = RewriteWorkspace(dir, true); err != nil || len(changed) != 3 {
		t.Fatalf("write: %v %v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if string(b) != "name = \"ws\"\n\n[java]\nversion = 25\n\n[workspace]\nmembers = [\"libs/*\", \"app\", \"tools/**/cli\"]\n" {
		t.Fatalf("root rewritten as\n%s", b)
	}
	// The file's mode is kept (Windows has no mode bits to keep).
	if info, _ := os.Stat(filepath.Join(dir, "app/jk.toml")); runtime.GOOS != "windows" && info.Mode().Perm() != 0o640 {
		t.Fatalf("mode %v", info.Mode())
	}
	if changed, err = RewriteWorkspace(dir, false); err != nil || len(changed) != 0 {
		t.Fatalf("second check: %v %v", changed, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "other/jk.toml")); !slices.Contains(strings.Split(string(b), "\n"), "[dependencies]") {
		t.Fatal("a manifest outside the workspace was rewritten")
	}
	// A refused member leaves every file as it was.
	_ = os.WriteFile(filepath.Join(dir, "libs/b/jk.toml"), []byte("name = \n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "app/jk.toml"), []byte("name = \"app\"\n[javac]\nargs = []\n"), 0o644)
	if _, err := RewriteWorkspace(dir, true); err == nil {
		t.Fatal("no refusal")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "app/jk.toml")); !strings.Contains(string(b), "[javac]") {
		t.Fatal("a refused workspace was partly written")
	}
}

// What a rewrite leaves out is said, with the reason.
func TestNotes(t *testing.T) {
	got := Notes([]byte("name = \"a\"\n[env]\nstrict = true\nscope = [\"X\"]\n"))
	if len(got) != 1 || !strings.HasPrefix(got[0], "[env] strict: dropped: tests get the caller's environment") {
		t.Errorf("notes %q", got)
	}
	if got := Notes([]byte("name = \"a\"\n[env]\nscope = [\"X\"]\n")); len(got) != 0 {
		t.Errorf("notes of a file that drops nothing: %q", got)
	}
}
