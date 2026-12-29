package sqlpack

import (
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/packs/sql/catalog"
)

// RelAlters is the relation of a migration to a table or column it changes but does not
// create: an open relation word (graph.RelUses would make every old migration a place to fix
// after a rename).
const RelAlters = "alters"

// An Effect is what one statement does to one table or column, as the graph records it.
type Effect struct {
	// Rel is graph.RelDefines, graph.RelDrops, RelAlters or graph.RelUses (a query's, a foreign
	// key's target).
	Rel string
	// Kind is graph.AnchorTable or graph.AnchorColumn.
	Kind string
	// Name is the anchor name: "schema.table" or "schema.table.column", parts quoted when
	// folding would change them.
	Name string
	// At is the byte offset in the statement's text where the name is written, Len its length
	// (0 when the name is not written there).
	At, Len int
	// From is the symbol the fact is of ("" the file): a foreign key's uses of its target.
	From string
	// Sym, when set, is a key, index or enum the statement defines or drops (Rel), not an
	// anchor: Kind and Name are empty.
	Sym *SymFact
	// lead: the statement may name it and nothing says it does: linked only to an anchor some file
	// defines ([graph.MentionAnchor]).
	lead bool
	// floor: read by the floor, not an exact parser (a lead: graph.Inferred).
	floor bool
}

// outcome is what applying one statement did.
type outcome int

const (
	applied outcome = iota
	ignored         // changes nothing the catalog models (a GRANT, an INSERT)
	refused         // static mode cannot follow it (see problem)
)

// interp folds PostgreSQL statements (libpg_query's tree) into a catalog, in order.
type interp struct {
	cat        *catalog.Catalog
	db         *catalog.Database
	searchPath []string
	// lenient: a table a statement alters but no earlier statement created is assumed to
	// exist (one file read alone for the graph), not a problem.
	lenient bool
	// effects receives what each statement does to tables and columns (nil: not wanted).
	effects func(Effect)
	// once: the statements are a migration's, which runs once: its queries name what stood then.
	once bool

	// from is the symbol the anchor facts being emitted are of ("" the file).
	from string

	// The statement being applied.
	file string
	src  string // its text
	line int
	why  string // why it was refused
}

func newInterp(cat *catalog.Catalog, lenient bool) *interp {
	if len(cat.Databases) == 0 {
		cat.Databases = []*catalog.Database{{}}
	}
	return &interp{cat: cat, db: cat.Databases[0], searchPath: []string{"public"}, lenient: lenient}
}

// apply folds one statement's tree (a RawStmt's "stmt") written as src in file at line.
func (in *interp) apply(file string, line int, src string, stmt any) outcome {
	in.file, in.src, in.line, in.why = file, src, line, ""
	kind, s := unwrap(stmt)
	switch kind {
	case "CreateStmt":
		in.createTable(s, catalog.KindTable)
	case "CreateForeignTableStmt":
		in.createTable(obj(s, "base"), catalog.KindForeign)
	case "AlterTableStmt":
		in.alterTable(s)
	case "RenameStmt":
		in.rename(s)
	case "DropStmt":
		in.drop(s)
	case "IndexStmt":
		in.createIndex(s)
	case "ViewStmt":
		in.createView(s)
	case "CreateTableAsStmt":
		in.createTableAs(s)
	case "CreateEnumStmt":
		in.createEnum(s)
	case "AlterEnumStmt":
		in.alterEnum(s)
	case "CreateSeqStmt":
		rv := obj(s, "sequence")
		sc := in.schemaFor(rv, true)
		if !slices.ContainsFunc(sc.Sequences, func(q *catalog.Sequence) bool { return q.Name == str(rv, "relname") }) {
			sc.Sequences = append(sc.Sequences, &catalog.Sequence{Name: str(rv, "relname"), Span: in.span()})
		}
	case "CreateDomainStmt":
		schema, name := in.qualified(names(list(s, "domainname")))
		sc := in.db.Schema(schema, true)
		sc.Domains = append(sc.Domains, &catalog.Domain{Name: name, Type: typeOf(obj(s, "typeName"), in.enumKey), Span: in.span()})
	case "CreateFunctionStmt":
		in.createRoutine(s)
	case "CreateSchemaStmt":
		in.db.Schema(str(s, "schemaname"), true).Span = in.span()
		for _, e := range list(s, "schemaElts") {
			saved := in.searchPath
			in.searchPath = []string{str(s, "schemaname")}
			in.apply(file, line, src, e)
			in.searchPath = saved
		}
	case "CreateExtensionStmt":
		// An extension's tables and types are its own: noted, not modelled.
		ext := str(s, "extname")
		if !slices.Contains(in.cat.Extensions, ext) {
			in.cat.Extensions = append(in.cat.Extensions, ext)
		}
	case "VariableSetStmt":
		in.set(s)
	case "CommentStmt":
		in.comment(s)
	case "AlterObjectSchemaStmt":
		in.setSchema(s)
	case "SelectStmt", "InsertStmt", "UpdateStmt", "DeleteStmt", "MergeStmt", "PrepareStmt", "ExplainStmt", "DeclareCursorStmt":
		in.uses(stmt)
		return ignored
	case "CopyStmt", "TruncateStmt", "CreateTrigStmt", "CreatePolicyStmt", "AlterPolicyStmt", "RefreshMatViewStmt", "LockStmt":
		in.tableStmt(s)
		return ignored
	case "DoStmt":
		return in.refuse("a DO block (static mode runs no procedural code)")
	case "RuleStmt":
		return in.refuse("CREATE RULE")
	case "CompositeTypeStmt", "CreateRangeStmt":
		return ignored // a composite type has no rows: no table, no column anchors
	default:
		if ignoredKinds[kind] {
			return ignored
		}
		return in.refuse("a " + strings.TrimSuffix(kind, "Stmt") + " statement")
	}
	if in.why != "" {
		return refused
	}
	return applied
}

// ignoredKinds change nothing the catalog models (Smaq's list).
var ignoredKinds = map[string]bool{
	"GrantStmt": true, "GrantRoleStmt": true, "AlterFunctionStmt": true,
	"TransactionStmt": true,
	"AlterOwnerStmt":  true, "CreateRoleStmt": true,
	"AlterRoleStmt": true, "DropRoleStmt": true, "AlterDefaultPrivilegesStmt": true, "CreateEventTrigStmt": true,
	"CreatePublicationStmt": true, "AlterPublicationStmt": true, "VacuumStmt": true, "ClusterStmt": true,
	"ReindexStmt": true, "NotifyStmt": true, "DiscardStmt": true,
	"AlterSeqStmt": true, "AlterDomainStmt": true, "DefineStmt": true, "CreateStatsStmt": true,
	"CallStmt": true, "CreateCastStmt": true, "CreateOpClassStmt": true, "CreateConversionStmt": true,
	"AlterExtensionStmt": true, "CreatePLangStmt": true, "SecLabelStmt": true, "AlterStatsStmt": true,
	"CheckPointStmt": true, "CreateTableSpaceStmt": true, "ListenStmt": true, "UnlistenStmt": true,
	"CreateSubscriptionStmt": true, "AlterSystemStmt": true, "VariableShowStmt": true,
	"CreateForeignServerStmt": true, "CreateFdwStmt": true, "CreateUserMappingStmt": true, "AlterTSConfigurationStmt": true,
	"AlterTSDictionaryStmt": true, "CreateOpFamilyStmt": true, "AlterOpFamilyStmt": true, "CreateAmStmt": true,
	"CreateTransformStmt": true, "AlterEventTrigStmt": true, "AlterCollationStmt": true, "AlterOperatorStmt": true,
	"AlterTypeStmt": true, "ExecuteStmt": true, "DeallocateStmt": true,
	"ClosePortalStmt": true, "FetchStmt": true, "ConstraintsSetStmt": true, "ImportForeignSchemaStmt": true,
	"AlterForeignServerStmt": true, "AlterFdwStmt": true, "AlterUserMappingStmt": true, "DropUserMappingStmt": true,
	"AlterSubscriptionStmt": true, "DropSubscriptionStmt": true, "AlterTableSpaceOptionsStmt": true,
	"AlterDatabaseStmt": true, "AlterDatabaseSetStmt": true, "AlterRoleSetStmt": true, "CreatedbStmt": true,
	"DropdbStmt": true, "DropTableSpaceStmt": true, "DropOwnedStmt": true, "ReassignOwnedStmt": true,
	"AlterObjectDependsStmt": true, "LoadStmt": true,
}

// refuse records why the statement cannot be followed.
func (in *interp) refuse(why string) outcome {
	if in.why == "" {
		in.why = why
	}
	return refused
}

func (in *interp) span() catalog.Span { return catalog.Span{File: in.file, Line: in.line} }

func (in *interp) effect(rel, kind, name string, at int) {
	if in.effects == nil {
		return
	}
	n := 0
	if at >= 0 && at < len(in.src) {
		n = nameLen(in.src, at)
	} else {
		at = -1
	}
	in.effects(Effect{Rel: rel, Kind: kind, Name: name, At: at, Len: n, From: in.from})
}

// tableName is the anchor name of schema.table.
func tableName(schema, table string) string { return quoteIdent(schema) + "." + quoteIdent(table) }

// columnName is the anchor name of schema.table.column.
func columnName(schema, table, col string) string {
	return tableName(schema, table) + "." + quoteIdent(col)
}

// qualified splits a name list into schema and name, the schema from the search path when the
// list has none.
func (in *interp) qualified(ns []string) (string, string) {
	switch len(ns) {
	case 0:
		return in.defaultSchema(), ""
	case 1:
		return in.defaultSchema(), ns[0]
	}
	return ns[len(ns)-2], ns[len(ns)-1]
}

func (in *interp) defaultSchema() string {
	if len(in.searchPath) > 0 {
		return in.searchPath[0]
	}
	return "public"
}

// schemaOf is the schema a RangeVar names or, unqualified, the first schema of the search
// path holding the relation (else the first of the path, where a new one is created).
func (in *interp) schemaOf(rv node) string {
	if s := str(rv, "schemaname"); s != "" {
		return s
	}
	name := str(rv, "relname")
	for _, p := range in.searchPath {
		if sc := in.db.Schema(p, false); sc != nil && sc.Table(name) != nil {
			return p
		}
	}
	return in.defaultSchema()
}

func (in *interp) schemaFor(rv node, create bool) *catalog.Schema {
	return in.db.Schema(in.schemaOf(rv), create)
}

// existing is the table a RangeVar names; when there is none it is a problem, or, lenient,
// a placeholder (one file read alone).
func (in *interp) existing(rv node, missingOK bool) (*catalog.Schema, *catalog.Table) {
	schema := in.schemaOf(rv)
	sc := in.db.Schema(schema, in.lenient)
	var t *catalog.Table
	if sc != nil {
		t = sc.Table(str(rv, "relname"))
	}
	if t != nil {
		return sc, t
	}
	if in.lenient {
		t = &catalog.Table{Name: str(rv, "relname"), Kind: catalog.KindTable}
		sc.Tables = append(sc.Tables, t)
		return sc, t
	}
	if !missingOK {
		in.refuse("table " + schema + "." + str(rv, "relname") + ", which no earlier statement creates")
	}
	return nil, nil
}

// isSequence reports whether a RangeVar names a sequence the catalog knows (and no table).
func (in *interp) isSequence(rv node) bool {
	sc := in.db.Schema(in.schemaOf(rv), false)
	if sc == nil || sc.Table(str(rv, "relname")) != nil {
		return false
	}
	return slices.ContainsFunc(sc.Sequences, func(q *catalog.Sequence) bool { return q.Name == str(rv, "relname") })
}

// enumKey is "schema.name" of an enum the catalog knows, or "".
func (in *interp) enumKey(schema, name string) string {
	paths := in.searchPath
	if schema != "" {
		paths = []string{schema}
	}
	for _, p := range paths {
		if sc := in.db.Schema(p, false); sc != nil && sc.Enum(name) != nil {
			return p + "." + name
		}
	}
	return ""
}

func (in *interp) createTable(s node, kind string) {
	rv := obj(s, "relation")
	schema := in.schemaOf(rv)
	if str(rv, "schemaname") == "" {
		schema = in.defaultSchema()
	}
	sc := in.db.Schema(schema, true)
	name := str(rv, "relname")
	if old := sc.Table(name); old != nil {
		if boolean(s, "if_not_exists") {
			return
		}
		if !in.lenient {
			in.refuse("CREATE TABLE " + schema + "." + name + ": it exists already")
			return
		}
		sc.DropTable(name)
	}
	t := &catalog.Table{Name: name, Kind: kind, Span: in.span()}
	if obj(s, "partspec") != nil {
		t.Kind = catalog.KindPartitioned
		t.Partition = "by " + partStrategy(str(obj(s, "partspec"), "strategy"))
	}
	in.effect(graph.RelDefines, graph.AnchorTable, tableName(schema, name), loc(rv))
	// Columns inherited first, as PostgreSQL orders them.
	for _, p := range list(s, "inhRelations") {
		prv := inner(p, "RangeVar")
		psc, parent := in.existing(prv, false)
		if parent == nil {
			continue
		}
		if obj(s, "partbound") != nil {
			t.Partition = "of " + psc.Name + "." + parent.Name
		}
		for _, c := range parent.Columns {
			if t.Column(c.Name) != nil {
				continue // two parents with one column: merged
			}
			cc := *c
			cc.Span = in.span()
			t.Columns = append(t.Columns, &cc)
			in.effect(graph.RelDefines, graph.AnchorColumn, columnName(schema, name, c.Name), -1)
		}
	}
	sc.Tables = append(sc.Tables, t)
	for _, e := range list(s, "tableElts") {
		switch k, b := unwrap(e); k {
		case "ColumnDef":
			if c := t.Column(str(b, "colname")); c != nil {
				in.columnConstraints(sc, t, c, b) // a partition's or child's WITH OPTIONS
				continue
			}
			in.addColumn(sc, t, b)
		case "Constraint":
			in.tableConstraint(sc, t, b)
		case "TableLikeClause":
			_, like := in.existing(obj(b, "relation"), false)
			if like != nil {
				opts := num(b, "options") // CREATE_TABLE_LIKE_* bits
				for _, c := range like.Columns {
					cc := *c
					cc.Span = in.span()
					if opts&(1<<3) == 0 {
						cc.Default = ""
					}
					if opts&(1<<4) == 0 && (strings.HasPrefix(cc.Generated, "stored") || strings.HasPrefix(cc.Generated, "virtual")) ||
						opts&(1<<5) == 0 && strings.HasPrefix(cc.Generated, "identity") {
						cc.Generated = ""
					}
					if opts&1 == 0 {
						cc.Comment = ""
					}
					t.Columns = append(t.Columns, &cc)
					in.effect(graph.RelDefines, graph.AnchorColumn, columnName(schema, name, c.Name), -1)
				}
			}
		}
	}
}

func partStrategy(s string) string {
	switch s {
	case "PARTITION_STRATEGY_RANGE", "r":
		return "range"
	case "PARTITION_STRATEGY_LIST", "l":
		return "list"
	case "PARTITION_STRATEGY_HASH", "h":
		return "hash"
	}
	return strings.ToLower(strings.TrimPrefix(s, "PARTITION_STRATEGY_"))
}

// addColumn adds a ColumnDef to t.
func (in *interp) addColumn(sc *catalog.Schema, t *catalog.Table, cd node) *catalog.Column {
	tn := obj(cd, "typeName")
	c := &catalog.Column{Name: str(cd, "colname"), Nullable: true, Span: in.span()}
	ns := names(list(tn, "names"))
	if len(ns) == 1 && serials[ns[0]] != "" {
		b := builtin[serials[ns[0]]]
		c.Type = catalog.Type{Engine: b[0], Neutral: b[1]}
		seq := t.Name + "_" + c.Name + "_seq"
		c.Default = "nextval('" + seq + "'::regclass)"
		c.Nullable = false
		sc.Sequences = append(sc.Sequences, &catalog.Sequence{Name: seq, Span: in.span()})
	} else {
		c.Type = typeOf(tn, in.enumKey)
	}
	t.Columns = append(t.Columns, c)
	in.effect(graph.RelDefines, graph.AnchorColumn, columnName(sc.Name, t.Name, c.Name), loc(cd))
	in.columnConstraints(sc, t, c, cd)
	return c
}

// columnConstraints applies a ColumnDef's constraints (NOT NULL, DEFAULT, keys, …) to c.
func (in *interp) columnConstraints(sc *catalog.Schema, t *catalog.Table, c *catalog.Column, cd node) {
	for _, k := range list(cd, "constraints") {
		con := inner(k, "Constraint")
		switch str(con, "contype") {
		case "CONSTR_NOTNULL":
			c.Nullable = false
		case "CONSTR_NULL":
			c.Nullable = true
		case "CONSTR_DEFAULT":
			c.Default = in.expr(obj(con, "raw_expr"))
			in.tableExpr(sc.Name, t.Name, con["raw_expr"])
		case "CONSTR_IDENTITY":
			c.Generated = identity(str(con, "generated_when"))
			c.Nullable = false
		case "CONSTR_GENERATED":
			c.Generated = "stored"
			if str(con, "generated_kind") == "v" {
				c.Generated = "virtual"
			}
			c.Generated += " " + in.expr(obj(con, "raw_expr"))
			in.tableExpr(sc.Name, t.Name, con["raw_expr"])
		case "CONSTR_PRIMARY":
			c.Nullable = false
			t.PrimaryKey = &catalog.Key{Name: orName(str(con, "conname"), t.Name+"_pkey"), Columns: []string{c.Name}}
			in.symbol(graph.RelDefines, keyFact(sc.Name, t.Name, "primary key", t.PrimaryKey.Name, t.PrimaryKey.Columns), conAt(con))
		case "CONSTR_UNIQUE":
			k := catalog.Key{Name: orName(str(con, "conname"), t.Name+"_"+c.Name+"_key"), Columns: []string{c.Name}}
			t.Uniques = append(t.Uniques, k)
			in.symbol(graph.RelDefines, keyFact(sc.Name, t.Name, "unique key", k.Name, k.Columns), conAt(con))
		case "CONSTR_FOREIGN":
			in.foreignKey(sc, t, con, []string{c.Name})
		case "CONSTR_CHECK":
			t.Checks = append(t.Checks, catalog.Check{Name: orName(str(con, "conname"), t.Name+"_"+c.Name+"_check"), Expr: in.expr(obj(con, "raw_expr"))})
			in.tableExpr(sc.Name, t.Name, con["raw_expr"])
		}
	}
}

func identity(when string) string {
	if when == "a" {
		return "identity always"
	}
	return "identity by default"
}

// orName is name, or PostgreSQL's choice for an unnamed constraint (cut to 63 bytes).
func orName(name, chosen string) string {
	if name != "" {
		return name
	}
	if len(chosen) > 63 {
		chosen = chosen[:63]
	}
	return chosen
}

// tableConstraint applies a table constraint (PRIMARY KEY (…), FOREIGN KEY, …).
func (in *interp) tableConstraint(sc *catalog.Schema, t *catalog.Table, con node) {
	keys := names(list(con, "keys"))
	switch str(con, "contype") {
	case "CONSTR_PRIMARY":
		t.PrimaryKey = &catalog.Key{Name: orName(str(con, "conname"), t.Name+"_pkey"), Columns: keys}
		for _, k := range keys {
			if c := t.Column(k); c != nil {
				c.Nullable = false
			}
		}
		in.symbol(graph.RelDefines, keyFact(sc.Name, t.Name, "primary key", t.PrimaryKey.Name, keys), conAt(con))
	case "CONSTR_UNIQUE":
		k := catalog.Key{Name: orName(str(con, "conname"), t.Name+"_"+strings.Join(keys, "_")+"_key"), Columns: keys}
		t.Uniques = append(t.Uniques, k)
		in.symbol(graph.RelDefines, keyFact(sc.Name, t.Name, "unique key", k.Name, keys), conAt(con))
	case "CONSTR_FOREIGN":
		in.foreignKey(sc, t, con, names(list(con, "fk_attrs")))
	case "CONSTR_CHECK":
		t.Checks = append(t.Checks, catalog.Check{Name: orName(str(con, "conname"), t.Name+"_check"), Expr: in.expr(obj(con, "raw_expr"))})
		in.tableExpr(sc.Name, t.Name, con["raw_expr"])
	case "CONSTR_EXCLUSION":
		t.Checks = append(t.Checks, catalog.Check{Name: orName(str(con, "conname"), t.Name+"_excl"), Expr: "exclude"})
	case "CONSTR_NOTNULL":
		for _, k := range keys {
			if c := t.Column(k); c != nil {
				c.Nullable = false
			}
		}
	}
}

func (in *interp) foreignKey(sc *catalog.Schema, t *catalog.Table, con node, fkCols []string) {
	pk := obj(con, "pktable")
	tschema := in.schemaOf(pk)
	target := str(pk, "relname")
	tcols := names(list(con, "pk_attrs"))
	if len(tcols) == 0 {
		// REFERENCES t: the target's primary key.
		if tsc := in.db.Schema(tschema, false); tsc != nil {
			if tt := tsc.Table(target); tt != nil && tt.PrimaryKey != nil {
				tcols = slices.Clone(tt.PrimaryKey.Columns)
			}
		}
	}
	name := orName(str(con, "conname"), t.Name+"_"+strings.Join(fkCols, "_")+"_fkey")
	fk := catalog.ForeignKey{Name: name, Columns: fkCols, TargetSchema: tschema, Target: target,
		TargetColumns: tcols, OnDelete: fkAction(str(con, "fk_del_action")), OnUpdate: fkAction(str(con, "fk_upd_action"))}
	t.ForeignKeys = append(t.ForeignKeys, fk)
	sig := "FOREIGN KEY " + cols(fkCols) + " REFERENCES " + strings.TrimPrefix(tableName(tschema, target), "public.")
	if len(tcols) > 0 {
		sig += " " + cols(tcols)
	}
	if fk.OnDelete != "" {
		sig += " ON DELETE " + strings.ToUpper(fk.OnDelete)
	}
	if fk.OnUpdate != "" {
		sig += " ON UPDATE " + strings.ToUpper(fk.OnUpdate)
	}
	sym := keySymbol(sc.Name, t.Name, name)
	in.symbol(graph.RelDefines, SymFact{ID: sym, Name: name, Kind: graph.KindConstant, Subkind: "foreign key", Signature: sig}, conAt(con))
	// The key's uses of what it references: an edge from the key to the table and each column.
	in.from = sym
	in.effect(graph.RelUses, graph.AnchorTable, tableName(tschema, target), loc(pk))
	for _, c := range tcols {
		in.effect(graph.RelUses, graph.AnchorColumn, columnName(tschema, target, c), -1)
	}
	in.from = ""
}

// conAt is where a constraint's name is written (its CONSTRAINT name, else the keyword): -1 when
// the tree does not say.
func conAt(con node) int {
	at := loc(con)
	if at < 0 || str(con, "conname") == "" {
		return at
	}
	return at + len("CONSTRAINT ")
}

func fkAction(a string) string {
	switch a {
	case "c":
		return "cascade"
	case "n":
		return "set null"
	case "d":
		return "set default"
	case "r":
		return "restrict"
	}
	return ""
}

// expr is an expression node's text as written in the statement.
func (in *interp) expr(e node) string {
	if e == nil {
		return ""
	}
	return exprText(in.src, minLoc(e))
}

func (in *interp) alterTable(s node) {
	switch str(s, "objtype") {
	case "OBJECT_TABLE", "OBJECT_FOREIGN_TABLE", "OBJECT_VIEW", "OBJECT_MATVIEW":
	default:
		return // ALTER INDEX, ALTER SEQUENCE …: nothing modelled changes
	}
	rv := obj(s, "relation")
	if in.isSequence(rv) {
		return // pg_dump's ALTER TABLE <sequence> OWNER TO …: nothing modelled changes
	}
	sc, t := in.existing(rv, boolean(s, "missing_ok"))
	if t == nil {
		return
	}
	in.effect(RelAlters, graph.AnchorTable, tableName(sc.Name, t.Name), loc(rv))
	for _, v := range list(s, "cmds") {
		cmd := inner(v, "AlterTableCmd")
		col := str(cmd, "name")
		def := obj(cmd, "def")
		need := func() *catalog.Column {
			c := t.Column(col)
			if c == nil {
				if in.lenient {
					c = &catalog.Column{Name: col, Nullable: true, Type: catalog.Type{Engine: "?", Neutral: "other"}}
					t.Columns = append(t.Columns, c)
				} else if !boolean(cmd, "missing_ok") {
					in.refuse("column " + t.Name + "." + col + ", which no earlier statement creates")
				}
			}
			return c
		}
		switch str(cmd, "subtype") {
		case "AT_AddColumn":
			cd := inner(def, "ColumnDef")
			if t.Column(str(cd, "colname")) != nil {
				if boolean(cmd, "missing_ok") || in.lenient {
					continue
				}
				in.refuse("ADD COLUMN " + str(cd, "colname") + ": the column exists already")
				continue
			}
			in.addColumn(sc, t, cd)
		case "AT_DropColumn":
			if !t.DropColumn(col) && !boolean(cmd, "missing_ok") && !in.lenient {
				in.refuse("DROP COLUMN " + t.Name + "." + col + ", which no earlier statement creates")
			}
			in.effect(graph.RelDrops, graph.AnchorColumn, columnName(sc.Name, t.Name, col), -1)
		case "AT_AlterColumnType":
			if c := need(); c != nil {
				c.Type = typeOf(obj(inner(def, "ColumnDef"), "typeName"), in.enumKey)
				in.effect(RelAlters, graph.AnchorColumn, columnName(sc.Name, t.Name, col), -1)
			}
		case "AT_SetNotNull":
			if c := need(); c != nil {
				c.Nullable = false
				in.effect(RelAlters, graph.AnchorColumn, columnName(sc.Name, t.Name, col), -1)
			}
		case "AT_DropNotNull":
			if c := need(); c != nil {
				c.Nullable = true
				in.effect(RelAlters, graph.AnchorColumn, columnName(sc.Name, t.Name, col), -1)
			}
		case "AT_ColumnDefault":
			if c := need(); c != nil {
				c.Default = ""
				if def != nil {
					c.Default = in.expr(def)
				}
				in.effect(RelAlters, graph.AnchorColumn, columnName(sc.Name, t.Name, col), -1)
			}
		case "AT_AddIdentity", "AT_SetIdentity":
			if c := need(); c != nil {
				if con := inner(def, "Constraint"); con != nil {
					c.Generated = identity(str(con, "generated_when"))
				}
				c.Nullable = false
			}
		case "AT_DropIdentity":
			if c := need(); c != nil {
				c.Generated = ""
			}
		case "AT_DropExpression":
			if c := need(); c != nil {
				c.Generated = ""
			}
		case "AT_AddConstraint":
			in.tableConstraint(sc, t, inner(def, "Constraint"))
		case "AT_DropConstraint":
			kind, _ := t.ConstraintKind(col)
			if !t.DropConstraint(col) && !boolean(cmd, "missing_ok") && !in.lenient {
				in.refuse("DROP CONSTRAINT " + col + " on " + t.Name + ", which no earlier statement creates")
			}
			if kind != "check" { // a check is no symbol; one of unknown kind (made in another file) may be a key
				in.symbol(graph.RelDrops, SymFact{ID: keySymbol(sc.Name, t.Name, col)}, -1)
			}
		case "AT_AttachPartition":
			pc := inner(def, "PartitionCmd")
			if _, part := in.existing(obj(pc, "name"), false); part != nil {
				part.Partition = "of " + sc.Name + "." + t.Name
			}
		case "AT_DetachPartition":
			if _, part := in.existing(obj(inner(def, "PartitionCmd"), "name"), true); part != nil {
				part.Partition = ""
			}
		}
	}
}

func (in *interp) rename(s node) {
	rv := obj(s, "relation")
	newName := str(s, "newname")
	switch str(s, "renameType") {
	case "OBJECT_TABLE", "OBJECT_VIEW", "OBJECT_MATVIEW", "OBJECT_FOREIGN_TABLE":
		sc, t := in.existing(rv, boolean(s, "missing_ok"))
		if t == nil {
			return
		}
		in.effect(graph.RelDrops, graph.AnchorTable, tableName(sc.Name, t.Name), loc(rv))
		for _, c := range t.Columns {
			in.effect(graph.RelDrops, graph.AnchorColumn, columnName(sc.Name, t.Name, c.Name), -1)
			in.effect(graph.RelDefines, graph.AnchorColumn, columnName(sc.Name, newName, c.Name), -1)
		}
		in.effect(graph.RelDefines, graph.AnchorTable, tableName(sc.Name, newName), -1)
		in.retarget(sc.Name, t.Name, sc.Name, newName)
		t.Name = newName
	case "OBJECT_COLUMN":
		sc, t := in.existing(rv, boolean(s, "missing_ok"))
		if t == nil {
			return
		}
		from := str(s, "subname")
		in.effect(RelAlters, graph.AnchorTable, tableName(sc.Name, t.Name), loc(rv))
		if !t.RenameColumn(from, newName) {
			if !in.lenient {
				in.refuse("RENAME COLUMN " + t.Name + "." + from + ", which no earlier statement creates")
				return
			}
			t.Columns = append(t.Columns, &catalog.Column{Name: newName, Nullable: true, Type: catalog.Type{Engine: "?", Neutral: "other"}})
		}
		in.effect(graph.RelDrops, graph.AnchorColumn, columnName(sc.Name, t.Name, from), -1)
		in.effect(graph.RelDefines, graph.AnchorColumn, columnName(sc.Name, t.Name, newName), -1)
		in.eachForeignKey(func(fk *catalog.ForeignKey) {
			if fk.TargetSchema == sc.Name && fk.Target == t.Name {
				for i, c := range fk.TargetColumns {
					if c == from {
						fk.TargetColumns[i] = newName
					}
				}
			}
		})
	case "OBJECT_TABCONSTRAINT":
		if sc, t := in.existing(rv, boolean(s, "missing_ok")); t != nil {
			from := str(s, "subname")
			sub, sig := t.ConstraintKind(from)
			in.renameConstraint(t, from, newName)
			if sub != "check" { // a check is no symbol
				in.symbol(graph.RelDrops, SymFact{ID: keySymbol(sc.Name, t.Name, from)}, -1)
				in.symbol(graph.RelDefines, SymFact{ID: keySymbol(sc.Name, t.Name, newName), Name: newName, Kind: graph.KindConstant,
					Subkind: orName(sub, "constraint"), Signature: sig}, -1)
			}
		}
	case "OBJECT_INDEX":
		from := str(rv, "relname")
		sub, sig := "index", ""
		for _, sc := range in.db.Schemas {
			for _, t := range sc.Tables {
				for i := range t.Indexes {
					if t.Indexes[i].Name == from {
						t.Indexes[i].Name = newName
						if t.Indexes[i].Unique {
							sub = "unique index"
						}
						sig = indexSignature(t, t.Indexes[i])
					}
				}
				in.renameConstraint(t, from, newName)
			}
		}
		schema := in.schemaOf(rv)
		in.symbol(graph.RelDrops, SymFact{ID: indexSymbol(schema, from)}, loc(rv))
		in.symbol(graph.RelDefines, SymFact{ID: indexSymbol(schema, newName), Name: newName, Kind: graph.KindConstant, Subkind: sub, Signature: sig}, -1)
	case "OBJECT_SCHEMA":
		if sc := in.db.Schema(str(s, "subname"), false); sc != nil {
			sc.Name = newName
		}
	case "OBJECT_TYPE":
		ns := names(list(inner(obj(s, "object"), "List"), "items"))
		schema, name := in.qualified(ns)
		var values []string
		if sc := in.db.Schema(schema, false); sc != nil {
			if e := sc.Enum(name); e != nil {
				e.Name = newName
				values = e.Values
			}
		}
		in.symbol(graph.RelDrops, SymFact{ID: enumSymbol(schema, name)}, -1)
		in.enumSymbols(schema, newName, values)
	}
}

func (in *interp) renameConstraint(t *catalog.Table, from, to string) {
	if t.PrimaryKey != nil && t.PrimaryKey.Name == from {
		t.PrimaryKey.Name = to
	}
	for i := range t.Uniques {
		if t.Uniques[i].Name == from {
			t.Uniques[i].Name = to
		}
	}
	for i := range t.ForeignKeys {
		if t.ForeignKeys[i].Name == from {
			t.ForeignKeys[i].Name = to
		}
	}
	for i := range t.Checks {
		if t.Checks[i].Name == from {
			t.Checks[i].Name = to
		}
	}
}

func (in *interp) drop(s node) {
	missingOK := boolean(s, "missing_ok")
	for _, o := range list(s, "objects") {
		var ns []string
		if l := inner(o, "List"); l != nil {
			ns = names(list(l, "items"))
		} else if tn := inner(o, "TypeName"); tn != nil {
			ns = names(list(tn, "names"))
		} else if sv := inner(o, "String"); sv != nil {
			ns = []string{str(sv, "sval")}
		}
		if len(ns) == 0 {
			continue
		}
		nsAt := minLoc(o)
		switch str(s, "removeType") {
		case "OBJECT_TABLE", "OBJECT_VIEW", "OBJECT_MATVIEW", "OBJECT_FOREIGN_TABLE":
			rv := node{"relname": ns[len(ns)-1]}
			if len(ns) > 1 {
				rv["schemaname"] = ns[len(ns)-2]
			}
			sc, t := in.existing(rv, missingOK || in.lenient)
			schema := in.schemaOf(rv)
			if t != nil {
				for _, c := range t.Columns {
					in.effect(graph.RelDrops, graph.AnchorColumn, columnName(sc.Name, t.Name, c.Name), -1)
				}
				for _, k := range t.ConstraintNames() {
					in.symbol(graph.RelDrops, SymFact{ID: keySymbol(sc.Name, t.Name, k)}, -1)
				}
				for _, x := range t.Indexes {
					in.symbol(graph.RelDrops, SymFact{ID: indexSymbol(sc.Name, x.Name)}, -1)
				}
				sc.DropTable(t.Name)
			}
			in.effect(graph.RelDrops, graph.AnchorTable, tableName(schema, ns[len(ns)-1]), -1)
		case "OBJECT_INDEX":
			name := ns[len(ns)-1]
			for _, sc := range in.db.Schemas {
				for _, t := range sc.Tables {
					t.Indexes = slices.DeleteFunc(t.Indexes, func(x catalog.Index) bool { return x.Name == name })
				}
			}
			schema, _ := in.qualified(ns)
			in.symbol(graph.RelDrops, SymFact{ID: indexSymbol(schema, name)}, nsAt)
		case "OBJECT_TYPE":
			schema, name := in.qualified(ns)
			if sc := in.db.Schema(schema, false); sc != nil {
				if e := sc.Enum(name); e != nil {
					for _, v := range e.Values {
						in.symbol(graph.RelDrops, SymFact{ID: enumValueSymbol(schema, name, v)}, -1)
					}
				}
				sc.Enums = slices.DeleteFunc(sc.Enums, func(e *catalog.Enum) bool { return e.Name == name })
			}
			in.symbol(graph.RelDrops, SymFact{ID: enumSymbol(schema, name)}, nsAt)
		case "OBJECT_SEQUENCE":
			schema, name := in.qualified(ns)
			if sc := in.db.Schema(schema, false); sc != nil {
				sc.Sequences = slices.DeleteFunc(sc.Sequences, func(q *catalog.Sequence) bool { return q.Name == name })
			}
		case "OBJECT_DOMAIN":
			schema, name := in.qualified(ns)
			if sc := in.db.Schema(schema, false); sc != nil {
				sc.Domains = slices.DeleteFunc(sc.Domains, func(q *catalog.Domain) bool { return q.Name == name })
			}
		case "OBJECT_SCHEMA":
			in.db.Schemas = slices.DeleteFunc(in.db.Schemas, func(q *catalog.Schema) bool { return q.Name == ns[0] })
		case "OBJECT_FUNCTION", "OBJECT_PROCEDURE", "OBJECT_ROUTINE":
			schema, name := in.qualified(ns)
			if sc := in.db.Schema(schema, false); sc != nil {
				sc.Routines = slices.DeleteFunc(sc.Routines, func(q *catalog.Routine) bool { return q.Name == name })
			}
		}
	}
}

func (in *interp) createIndex(s node) {
	rv := obj(s, "relation")
	sc, t := in.existing(rv, false)
	if t == nil {
		return
	}
	in.effect(RelAlters, graph.AnchorTable, tableName(sc.Name, t.Name), loc(rv))
	x := catalog.Index{Name: str(s, "idxname"), Unique: boolean(s, "unique"), Method: str(s, "accessMethod")}
	for _, p := range list(s, "indexParams") {
		e := inner(p, "IndexElem")
		if n := str(e, "name"); n != "" {
			x.Columns = append(x.Columns, n)
			in.effect(graph.RelUses, graph.AnchorColumn, columnName(sc.Name, t.Name, n), -1)
		} else {
			x.Columns = append(x.Columns, in.expr(obj(e, "expr")))
			in.tableExpr(sc.Name, t.Name, e["expr"])
		}
	}
	if x.Name == "" {
		x.Name = orName("", t.Name+"_"+strings.Join(x.Columns, "_")+"_idx")
	}
	if w := obj(s, "whereClause"); w != nil {
		in.tableExpr(sc.Name, t.Name, w)
		x.Where = strings.TrimSpace(in.src[max(minLoc(w), 0):])
	}
	if boolean(s, "if_not_exists") && slices.ContainsFunc(t.Indexes, func(o catalog.Index) bool { return o.Name == x.Name }) {
		return
	}
	t.Indexes = append(t.Indexes, x)
	sub := "index"
	if x.Unique {
		sub = "unique index"
	}
	at := -1
	if n := str(s, "idxname"); n != "" {
		at = strings.Index(in.src, n) // written before ON; a quoted or upper-case name is not found
	}
	in.symbol(graph.RelDefines, SymFact{ID: indexSymbol(sc.Name, x.Name), Name: x.Name, Kind: graph.KindConstant, Subkind: sub,
		Signature: indexSignature(t, x)}, at)
}

// indexSignature is "[UNIQUE ]INDEX ON <table> (<columns>)[ USING <method>]".
func indexSignature(t *catalog.Table, x catalog.Index) string {
	sig := "INDEX ON " + quoteIdent(t.Name) + " (" + strings.Join(x.Columns, ", ") + ")"
	if x.Unique {
		sig = "UNIQUE " + sig
	}
	if x.Method != "" && x.Method != "btree" {
		sig += " USING " + x.Method
	}
	return sig
}

func (in *interp) createView(s node) {
	rv := obj(s, "view")
	q := obj(s, "query")
	in.relationFromQuery(rv, q, names(list(s, "aliases")), catalog.KindView, boolean(s, "replace"))
	in.uses(q)
}

func (in *interp) createTableAs(s node) {
	into := obj(s, "into")
	kind := catalog.KindTable
	if str(s, "objtype") == "OBJECT_MATVIEW" {
		kind = catalog.KindMaterialized
	}
	if boolean(s, "if_not_exists") {
		if sc := in.schemaFor(obj(into, "rel"), false); sc != nil && sc.Table(str(obj(into, "rel"), "relname")) != nil {
			return
		}
	}
	in.relationFromQuery(obj(into, "rel"), obj(s, "query"), names(list(into, "colNames")), kind, false)
	in.uses(s["query"])
}

// relationFromQuery creates a view (or a table from a query): its columns are the aliases,
// else the select list's names, else, for t.* or *, the columns of the one table it reads.
func (in *interp) relationFromQuery(rv, q node, aliases []string, kind string, replace bool) {
	schema := str(rv, "schemaname")
	if schema == "" {
		schema = in.defaultSchema()
	}
	sc := in.db.Schema(schema, true)
	name := str(rv, "relname")
	if sc.Table(name) != nil {
		if !replace && !in.lenient {
			in.refuse(strings.ToUpper(kind) + " " + schema + "." + name + ": it exists already")
			return
		}
		sc.DropTable(name)
	}
	t := &catalog.Table{Name: name, Kind: kind, Span: in.span()}
	if start := minLoc(q); start >= 0 && start < len(in.src) {
		t.View = strings.TrimSpace(in.src[start:])
	}
	in.effect(graph.RelDefines, graph.AnchorTable, tableName(schema, name), loc(rv))
	cols, complete := in.selectColumns(q)
	for i, a := range aliases {
		if i < len(cols) {
			cols[i].name = a
		} else {
			cols = append(cols, outCol{a, unknownType})
		}
	}
	if !complete && len(aliases) == 0 {
		in.refuse("the columns of " + kind + " " + schema + "." + name + " (a select list it cannot expand)")
	}
	for _, c := range cols {
		t.Columns = append(t.Columns, &catalog.Column{Name: c.name, Nullable: true, Type: c.typ, Span: in.span()})
		in.effect(graph.RelDefines, graph.AnchorColumn, columnName(schema, name, c.name), -1)
	}
	sc.Tables = append(sc.Tables, t)
}

// outCol is one output column of a query: its name and, when it is a plain column of a
// table the query reads (or a cast), its type.
type outCol struct {
	name string
	typ  catalog.Type
}

var unknownType = catalog.Type{Engine: "?", Neutral: "other"}

// fromTable is a table a FROM list reads, with the name it goes by there.
type fromTable struct {
	alias string
	t     *catalog.Table
}

// merged are the columns a JOIN … USING or NATURAL JOIN outputs once.
type merged = map[string]bool

// fromTables are the tables of a FROM list (joins walked); ok is false when an item is not a
// table the catalog knows (a subquery, a function, an unknown table).
func (in *interp) fromTables(items []any) (out []fromTable, merged merged, ok bool) {
	ok = true
	merged = map[string]bool{}
	var walk func(v any)
	walk = func(v any) {
		switch k, b := unwrap(v); k {
		case "RangeVar":
			sc := in.db.Schema(in.schemaOf(b), false)
			var t *catalog.Table
			if sc != nil {
				t = sc.Table(str(b, "relname"))
			}
			if t == nil {
				ok = false
				return
			}
			alias := str(obj(b, "alias"), "aliasname")
			if alias == "" {
				alias = t.Name
			}
			out = append(out, fromTable{alias, t})
		case "JoinExpr":
			walk(b["larg"])
			walk(b["rarg"])
			for _, n := range names(list(b, "usingClause")) {
				merged[n] = true
			}
			if boolean(b, "isNatural") && len(out) >= 2 {
				for _, c := range out[len(out)-1].t.Columns {
					if out[len(out)-2].t.Column(c.Name) != nil {
						merged[c.Name] = true
					}
				}
			}
		default:
			ok = false
		}
	}
	for _, it := range items {
		walk(it)
	}
	return out, merged, ok
}

// column finds a column a query names (qualified by a table's alias or not) in its FROM tables.
func column(from []fromTable, qual, name string) *catalog.Column {
	var hit *catalog.Column
	for _, f := range from {
		if qual != "" && qual != f.alias && qual != f.t.Name {
			continue
		}
		if c := f.t.Column(name); c != nil {
			if hit != nil && qual == "" {
				return nil // ambiguous
			}
			hit = c
		}
	}
	return hit
}

// selectColumns are a SELECT's output columns, and whether every one is known.
func (in *interp) selectColumns(q node) ([]outCol, bool) {
	sel := inner(q, "SelectStmt")
	if sel == nil {
		return nil, false
	}
	if larg := obj(sel, "larg"); larg != nil { // UNION: the left side names the columns
		return in.selectColumns(node{"SelectStmt": larg})
	}
	from, shared, fromOK := in.fromTables(list(sel, "fromClause"))
	once := map[string]bool{}
	var out []outCol
	complete := true
	for _, v := range list(sel, "targetList") {
		rt := inner(v, "ResTarget")
		col := outCol{name: str(rt, "name"), typ: unknownType}
		val := obj(rt, "val")
		if tc := inner(val, "TypeCast"); tc != nil {
			col.typ = typeOf(obj(tc, "typeName"), in.enumKey)
			val = obj(tc, "arg")
		}
		switch k, b := unwrap(val); k {
		case "ColumnRef":
			fields := list(b, "fields")
			last := fields[len(fields)-1]
			qual := ""
			if len(fields) > 1 {
				qual = str(inner(fields[len(fields)-2], "String"), "sval")
			}
			if inner(last, "A_Star") != nil {
				if !fromOK {
					complete = false
					continue
				}
				for _, f := range from {
					if qual == "" || qual == f.alias || qual == f.t.Name {
						for _, c := range f.t.Columns {
							if qual == "" && shared[c.Name] {
								if once[c.Name] {
									continue
								}
								once[c.Name] = true
							}
							out = append(out, outCol{c.Name, c.Type})
						}
					}
				}
				continue
			}
			n := str(inner(last, "String"), "sval")
			if col.name == "" {
				col.name = n
			}
			if c := column(from, qual, n); c != nil && col.typ == unknownType {
				col.typ = c.Type
			}
		case "FuncCall":
			if col.name == "" {
				fn := names(list(b, "funcname"))
				col.name = fn[len(fn)-1]
			}
		}
		if col.name == "" {
			col.name = "?column?"
		}
		out = append(out, col)
	}
	return out, complete
}

func (in *interp) createEnum(s node) {
	schema, name := in.qualified(names(list(s, "typeName")))
	sc := in.db.Schema(schema, true)
	if sc.Enum(name) != nil {
		if !in.lenient {
			in.refuse("CREATE TYPE " + schema + "." + name + ": it exists already")
		}
		return
	}
	e := &catalog.Enum{Name: name, Values: names(list(s, "vals")), Span: in.span()}
	sc.Enums = append(sc.Enums, e)
	in.enumSymbols(schema, name, e.Values)
}

// enumSymbols defines enum schema.name and its values.
func (in *interp) enumSymbols(schema, name string, values []string) {
	q := make([]string, len(values))
	for i, v := range values {
		q[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	id := enumSymbol(schema, name)
	in.symbol(graph.RelDefines, SymFact{ID: id, Name: name, Kind: graph.KindEnum, Subkind: "enum",
		Signature: "ENUM (" + strings.Join(q, ", ") + ")"}, -1)
	for i, v := range values {
		in.symbol(graph.RelDefines, SymFact{ID: enumValueSymbol(schema, name, v), Name: v, Parent: id, Kind: graph.KindConstant,
			Subkind: "enum value", Signature: q[i]}, -1)
	}
}

func (in *interp) alterEnum(s node) {
	schema, name := in.qualified(names(list(s, "typeName")))
	sc := in.db.Schema(schema, in.lenient)
	var e *catalog.Enum
	if sc != nil {
		e = sc.Enum(name)
	}
	if e == nil {
		if !in.lenient {
			in.refuse("ALTER TYPE " + schema + "." + name + ", which no earlier statement creates")
			return
		}
		e = &catalog.Enum{Name: name}
		sc.Enums = append(sc.Enums, e)
	}
	enumID := enumSymbol(schema, name)
	value := func(v string) SymFact {
		return SymFact{ID: enumValueSymbol(schema, name, v), Name: v, Parent: enumID, Kind: graph.KindConstant, Subkind: "enum value",
			Signature: "'" + strings.ReplaceAll(v, "'", "''") + "'"}
	}
	if old := str(s, "oldVal"); old != "" {
		for i, v := range e.Values {
			if v == old {
				e.Values[i] = str(s, "newVal")
			}
		}
		in.symbol(graph.RelDrops, SymFact{ID: enumValueSymbol(schema, name, old)}, -1)
		in.symbol(graph.RelDefines, value(str(s, "newVal")), -1)
		return
	}
	v := str(s, "newVal")
	if slices.Contains(e.Values, v) {
		return
	}
	in.symbol(graph.RelDefines, value(v), -1)
	at := len(e.Values)
	if nb := str(s, "newValNeighbor"); nb != "" {
		if i := slices.Index(e.Values, nb); i >= 0 {
			at = i
			if boolean(s, "newValIsAfter") {
				at = i + 1
			}
		}
	}
	e.Values = slices.Insert(e.Values, at, v)
}

func (in *interp) createRoutine(s node) {
	schema, name := in.qualified(names(list(s, "funcname")))
	var args []string
	for _, p := range list(s, "parameters") {
		fp := inner(p, "FunctionParameter")
		if m := str(fp, "mode"); m == "FUNC_PARAM_OUT" || m == "FUNC_PARAM_TABLE" {
			continue
		}
		args = append(args, typeOf(obj(fp, "argType"), in.enumKey).Engine)
	}
	sig := name + "(" + strings.Join(args, ", ") + ")"
	if rt := obj(s, "returnType"); rt != nil {
		sig += " returns " + typeOf(rt, in.enumKey).Engine
	}
	sc := in.db.Schema(schema, true)
	sc.Routines = slices.DeleteFunc(sc.Routines, func(r *catalog.Routine) bool { return r.Signature == sig })
	sc.Routines = append(sc.Routines, &catalog.Routine{Name: name, Signature: sig, Span: in.span()})
}

// set follows SET [LOCAL] search_path; other settings change nothing modelled.
func (in *interp) set(s node) {
	if str(s, "name") != "search_path" {
		return
	}
	var path []string
	if str(s, "kind") == "VAR_SET_VALUE" {
		for _, a := range list(s, "args") {
			v, _ := constString(a)
			for _, p := range strings.Split(v, ",") {
				p = strings.TrimSpace(p)
				if p != "" && p != "$user" && p != "pg_catalog" {
					path = append(path, strings.Trim(p, `"`))
				}
			}
		}
	}
	if len(path) == 0 {
		path = []string{"public"}
	}
	in.searchPath = path
}

func (in *interp) comment(s node) {
	ns := names(list(inner(obj(s, "object"), "List"), "items"))
	text := str(s, "comment")
	switch str(s, "objtype") {
	case "OBJECT_TABLE", "OBJECT_VIEW", "OBJECT_MATVIEW":
		if len(ns) == 0 {
			return
		}
		rv := node{"relname": ns[len(ns)-1]}
		if len(ns) > 1 {
			rv["schemaname"] = ns[len(ns)-2]
		}
		if _, t := in.existing(rv, true); t != nil {
			t.Comment = text
		}
	case "OBJECT_COLUMN":
		if len(ns) < 2 {
			return
		}
		rv := node{"relname": ns[len(ns)-2]}
		if len(ns) > 2 {
			rv["schemaname"] = ns[len(ns)-3]
		}
		if _, t := in.existing(rv, true); t != nil {
			if c := t.Column(ns[len(ns)-1]); c != nil {
				c.Comment = text
			}
		}
	}
}

func (in *interp) setSchema(s node) {
	switch str(s, "objectType") {
	case "OBJECT_TABLE", "OBJECT_VIEW", "OBJECT_MATVIEW", "OBJECT_FOREIGN_TABLE":
	default:
		return
	}
	rv := obj(s, "relation")
	sc, t := in.existing(rv, boolean(s, "missing_ok"))
	if t == nil {
		return
	}
	to := in.db.Schema(str(s, "newschema"), true)
	in.effect(graph.RelDrops, graph.AnchorTable, tableName(sc.Name, t.Name), loc(rv))
	in.effect(graph.RelDefines, graph.AnchorTable, tableName(to.Name, t.Name), -1)
	for _, c := range t.Columns {
		in.effect(graph.RelDrops, graph.AnchorColumn, columnName(sc.Name, t.Name, c.Name), -1)
		in.effect(graph.RelDefines, graph.AnchorColumn, columnName(to.Name, t.Name, c.Name), -1)
	}
	in.retarget(sc.Name, t.Name, to.Name, t.Name)
	sc.DropTable(t.Name)
	to.Tables = append(to.Tables, t)
}

// retarget points the foreign keys at schema.table to toSchema.toTable (a rename, a move).
func (in *interp) retarget(schema, table, toSchema, toTable string) {
	in.eachForeignKey(func(fk *catalog.ForeignKey) {
		if fk.TargetSchema == schema && fk.Target == table {
			fk.TargetSchema, fk.Target = toSchema, toTable
		}
	})
}

func (in *interp) eachForeignKey(f func(*catalog.ForeignKey)) {
	for _, sc := range in.db.Schemas {
		for _, t := range sc.Tables {
			for i := range t.ForeignKeys {
				f(&t.ForeignKeys[i])
			}
		}
	}
}
