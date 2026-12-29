package sqlpack

import (
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// What a query reads and writes: the tables of its FROM lists and the columns its expressions name,
// each a use where it is written. A file is read alone, so which table has a column is known only
// when the query leaves one answer (a qualified name, or one table in sight); a name several tables
// could have is a lead to each, linked where a file defines that column ([Effect.lead]).

// queryScope is what one SELECT (or the target of an INSERT, UPDATE, DELETE or MERGE) sees.
type queryScope struct {
	outer *queryScope
	rels  []queryRel
	// ctes are the names WITH gives in it: a FROM of one reads no table.
	ctes map[string]bool
	// outputs are the names its select list gives, which ORDER BY and GROUP BY may mean.
	outputs map[string]bool
}

// queryRel is one item of a FROM list by the name it goes by: a table, or (name "") something else
// with columns: a subquery, a function, a WITH query.
type queryRel struct {
	alias, schema, name string
}

func (sc *queryScope) hasCTE(name string) bool {
	for ; sc != nil; sc = sc.outer {
		if sc.ctes[name] {
			return true
		}
	}
	return false
}

// uses reads the queries under v, a statement's tree or a part of it, for the tables and columns
// they use.
func (in *interp) uses(v any) {
	if in.effects != nil {
		in.walkQuery(v, nil)
	}
}

func (in *interp) walkQuery(v any, sc *queryScope) {
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			in.walkQuery(x, sc)
		}
	case map[string]any:
		for _, k := range sortedKeys(t) {
			body, _ := t[k].(map[string]any)
			switch k {
			case "SelectStmt":
				in.selectUses(body, sc)
			case "InsertStmt", "UpdateStmt", "DeleteStmt", "MergeStmt":
				in.changeUses(k, body, sc)
			case "ColumnRef":
				in.columnUse(body, sc)
			case "RangeVar":
				in.tableUse(body, sc)
			case "FuncCall":
				// sqlc.arg(status) names a parameter.
				if fn := names(list(body, "funcname")); len(fn) == 2 && fn[0] == "sqlc" {
					continue
				}
				in.walkQuery(body, sc)
			case "A_Expr":
				// @status, which sqlc reads as a parameter, parses as an operator before a column.
				if op := names(list(body, "name")); len(op) == 1 && op[0] == "@" && body["lexpr"] == nil {
					if at := loc(inner(body["rexpr"], "ColumnRef")); at > 0 && at <= len(in.src) && in.src[at-1] == '@' {
						continue
					}
				}
				in.walkQuery(body, sc)
			default:
				in.walkQuery(t[k], sc)
			}
		}
	}
}

func sortedKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// withQueries reads a WITH clause into sc: each query sees the names before it, and with RECURSIVE
// its own.
func (in *interp) withQueries(s node, sc *queryScope) {
	with := obj(s, "withClause")
	for _, c := range list(with, "ctes") {
		cte := inner(c, "CommonTableExpr")
		name := str(cte, "ctename")
		if boolean(with, "recursive") {
			sc.ctes[name] = true
		}
		in.walkQuery(cte["ctequery"], sc)
		sc.ctes[name] = true
	}
}

func (in *interp) selectUses(s node, outer *queryScope) {
	sc := &queryScope{outer: outer, ctes: map[string]bool{}, outputs: map[string]bool{}}
	in.withQueries(s, sc)
	if l := obj(s, "larg"); l != nil {
		// UNION and its like: ORDER BY names their output.
		in.selectUses(l, sc)
		in.selectUses(obj(s, "rarg"), sc)
		return
	}
	in.fromItems(list(s, "fromClause"), sc)
	for _, v := range list(s, "targetList") {
		if n := str(inner(v, "ResTarget"), "name"); n != "" {
			sc.outputs[n] = true
		}
	}
	for _, k := range sortedKeys(s) {
		switch k {
		case "withClause", "fromClause":
		case "sortClause", "groupClause", "distinctClause":
			for _, v := range list(s, k) {
				in.outputOr(v, sc)
			}
		default:
			in.walkQuery(s[k], sc)
		}
	}
}

// outputOr reads one ORDER BY, GROUP BY or DISTINCT ON item, whose bare name may be a name the
// select list gives.
func (in *interp) outputOr(v any, sc *queryScope) {
	e := v
	if b := inner(v, "SortBy"); b != nil {
		e = b["node"]
	}
	if f := columnFields(inner(e, "ColumnRef")); len(f) == 1 && sc.outputs[f[0]] {
		return
	}
	in.walkQuery(e, sc)
}

// changeUses reads an INSERT, UPDATE, DELETE or MERGE: the columns it writes are its target's.
func (in *interp) changeUses(kind string, s node, outer *queryScope) {
	sc := &queryScope{outer: outer, ctes: map[string]bool{}}
	in.withQueries(s, sc)
	target := in.tableUse(obj(s, "relation"), &queryScope{}) // never a WITH query
	sc.rels = append(sc.rels, target)
	column := func(b node, at int) {
		if n := str(b, "name"); n != "" && target.name != "" {
			in.effect(in.useRel(), graph.AnchorColumn, columnName(target.schema, target.name, n), at)
		}
	}
	writes := func(targets []any) {
		for _, v := range targets {
			rt := inner(v, "ResTarget")
			column(rt, loc(rt))
			in.walkQuery(rt["val"], sc)
		}
	}
	switch kind {
	case "InsertStmt":
		for _, v := range list(s, "cols") {
			rt := inner(v, "ResTarget")
			column(rt, loc(rt))
		}
		// The query it inserts does not see its target.
		in.walkQuery(s["selectStmt"], &queryScope{outer: outer, ctes: sc.ctes})
		if c := obj(s, "onConflictClause"); c != nil {
			for _, v := range list(obj(c, "infer"), "indexElems") {
				column(inner(v, "IndexElem"), loc(obj(c, "infer")))
			}
			excluded := target
			excluded.alias = "excluded"
			sc.rels = append(sc.rels, excluded)
			writes(list(c, "targetList"))
			in.walkQuery(c["whereClause"], sc)
		}
	case "MergeStmt":
		in.fromItems([]any{s["sourceRelation"]}, sc)
		in.walkQuery(s["joinCondition"], sc)
		for _, v := range list(s, "mergeWhenClauses") {
			w := inner(v, "MergeWhenClause")
			in.walkQuery(w["condition"], sc)
			writes(list(w, "targetList"))
			in.walkQuery(w["values"], sc)
		}
	default:
		in.fromItems(list(s, "fromClause"), sc)
		in.fromItems(list(s, "usingClause"), sc)
		writes(list(s, "targetList"))
		in.walkQuery(s["whereClause"], sc)
	}
	in.walkQuery(s["returningList"], sc)
	in.walkQuery(s["returningClause"], sc)
}

// fromItems adds a FROM list's items to sc and reads what they hold: subqueries, functions, and the
// conditions of joins, which see the items beside them.
func (in *interp) fromItems(items []any, sc *queryScope) {
	var conds []any
	var add func(v any)
	add = func(v any) {
		k, b := unwrap(v)
		alias := str(obj(b, "alias"), "aliasname")
		switch k {
		case "RangeVar":
			sc.rels = append(sc.rels, in.tableUse(b, sc))
		case "JoinExpr":
			before := len(sc.rels)
			add(b["larg"])
			add(b["rarg"])
			for _, n := range names(list(b, "usingClause")) {
				for _, r := range sc.rels[before:] {
					if r.name != "" {
						in.lead(columnName(r.schema, r.name, n), loc(b))
					}
				}
			}
			conds = append(conds, b["quals"])
			if alias != "" {
				sc.rels = append(sc.rels, queryRel{alias: alias})
			}
		case "":
		default:
			// A subquery (LATERAL sees the items before it), a function, a VALUES list.
			in.walkQuery(b, sc)
			sc.rels = append(sc.rels, queryRel{alias: alias})
		}
	}
	for _, it := range items {
		add(it)
	}
	in.walkQuery(conds, sc)
}

// tableUse records the use of the table a RangeVar names and is the item it adds to a FROM list.
func (in *interp) tableUse(rv node, sc *queryScope) queryRel {
	name, schema := str(rv, "relname"), str(rv, "schemaname")
	alias := str(obj(rv, "alias"), "aliasname")
	if alias == "" {
		alias = name
	}
	if name == "" || schema == "" && sc.hasCTE(name) || schema == "information_schema" || strings.HasPrefix(schema, "pg_") ||
		schema == "" && strings.HasPrefix(name, "pg_") {
		return queryRel{alias: alias}
	}
	schema = in.schemaOf(rv)
	in.effect(in.useRel(), graph.AnchorTable, tableName(schema, name), loc(rv))
	return queryRel{alias, schema, name}
}

// tableExpr records what an expression written in the definition of schema.table uses, where it is
// written: a partial index's WHERE, a check, a generated column.
func (in *interp) tableExpr(schema, table string, e any) {
	if in.effects != nil && e != nil {
		in.walkQuery(e, &queryScope{rels: []queryRel{{alias: table, schema: schema, name: table}}})
	}
}

// systemColumns are every table's, declared nowhere.
var systemColumns = map[string]bool{"ctid": true, "xmin": true, "xmax": true, "cmin": true, "cmax": true, "tableoid": true}

func columnFields(ref node) []string { return names(list(ref, "fields")) }

func (in *interp) columnUse(ref node, sc *queryScope) {
	f := columnFields(ref)
	if len(f) < len(list(ref, "fields")) || len(f) == 0 || systemColumns[f[len(f)-1]] {
		return // o.*: no column is named
	}
	at, col := loc(ref), f[len(f)-1]
	if len(f) > 2 {
		in.effect(in.useRel(), graph.AnchorColumn, columnName(f[len(f)-3], f[len(f)-2], col), at)
		return
	}
	if len(f) == 2 {
		for s := sc; s != nil; s = s.outer {
			for _, r := range s.rels {
				if r.alias == f[0] {
					if r.name != "" {
						in.effect(in.useRel(), graph.AnchorColumn, columnName(r.schema, r.name, col), at)
					}
					return
				}
			}
		}
		return // OLD and NEW, a composite column's field
	}
	var tables []queryRel
	seen := 0
	for s := sc; s != nil; s = s.outer {
		for _, r := range s.rels {
			if r.alias == col {
				return // the whole row
			}
			if r.alias == "excluded" {
				continue
			}
			seen++
			if r.name != "" {
				tables = append(tables, r)
			}
		}
	}
	if seen == 1 && len(tables) == 1 {
		in.effect(in.useRel(), graph.AnchorColumn, columnName(tables[0].schema, tables[0].name, col), at)
		return
	}
	for _, r := range tables {
		in.lead(columnName(r.schema, r.name, col), at)
	}
}

// useRel is a query's relation to what it names: a use, a place to change when the name does; in a
// migration, which ran before a later one renames it, what the migration touched.
func (in *interp) useRel() string {
	if in.once {
		return RelAlters
	}
	return graph.RelUses
}

// tableStmt reads a statement about one table (or a list) that names columns of it in lists of
// names (COPY t (a, b), a trigger's UPDATE OF a) or in expressions (a policy's).
func (in *interp) tableStmt(s node) {
	if in.effects == nil {
		return
	}
	sc := &queryScope{}
	for _, k := range []string{"relation", "table"} {
		if rv := obj(s, k); rv != nil {
			sc.rels = append(sc.rels, in.tableUse(rv, sc))
		}
	}
	if len(sc.rels) == 1 && sc.rels[0].name != "" {
		r := sc.rels[0]
		for _, k := range []string{"attlist", "columns"} {
			for _, n := range names(list(s, k)) {
				in.effect(in.useRel(), graph.AnchorColumn, columnName(r.schema, r.name, n), -1)
			}
		}
	}
	for _, k := range []string{"relations", "query", "whereClause", "qual", "with_check"} {
		in.walkQuery(s[k], sc)
	}
}

// lead records a column a query may name: linked when a file defines it.
func (in *interp) lead(column string, at int) {
	n := 0
	if at >= 0 && at < len(in.src) {
		n = nameLen(in.src, at)
	} else {
		at = -1
	}
	in.effects(Effect{Rel: in.useRel(), Kind: graph.AnchorColumn, Name: column, At: at, Len: n, lead: true})
}

// notTables are words that follow FROM, JOIN, INTO, UPDATE or USING and name no table.
var notTables = map[string]bool{"SELECT": true, "SET": true, "ONLY": true, "LATERAL": true, "OUTFILE": true, "VALUES": true}

// floorQuery reads a query no exact parser read (another dialect's, one with a tool's :parameters):
// the names after FROM, JOIN, INTO, UPDATE and USING are tables, and every other name may be a
// column of each. All are leads, linked where a file defines them.
func floorQuery(t []token, effect func(Effect)) {
	var tables []string
	isTable := map[int]bool{}
	table := func(i int) int {
		for word(t, i, "ONLY") || word(t, i, "LATERAL") {
			i++
		}
		if i >= len(t) || !isName(t[i].text) || notTables[strings.ToUpper(t[i].text)] || word(t, i+1, "(") && !word(t, i-1, "INTO") {
			return i
		}
		n := floorName(t[i].text)
		isTable[i] = true
		effect(Effect{Rel: graph.RelUses, Kind: graph.AnchorTable, Name: n, At: t[i].at, Len: len(t[i].text), lead: true})
		if !slices.Contains(tables, n) {
			tables = append(tables, n)
		}
		return i
	}
	for i := range t {
		switch {
		case word(t, i, "FROM"):
			// FROM a, b x, c AS y
			for j := table(i+1) + 1; isTable[j-1]; j = table(j+1) + 1 {
				if word(t, j, "AS") {
					j++
				}
				if j < len(t) && isName(t[j].text) && word(t, j+1, ",") {
					j++
				}
				if !word(t, j, ",") {
					break
				}
			}
		case word(t, i, "JOIN"), word(t, i, "INTO"), word(t, i, "UPDATE"), word(t, i, "USING"):
			table(i + 1)
		}
	}
	for i, x := range t {
		if isTable[i] || !isName(x.text) || i > 0 && strings.Contains(":@#{", t[i-1].text) || word(t, i+1, "(") && !word(t, i-1, "INTO") {
			continue
		}
		parts := splitQualified(floorName(x.text))
		for _, n := range tables {
			effect(Effect{Rel: graph.RelUses, Kind: graph.AnchorColumn, Name: n + "." + parts[len(parts)-1], At: x.at, Len: len(x.text), lead: true})
		}
	}
}
