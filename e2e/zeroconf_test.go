package e2e

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// allFiles is every file under dir, relative and "/"-separated, sorted.
func allFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// unchanged fails the test when dir's files are not want.
func unchanged(t *testing.T, dir string, want []string, after string) {
	t.Helper()
	if got := allFiles(t, dir); !slices.Equal(got, want) {
		var added []string
		for _, f := range got {
			if !slices.Contains(want, f) {
				added = append(added, f)
			}
		}
		t.Errorf("after %s the tree changed; new files: %v", after, added)
	}
}

// A repository with a go.mod and no jk.toml: build, test, run, results, the code verbs and MCP
// work, and none of them writes into the tree; jk agents writes exactly the files it reports.
func TestZeroConfigGoModule(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "tiny")
	before := allFiles(t, dir)
	// The first passing build starts the graph; code status --refresh waits for it.
	for _, c := range [][]string{{"build"}, {"test"}, {"run", "-m", "cmd/tiny"}, {"results"},
		{"code", "status", "--refresh"}, {"code", "outline", "calc/calc.go"}, {"code", "usages", "Add"}} {
		r := e.jk(dir, c...)
		if r.code != 0 {
			t.Fatalf("jk %v: %s", c, r)
		}
		if c[0] == "code" && c[1] != "status" && !strings.Contains(r.stdout, "tier exact") {
			t.Errorf("jk %v: not exact: %s", c, r.stdout)
		}
		unchanged(t, dir, before, "jk "+strings.Join(c, " "))
	}
	if _, err := os.Stat(e.out(dir, "jk-results.md")); err != nil {
		t.Errorf("the results file is not in the output tree under the home: %v", err)
	}

	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, isErr := c.tool("build", map[string]any{"kind": "test"}); isErr || !strings.HasPrefix(text, "OK test") {
		t.Errorf("MCP test: %q", text)
	}
	if text, _ := c.tool("usages", map[string]any{"address": "Add"}); !strings.Contains(text, "calc/calc_test.go") {
		t.Errorf("MCP usages: %q", text)
	}
	unchanged(t, dir, before, "jk mcp")

	r := e.jk(dir, "agents", "-v") // the files it wrote are listed under -v
	if r.code != 0 {
		t.Fatalf("agents: %s", r)
	}
	for _, f := range allFiles(t, dir) {
		if slices.Contains(before, f) {
			continue
		}
		if !strings.Contains(r.stdout+r.stderr, "created "+f) {
			t.Errorf("jk agents wrote %s without reporting it:\n%s", f, r)
		}
	}
}

// A go.work with no jk.toml is a workspace of the modules it uses: found from the root or from
// a member, a module it does not use stands alone, and an edit to it is seen on the next build.
func TestZeroConfigGoWork(t *testing.T) {
	e := newEnv(t)
	// The go command reads the go.work only when GOWORK is not off.
	for i, kv := range e.vars {
		if strings.HasPrefix(kv, "GOWORK=") {
			e.vars[i] = "GOWORK="
		}
	}
	src := fixture(t, "duo")
	dir := filepath.Join(t.TempDir(), "work")
	for _, m := range []string{"app", "lib"} {
		copyTree(t, filepath.Join(src, m), filepath.Join(dir, m))
	}
	write(t, filepath.Join(dir, "go.work"), "go 1.25\n\nuse (\n\t./app\n\t./lib\n)\n")
	if err := os.MkdirAll(filepath.Join(dir, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "tools", "go.mod"), "module example.com/tools\n\ngo 1.25\n")
	write(t, filepath.Join(dir, "tools", "main.go"), "package main\n\nfunc main() {}\n")
	before := allFiles(t, dir)

	r := e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build at the root: %s", r)
	}
	members := func(r result) []string {
		var out []string
		for k := range stepStatuses(t, r.stdout) {
			m, _, _ := strings.Cut(k, " ")
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		slices.Sort(out)
		return out
	}
	if got := members(r); !slices.Equal(got, []string{"app", "lib"}) {
		t.Errorf("root build's members: %v", got)
	}
	if r := e.jk(filepath.Join(dir, "app"), "test"); r.code != 0 {
		t.Errorf("test from a member: %s", r)
	}
	if r := e.jk(filepath.Join(dir, "app"), "code", "usages", "Greet"); r.code != 0 || !strings.Contains(r.stdout, "app/main.go") {
		t.Errorf("usages across the go.work's modules: %s", r)
	}
	// A module the go.work does not use is a project of its own, and the go command refuses to
	// build it inside that workspace, as `go build` there would: jk says what the go command said.
	r = e.jk(filepath.Join(dir, "tools"), "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "go.work") || !strings.Contains(r.stdout+r.stderr, "example.com/tools") {
		t.Errorf("build in the unlisted module: %s", r)
	}
	// vet alone, so it fails first whatever the build's timing: the go command writes its refusal
	// as plain text into vet's JSON report, which holds no finding, and the verdict still says it.
	c := e.mcpFor(t, filepath.Join(dir, "tools"))
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, _ := c.tool("build", map[string]any{"kind": "vet"}); !strings.HasPrefix(text, "FAIL vet") || !strings.Contains(text, "go.work") {
		t.Errorf("vet in the unlisted module: %q\nstderr: %s", text, c.stderrText())
	}
	unchanged(t, dir, before, "the builds")

	write(t, filepath.Join(dir, "go.work"), "go 1.25\n\nuse (\n\t./app\n\t./lib\n\t./tools\n)\n")
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("build after the go.work edit: %s", r)
	}
	if got := members(r); !slices.Equal(got, []string{"app", "lib", "tools"}) {
		t.Errorf("after the go.work edit: %v", got)
	}
}

// harnessWords are what a Go-only repository must not be told about, with the Java pack loaded
// beside the Go one: the JVM harness's words and the output tree a jk.toml project has.
var harnessWords = regexp.MustCompile(`(?i)\b(java|jvm|jdk|maven|gradle|kotlin|groovy|scala|classpath)\b|target/`)

// A Go-only repository with no jk.toml, on a daemon that has the Java pack too: what jk agents
// writes, the MCP instructions, the default tool list and the skill's core name nothing of the
// Java harness and no target/, and the written files are exactly the reported ones.
func TestZeroConfigGoModuleNoHarnessWords(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "tiny")
	before := allFiles(t, dir)
	r := e.jk(dir, "agents", "-v") // the files it wrote are listed under -v
	if r.code != 0 {
		t.Fatalf("agents: %s", r)
	}
	for _, f := range allFiles(t, dir) {
		if slices.Contains(before, f) {
			continue
		}
		if !strings.Contains(r.stdout+r.stderr, "created "+f) {
			t.Errorf("jk agents wrote %s without reporting it:\n%s", f, r)
		}
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		if m := harnessWords.FindAllString(string(b), 5); m != nil {
			t.Errorf("jk agents wrote %v into %s of a Go-only repository", m, f)
		}
	}
	if m := harnessWords.FindAllString(r.stdout+r.stderr, 5); m != nil {
		t.Errorf("jk agents said %v in a Go-only repository:\n%s", m, r)
	}

	c := e.mcp(dir)
	init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if in, _ := init["instructions"].(string); harnessWords.MatchString(in) {
		t.Errorf("instructions name the Java harness: %v", harnessWords.FindAllString(in, 5))
	}
	list, _ := json.Marshal(c.call("tools/list", map[string]any{}))
	if d := e.jk(dir, "-O", "jsonl", "toolchain"); !strings.Contains(d.stdout, "jdk") {
		t.Fatalf("the daemon has no Java pack loaded, so this proves nothing:\n%s", d)
	}
	if m := harnessWords.FindAllString(string(list), 5); m != nil {
		t.Errorf("the default tool list names %v", m)
	}
	if text, _ := c.tool("skill", map[string]any{}); harnessWords.MatchString(text) {
		t.Errorf("the skill's core names %v", harnessWords.FindAllString(text, 5))
	}

	// A text file no extractor reads is counted unread in the answers of a repository with no
	// jk.toml too (branch fresh), named while its reason has two files at most; the outputs under
	// the home are not files of the tree. The files jk agents wrote into the project (AGENTS.md,
	// CLAUDE.md, .mcp.json, opencode.json, .github/hooks/jk.json) are project files the outline
	// tier reads.
	write(t, filepath.Join(dir, "deploy.cfg"), "region = east\n")
	if st := e.jk(dir, "code", "status", "--refresh"); st.code != 0 {
		t.Fatalf("code status: %s", st)
	}
	u := e.jk(dir, "code", "usages", "Add", "-v") // -v: a complete answer counts what it did not read there
	if u.code != 0 || !strings.Contains(u.stdout, "deploy.cfg, go.mod (no graph extractor reads its kind)") || !strings.Contains(u.stdout, "tier exact") {
		t.Errorf("usages does not count the .cfg file unread:\n%s", u)
	}
}
