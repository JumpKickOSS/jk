package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// tomlFormat reads TOML (*.toml): its tables and arrays of tables ([a.b], [[a]]) with their
// extents, nested by their dotted names where the parent was declared, and the keys of each, a
// multi-line string or array as one key over its lines. Keys are not anchors: a TOML file's keys
// are read by its own tool, not looked up by name in code.
var tomlFormat = format{
	name:  "toml",
	kind:  kind("config"),
	rules: []graph.Rule{{Glob: "*.toml", Fold: true}},
	read:  toml,
}

var (
	tomlTable = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*(\[\[?)\s*([^\]]+?)\s*\]\]?`) })
	tomlKey   = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*("[^"]*"|'[^']*'|[A-Za-z0-9_.-]+(?:\s*\.\s*(?:"[^"]*"|[A-Za-z0-9_-]+))*)\s*=\s*(.*)$`)
	})
)

func toml(d *doc) {
	tables := map[string]string{} // a table's dotted name → its symbol
	table := ""
	// tableEnd is the line before the next table header.
	tableEnd := func(i int) int {
		for j := i + 1; j < len(d.lines); j++ {
			if t := strings.TrimSpace(d.lines[j]); strings.HasPrefix(t, "[") && !strings.HasPrefix(t, "[\"") && tomlTable().MatchString(t) {
				for j > i+1 && strings.TrimSpace(d.lines[j-1]) == "" {
					j--
				}
				return j
			}
		}
		return len(d.lines)
	}
	for i := 0; i < len(d.lines); i++ {
		l := d.lines[i]
		n := i + 1
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		if m := tableHeader(l, t); m != nil {
			arr := l[m[2]:m[3]] == "[["
			name := l[m[4]:m[5]]
			parent, short := "", name
			// Nest under the longest declared prefix.
			parts := splitDotted(name)
			for k := len(parts) - 1; k > 0; k-- {
				if sym, ok := tables[strings.Join(parts[:k], ".")]; ok {
					parent, short = sym, strings.Join(parts[k:], ".")
					break
				}
			}
			sub := "table"
			if arr {
				sub = "array of tables"
			}
			table = d.add(decl{parent: parent, name: short, kind: graph.KindModule, sub: sub, line: n, col: m[4] + 1, end: tableEnd(i), sig: strings.TrimSpace(l[m[0]:m[1]])})
			tableName := strings.Join(parts, ".")
			if _, ok := tables[tableName]; !ok || !arr {
				tables[tableName] = table
			}
			continue
		}
		if !strings.Contains(t, "=") {
			continue
		}
		m := tomlKey().FindStringSubmatchIndex(l)
		if m == nil {
			continue
		}
		key, val := unquote(l[m[2]:m[3]]), strings.TrimSpace(l[m[4]:m[5]])
		end := tomlValueEnd(d, i, val)
		d.add(decl{parent: table, name: key, kind: graph.KindProperty, sub: "key", line: n, col: m[2] + 1, end: end, sig: cutText(key+" = "+val, 120)})
		i = end - 1
	}
}

// tableHeader is tomlTable's match of line l (t trimmed), tried only on a line starting "[".
func tableHeader(l, t string) []int {
	if t[0] != '[' {
		return nil
	}
	return tomlTable().FindStringSubmatchIndex(l)
}

// splitDotted splits a dotted TOML name at dots outside quotes, quotes dropped.
func splitDotted(s string) []string {
	var out []string
	quote, start := byte(0), 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '.':
			out = append(out, unquote(strings.TrimSpace(s[start:i])))
			start = i + 1
		}
	}
	return append(out, unquote(strings.TrimSpace(s[start:])))
}

// tomlValueEnd is the 1-based last line of a value starting on line i (0-based): a multi-line
// string ends at its closing triple quote, a multi-line array or inline table at its bracket.
func tomlValueEnd(d *doc, i int, val string) int {
	for _, q := range []string{`"""`, `'''`} {
		if strings.HasPrefix(val, q) {
			if strings.Count(val, q) >= 2 {
				return i + 1
			}
			for j := i + 1; j < len(d.lines); j++ {
				if strings.Contains(d.lines[j], q) {
					return j + 1
				}
			}
			return len(d.lines)
		}
	}
	if !strings.HasPrefix(val, "[") && !strings.HasPrefix(val, "{") {
		return i + 1
	}
	depth := 0
	for j := i; j < len(d.lines); j++ {
		s := d.lines[j]
		if j == i {
			s = val
		}
		quote := byte(0)
		for k := 0; k < len(s); k++ {
			switch c := s[k]; {
			case quote != 0:
				if c == '\\' && quote == '"' {
					k++
				} else if c == quote {
					quote = 0
				}
			case c == '"' || c == '\'':
				quote = c
			case c == '#':
				k = len(s)
			case c == '[' || c == '{':
				depth++
			case c == ']' || c == '}':
				depth--
			}
		}
		if depth <= 0 {
			return j + 1
		}
	}
	return len(d.lines)
}
