package callform

import (
	"context"
	"testing"
)

func TestForms(t *testing.T) {
	for _, tc := range []struct {
		name     string
		call     func(Form) string
		mcp, cli string
	}{
		{"usages", func(f Form) string { return f.Usages("Shop.total") }, `usages(address="Shop.total")`, "jk code usages Shop.total"},
		{"usages of a route", func(f Form) string { return f.Usages("route:GET /x") }, `usages(address="route:GET /x")`, "jk code usages 'route:GET /x'"},
		{"usages under a budget", func(f Form) string { return f.UsagesBudget("Shop.total", 2845) }, `usages(address="Shop.total", token_budget=2845)`, "jk code usages Shop.total --budget 2845"},
		{"find with filters", func(f Form) string {
			return f.Find("Shop*", Arg{"visibility", "public"}, Arg{"kind", Bare("type")})
		}, `find(name="Shop*", visibility="public", kind=type)`, "jk code find 'Shop*' --visibility public --kind type"},
		{"find of no name", func(f Form) string { return f.Find("", Arg{"kind", Bare("method")}) }, "find(kind=method)", "jk code find '*' --kind method"},
		{"tests", func(f Form) string { return f.Tests([]string{"a/b#TestX", "c"}, Suites{}) }, `build(kind=test, tests=["a/b#TestX","c"])`, "jk test -S a/b#TestX,c"},
		{"a test with a space", func(f Form) string { return f.Tests([]string{"x#it works"}, Suites{}) }, `build(kind=test, tests=["x#it works"])`, "jk test -S 'x#it works'"},
		{"tests of a named suite", func(f Form) string { return f.Tests([]string{"x"}, Suites{Named: []string{"integration"}}) },
			`build(kind=test, tests=["x"], suites=["integration"])`, "jk test -s integration -S x"},
		{"tests of several suites", func(f Form) string { return f.Tests([]string{"x"}, Suites{Named: []string{"test", "e2e"}}) },
			`build(kind=test, tests=["x"], suites=["test","e2e"])`, "jk test -s test,e2e -S x"},
		{"tests of every suite", func(f Form) string { return f.Tests([]string{"x"}, Suites{All: true}) }, "", "jk test -A -S x"},
		{"tests of the guard's suites", func(f Form) string { return f.Tests([]string{"x"}, Suites{Guard: true}) }, "", "jk test -g -S x"},
		{"every test", Form.AllTests, "build()", "jk test"},
		{"await", func(f Form) string { return f.Await(7) }, "build(jid=7)", ""},
		{"also", func(f Form) string { return f.Also("c1,c2") }, `also="c1,c2"`, "--also c1,c2"},
		{"also's name", Form.AlsoName, "also", "--also"},
		{"propagate", func(f Form) string { return f.Propagate(1) }, "propagate=true", "--propagate=1"},
		{"propagate two levels", func(f Form) string { return f.Propagate(2) }, "propagate=2", "--propagate=2"},
		{"a signature call threading two levels", func(f Form) string { return f.SignatureThreaded("A.f", []string{"...", "n int <- 0"}, 2, false) },
			`signature(address="A.f", params=["...", "n int <- 0"], propagate=2)`, "jk code signature A.f ... 'n int <- 0' --propagate=2"},
		{"a signature call threading the direct callers, keeping the uncalled", func(f Form) string { return f.SignatureThreaded("A.f", []string{"..."}, 1, true) },
			`signature(address="A.f", params=["..."], propagate=true, uncalled=false)`, "jk code signature A.f ... --propagate=1 --uncalled=false"},
		{"a signature call threading two levels, keeping the uncalled", func(f Form) string { return f.SignatureThreaded("A.f", []string{"..."}, 2, true) },
			`signature(address="A.f", params=["..."], propagate=2, uncalled=false)`, "jk code signature A.f ... --propagate=2 --uncalled=false"},
		{"keep the uncalled", Form.KeepUncalled, "uncalled=false", "--uncalled=false"},
		{"a signature call threading none: keeping the uncalled says nothing", func(f Form) string { return f.SignatureThreaded("A.f", []string{"..."}, 0, true) },
			`signature(address="A.f", params=["..."])`, "jk code signature A.f ..."},
		{"move", func(f Form) string { return f.Move("A.m", "B") }, `call(tool="move", args={"address": "A.m", "to": "B"})`, "jk code move A.m B"},
		{"signature", func(f Form) string { return f.Signature("calc.Plus", []string{"a", "c int <- 0"}) },
			`signature(address="calc.Plus", params=["a", "c int <- 0"])`, "jk code signature calc.Plus a 'c int <- 0'"},
		{"diagnostics of a file", func(f Form) string { return f.Diagnostics("a.go", 50) }, `skill(tool="diagnostics", args={"file":"a.go","limit":50})`, "jk results -A"},
		{"diagnostics", func(f Form) string { return f.Diagnostics("", 0) }, `skill(tool="diagnostics", args={})`, "jk results -A"},
		{"rename", func(f Form) string { return f.Rename("A.m", "n") }, `rename(address="A.m", to="n")`, "jk code rename A.m n"},
		{"a file moved", func(f Form) string { return f.MoveFile("src/a.ts", "src/b/a.ts") }, `rename(address="file:src/a.ts", to="src/b/a.ts")`, "jk code rename file:src/a.ts src/b/a.ts"},
		{"a file moved by its address", func(f Form) string { return f.MoveFile("file:a.go", "b.go") }, `rename(address="file:a.go", to="b.go")`, "jk code rename file:a.go b.go"},
		{"a file moved, named by a module's name", func(f Form) string { return f.MoveFile("DateUtils", "") },
			`rename(address="file:<path>", to="<new path or package>")`, "jk code rename 'file:<path>' '<new path or package>'"},
		{"guard", Form.Guard, "build(kind=guard)", "jk guard"},
		{"start the app", Form.StartApp, "run(action=start)", "jk run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.call(MCP); got != tc.mcp {
				t.Errorf("MCP: %q, want %q", got, tc.mcp)
			}
			if got := tc.call(CLI); got != tc.cli {
				t.Errorf("CLI: %q, want %q", got, tc.cli)
			}
		})
	}
}

func TestContext(t *testing.T) {
	ctx := context.Background()
	if Of(ctx) != MCP {
		t.Errorf("no form set: %v, want MCP", Of(ctx))
	}
	if Of(With(ctx, CLI)) != CLI {
		t.Errorf("CLI set: not read back")
	}
}

// Through the code tool, the calls of the verbs it faces name it; the others are MCP's.
func TestCodeForm(t *testing.T) {
	for _, tc := range []struct{ got, want string }{
		{Code.Usages("Shop.total"), `code(verb="usages", address="Shop.total")`},
		{Code.UsagesBudget("Shop.total", 2845), `code(verb="usages", address="Shop.total", token_budget=2845)`},
		{Code.Find("Shop*"), `code(verb="find", name="Shop*")`},
		{Code.Find("Shop*", Arg{"kind", Bare("type")}), `find(name="Shop*", kind=type)`},
		{Code.Signature("f", []string{"1", "xs: T[]"}), `code(verb="signature", address="f", params=["1", "xs: T[]"])`},
		{Code.Rename("A.m", "n"), `code(verb="rename", address="A.m", to="n")`},
		{Code.MoveFile("src/a.ts", "src/b/a.ts"), `code(verb="rename", address="file:src/a.ts", to="src/b/a.ts")`},
		{Code.Tests([]string{"x"}, Suites{}), `build(kind=test, tests=["x"])`},
	} {
		if tc.got != tc.want {
			t.Errorf("%q, want %q", tc.got, tc.want)
		}
	}
}

func TestMovesFile(t *testing.T) {
	for verb, want := range map[string]bool{"move": true, "MV": true, "move_file": true, "move-file": true, "relocate": true, "rename": false, "remove": false, "": false} {
		if MovesFile(verb) != want {
			t.Errorf("MovesFile(%q) = %v", verb, !want)
		}
	}
}
