package tools

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/mcptest"
)

// stubOps and stubIde serve the housekeeping and ide tools; no test here reaches their bodies.
type stubOps struct{ Ops }
type stubIde struct{ IdeFiles }

func (stubIde) Serves() bool { return true }

// servingEveryTool is a server over a set that serves every tool New registers, and that set: a test
// over it fails when a tool is added that it does not serve, so no tool escapes the checks.
func servingEveryTool(t *testing.T) (*mcptest.Client, *Set) {
	t.Helper()
	r := newRig(t)
	r.b.Ops = stubOps{}
	r.b.Ide = stubIde{}
	r.b.Lifecycle = fakeExporter{fakeLifecycle{map[string]bool{"new": true, "import": true, "export": true}}}
	set := New(r.b)
	if len(set.Tools()) != len(set.catalog) {
		var served []string
		for _, tl := range set.Tools() {
			served = append(served, tl.Spec().Name)
		}
		t.Fatalf("the rig serves %v of %v: serve the new tool here", served, set.catalog)
	}
	s, err := mcp.NewServer(mcp.Options{Catalog: set, Version: "0.1.0-test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	c, _ := mcptest.NewStdio(t, func(ctx context.Context, rd io.Reader, w io.Writer) error {
		return s.ServeStdio(ctx, rd, w, "")
	})
	if m := c.Initialize(nil); m.Error != nil {
		t.Fatalf("initialize: %s", m.Raw)
	}
	return c, set
}

// argNames is every argument a tool takes: its card's, then its quiet ones.
func argNames(sp mcp.Spec) []string {
	var out []string
	for _, p := range append(slices.Clone(sp.Input.Properties), sp.Quiet...) {
		out = append(out, p.Name)
	}
	return out
}

// Every tool refuses an argument it does not take, as a result flagged isError the model reads,
// naming the argument and every one the tool takes (JK-9YS9K: find(pattern=…) answered every
// declaration of the tree).
func TestEveryToolRefusesAnUndeclaredArgument(t *testing.T) {
	c, set := servingEveryTool(t)
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		t.Run(sp.Name, func(t *testing.T) {
			res := c.Tool(sp.Name, map[string]any{"zzq": 1})
			if res.Err != nil || !res.IsError {
				t.Fatalf("not refused as a result: %+v", res)
			}
			if !strings.HasPrefix(res.Text, sp.Name+": zzq: unknown argument") {
				t.Errorf("refusal %q", res.Text)
			}
			takes := sp.Name + " takes " + strings.Join(names(sp.Input.Properties), ", ")
			if len(sp.Input.Properties) == 0 {
				takes = sp.Name + " takes no arguments"
			}
			if !strings.Contains(res.Text, takes) {
				t.Errorf("refusal %q does not say %q", res.Text, takes)
			}
			for _, q := range sp.Quiet {
				if !strings.Contains(res.Text, q.Name) {
					t.Errorf("refusal %q does not name quiet argument %s", res.Text, q.Name)
				}
			}
			if strings.Count(strings.TrimSuffix(res.Text, "\n"), "\n") > 0 {
				t.Errorf("refusal is not one line: %q", res.Text)
			}
		})
	}
}

func names(ps []mcp.Prop) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return out
}

// A name one slip away from a declared one (a swapped pair of letters, camelCase, a case
// change) is refused with the declared name to use.
func TestEveryToolSuggestsTheNearMiss(t *testing.T) {
	c, set := servingEveryTool(t)
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		for _, name := range argNames(sp) {
			if len(name) < 4 {
				continue
			}
			for _, miss := range []string{swapped(name), camel(name), strings.ToUpper(name)} {
				if miss == name || slices.Contains(argNames(sp), miss) {
					continue
				}
				res := c.Tool(sp.Name, map[string]any{miss: "x"})
				want := sp.Name + ": " + miss + ": unknown argument; did you mean " + name + "?"
				if !res.IsError || !strings.HasPrefix(res.Text, want) {
					t.Errorf("%s(%s): %q, want %q", sp.Name, miss, res.Text, want)
				}
			}
		}
	}
}

// swapped is name with its two middle letters swapped.
func swapped(name string) string {
	b := []byte(name)
	i := len(b) / 2
	b[i-1], b[i] = b[i], b[i-1]
	return string(b)
}

// camel is snake_case as camelCase.
func camel(name string) string {
	parts := strings.Split(name, "_")
	for i := 1; i < len(parts); i++ {
		if parts[i] != "" {
			parts[i] = strings.ToUpper(parts[i][:1]) + parts[i][1:]
		}
	}
	return strings.Join(parts, "")
}

// An argument of a form its decoder cannot read is refused with the form expected and an example
// written from the tool's schema; one it reads without loss is taken.
func TestEveryToolRefusesAWrongType(t *testing.T) {
	c, set := servingEveryTool(t)
	wrong := map[string]any{"integer": "ten", "boolean": "maybe", "array": 7, "object": 7, "string": map[string]any{"a": 1}}
	expected := map[string]string{"integer": "an integer", "boolean": "true or false", "array": "a list", "object": "an object", "string": "a string"}
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		for _, p := range append(slices.Clone(sp.Input.Properties), sp.Quiet...) {
			v, want := wrong[p.Schema.Type], expected[p.Schema.Type]
			if len(p.Schema.Enum) > 0 {
				v, want = "zzq", "one of "+strings.Join(p.Schema.Enum, ", ")
			}
			if p.Schema.Type == "array" && p.Schema.Items != nil && p.Schema.Items.Type == "string" {
				want = "a list of strings"
			}
			if p.Schema.Or == "integer" {
				want = "true, false or a whole number"
			}
			args := map[string]any{p.Name: v}
			for _, req := range sp.Input.Required {
				if req != p.Name {
					rp, _ := sp.Input.Prop(req)
					args[req] = sample(rp)
				}
			}
			res := c.Tool(sp.Name, args)
			prefix := sp.Name + ": " + p.Name + ": expected " + want + ", as \"" + p.Name + "\": "
			if !res.IsError || !strings.HasPrefix(res.Text, prefix) {
				t.Errorf("%s(%s=%v): %q, want %q…", sp.Name, p.Name, v, res.Text, prefix)
			}
		}
	}
}

// A required argument left out is refused with its form, but goal, which the card asks for and
// no call is refused without.
func TestEveryToolRefusesAMissingRequiredArgument(t *testing.T) {
	c, set := servingEveryTool(t)
	for _, tl := range set.Tools() {
		sp := tl.Spec()
		for _, req := range sp.Input.Required {
			if slices.Contains(sp.Input.Soft, req) {
				continue
			}
			args := map[string]any{}
			for _, other := range sp.Input.Required {
				if other != req {
					p, _ := sp.Input.Prop(other)
					args[other] = sample(p)
				}
			}
			res := c.Tool(sp.Name, args)
			if !res.IsError || !strings.Contains(res.Text, req+": required, as \""+req+"\": ") || !strings.Contains(res.Text, sp.Name+" takes ") {
				t.Errorf("%s without %s: %q", sp.Name, req, res.Text)
			}
		}
	}
}

func sample(s mcp.Schema) any {
	switch s.Type {
	case "array":
		return []any{"a"}
	case "integer":
		return 1
	case "boolean":
		return true
	case "object":
		return map[string]any{}
	}
	if len(s.Enum) > 0 {
		return s.Enum[0]
	}
	return "a"
}

// The refusals agents meet, whole.
func TestArgumentRefusals(t *testing.T) {
	c, _ := servingEveryTool(t)
	findTakes := "find takes name, kind, visibility, extends, implements, annotated, token_budget, fresh, dir (also goal)."
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"find", map[string]any{"pattern": "route:*cron*"}, "find: pattern: unknown argument; did you mean name? " + findTakes},
		{"find", map[string]any{"query": "Foo", "path": "src"}, "find: path, query: unknown arguments; for query, did you mean name? " + findTakes},
		{"find", map[string]any{"tokenBudget": 100}, "find: tokenBudget: unknown argument; did you mean token_budget? " + findTakes},
		{"usages", map[string]any{"symbol": "A.b"}, "usages: symbol: unknown argument; did you mean address? usages takes address, transitive, max_hops, token_budget, fresh, dir (also goal)."},
		{"call", map[string]any{"tool": "find", "pattern": "x"},
			`call: pattern: not an argument of call; find's arguments go inside args, as call(tool="find", args={…}). find: pattern: unknown argument; did you mean name? ` + findTakes},
		{"call", map[string]any{"tool": "find", "args": map[string]any{"pattern": "x"}}, "find: pattern: unknown argument; did you mean name? " + findTakes},
		{"skill", map[string]any{"tool": "find", "args": `{"pattern": "x"}`}, "find: pattern: unknown argument; did you mean name? " + findTakes},
		{"run", map[string]any{"action": "start", "kind": "test"},
			"run: kind: unknown argument; run starts the app; builds and tests are build(kind=…). run takes action, dir, port, args, request, lines, log (also timeout_s, goal)."},
		{"build", map[string]any{"modules": []any{"api"}}, "build: modules: unknown argument; did you mean members? build takes goal, kind, dir, members, tests, suites, jid, id, decision (also check, include_tags, exclude_tags, skip_tests, wait, timeout_s)."},
		{"build", map[string]any{"members": 3}, `build: members: expected a list of strings, as "members": ["…"]; got 3.`},
		{"build", map[string]any{"skip_tests": "maybe"}, `build: skip_tests: expected true or false, as "skip_tests": true; got "maybe".`},
		{"history", map[string]any{"limit": "ten"}, `history: limit: expected an integer, as "limit": 10; got "ten" (Max rows (default 10, max 200)).`},
		{"read", map[string]any{"address": "A", "view": "full"}, `read: view: expected one of content, structure, headline, as "view": "content"; got "full".`},
		{"rename", map[string]any{"address": "A.b"}, `rename: to: required, as "to": "…". rename takes goal, address, to, also, check, base_sha, dir.`},
		{"why", map[string]any{"coord": "g:a"}, "why: coord: unknown argument; did you mean package? why takes package, dir."},
		{"flaky", map[string]any{"class": "ShopTest"}, "flaky: class: unknown argument; did you mean test? flaky takes action, test, issue, url, dir."},
		{"update", map[string]any{"packages": []any{"g:a"}}, "update: packages: unknown argument; did you mean deps? update takes goal, dir, deps, major, apply (also wait, timeout_s)."},
		{"status", map[string]any{"verbose": true}, "status: verbose: unknown argument. status takes no arguments."},
	} {
		res := c.Tool(tc.tool, tc.args)
		if !res.IsError || res.Text != tc.want+"\n" {
			t.Errorf("%s %v:\n got %q\nwant %q", tc.tool, tc.args, res.Text, tc.want+"\n")
		}
	}
}

// A form the decoders read without loss is taken: an integer's digits, a truth word, a comma list,
// a one-item list for a string, an enum in another case, goal left out.
func TestArgumentFormsTaken(t *testing.T) {
	r := newRig(t)
	c, _ := r.client(t, "stdio", nil)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"history", map[string]any{"limit": "5", "success": "yes"}},
		{"history", map[string]any{"limit": 5.0, "next": ""}},
		{"find", map[string]any{"dir": r.dir, "name": []any{"Shop*"}}},
		{"read", map[string]any{"dir": r.dir, "address": "Shop", "view": "Structure"}},
		{"build", map[string]any{"dir": r.dir, "tests": "ShopTest, CartTest", "wait": "false"}},
	} {
		if res := c.Tool(tc.tool, tc.args); res.Err != nil || strings.Contains(res.Text, "unknown argument") || strings.Contains(res.Text, ": expected ") {
			t.Errorf("%s %v refused: %+v", tc.tool, tc.args, res)
		}
	}
	// jid sent as its digits waits on that job, not a new one.
	res := c.Tool("build", map[string]any{"dir": r.dir, "wait": false})
	jid := strings.Fields(strings.SplitN(res.Text, "jid=", 2)[1])[0]
	before := len(r.jobs.all())
	c.Tool("build", map[string]any{"dir": r.dir, "jid": jid, "timeout_s": "1"})
	if after := len(r.jobs.all()); after != before {
		t.Errorf("build(jid=%q) started a job: %d jobs, was %d", jid, after, before)
	}
}
