package mcp

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
)

// The arguments of a call are held to the tool's schema before it runs: an argument the tool
// does not take, a required one missing, or one of a form its decoder cannot read is refused
// with a result flagged isError, which the model reads and corrects the call from in its next
// turn (MCP 2025-11-25: input validation errors are tool execution errors, not protocol
// errors). Before this, an unknown argument was dropped unsaid: find(pattern=…) answered every
// declaration of the tree. Nothing is taken in place of what was sent: the refusal names the
// argument meant, the call does not guess it.

// argRefusal is why args do not fit spec, as the text the model corrects the call from; "" when
// they fit. An argument sent in a form its decoder reads without loss is set to its declared type
// in place: an integer's digits become the number, an object's JSON the object, a list for a
// string its comma list, and "" for a non-string argument is taken as absent. pinned leaves dir
// out of the arguments the refusal names, as the session's card does; bound is a session bound to
// a dir, which a required dir falls back on.
func argRefusal(spec Spec, args map[string]any, pinned, bound bool) string {
	if unknown := spec.unknown(args); len(unknown) > 0 {
		return spec.unknownRefusal(unknown, pinned)
	}
	var wrong []string
	for _, p := range spec.args() {
		v, ok := args[p.Name]
		if !ok || v == nil {
			continue
		}
		fixed, absent, bad := conform(p.Schema, v)
		switch {
		case bad != "":
			part := fmt.Sprintf("%s: expected %s, as %s; got %s", p.Name, bad, example(p), shown(v))
			if p.Schema.Description != "" {
				part += " (" + p.Schema.Description + ")"
			}
			if spec.Values != nil {
				if h := spec.Values(p.Name, args); h != "" {
					part = p.Name + ": " + h
				}
			}
			wrong = append(wrong, part)
		case absent:
			delete(args, p.Name)
		default:
			args[p.Name] = fixed
		}
	}
	if len(wrong) > 0 {
		return spec.Name + ": " + strings.Join(wrong, "; ") + "."
	}
	if missing := spec.missing(args, bound); len(missing) > 0 {
		var parts []string
		for _, p := range missing {
			part := p.Name + ": required, as " + example(p)
			if p.Schema.Description != "" {
				part += " (" + p.Schema.Description + ")"
			}
			parts = append(parts, part)
		}
		return spec.Name + ": " + strings.Join(parts, "; ") + ". " + spec.takes(pinned)
	}
	return ""
}

// args is every argument the tool reads: its card's, then its quiet ones.
func (s Spec) args() []Prop { return append(slices.Clone(s.Input.Properties), s.Quiet...) }

// unknown is the argument names spec does not declare, sorted.
func (s Spec) unknown(args map[string]any) []string {
	var out []string
	for k := range args {
		if !slices.ContainsFunc(s.args(), func(p Prop) bool { return p.Name == k }) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// missing is the required arguments a call left out (absent, null or blank), but those the
// schema only asks for ([Schema.Soft]) and, in a bound session, dir.
func (s Spec) missing(args map[string]any, bound bool) []Prop {
	var out []Prop
	for _, name := range s.Input.Required {
		if slices.Contains(s.Input.Soft, name) || bound && name == "dir" {
			continue
		}
		switch v := args[name].(type) {
		case nil:
		case string:
			if strings.TrimSpace(v) != "" {
				continue
			}
		default:
			continue
		}
		p, _ := s.Input.Prop(name)
		out = append(out, Prop{name, p})
	}
	return out
}

// unknownRefusal names the arguments the tool does not take, the one each was likely meant to be,
// and every one it takes.
func (s Spec) unknownRefusal(unknown []string, pinned bool) string {
	noun := "unknown argument"
	if len(unknown) > 1 {
		noun = "unknown arguments"
	}
	var b strings.Builder
	b.WriteString(s.Name + ": " + strings.Join(unknown, ", ") + ": " + noun)
	names := make([]string, 0, len(s.args()))
	for _, p := range s.args() {
		names = append(names, p.Name)
	}
	for _, u := range unknown {
		if h := s.Hints[u]; h != "" {
			b.WriteString("; " + h)
			continue
		}
		if n := nearest(u, names); n != "" {
			if len(unknown) > 1 {
				b.WriteString("; for " + u + ", did you mean " + n + "?")
			} else {
				b.WriteString("; did you mean " + n + "?")
			}
		}
	}
	if !strings.HasSuffix(b.String(), "?") && !strings.HasSuffix(b.String(), ".") {
		b.WriteString(".")
	}
	return b.String() + " " + s.takes(pinned)
}

// takes is the sentence that names every argument the tool takes: the card's, then the quiet
// ones.
func (s Spec) takes(pinned bool) string {
	var card, quiet []string
	for _, p := range s.Input.Properties {
		if !(pinned && p.Name == "dir") {
			card = append(card, p.Name)
		}
	}
	for _, p := range s.Quiet {
		quiet = append(quiet, p.Name)
	}
	line := s.Name + " takes " + strings.Join(card, ", ")
	if len(card) == 0 {
		line = s.Name + " takes no arguments"
	}
	if len(quiet) > 0 {
		line += " (also " + strings.Join(quiet, ", ") + ")"
	}
	return line + "."
}

// guesses are the names models send for an argument under another name, each with the names
// it is likely meant as, in order: a tool's refusal suggests the first it declares. A guess is
// never taken in its place.
var guesses = map[string][]string{
	"pattern": {"name", "address", "question"}, "glob": {"name", "address"}, "query": {"question", "name", "address"},
	"search": {"name", "question", "address"}, "q": {"question", "name"}, "term": {"name", "question"},
	"regex": {"name", "request"}, "filter": {"name", "tests", "test", "kind"}, "match": {"name", "request"},
	"symbol": {"address", "name"}, "target": {"address", "to"}, "identifier": {"address", "name"},
	"fqn": {"address", "name"}, "qualifiedname": {"address", "name"}, "method": {"address", "name"},
	"function": {"address", "name"}, "class": {"address", "test", "name", "tests"}, "member": {"address", "members", "name"},
	"element": {"address", "name"}, "ref": {"address"}, "reference": {"address"},
	"path": {"path", "file", "address"}, "file": {"file", "address", "path"}, "filename": {"file", "address"},
	"filepath": {"file", "address"}, "location": {"address", "file"},
	"directory": {"dir"}, "cwd": {"dir"}, "root": {"dir"}, "project": {"dir"}, "projectdir": {"dir"},
	"workdir": {"dir"}, "workspace": {"dir"}, "repo": {"dir"}, "repository": {"dir"}, "folder": {"dir"},
	"newname": {"to"}, "new": {"to"}, "renameto": {"to"}, "destination": {"to"}, "dest": {"to"},
	"type": {"kind"}, "kinds": {"kind"}, "category": {"kind"},
	"max": {"limit", "token_budget", "tail", "lines"}, "maxresults": {"limit", "token_budget"}, "count": {"limit", "tail", "lines"},
	"top": {"limit"}, "n": {"limit", "tail", "lines"}, "maxtokens": {"token_budget"}, "tokens": {"token_budget"},
	"budget": {"token_budget"}, "recursive": {"transitive"}, "deep": {"transitive"}, "depth": {"max_hops"},
	"testname": {"tests", "test"}, "testclass": {"tests", "test"}, "classes": {"tests"}, "testcases": {"tests"},
	"module": {"members"}, "modules": {"members"}, "subprojects": {"members"},
	"dependency": {"packages", "package", "deps"}, "coord": {"package", "packages", "deps"}, "packages": {"deps", "package"}, "package": {"packages", "deps"}, "coords": {"packages", "deps", "package"}, "dependencies": {"packages", "deps"}, "coordinate": {"packages", "package"},
	"coordinates": {"packages", "deps"}, "artifact": {"packages", "package"}, "library": {"packages", "package"},
	"timeout": {"timeout_s"}, "timeoutseconds": {"timeout_s"}, "job": {"jid"}, "jobid": {"jid"},
	"prompt": {"question"}, "ask": {"question"}, "arguments": {"args", "params"}, "parameters": {"params", "args"},
	"input": {"args"}, "task": {"goal"}, "intent": {"goal"}, "purpose": {"goal"}, "reason": {"goal"},
	"version": {"spec"}, "dryrun": {"preview"}, "dry": {"preview"}, "force": {"confirm", "overwrite"}, "yes": {"confirm"},
	"command": {"action"}, "op": {"action"}, "operation": {"action"}, "mode": {"action", "view"},
}

// nearest is the declared name unknown was likely meant as, or "": the same name in another case
// or spelling (tokenBudget, token-budget), a known guess, then one within two edits or that
// one's name holds the other's.
func nearest(unknown string, declared []string) string {
	u := fold(unknown)
	for _, d := range declared {
		if fold(d) == u || fold(d) == u+"s" || fold(d)+"s" == u {
			return d
		}
	}
	for _, g := range guesses[u] {
		if slices.Contains(declared, g) {
			return g
		}
	}
	folded := make([]string, len(declared))
	for i, d := range declared {
		folded[i] = fold(d)
	}
	if len(u) >= 3 {
		if d, ok := args.Closest(u, folded); ok {
			return declared[slices.Index(folded, d)]
		}
	}
	if len(u) >= 4 {
		for i, d := range folded {
			if strings.Contains(d, u) || len(d) >= 4 && strings.Contains(u, d) {
				return declared[i]
			}
		}
	}
	return ""
}

// fold is a name without case, '_' or '-'.
func fold(s string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(s)))
}

// conform reads v as schema s declares it: fixed is v in its declared form, absent when v says
// nothing (a blank for a non-string), bad the form expected when v cannot be read as it.
func conform(s Schema, v any) (fixed any, absent bool, bad string) {
	if s.Type == "boolean" && s.Or == "integer" {
		switch t := v.(type) {
		case bool:
			return t, false, ""
		case json.Number, float64, int, int64:
			if n, _, b := conform(Schema{Type: "integer"}, v); b == "" {
				return n, false, ""
			}
		}
		return nil, false, "true, false or a whole number"
	}
	switch s.Type {
	case "string":
		switch t := v.(type) {
		case string:
			if len(s.Enum) > 0 && strings.TrimSpace(t) != "" {
				for _, e := range s.Enum {
					if strings.EqualFold(strings.TrimSpace(t), e) {
						return e, false, ""
					}
				}
				return nil, false, "one of " + strings.Join(s.Enum, ", ")
			}
			return t, false, ""
		case json.Number, float64, bool:
			if len(s.Enum) > 0 {
				return nil, false, "one of " + strings.Join(s.Enum, ", ")
			}
			return v, false, ""
		case []any:
			// A list for a string: the comma list the graph tools' string filters read.
			parts := make([]string, 0, len(t))
			for _, x := range t {
				str, ok := x.(string)
				if !ok {
					return nil, false, "a string"
				}
				parts = append(parts, str)
			}
			if len(s.Enum) > 0 {
				if len(parts) == 1 {
					return conform(s, parts[0])
				}
				return nil, false, "one of " + strings.Join(s.Enum, ", ")
			}
			return strings.Join(parts, ","), false, ""
		}
		return nil, false, "a string"
	case "integer":
		switch t := v.(type) {
		case json.Number:
			if n, ok := integral(t.String()); ok {
				return n, false, ""
			}
		case float64:
			if t == math.Trunc(t) && !math.IsInf(t, 0) {
				return json.Number(strconv.FormatInt(int64(t), 10)), false, ""
			}
		case int, int64:
			return v, false, ""
		case string:
			if strings.TrimSpace(t) == "" {
				return nil, true, ""
			}
			if n, ok := integral(strings.TrimSpace(t)); ok {
				return n, false, ""
			}
		}
		return nil, false, "an integer"
	case "boolean":
		if t, ok := v.(string); ok && strings.TrimSpace(t) == "" {
			return nil, true, ""
		}
		if _, ok := ParseBool(v); ok {
			return v, false, ""
		}
		return nil, false, "true or false"
	case "array":
		switch t := v.(type) {
		case string:
			return t, false, "" // a comma list: Call.List reads it
		case []any:
			for _, x := range t {
				if _, ok := x.(string); !ok && s.Items != nil && s.Items.Type == "string" {
					return nil, false, "a list of strings"
				}
			}
			return t, false, ""
		case []string:
			return t, false, ""
		}
		if s.Items != nil && s.Items.Type == "string" {
			return nil, false, "a list of strings"
		}
		return nil, false, "a list"
	case "object":
		switch t := v.(type) {
		case map[string]any:
			return t, false, ""
		case string:
			if strings.TrimSpace(t) == "" {
				return nil, true, ""
			}
			d := json.NewDecoder(strings.NewReader(t))
			d.UseNumber()
			var m map[string]any
			if d.Decode(&m) == nil && m != nil {
				return m, false, ""
			}
		}
		return nil, false, "an object"
	}
	return v, false, ""
}

// integral is s as a json.Number when it is a whole number.
func integral(s string) (json.Number, bool) {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return json.Number(strconv.FormatInt(n, 10)), true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f == math.Trunc(f) && !math.IsInf(f, 0) && math.Abs(f) < 1<<62 {
		return json.Number(strconv.FormatInt(int64(f), 10)), true
	}
	return "", false
}

// defaultNumber is the "default N" a description names.
var defaultNumber = regexp.MustCompile(`default (\d+)`)

// example is p as a call writes it: its first value, the default its description names, or a
// placeholder of its type.
func example(p Prop) string {
	v := `"…"`
	switch p.Schema.Type {
	case "string":
		if len(p.Schema.Enum) > 0 {
			v = strconv.Quote(p.Schema.Enum[0])
		}
	case "integer":
		v = "10"
		if m := defaultNumber.FindStringSubmatch(p.Schema.Description); m != nil {
			v = m[1]
		}
	case "boolean":
		v = "true"
	case "array":
		v = `["…"]`
	case "object":
		v = "{…}"
	}
	return strconv.Quote(p.Name) + ": " + v
}

// shown is v as the call sent it, cut to 40 bytes.
func shown(v any) string {
	b, err := Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	if len(b) > 40 {
		return string(b[:37]) + "..."
	}
	return string(b)
}
