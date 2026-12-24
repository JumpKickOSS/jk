package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Failed tests are located in files that exist, relative to the workspace, in every channel an
// agent reads: the -O jsonl events, jk-results.md and the MCP verdict. The Go failures are in a
// package below its module's root, an external test package, another package's helper, a module
// nested in a member and a member go.work names; the Node one in an ES module. A package that does
// not compile is said apart from the tests' count.
func TestFailedTestsAreLocatedInFilesThatExist(t *testing.T) {
	needNode(t)
	e := newEnv(t)
	dir := t.TempDir()
	for name, text := range map[string]string{
		"jk.toml":                            "name = \"located\"\nversion = \"0.1.0\"\n\n[workspace]\nmembers = [\"server\", \"server/nested\", \"lib\", \"web\"]\n",
		"go.work":                            "go 1.25\n\nuse (\n\t./server\n\t./server/nested\n\t./lib\n)\n",
		"server/go.mod":                      "module example.com/server\n\ngo 1.25\n",
		"server/internal/api/api_test.go":    "package api\n\nimport (\n\t\"testing\"\n\n\t\"example.com/server/testutil\"\n)\n\nfunc TestAPI(t *testing.T) { t.Error(\"api\") }\nfunc TestHelped(t *testing.T) { testutil.Want(t) }\n",
		"server/internal/api/ext_test.go":    "package api_test\n\nimport \"testing\"\n\nfunc TestExternal(t *testing.T) { t.Error(\"ext\") }\n",
		"server/testutil/want.go":            "package testutil\n\nimport \"testing\"\n\nfunc Want(t *testing.T) { t.Error(\"want\") }\n",
		"server/internal/broken/bad_test.go": "package broken\n\nimport \"testing\"\n\nfunc TestBad(t *testing.T) { undefinedName() }\n",
		"server/nested/go.mod":               "module example.com/server/nested\n\ngo 1.25\n",
		"server/nested/in/in_test.go":        "package in\n\nimport \"testing\"\n\nfunc TestIn(t *testing.T) { t.Error(\"in\") }\n",
		"lib/go.mod":                         "module example.com/lib\n\ngo 1.25\n",
		"lib/deep/deep_test.go":              "package deep\n\nimport \"testing\"\n\nfunc TestLib(t *testing.T) { t.Error(\"lib\") }\n",
		"web/package.json":                   "{\n  \"name\": \"web\",\n  \"version\": \"1.0.0\",\n  \"type\": \"module\",\n  \"scripts\": { \"test\": \"node --test\" }\n}\n",
		"web/package-lock.json":              "{\n  \"name\": \"web\",\n  \"version\": \"1.0.0\",\n  \"lockfileVersion\": 3,\n  \"requires\": true,\n  \"packages\": { \"\": { \"name\": \"web\", \"version\": \"1.0.0\" } }\n}\n",
		"web/test/a.test.js":                 "import test from 'node:test';\nimport assert from 'node:assert/strict';\n\ntest('adds', () => {\n  assert.equal(1 + 1, 3);\n});\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, text)
	}
	want := map[string]string{
		"TestAPI":      "server/internal/api/api_test.go:9",
		"TestHelped":   "server/testutil/want.go:5",
		"TestExternal": "server/internal/api/ext_test.go:5",
		"TestIn":       "server/nested/in/in_test.go:5",
		"TestLib":      "lib/deep/deep_test.go:5",
		"adds":         "web/test/a.test.js:5",
	}

	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code == 0 {
		t.Fatalf("test passed: %s", r)
	}
	got := map[string]string{}
	for _, l := range strings.Split(r.stdout, "\n") {
		var ev struct {
			Result struct {
				Test     struct{ Case string }
				Outcome  string
				Location *struct {
					File string
					Line int
				}
			}
		}
		if json.Unmarshal([]byte(l), &ev) == nil && ev.Result.Outcome == "failed" {
			got[ev.Result.Test.Case] = "nowhere"
			if at := ev.Result.Location; at != nil {
				got[ev.Result.Test.Case] = fmt.Sprintf("%s:%d", at.File, at.Line)
			}
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("-O jsonl locates %v\nwant %v", got, want)
	}

	res, err := os.ReadFile(e.out(dir, "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	c := e.agentMCP(t, dir)
	verdict, _ := c.tool("build", map[string]any{"kind": "test"})
	// The verdict shows its first failures and names the call that lists the rest, by file.
	all := verdict
	for _, at := range want {
		file, _, _ := strings.Cut(at, ":")
		text, _ := c.tool("diagnostics", map[string]any{"file": file})
		all += "\n" + text
	}
	for name, at := range want {
		if !strings.Contains(string(res), at) {
			t.Errorf("jk-results.md does not locate %s at %s", name, at)
		}
		if !strings.Contains(all, "at "+at) {
			t.Errorf("the MCP verdict and its details do not locate %s at %s", name, at)
		}
	}
	if strings.Contains(all, "file://") {
		t.Errorf("a file URL in the verdict:\n%s", all)
	}
	if want := "**6 failed** · 0 passed (6 total) · **1 test container did not run**"; !strings.Contains(string(res), want) {
		t.Errorf("jk-results.md lacks %q:\n%s", want, res)
	}
	if want := "6 of 6 failed, 1 test container did not run"; !strings.Contains(verdict, want) {
		t.Errorf("the verdict lacks %q:\n%s", want, verdict)
	}
}
