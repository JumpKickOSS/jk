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
		{"find with filters", func(f Form) string {
			return f.Find("Shop*", Arg{"visibility", "public"}, Arg{"kind", Bare("type")})
		}, `find(name="Shop*", visibility="public", kind=type)`, "jk code find 'Shop*' --visibility public --kind type"},
		{"find of no name", func(f Form) string { return f.Find("", Arg{"kind", Bare("method")}) }, "find(kind=method)", "jk code find '*' --kind method"},
		{"tests", func(f Form) string { return f.Tests([]string{"a/b#TestX", "c"}) }, `build(kind=test, tests=["a/b#TestX","c"])`, "jk test -S a/b#TestX,c"},
		{"a test with a space", func(f Form) string { return f.Tests([]string{"x#it works"}) }, `build(kind=test, tests=["x#it works"])`, "jk test -S 'x#it works'"},
		{"affected", Form.Affected, "build()", "jk test"},
		{"await", func(f Form) string { return f.Await(7) }, "build(jid=7)", ""},
		{"also", func(f Form) string { return f.Also("c1,c2") }, `also="c1,c2"`, "--also c1,c2"},
		{"also's name", Form.AlsoName, "also", "--also"},
		{"propagate", Form.Propagate, "propagate: true", "--propagate"},
		{"move", func(f Form) string { return f.Move("A.m", "B") }, `move(address="A.m", to="B")`, "jk code move A.m B"},
		{"signature", func(f Form) string { return f.Signature("calc.Plus", []string{"a", "c int <- 0"}) },
			`signature(address="calc.Plus", params=["a", "c int <- 0"])`, "jk code signature calc.Plus a 'c int <- 0'"},
		{"diagnostics of a file", func(f Form) string { return f.Diagnostics("a.go", 50) }, `skill(tool="diagnostics", args={"file":"a.go","limit":50})`, "jk results -A"},
		{"diagnostics", func(f Form) string { return f.Diagnostics("", 0) }, `skill(tool="diagnostics", args={})`, "jk results -A"},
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
