package nodepack

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestLocateFailure: a failure is located in a file of the workspace, relative to the member,
// however its runner's stack names it.
func TestLocateFailure(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"web/test/a b.test.js":        "",
		"web/src/x.ts":                "",
		"lib/y.js":                    "",
		"web/app/(shop)/p.ts":         "",
		"web/my dir/q (1).ts":         "",
		"web/node_modules/dep/i.js":   "",
		"node_modules/hoisted/lib.js": "",
	})
	dir := filepath.Join(root, "web")
	abs := func(p string) string { return filepath.Join(root, filepath.FromSlash(p)) }
	href := func(p string) string {
		s := filepath.ToSlash(abs(p))
		if runtime.GOOS == "windows" {
			s = "/" + s
		}
		return (&url.URL{Scheme: "file", Path: s}).String()
	}
	at := func(file string, line, col int) *protocol.Location {
		return &protocol.Location{File: file, Line: line, Col: col}
	}
	outside := filepath.Join(t.TempDir(), "o.js")
	write(t, filepath.Dir(outside), map[string]string{"o.js": ""})
	for _, c := range []struct {
		name, file string
		stack      []string
		want       *protocol.Location
	}{
		{"an ES module's URL", "", []string{"Error: x", "    at TestContext.<anonymous> (" + href("web/test/a b.test.js") + ":5:10)", "    at new Promise (<anonymous>)"}, at("test/a b.test.js", 5, 10)},
		{"an anonymous function", "", []string{"    at " + href("web/src/x.ts") + ":1:2"}, at("src/x.ts", 1, 2)},
		{"an async one", "", []string{"    at async " + href("web/src/x.ts") + ":1:2"}, at("src/x.ts", 1, 2)},
		{"a path", "", []string{"    at f (" + abs("web/test/a b.test.js") + ":7:3)"}, at("test/a b.test.js", 7, 3)},
		{"another member", "", []string{"    at f (" + href("lib/y.js") + ":7:3)"}, at("../lib/y.js", 7, 3)},
		{"below a dependency and Node", "", []string{"    at ok (node:assert:4:5)", "    at i (" + abs("web/node_modules/dep/i.js") + ":1:1)", "    at h (" + href("node_modules/hoisted/lib.js") + ":1:1)", "    at f (" + abs("web/src/x.ts") + ":9:9)"}, at("src/x.ts", 9, 9)},
		{"vitest", "", []string{"AssertionError: x", " ❯ src/x.ts:5:20"}, at("src/x.ts", 5, 20)},
		{"vitest in a function", "", []string{" ❯ Module.f src/x.ts:5:20"}, at("src/x.ts", 5, 20)},
		{"a frame that opens the error's fields", "", []string{"    at f (" + href("web/src/x.ts") + ":2:9) {", "  code: 'X'"}, at("src/x.ts", 2, 9)},
		{"a space, no parentheses", "", []string{"    at " + abs("web/test/a b.test.js") + ":7:3"}, at("test/a b.test.js", 7, 3)},
		{"a space, async, no parentheses", "", []string{"    at async " + abs("web/test/a b.test.js") + ":7:3"}, at("test/a b.test.js", 7, 3)},
		{"a space, vitest", "", []string{" ❯ test/a b.test.js:7:3"}, at("test/a b.test.js", 7, 3)},
		{"a space, vitest in a function", "", []string{" ❯ Module.f test/a b.test.js:7:3"}, at("test/a b.test.js", 7, 3)},
		{"parentheses in a directory", "", []string{"    at Page (" + abs("web/app/(shop)/p.ts") + ":3:4)"}, at("app/(shop)/p.ts", 3, 4)},
		{"parentheses in a URL", "", []string{"    at new Page (" + href("web/app/(shop)/p.ts") + ":3:4)"}, at("app/(shop)/p.ts", 3, 4)},
		{"parentheses, no function", "", []string{"    at " + href("web/app/(shop)/p.ts") + ":3:4"}, at("app/(shop)/p.ts", 3, 4)},
		{"parentheses, vitest", "", []string{" ❯ app/(shop)/p.ts:3:4"}, at("app/(shop)/p.ts", 3, 4)},
		{"parentheses and spaces", "", []string{"    at Object.f [as g] (" + abs("web/my dir/q (1).ts") + ":3:4)"}, at("my dir/q (1).ts", 3, 4)},
		{"the test's file alone", abs("web/test/a b.test.js"), []string{"no frames"}, at("test/a b.test.js", 0, 0)},
		{"outside the workspace", outside, []string{"    at f (" + outside + ":1:1)"}, nil},
		{"a file that is not there", "test/gone.js", []string{"    at f (" + href("web/gone.js") + ":1:1)"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := locateFailure(root, dir, c.file, strings.Join(c.stack, "\n"))
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Errorf("located at %+v, want %+v", got, c.want)
			}
		})
	}
}
