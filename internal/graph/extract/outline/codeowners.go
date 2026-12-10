package outline

import (
	"path"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// codeownersFormat reads a CODEOWNERS file (at the root, in .github/, .gitlab/ or docs/): each
// rule as its pattern with its owners, GitLab's [sections] holding theirs, and the files a pattern
// names literally (a path without wildcards, relative to the root).
var codeownersFormat = format{
	name:  "codeowners",
	kind:  kind("forge"),
	rules: []graph.Rule{{Glob: "CODEOWNERS"}},
	read:  codeowners,
}

func codeowners(d *doc) {
	section := ""
	sectionEnd := func(i int) int {
		for j := i + 1; j < len(d.lines); j++ {
			if t := strings.TrimSpace(d.lines[j]); strings.HasPrefix(t, "[") || strings.HasPrefix(t, "^[") {
				return j
			}
		}
		return len(d.lines)
	}
	for i, l := range d.lines {
		n := i + 1
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		if strings.HasPrefix(t, "[") || strings.HasPrefix(t, "^[") {
			name := t[strings.IndexByte(t, '[')+1:]
			if j := strings.IndexByte(name, ']'); j >= 0 {
				name = name[:j]
			}
			section = d.add(decl{name: name, kind: graph.KindModule, sub: "section", line: n, col: d.col(n, name, 0), end: sectionEnd(i), sig: t})
			continue
		}
		f := strings.Fields(stripShellComment(t))
		if len(f) == 0 {
			continue
		}
		pat := f[0]
		sig := pat
		if len(f) > 1 {
			sig += " " + strings.Join(f[1:], " ")
		}
		sym := d.add(decl{parent: section, name: pat, kind: graph.KindProperty, sub: "rule", line: n, col: d.col(n, pat, 0), sig: sig})
		d.file(sym, path.Clean("/"+strings.TrimSuffix(pat, "/")), n, d.col(n, pat, 0)) // a pattern with wildcards names no one file
	}
}
