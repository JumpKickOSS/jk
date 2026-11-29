package main

import (
	"os"
	"path/filepath"
	"sort"

	ts "github.com/odvcencio/gotreesitter"
	csharp "github.com/odvcencio/gotreesitter/grammars/c_sharp"
	golang "github.com/odvcencio/gotreesitter/grammars/go"
	"github.com/odvcencio/gotreesitter/grammars/java"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

// spec is one language under test: its grammar, the corpus directory it reads
// and one declaration query. Every query captures @type for type-like
// declarations and @method for functions, methods and constructors, so the
// oracles can be compared as "kind<TAB>name" multisets.
type spec struct {
	name  string
	dir   string // corpus subdirectory
	lang  func() *ts.Language
	query string
}

var specs = []spec{
	{
		name: "java", dir: "java", lang: java.Language,
		query: `
(class_declaration name: (identifier) @type)
(interface_declaration name: (identifier) @type)
(enum_declaration name: (identifier) @type)
(record_declaration name: (identifier) @type)
(annotation_type_declaration name: (identifier) @type)
(method_declaration name: (identifier) @method)
(constructor_declaration name: (identifier) @method)
(compact_constructor_declaration name: (identifier) @method)
(annotation_type_element_declaration name: (identifier) @method)
`,
	},
	{
		name: "go", dir: "go", lang: golang.Language,
		query: `
(source_file (function_declaration name: (identifier) @method))
(source_file (method_declaration name: (field_identifier) @method))
(source_file (type_declaration (type_spec name: (type_identifier) @type)))
(source_file (type_declaration (type_alias name: (type_identifier) @type)))
`,
	},
	{
		name: "typescript", dir: "ts", lang: typescript.Language,
		query: `
(class_declaration name: (type_identifier) @type)
(abstract_class_declaration name: (type_identifier) @type)
(interface_declaration name: (type_identifier) @type)
(enum_declaration name: (identifier) @type)
(type_alias_declaration name: (type_identifier) @type)
(function_declaration name: (identifier) @method)
(generator_function_declaration name: (identifier) @method)
(function_signature name: (identifier) @method)
(method_definition name: (_) @method)
(method_signature name: (_) @method)
(abstract_method_signature name: (_) @method)
`,
	},
	{
		name: "csharp", dir: "cs", lang: csharp.Language,
		query: `
(class_declaration name: (identifier) @type)
(struct_declaration name: (identifier) @type)
(interface_declaration name: (identifier) @type)
(enum_declaration name: (identifier) @type)
(record_declaration name: (identifier) @type)
(method_declaration name: (identifier) @method)
(constructor_declaration name: (identifier) @method)
`,
	},
}

// corpusDir is where the input files live; see the doc for how it is built.
func corpusDir() string {
	if d := os.Getenv("TS_SPIKE_CORPUS"); d != "" {
		return d
	}
	return "/var/tmp/jkd-ts-spike/corpus"
}

func (s spec) files() []string {
	m, _ := filepath.Glob(filepath.Join(corpusDir(), s.dir, "*"))
	sort.Strings(m)
	return m
}

// problems counts ERROR and MISSING nodes and returns the first few.
func problems(root *ts.Node, lang *ts.Language) (nErr, nMissing int, first []*ts.Node) {
	stack := []*ts.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n.IsError() {
			nErr++
			if len(first) < 3 {
				first = append(first, n)
			}
		}
		if n.IsMissing() {
			nMissing++
			if len(first) < 3 {
				first = append(first, n)
			}
		}
		for i := n.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, n.Child(i))
		}
	}
	return
}

// countNodes returns the number of nodes in the tree.
func countNodes(root *ts.Node) int {
	c := 0
	stack := []*ts.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		c++
		for i := n.ChildCount() - 1; i >= 0; i-- {
			stack = append(stack, n.Child(i))
		}
	}
	return c
}

// decls runs the declaration query and returns "kind\tname" lines.
func decls(q *ts.Query, tree *ts.Tree, lang *ts.Language, src []byte) []string {
	var out []string
	cur := q.Exec(tree.RootNode(), lang, src)
	for {
		m, ok := cur.NextMatch()
		if !ok {
			break
		}
		for _, c := range m.Captures {
			out = append(out, c.Name+"\t"+c.Node.Text(src))
		}
	}
	return out
}
