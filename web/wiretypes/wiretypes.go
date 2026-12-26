// Package wiretypes writes the TypeScript types of what the dashboard reads and sends
// (web/src/protocol/wire.ts) from the protocol's JSON Schemas, so a change to a protocol type is an
// error of the web type check wherever the dashboard relied on what it was. After a schema changes:
//
//	go run ./web/cmd/wiretypes
package wiretypes

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
)

// File is the generated file, from the repository's root.
const File = "web/src/protocol/wire.ts"

// Roots are the definitions the dashboard names; what they reach comes with them.
var Roots = []string{
	"client-events.schema.json#/$defs/JobEvent",
	"client-session.schema.json#/$defs/StatusResult",
	"client-history.schema.json#/$defs/RunRecord",
	"client-history.schema.json#/$defs/HistoryDetailsResult",
	"client-job.schema.json#/$defs/SubmitParams",
	"client-job.schema.json#/$defs/JobOutcome",
	"client-job.schema.json#/$defs/CancelParams",
	"client-job.schema.json#/$defs/CancelResult",
	"client-job.schema.json#/$defs/ControlResult",
	"client-project.schema.json#/$defs/ProjectInfo",
}

const header = `// Written by go run ./web/cmd/wiretypes from protocol/schema. Do not edit.
// A wire type of the client contract, as the dashboard's code sees it; the schemas say what each
// field means.

`

type node = map[string]any

type generator struct {
	docs  map[string]node
	names map[string]string // definition -> its TypeScript name
	order []string
}

// Generate is the text of [File] for the schemas in fsys and the definitions roots reach.
func Generate(fsys fs.FS, roots []string) (out []byte, err error) {
	g := &generator{docs: map[string]node{}, names: map[string]string{}}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(genError)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	for _, r := range roots {
		g.reach(fsys, r)
	}
	g.name()
	var b strings.Builder
	b.WriteString(header)
	sort.Slice(g.order, func(i, j int) bool { return g.names[g.order[i]] < g.names[g.order[j]] })
	for i, id := range g.order {
		if i > 0 {
			b.WriteString("\n")
		}
		g.declare(&b, id)
	}
	return []byte(b.String()), nil
}

type genError struct{ error }

func fail(format string, a ...any) { panic(genError{fmt.Errorf("wiretypes: "+format, a...)}) }

// reach loads the definition id names and every one it refers to.
func (g *generator) reach(fsys fs.FS, id string) {
	if slices.Contains(g.order, id) {
		return
	}
	file, _, _ := strings.Cut(id, "#")
	if g.docs[file] == nil {
		raw, err := fs.ReadFile(fsys, file)
		if err != nil {
			fail("%v", err)
		}
		doc := node{}
		if err := json.Unmarshal(raw, &doc); err != nil {
			fail("%s: %v", file, err)
		}
		g.docs[file] = doc
	}
	g.order = append(g.order, id)
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case node:
			for k, c := range x {
				if ref, ok := c.(string); ok && k == "$ref" {
					g.reach(fsys, resolve(file, ref))
					continue
				}
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(g.def(id))
}

// resolve is a $ref read in file, as an id of its own.
func resolve(file, ref string) string {
	if strings.HasPrefix(ref, "#") {
		return file + ref
	}
	return ref
}

func (g *generator) def(id string) node {
	file, ptr, _ := strings.Cut(id, "#/$defs/")
	defs, _ := g.docs[file]["$defs"].(node)
	d, ok := defs[ptr].(node)
	if !ok {
		fail("%s is no definition", id)
	}
	return d
}

// name gives each definition its own name, and one that two schemas define (Output) their topic
// before it: EventsOutput, ProjectOutput.
func (g *generator) name() {
	count := map[string]int{}
	for _, id := range g.order {
		count[path.Base(id)]++
	}
	for _, id := range g.order {
		n := path.Base(id)
		if count[n] > 1 {
			file, _, _ := strings.Cut(id, ".")
			topic := file[strings.LastIndex(file, "-")+1:]
			n = strings.ToUpper(topic[:1]) + topic[1:] + n
		}
		g.names[id] = n
	}
}

func (g *generator) declare(b *strings.Builder, id string) {
	file, _, _ := strings.Cut(id, "#")
	d := g.def(id)
	name := g.names[id]
	if _, ok := d["properties"]; !ok {
		fmt.Fprintf(b, "export type %s = %s;\n", name, g.expr(file, d, ""))
		return
	}
	ext := ""
	for i, base := range g.bases(file, d) {
		ext += []string{" extends ", ", "}[min(i, 1)] + g.names[base]
	}
	fmt.Fprintf(b, "export interface %s%s %s\n", name, ext, g.object(file, d, ""))
}

// bases are the definitions an object builds on: its $ref and its allOf.
func (g *generator) bases(file string, d node) []string {
	var out []string
	if ref, ok := d["$ref"].(string); ok {
		out = append(out, resolve(file, ref))
	}
	all, _ := d["allOf"].([]any)
	for _, a := range all {
		if ref, ok := a.(node)["$ref"].(string); ok {
			out = append(out, resolve(file, ref))
		}
	}
	return out
}

// required are the names an object must have: its own, and those of what it builds on, which it may
// define again (every event's type is a constant of its own).
func (g *generator) required(file string, d node) map[string]bool {
	out := map[string]bool{}
	for _, base := range g.bases(file, d) {
		baseFile, _, _ := strings.Cut(base, "#")
		for k := range g.required(baseFile, g.def(base)) {
			out[k] = true
		}
	}
	list, _ := d["required"].([]any)
	for _, r := range list {
		out[r.(string)] = true
	}
	return out
}

func (g *generator) object(file string, d node, indent string) string {
	props, _ := d["properties"].(node)
	required := g.required(file, d)
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	if len(keys) == 0 {
		return "{}"
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range keys {
		opt := "?"
		if required[k] {
			opt = ""
		}
		p, _ := props[k].(node)
		fmt.Fprintf(&b, "%s  %s%s: %s;\n", indent, k, opt, g.expr(file, p, indent+"  "))
	}
	b.WriteString(indent + "}")
	return b.String()
}

// expr is a schema as a type. A keyword that only narrows (a pattern, a minimum, which of two
// optional fields goes with which) is not in it: the daemon and its contract tests hold those.
func (g *generator) expr(file string, d node, indent string) string {
	if c, ok := d["const"]; ok {
		return literal(c)
	}
	if e, ok := d["enum"].([]any); ok {
		out := make([]string, len(e))
		for i, v := range e {
			out[i] = literal(v)
		}
		return strings.Join(out, " | ")
	}
	if ref, ok := d["$ref"].(string); ok {
		return g.names[resolve(file, ref)]
	}
	if d["properties"] != nil {
		if len(g.bases(file, d)) > 0 {
			fail("%s: an object inside another builds on a definition", file)
		}
		return g.object(file, d, indent)
	}
	for _, k := range []string{"oneOf", "anyOf"} {
		if list, ok := d[k].([]any); ok {
			out := make([]string, len(list))
			for i, v := range list {
				out[i] = g.expr(file, v.(node), indent)
			}
			return strings.Join(out, " | ")
		}
	}
	switch t := d["type"].(type) {
	case string:
		return g.simple(file, t, d, indent)
	case []any:
		out := make([]string, len(t))
		for i, v := range t {
			out[i] = g.simple(file, v.(string), d, indent)
		}
		return strings.Join(out, " | ")
	case nil:
		return "unknown"
	}
	fail("%s: a schema this generator does not know: %v", file, d)
	return ""
}

func (g *generator) simple(file, t string, d node, indent string) string {
	switch t {
	case "string", "boolean", "null":
		return t
	case "integer", "number":
		return "number"
	case "array":
		items, ok := d["items"].(node)
		if !ok {
			return "unknown[]"
		}
		of := g.expr(file, items, indent)
		if strings.Contains(of, " | ") {
			of = "(" + of + ")"
		}
		return of + "[]"
	case "object":
		if extra, ok := d["additionalProperties"].(node); ok {
			return "Record<string, " + g.expr(file, extra, indent) + ">"
		}
		if d["additionalProperties"] == false {
			return "Record<string, never>"
		}
		return "Record<string, unknown>"
	}
	fail("%s: a type this generator does not know: %s", file, t)
	return ""
}

func literal(v any) string {
	if s, ok := v.(string); ok {
		return "'" + strings.ReplaceAll(s, "'", `\'`) + "'"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		fail("%v", err)
	}
	return string(raw)
}
