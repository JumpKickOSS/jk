// Package catalog is the SQL harness's model of a database schema: databases, schemas, tables
// (and views), columns, keys, indexes, enums, sequences, domains and routines, with where each
// was defined and what could not be followed. It is built from migration files (static mode)
// or, later, read from a live database; both give the same model, which says its source.
//
// Names are stored as the database folds them (PostgreSQL: unquoted lower-cased, quoted kept).
package catalog

import (
	"slices"
	"strconv"
	"strings"
)

// Catalog is one workspace's schema.
type Catalog struct {
	// Dialect is the SQL dialect ("postgres"): a value, not a branch in the core.
	Dialect string
	// Parser names the grammar or engine that built it ("libpg_query 18.1 (wasm)").
	Parser string
	// Source is "static" (migration files, in order) or "live".
	Source string
	// Inputs is the SHA-256 over the inputs (each file's path and content, in order).
	Inputs string
	// Files are the files applied, in order.
	Files     []string
	Databases []*Database
	// Extensions are the extensions created (CREATE EXTENSION): their own tables and types
	// are not modelled.
	Extensions []string
	// Problems are what could not be followed, each with its file and line.
	Problems []Problem
	// Counts are how many statements were applied, ignored (changing nothing modelled) and
	// not followed.
	Applied, Ignored, NotFollowed int
}

// Database is one database; a static catalog has one, named "".
type Database struct {
	Name    string
	Schemas []*Schema
}

// Schema is one namespace.
type Schema struct {
	Name      string
	Tables    []*Table
	Enums     []*Enum
	Sequences []*Sequence
	Domains   []*Domain
	Routines  []*Routine
	Span      Span
}

// Table kinds.
const (
	KindTable        = "table"
	KindView         = "view"
	KindMaterialized = "materialized view"
	KindForeign      = "foreign table"
	KindPartitioned  = "partitioned table"
)

// Table is a table, view, materialised view or foreign table (Kind).
type Table struct {
	Name, Kind, Comment string
	Columns             []*Column
	PrimaryKey          *Key
	Uniques             []Key
	ForeignKeys         []ForeignKey
	Indexes             []Index
	Checks              []Check
	// View is a view's definition as written.
	View string
	// Partition is "of <parent>" for a partition, "by <strategy> (...)" for a partitioned table.
	Partition string
	Span      Span
}

// Column is a table's or view's column.
type Column struct {
	Name     string
	Type     Type
	Nullable bool
	// Default is the default expression as written.
	Default string
	// Generated is "identity always", "identity by default", "stored", "virtual".
	Generated string
	Comment   string
	Span      Span
}

// Type is a column's type: the engine's spelling and the neutral kind.
type Type struct {
	// Engine is the type as the engine spells it ("timestamp with time zone", "character varying(40)").
	Engine string
	// Neutral is the engine-independent kind: int16, int32, int64, decimal(p,s), float32,
	// float64, bool, string, text, bytes, uuid, json, date, time, timestamp, timestamptz,
	// interval, array<…>, enum<schema.name>, or "other".
	Neutral string
}

// Key is a primary key or unique constraint.
type Key struct {
	Name    string
	Columns []string
}

// ForeignKey is a foreign key.
type ForeignKey struct {
	Name                 string
	Columns              []string
	TargetSchema, Target string
	TargetColumns        []string
	OnDelete, OnUpdate   string
}

// Index is an index.
type Index struct {
	Name    string
	Unique  bool
	Method  string
	Columns []string // a column name, or an expression as written
	Where   string
}

// Check is a check constraint.
type Check struct{ Name, Expr string }

// Enum is an enumerated type.
type Enum struct {
	Name   string
	Values []string
	Span   Span
}

// Sequence is a sequence.
type Sequence struct {
	Name string
	Span Span
}

// Domain is a domain over a base type.
type Domain struct {
	Name string
	Type Type
	Span Span
}

// Routine is a function or procedure: name and signature only.
type Routine struct {
	Name, Signature string
	Span            Span
}

// Span is where something is defined: a file and a 1-based line.
type Span struct {
	File string
	Line int
}

// Problem is one statement the builder could not follow.
type Problem struct {
	Span Span
	// What it was ("a DO block", "CREATE RULE", "a syntax error: …").
	What string
	// Statement is the statement's first line, cut short.
	Statement string
}

// Schema is the named schema of the database, created when create is set.
func (d *Database) Schema(name string, create bool) *Schema {
	for _, s := range d.Schemas {
		if s.Name == name {
			return s
		}
	}
	if !create {
		return nil
	}
	s := &Schema{Name: name}
	d.Schemas = append(d.Schemas, s)
	return s
}

// Table is the named table or view, or nil.
func (s *Schema) Table(name string) *Table {
	for _, t := range s.Tables {
		if t.Name == name {
			return t
		}
	}
	return nil
}

// DropTable removes the named table; it reports whether there was one.
func (s *Schema) DropTable(name string) bool {
	n := len(s.Tables)
	s.Tables = slices.DeleteFunc(s.Tables, func(t *Table) bool { return t.Name == name })
	return len(s.Tables) < n
}

// Enum is the named enum, or nil.
func (s *Schema) Enum(name string) *Enum {
	for _, e := range s.Enums {
		if e.Name == name {
			return e
		}
	}
	return nil
}

// Column is the named column, or nil.
func (t *Table) Column(name string) *Column {
	for _, c := range t.Columns {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// DropColumn removes the named column and every key and index over it; it reports whether
// there was one.
func (t *Table) DropColumn(name string) bool {
	n := len(t.Columns)
	t.Columns = slices.DeleteFunc(t.Columns, func(c *Column) bool { return c.Name == name })
	if len(t.Columns) == n {
		return false
	}
	if t.PrimaryKey != nil && slices.Contains(t.PrimaryKey.Columns, name) {
		t.PrimaryKey = nil
	}
	t.Uniques = slices.DeleteFunc(t.Uniques, func(k Key) bool { return slices.Contains(k.Columns, name) })
	t.ForeignKeys = slices.DeleteFunc(t.ForeignKeys, func(k ForeignKey) bool { return slices.Contains(k.Columns, name) })
	t.Indexes = slices.DeleteFunc(t.Indexes, func(x Index) bool { return slices.Contains(x.Columns, name) })
	return true
}

// RenameColumn renames a column, and its name in the table's keys and indexes.
func (t *Table) RenameColumn(from, to string) bool {
	c := t.Column(from)
	if c == nil {
		return false
	}
	c.Name = to
	rename := func(cols []string) {
		for i, n := range cols {
			if n == from {
				cols[i] = to
			}
		}
	}
	if t.PrimaryKey != nil {
		rename(t.PrimaryKey.Columns)
	}
	for _, k := range t.Uniques {
		rename(k.Columns)
	}
	for _, k := range t.ForeignKeys {
		rename(k.Columns)
	}
	for _, x := range t.Indexes {
		rename(x.Columns)
	}
	return true
}

// DropConstraint removes the named key, foreign key, check or index of the table.
func (t *Table) DropConstraint(name string) bool {
	found := false
	if t.PrimaryKey != nil && t.PrimaryKey.Name == name {
		t.PrimaryKey, found = nil, true
	}
	n := len(t.Uniques) + len(t.ForeignKeys) + len(t.Checks) + len(t.Indexes)
	t.Uniques = slices.DeleteFunc(t.Uniques, func(k Key) bool { return k.Name == name })
	t.ForeignKeys = slices.DeleteFunc(t.ForeignKeys, func(k ForeignKey) bool { return k.Name == name })
	t.Checks = slices.DeleteFunc(t.Checks, func(k Check) bool { return k.Name == name })
	t.Indexes = slices.DeleteFunc(t.Indexes, func(k Index) bool { return k.Name == name })
	return found || len(t.Uniques)+len(t.ForeignKeys)+len(t.Checks)+len(t.Indexes) < n
}

// ConstraintKind is the kind of t's constraint name ("primary key", "unique key", "foreign key",
// "check"; "" when t has none of that name) and how it reads ("PRIMARY KEY (id)").
func (t *Table) ConstraintKind(name string) (kind, text string) {
	list := func(cs []string) string { return "(" + strings.Join(cs, ", ") + ")" }
	if t.PrimaryKey != nil && t.PrimaryKey.Name == name {
		return "primary key", "PRIMARY KEY " + list(t.PrimaryKey.Columns)
	}
	for _, k := range t.Uniques {
		if k.Name == name {
			return "unique key", "UNIQUE " + list(k.Columns)
		}
	}
	for _, k := range t.ForeignKeys {
		if k.Name == name {
			return "foreign key", "FOREIGN KEY " + list(k.Columns) + " REFERENCES " + k.Target + " " + list(k.TargetColumns)
		}
	}
	for _, k := range t.Checks {
		if k.Name == name {
			return "check", "CHECK " + k.Expr
		}
	}
	return "", ""
}

// ConstraintNames are the names of t's keys: primary, unique and foreign.
func (t *Table) ConstraintNames() []string {
	var out []string
	if t.PrimaryKey != nil {
		out = append(out, t.PrimaryKey.Name)
	}
	for _, k := range t.Uniques {
		out = append(out, k.Name)
	}
	for _, k := range t.ForeignKeys {
		out = append(out, k.Name)
	}
	return out
}

// Tables are every table of every schema, schema by schema in order.
func (c *Catalog) Tables() []QualifiedTable {
	var out []QualifiedTable
	for _, d := range c.Databases {
		for _, s := range d.Schemas {
			for _, t := range s.Tables {
				out = append(out, QualifiedTable{Database: d.Name, Schema: s.Name, Table: t})
			}
		}
	}
	return out
}

// QualifiedTable is a table with its database and schema.
type QualifiedTable struct {
	Database, Schema string
	Table            *Table
}

// Name is schema.table.
func (q QualifiedTable) Name() string { return q.Schema + "." + q.Table.Name }

// Summary is a one-line account of the catalog: its source, parser, files, tables and what it
// could not follow ("static, libpg_query 18.1 (wasm): 3 files, 4 tables, 21 columns; 1
// statement not followed").
func (c *Catalog) Summary() string {
	tables, cols := 0, 0
	for _, q := range c.Tables() {
		tables++
		cols += len(q.Table.Columns)
	}
	var b strings.Builder
	b.WriteString(c.Source)
	if c.Parser != "" {
		b.WriteString(", " + c.Parser)
	}
	b.WriteString(": ")
	b.WriteString(plural(len(c.Files), "file") + ", " + plural(tables, "table") + ", " + plural(cols, "column"))
	if c.NotFollowed > 0 {
		b.WriteString("; " + plural(c.NotFollowed, "statement") + " not followed")
	}
	return b.String()
}

func plural(n int, word string) string {
	s := strconv.Itoa(n) + " " + word
	if n != 1 {
		s += "s"
	}
	return s
}

// Text is the whole catalog as text, one line per table, column, key, index, enum, sequence,
// domain and routine, then the problems: deterministic, for tests and for diffs between two
// sources.
func (c *Catalog) Text() string {
	var b strings.Builder
	b.WriteString(c.Summary() + "\n")
	for _, d := range c.Databases {
		for _, s := range d.Schemas {
			prefix := s.Name + "."
			if d.Name != "" {
				prefix = d.Name + "/" + prefix
			}
			for _, e := range s.Enums {
				b.WriteString("enum " + prefix + e.Name + " (" + strings.Join(e.Values, ", ") + ")\n")
			}
			for _, q := range s.Sequences {
				b.WriteString("sequence " + prefix + q.Name + "\n")
			}
			for _, q := range s.Domains {
				b.WriteString("domain " + prefix + q.Name + " " + q.Type.Engine + "\n")
			}
			for _, r := range s.Routines {
				b.WriteString("routine " + prefix + r.Signature + "\n")
			}
			for _, t := range s.Tables {
				b.WriteString(t.Kind + " " + prefix + t.Name)
				if t.Partition != "" {
					b.WriteString(" (partition " + t.Partition + ")")
				}
				if t.Comment != "" {
					b.WriteString(" -- " + t.Comment)
				}
				b.WriteString("\n")
				for _, col := range t.Columns {
					b.WriteString("  " + col.Name + " " + col.Type.Engine + " [" + col.Type.Neutral + "]")
					if !col.Nullable {
						b.WriteString(" not null")
					}
					if col.Default != "" {
						b.WriteString(" default " + col.Default)
					}
					if col.Generated != "" {
						b.WriteString(" generated " + col.Generated)
					}
					if col.Comment != "" {
						b.WriteString(" -- " + col.Comment)
					}
					b.WriteString("\n")
				}
				if k := t.PrimaryKey; k != nil {
					b.WriteString("  primary key " + k.Name + " (" + strings.Join(k.Columns, ", ") + ")\n")
				}
				for _, k := range t.Uniques {
					b.WriteString("  unique " + k.Name + " (" + strings.Join(k.Columns, ", ") + ")\n")
				}
				for _, k := range t.ForeignKeys {
					b.WriteString("  foreign key " + k.Name + " (" + strings.Join(k.Columns, ", ") + ") -> " +
						k.TargetSchema + "." + k.Target + " (" + strings.Join(k.TargetColumns, ", ") + ")")
					if k.OnDelete != "" {
						b.WriteString(" on delete " + k.OnDelete)
					}
					if k.OnUpdate != "" {
						b.WriteString(" on update " + k.OnUpdate)
					}
					b.WriteString("\n")
				}
				for _, x := range t.Indexes {
					b.WriteString("  index " + x.Name)
					if x.Unique {
						b.WriteString(" unique")
					}
					if x.Method != "" && x.Method != "btree" {
						b.WriteString(" using " + x.Method)
					}
					b.WriteString(" (" + strings.Join(x.Columns, ", ") + ")")
					if x.Where != "" {
						b.WriteString(" where " + x.Where)
					}
					b.WriteString("\n")
				}
				for _, k := range t.Checks {
					b.WriteString("  check " + k.Name + " " + k.Expr + "\n")
				}
			}
		}
	}
	if len(c.Extensions) > 0 {
		b.WriteString("extensions " + strings.Join(c.Extensions, ", ") + "\n")
	}
	for _, p := range c.Problems {
		b.WriteString("not followed " + p.Span.File + ":" + strconv.Itoa(p.Span.Line) + ": " + p.What + ": " + p.Statement + "\n")
	}
	return b.String()
}
