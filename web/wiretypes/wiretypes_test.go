package wiretypes

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"jumpkick.build/jk/protocol/schema"
)

// The checked-in types are what the schemas say now.
func TestWireTypesUpToDate(t *testing.T) {
	want, err := Generate(schema.FS(), Roots)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(File)))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("%s is stale (%v); run: go run ./web/cmd/wiretypes, then the web type check", File, err)
	}
}

func TestGenerate(t *testing.T) {
	const a = `{"$defs": {
		"Any": {"oneOf": [{"$ref": "#/$defs/Started"}, {"$ref": "#/$defs/Output"}]},
		"Base": {"type": "object", "properties": {"type": {"type": "string"}, "t": {"$ref": "b.schema.json#/$defs/Millis"}}, "required": ["type"]},
		"Started": {"$ref": "#/$defs/Base", "properties": {"type": {"const": "started"}, "tags": {"type": "array", "items": {"enum": ["x", "y"]}}}, "unevaluatedProperties": false},
		"Output": {"allOf": [{"$ref": "#/$defs/Base"}], "type": "object", "properties": {"env": {"type": "object", "additionalProperties": {"type": "string"}}, "args": {}, "of": {"$ref": "b.schema.json#/$defs/Output"}}, "required": ["args"]}
	}}`
	const b = `{"$defs": {
		"Millis": {"type": "integer", "minimum": 0},
		"Output": {"type": "object", "properties": {"at": {"type": "object", "properties": {"line": {"type": "integer"}}}}, "additionalProperties": false},
		"Strange": {"type": "strange"}
	}}`
	fsys := fstest.MapFS{"x-a.schema.json": {Data: []byte(a)}, "b.schema.json": {Data: []byte(b)}}
	out, err := Generate(fsys, []string{"x-a.schema.json#/$defs/Any"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export type Any = Started | AOutput;\n",
		"export interface Base {\n  t?: Millis;\n  type: string;\n}\n",
		"export interface Started extends Base {\n  tags?: ('x' | 'y')[];\n  type: 'started';\n}\n",
		"export interface AOutput extends Base {\n  args: unknown;\n  env?: Record<string, string>;\n  of?: BOutput;\n}\n",
		"export interface BOutput {\n  at?: {\n    line?: number;\n  };\n}\n",
		"export type Millis = number;\n",
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
	if strings.Contains(string(out), "Strange") {
		t.Errorf("a definition nothing reaches is written:\n%s", out)
	}
	for _, root := range []string{"x-a.schema.json#/$defs/Gone", "gone.schema.json#/$defs/X", "b.schema.json#/$defs/Strange"} {
		if _, err := Generate(fsys, []string{root}); err == nil {
			t.Errorf("%s: no error", root)
		}
	}
}
