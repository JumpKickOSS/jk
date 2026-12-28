package sqlpack

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// Dialects a file is sniffed as. Only PostgreSQL has an exact parser in jkd; the others are
// read by the floor (tables and columns, inferred) and every statement is counted as not
// followed exactly.
const (
	DialectPostgres  = "postgres"
	DialectMySQL     = "mysql"
	DialectSQLServer = "sqlserver"
	DialectSQLite    = "sqlite"
	DialectOracle    = "oracle"
)

var (
	mysqlRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile("(?i)`[^`\n]+`|\\bENGINE\\s*=|\\bAUTO_INCREMENT\\b|\\bUNSIGNED\\b|^\\s*DELIMITER\\b")
	})
	sqlserverRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?im)^[ \t]*GO(?:[ \t]+\d+)?[ \t]*\r?$|\[dbo\]|\bNVARCHAR\s*\(|\bIDENTITY\s*\(\s*\d+\s*,\s*\d+\s*\)|\bUNIQUEIDENTIFIER\b`)
	})
	sqliteRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)\bAUTOINCREMENT\b|\bWITHOUT\s+ROWID\b|^\s*PRAGMA\b`)
	})
	oracleRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)\bVARCHAR2\s*\(|\bNUMBER\s*\(|^\s*/\s*$`) })
)

// Sniff names the dialect a SQL file is written in: PostgreSQL unless it carries another's
// marks (MySQL backticks and ENGINE=, T-SQL GO lines and [dbo], SQLite AUTOINCREMENT, Oracle
// VARCHAR2).
func Sniff(src string) string {
	head := src
	if len(head) > 64<<10 {
		head = head[:64<<10]
	}
	head = codeOnly(head)
	switch {
	case sqlserverRE().MatchString(head):
		return DialectSQLServer
	case mysqlRE().MatchString(head):
		return DialectMySQL
	case oracleRE().MatchString(head):
		return DialectOracle
	case sqliteRE().MatchString(head):
		return DialectSQLite
	}
	return DialectPostgres
}

// codeOnly is src with the text of its comments and strings blanked, every line kept: what they say
// ("a `status` column") marks no dialect.
func codeOnly(src string) string {
	b := []byte(src)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if b[i] != '\n' && b[i] != '\r' {
				b[i] = ' '
			}
		}
	}
	for i := 0; i < len(src); {
		end := i + 1
		switch c := src[i]; {
		case c == '-' && strings.HasPrefix(src[i:], "--"), c == '#' && (i == 0 || src[i-1] == '\n'): // MySQL's
			end = skipLine(src, i)
			blank(i, end)
		case c == '/' && strings.HasPrefix(src[i:], "/*"):
			end = skipBlock(src, i)
			blank(i, end)
		case c == '\'':
			end = skipQuoted(src, i, c, escapeString(src, i))
			blank(i+1, end-1)
		case c == '"' || c == '`':
			end = skipQuoted(src, i, c, false)
		case c == '$':
			if e, ok := dollarQuote(src, i); ok {
				end = e
				blank(i, end)
			}
		}
		i = end
	}
	return string(b)
}

// A token of the floor's scanner: a word (an identifier or keyword, quotes kept), or one byte
// of punctuation.
type token struct {
	text string
	at   int
}

func tokens(src string) []token {
	var out []token
	i := 0
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			i = skipLine(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipBlock(src, i)
		case c == '\'':
			j := skipQuoted(src, i, '\'', escapeString(src, i))
			out = append(out, token{src[i:j], i})
			i = j
		case c == '"' || c == '`' || c == '[' || isIdentStart(c) || c >= '0' && c <= '9':
			j := nameEnd(src, i)
			out = append(out, token{src[i:j], i})
			i = j
		case c == '$':
			if end, ok := dollarQuote(src, i); ok {
				out = append(out, token{src[i:end], i})
				i = end
				continue
			}
			out = append(out, token{"$", i})
			i++
		default:
			out = append(out, token{src[i : i+1], i})
			i++
		}
	}
	return out
}

// nameEnd is where the name (or number) starting at src[i] ends: its parts, each a word or written
// in a dialect's quotes ("x", `x`, [x]), and the dots between them.
func nameEnd(src string, i int) int {
	for {
		switch c := src[i]; {
		case c == '"' || c == '`':
			i = skipQuoted(src, i, c, false)
		case c == '[':
			k := strings.IndexByte(src[i:], ']')
			if k < 0 {
				return len(src)
			}
			i += k + 1
		default:
			for i++; i < len(src) && isIdentPart(src[i]); i++ {
			}
		}
		if i+1 >= len(src) || src[i] != '.' {
			return i
		}
		if c := src[i+1]; !isIdentStart(c) && c != '"' && c != '`' && c != '[' {
			return i
		}
		i++
	}
}

// goLine is a T-SQL batch separator, a line of its own: GO, or GO and a count.
var goLine = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`(?im)^[ \t]*GO(?:[ \t]+\d+)?[ \t]*(?:--[^\n]*)?\r?$`)
})

// endBatches makes each GO line of a T-SQL script a semicolon, every byte else in its place: GO is
// no statement, and it ends the one before it, which needs no semicolon.
func endBatches(src string) string {
	return goLine().ReplaceAllStringFunc(src, func(l string) string {
		return ";" + strings.Repeat(" ", len(l)-1)
	})
}

// floorName folds a name written in any dialect's quotes into the anchor form: [x] and `x`
// become "x".
func floorName(w string) string {
	parts := splitQualified(w)
	for i, p := range parts {
		if len(p) >= 2 && (p[0] == '[' && p[len(p)-1] == ']' || p[0] == '`' && p[len(p)-1] == '`') {
			p = `"` + p[1:len(p)-1] + `"`
		}
		if len(p) >= 2 && p[0] == '"' {
			parts[i] = p
		} else {
			parts[i] = strings.ToLower(p)
		}
	}
	return strings.Join(parts, ".")
}

// splitQualified splits a.b."c.d" at the dots outside quotes.
func splitQualified(w string) []string {
	var out []string
	start := 0
	var q byte
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case q != 0:
			if c == q {
				q = 0
			}
		case c == '"' || c == '`':
			q = c
		case c == '[':
			q = ']'
		case c == '.':
			out = append(out, w[start:i])
			start = i + 1
		}
	}
	return append(out, w[start:])
}

func word(t []token, i int, w string) bool { return i < len(t) && strings.EqualFold(t[i].text, w) }

// constraintStart are the words that open a table element which is not a column.
var constraintStart = map[string]bool{"CONSTRAINT": true, "PRIMARY": true, "UNIQUE": true, "FOREIGN": true,
	"CHECK": true, "KEY": true, "INDEX": true, "EXCLUDE": true, "LIKE": true, "FULLTEXT": true, "SPATIAL": true,
	"PERIOD": true}

// floor reads what it can of one statement no exact parser read: CREATE TABLE's name and
// columns, ALTER TABLE … ADD [COLUMN], CREATE VIEW, DROP TABLE, and what a query names. Everything it finds is a lead
// (graph.Inferred). Names default to the dialect's schema-less form.
func floor(src string, effect func(Effect)) {
	t := tokens(src)
	emit := func(rel, kind, name string, at token) {
		effect(Effect{Rel: rel, Kind: kind, Name: name, At: at.at, Len: len(at.text)})
	}
	i := 0
	if !word(t, i, "CREATE") && !word(t, i, "ALTER") && !word(t, i, "DROP") {
		floorQuery(t, effect)
		return
	}
	verb := strings.ToUpper(t[0].text)
	i++
	for i < len(t) && (word(t, i, "OR") || word(t, i, "REPLACE") || word(t, i, "TEMP") || word(t, i, "TEMPORARY") ||
		word(t, i, "UNLOGGED") || word(t, i, "GLOBAL") || word(t, i, "LOCAL") || word(t, i, "VIRTUAL") ||
		word(t, i, "MATERIALIZED") || word(t, i, "RECURSIVE") || word(t, i, "ONLY")) {
		i++
	}
	object := ""
	switch {
	case word(t, i, "TABLE"):
		object = "table"
	case word(t, i, "VIEW"):
		object = "view"
	default:
		return
	}
	i++
	for word(t, i, "IF") || word(t, i, "NOT") || word(t, i, "EXISTS") || word(t, i, "ONLY") {
		i++
	}
	if i >= len(t) {
		return
	}
	nameTok := t[i]
	table := floorName(nameTok.text)
	i++
	switch {
	case verb == "DROP":
		emit(graph.RelDrops, graph.AnchorTable, table, nameTok)
	case verb == "CREATE" && object == "view":
		emit(graph.RelDefines, graph.AnchorTable, table, nameTok)
		floorQuery(t[i:], effect)
	case verb == "CREATE":
		emit(graph.RelDefines, graph.AnchorTable, table, nameTok)
		if !word(t, i, "(") {
			return
		}
		depth := 0
		elemStart := true
		for i++; i < len(t); i++ {
			switch t[i].text {
			case "(":
				depth++
				continue
			case ")":
				if depth == 0 {
					return
				}
				depth--
				continue
			case ",":
				if depth == 0 {
					elemStart = true
				}
				continue
			}
			if elemStart && depth == 0 {
				elemStart = false
				if !constraintStart[strings.ToUpper(t[i].text)] && isName(t[i].text) {
					emit(graph.RelDefines, graph.AnchorColumn, table+"."+floorName(t[i].text), t[i])
				}
			}
		}
	case verb == "ALTER":
		emit(RelAlters, graph.AnchorTable, table, nameTok)
		for ; i < len(t); i++ {
			if !word(t, i, "ADD") {
				continue
			}
			j := i + 1
			if word(t, j, "COLUMN") {
				j++
			}
			for word(t, j, "IF") || word(t, j, "NOT") || word(t, j, "EXISTS") {
				j++
			}
			if j < len(t) && !constraintStart[strings.ToUpper(t[j].text)] && isName(t[j].text) {
				emit(graph.RelDefines, graph.AnchorColumn, table+"."+floorName(t[j].text), t[j])
			}
		}
	}
}

// isName reports whether a token can be a column name.
func isName(w string) bool {
	if w == "" {
		return false
	}
	c := w[0]
	return c == '"' || c == '`' || c == '[' || isIdentStart(c)
}
