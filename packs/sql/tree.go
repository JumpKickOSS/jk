package sqlpack

import (
	"strconv"
	"strings"
)

// Helpers over libpg_query's JSON parse tree decoded into any: a node is
// {"KindName": {fields…}}, a list a []any, a name a list of {"String":{"sval":…}}.

type node = map[string]any

// obj is field key of n as an object (nil when absent).
func obj(n node, key string) node {
	if n == nil {
		return nil
	}
	m, _ := n[key].(map[string]any)
	return m
}

// str is field key of n as a string ("" when absent).
func str(n node, key string) string {
	if n == nil {
		return ""
	}
	s, _ := n[key].(string)
	return s
}

func boolean(n node, key string) bool {
	if n == nil {
		return false
	}
	b, _ := n[key].(bool)
	return b
}

// num is field key of n as an int (0 when absent: the JSON leaves zero values out).
func num(n node, key string) int {
	if n == nil {
		return 0
	}
	f, _ := n[key].(float64)
	return int(f)
}

// loc is a node's location field, -1 when it has none.
func loc(n node) int {
	if n == nil {
		return -1
	}
	f, ok := n["location"].(float64)
	if !ok {
		return -1
	}
	return int(f)
}

func list(n node, key string) []any {
	if n == nil {
		return nil
	}
	l, _ := n[key].([]any)
	return l
}

// unwrap is the kind and body of a wrapped node {"Kind": {…}}.
func unwrap(v any) (string, node) {
	m, _ := v.(map[string]any)
	for k, b := range m {
		body, _ := b.(map[string]any)
		return k, body
	}
	return "", nil
}

// inner is the body of v if it is a node of kind, else nil.
func inner(v any, kind string) node {
	k, b := unwrap(v)
	if k != kind {
		return nil
	}
	return b
}

// names is a list of String nodes as their values.
func names(l []any) []string {
	out := make([]string, 0, len(l))
	for _, v := range l {
		if s := inner(v, "String"); s != nil {
			out = append(out, str(s, "sval"))
		}
	}
	return out
}

// minLoc is the smallest location anywhere under v: where an expression starts in the text.
func minLoc(v any) int {
	best := -1
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, c := range t {
				if k == "location" {
					if f, ok := c.(float64); ok && f >= 0 && (best < 0 || int(f) < best) {
						best = int(f)
					}
					continue
				}
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	return best
}

// constInt is an A_Const integer's value.
func constInt(v any) (int, bool) {
	c := inner(v, "A_Const")
	if c == nil {
		return 0, false
	}
	if iv := obj(c, "ival"); iv != nil {
		return num(iv, "ival"), true
	}
	return 0, false
}

// constString is an A_Const string's value.
func constString(v any) (string, bool) {
	c := inner(v, "A_Const")
	if c == nil {
		return "", false
	}
	if sv := obj(c, "sval"); sv != nil {
		return str(sv, "sval"), true
	}
	return "", false
}

// exprText is the text of the expression starting at byte from of src: up to the first ',' or
// ')' outside parentheses and quotes, or a column constraint keyword, or the end.
func exprText(src string, from int) string {
	if from < 0 || from >= len(src) {
		return ""
	}
	depth := 0
	i := from
	for i < len(src) {
		c := src[i]
		switch {
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			if depth == 0 {
				return strings.TrimSpace(src[from:i])
			}
			depth--
		case c == ',' && depth == 0:
			return strings.TrimSpace(src[from:i])
		case c == '\'':
			i = skipQuoted(src, i, '\'', escapeString(src, i))
			continue
		case c == '"':
			i = skipQuoted(src, i, '"', false)
			continue
		case c == '$':
			if end, ok := dollarQuote(src, i); ok {
				i = end
				continue
			}
		case depth == 0 && isIdentStart(c) && (i == from || !isIdentPart(src[i-1])):
			j := i
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			if i > from && stopWords[strings.ToUpper(src[i:j])] {
				return strings.TrimSpace(src[from:i])
			}
			i = j
			continue
		}
		i++
	}
	return strings.TrimSpace(src[from:])
}

// stopWords end a column default's expression.
var stopWords = map[string]bool{"NOT": true, "NULL": true, "CHECK": true, "REFERENCES": true, "PRIMARY": true,
	"UNIQUE": true, "CONSTRAINT": true, "COLLATE": true, "GENERATED": true, "DEFAULT": true, "DEFERRABLE": true,
	"INITIALLY": true}

// nameLen is the length of the (qualified, possibly quoted) name written at byte at of src.
func nameLen(src string, at int) int {
	i := at
	for i < len(src) {
		switch c := src[i]; {
		case c == '"':
			i = skipQuoted(src, i, '"', false)
		case isIdentStart(c):
			for i < len(src) && isIdentPart(src[i]) {
				i++
			}
		default:
			return i - at
		}
		if i < len(src) && src[i] == '.' {
			i++
			continue
		}
		return i - at
	}
	return i - at
}

// quoteIdent writes a folded name so an anchor key keeps it: plain lower-case names as they
// are, anything else in double quotes.
func quoteIdent(name string) string {
	plain := name != ""
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !(c == '_' || c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '$')) {
			plain = false
			break
		}
	}
	if plain {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func itoa(n int) string { return strconv.Itoa(n) }
