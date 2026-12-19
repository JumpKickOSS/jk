package mcp

import (
	"encoding/json"
	"testing"
)

func TestNearest(t *testing.T) {
	find := []string{"name", "kind", "visibility", "extends", "implements", "annotated", "token_budget", "fresh", "dir"}
	usages := []string{"address", "transitive", "max_hops", "token_budget", "fresh", "dir"}
	for _, tc := range []struct {
		unknown  string
		declared []string
		want     string
	}{
		{"pattern", find, "name"},
		{"query", find, "name"},
		{"glob", find, "name"},
		{"type", find, "kind"},
		{"tokenBudget", find, "token_budget"},
		{"token-budget", find, "token_budget"},
		{"max_tokens", find, "token_budget"},
		{"budget", find, "token_budget"},
		{"visiblity", find, "visibility"},
		{"symbol", usages, "address"},
		{"pattern", usages, "address"},
		{"recursive", usages, "transitive"},
		{"maxHops", usages, "max_hops"},
		{"hops", usages, "max_hops"},
		{"path", find, ""},
		{"zzq", find, ""},
		{"x", find, ""},
	} {
		if got := nearest(tc.unknown, tc.declared); got != tc.want {
			t.Errorf("nearest(%q) = %q, want %q", tc.unknown, got, tc.want)
		}
	}
}

func TestConform(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema Schema
		in     any
		want   string // the value taken, as JSON; "" when absent
		bad    string
	}{
		{"digits for an integer", Integer(), "42", "42", ""},
		{"a whole float", Integer(), 3.0, "3", ""},
		{"a fraction", Integer(), json.Number("1.5"), "", "an integer"},
		{"a word for an integer", Integer(), "ten", "", "an integer"},
		{"blank integer", Integer(), " ", "", ""},
		{"truth word", Boolean(), "yes", `"yes"`, ""},
		{"not a truth word", Boolean(), "maybe", "", "true or false"},
		{"comma list", Strings(), "a, b", `"a, b"`, ""},
		{"list of numbers", Strings(), []any{json.Number("1")}, "", "a list of strings"},
		{"number for a list", Strings(), json.Number("7"), "", "a list of strings"},
		{"one-item list for a string", String(), []any{"Shop*"}, `"Shop*"`, ""},
		{"list for a string", String(), []any{"A", "B"}, `"A,B"`, ""},
		{"object for a string", String(), map[string]any{}, "", "a string"},
		{"enum in another case", OneOf("start", "stop"), "Start", `"start"`, ""},
		{"not in the enum", OneOf("start", "stop"), "go", "", "one of start, stop"},
		{"object as JSON", AnyObject(), `{"a": 1}`, `{"a":1}`, ""},
		{"not an object", AnyObject(), []any{}, "", "an object"},
		{"true for a switch or a count", BooleanOrInteger(), true, "true", ""},
		{"a count for a switch or a count", BooleanOrInteger(), json.Number("2"), "2", ""},
		{"a whole float for a switch or a count", BooleanOrInteger(), 3.0, "3", ""},
		{"a string for a switch or a count", BooleanOrInteger(), "true", "", "true, false or a whole number"},
		{"a fraction for a switch or a count", BooleanOrInteger(), 1.5, "", "true, false or a whole number"},
	} {
		got, absent, bad := conform(tc.schema, tc.in)
		if bad != tc.bad {
			t.Errorf("%s: bad %q, want %q", tc.name, bad, tc.bad)
			continue
		}
		if bad != "" {
			continue
		}
		if absent != (tc.want == "") {
			t.Errorf("%s: absent %v", tc.name, absent)
			continue
		}
		if !absent {
			if b, _ := Marshal(got); string(b) != tc.want {
				t.Errorf("%s: took %s, want %s", tc.name, b, tc.want)
			}
		}
	}
}

// A value an argument does not take, that the tool knows the meaning of (Spec.Values), is refused
// with that meaning in place of the values it takes; any other with the values.
func TestValuesRefusal(t *testing.T) {
	spec := Spec{Name: "t", Input: ObjectOf([]Prop{P("verb", OneOf("a", "b")), P("x", String())}, "verb"),
		Values: func(arg string, args map[string]any) string {
			if v, _ := args["verb"].(string); arg == "verb" && v == "c" {
				return "no verb c; b does it: t(verb=\"b\", x=" + args["x"].(string) + ")"
			}
			return ""
		}}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"verb": "c", "x": "1"}, `t: verb: no verb c; b does it: t(verb="b", x=1).`},
		{map[string]any{"verb": "d"}, `t: verb: expected one of a, b, as "verb": "a"; got "d".`},
		{map[string]any{"verb": "a"}, ""},
	} {
		if got := argRefusal(spec, tc.args, false, false); got != tc.want {
			t.Errorf("%v: %q, want %q", tc.args, got, tc.want)
		}
	}
}
