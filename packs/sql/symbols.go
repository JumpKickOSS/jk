package sqlpack

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Keys, indexes and enums are the graph's sql symbols: declarations in the migration that makes
// them, a drops reference from the one that drops or renames them away, and, for a foreign key,
// uses of the table and columns it references from the key itself.
//
//	primary, unique and foreign keys   sql . . . [<schema>/]<table>#<name>.
//	indexes (named per schema)          sql . . . [<schema>/]<name>.
//	enum types and their values         sql . . . [<schema>/]<enum>#  and  …<enum>#<value>.
//
// The default schema, public, is left out as anchors leave it out.

// SymbolScheme is the scheme of the SQL harness's symbols.
const SymbolScheme = "sql"

// SymFact is a key, index, enum or enum value a statement defines or drops.
type SymFact struct {
	ID, Name, Parent string
	Kind             graph.DeclKind
	// Subkind: "primary key", "unique key", "foreign key", "index", "unique index", "enum",
	// "enum value", or "constraint" (renamed in a file that does not say which).
	Subkind   string
	Signature string
}

func sqlSymbol(schema string, descs ...graph.Descriptor) string {
	if schema != "" && schema != "public" {
		descs = append([]graph.Descriptor{{Kind: graph.Namespace, Name: schema}}, descs...)
	}
	return graph.Symbol{Scheme: SymbolScheme, Descriptors: descs}.String()
}

// keySymbol is the id of constraint name of schema.table.
func keySymbol(schema, table, name string) string {
	return sqlSymbol(schema, graph.Descriptor{Kind: graph.Type, Name: table}, graph.Descriptor{Kind: graph.Term, Name: name})
}

// indexSymbol is the id of index name of schema (index names are unique in a schema).
func indexSymbol(schema, name string) string {
	return sqlSymbol(schema, graph.Descriptor{Kind: graph.Term, Name: name})
}

func enumSymbol(schema, name string) string {
	return sqlSymbol(schema, graph.Descriptor{Kind: graph.Type, Name: name})
}

func enumValueSymbol(schema, enum, value string) string {
	return sqlSymbol(schema, graph.Descriptor{Kind: graph.Type, Name: enum}, graph.Descriptor{Kind: graph.Term, Name: value})
}

// symbol records that the statement defines (graph.RelDefines) or drops f, its name written at
// offset at of the statement (-1: not written there).
func (in *interp) symbol(rel string, f SymFact, at int) {
	if in.effects == nil {
		return
	}
	n := 0
	if at >= 0 && at < len(in.src) {
		n = nameLen(in.src, at)
	} else {
		at = -1
	}
	in.effects(Effect{Rel: rel, Sym: &f, At: at, Len: n})
}

func cols(cs []string) string {
	q := make([]string, len(cs))
	for i, c := range cs {
		q[i] = quoteIdent(c)
	}
	return "(" + strings.Join(q, ", ") + ")"
}

// keyFact is a primary or unique key of schema.table as a symbol.
func keyFact(schema, table, subkind, name string, columns []string) SymFact {
	sig := "PRIMARY KEY " + cols(columns)
	if subkind == "unique key" {
		sig = "UNIQUE " + cols(columns)
	}
	return SymFact{ID: keySymbol(schema, table, name), Name: name, Kind: graph.KindConstant, Subkind: subkind, Signature: sig}
}
