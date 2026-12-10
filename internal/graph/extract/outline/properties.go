package outline

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// propertiesFormat reads a properties file (*.properties): its keys, a value continued over lines
// as one key over them, grouped under their first dotted segment when several keys share it. The
// keys a program binds by name are the envconfig extractor's configuration anchors.
var propertiesFormat = format{
	name:  "properties",
	kind:  kind("config"),
	rules: []graph.Rule{{Glob: "*.properties", Fold: true}},
	read:  properties,
}

func properties(d *doc) {
	type entry struct {
		key       string
		line, end int
		col       int
		val       string
	}
	var es []entry
	for i := 0; i < len(d.lines); i++ {
		l := d.lines[i]
		t := strings.TrimLeft(l, " \t\f")
		if t == "" || t[0] == '#' || t[0] == '!' {
			continue
		}
		e := entry{line: i + 1, end: i + 1, col: len(l) - len(t) + 1}
		j := 0
		for j < len(t) && !strings.ContainsRune("=: \t", rune(t[j])) {
			if t[j] == '\\' {
				j++
			}
			j++
		}
		e.key = strings.ReplaceAll(t[:min(j, len(t))], `\`, "")
		e.val = strings.TrimLeft(t[min(j, len(t)):], " \t=:")
		for strings.HasSuffix(d.lines[e.end-1], `\`) && !strings.HasSuffix(d.lines[e.end-1], `\\`) && e.end < len(d.lines) {
			e.end++
		}
		i = e.end - 1
		if e.key != "" {
			es = append(es, e)
		}
	}
	groups := map[string]int{}
	for _, e := range es {
		if g, _, ok := strings.Cut(e.key, "."); ok {
			groups[g]++
		}
	}
	syms := map[string]string{}
	for _, e := range es {
		parent, name := "", e.key
		if g, rest, ok := strings.Cut(e.key, "."); ok && groups[g] > 1 {
			if _, ok := syms[g]; !ok {
				first, last := 0, 0
				for _, x := range es {
					if strings.HasPrefix(x.key, g+".") {
						if first == 0 {
							first = x.line
						}
						last = x.end
					}
				}
				syms[g] = d.add(decl{name: g, kind: graph.KindModule, sub: "group", line: first, col: e.col, end: last, sig: g + ".*"})
			}
			parent, name = syms[g], rest
		}
		d.add(decl{parent: parent, name: name, kind: graph.KindProperty, sub: "key", line: e.line, col: d.col(e.line, name, e.col-1), end: e.end, sig: cutText(e.key+" = "+e.val, 120)})
	}
}
