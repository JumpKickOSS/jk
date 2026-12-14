package outline

import (
	"path"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// shellFormat reads a shell script (*.sh, *.bash): its functions with their extents, and the
// files it sources or runs by path (relative to its own directory, or to the root a script is
// most often run from). The variables it exports and reads are the envconfig extractor's.
var shellFormat = format{
	name:  "shell",
	kind:  kind("shell"),
	rules: []graph.Rule{{Glob: "*.sh", Fold: true}, {Glob: "*.bash", Fold: true}},
	read:  shell,
}

var (
	shellFunc = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*(?:function\s+([A-Za-z_][\w:.-]*)\s*(?:\(\s*\))?|([A-Za-z_][\w:.-]*)\s*\(\s*\))\s*\{?`)
	})
	shellSource = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?:^|[\s;&|])(?:source|\.)\s+["']?([\w./-]+)`) })
)

func shell(d *doc) {
	fn, fnEnd := "", 0
	for i, l := range d.lines {
		n := i + 1
		t := strings.TrimSpace(l)
		if t == "" || t[0] == '#' {
			continue
		}
		if n > fnEnd {
			fn = ""
		}
		if fn == "" && (strings.Contains(l, "()") || strings.HasPrefix(t, "function") || strings.Contains(l, "( )")) {
			if m := shellFunc().FindStringSubmatchIndex(l); m != nil {
				s, e := m[2], m[3]
				if s < 0 {
					s, e = m[4], m[5]
				}
				name := l[s:e]
				fnEnd = shellBlockEnd(d, i)
				fn = d.add(decl{name: name, kind: graph.KindFunction, sub: "function", line: n, col: s + 1, end: fnEnd, sig: "function " + name})
			}
		}
		d.shellFiles(fn, l, n)
		d.routeWords(fn, l, n)
	}
}

// shellBlockEnd is the line that closes the brace block opened on line i (0-based), counting
// braces outside quotes and comments; i+1 when no block opens there or it never closes.
func shellBlockEnd(d *doc, i int) int {
	depth := 0
	opened := false
	for j := i; j < len(d.lines) && j < i+5000; j++ {
		b := braces(d.lines[j])
		if strings.Contains(stripShellComment(d.lines[j]), "{") {
			opened = true
		}
		depth += b
		if opened && depth <= 0 {
			return j + 1
		}
		if !opened && j > i+1 {
			return i + 1
		}
	}
	return i + 1
}

// braces is the count of { minus } on a line outside quotes and comments, ${…} not counted.
func braces(l string) int {
	l = stripShellComment(l)
	n := 0
	quote := byte(0)
	for i := 0; i < len(l); i++ {
		c := l[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '$' && i+1 < len(l) && l[i+1] == '{':
			if j := strings.IndexByte(l[i:], '}'); j > 0 {
				i += j
			}
		case c == '{':
			n++
		case c == '}':
			n--
		}
	}
	return n
}

func stripShellComment(l string) string {
	for i := 0; i < len(l); i++ {
		if l[i] == '#' && (i == 0 || l[i-1] == ' ' || l[i-1] == '\t') {
			return l[:i]
		}
	}
	return l
}

// shellFiles records the files a script line sources or runs by path.
func (d *doc) shellFiles(from, l string, n int) {
	l = stripShellComment(l)
	dir := path.Dir(d.path)
	seen := map[string]bool{}
	add := func(p string, col int) {
		rel := strings.TrimPrefix(p, "./")
		if seen[rel] || strings.Trim(rel, "./") == "" || strings.HasPrefix(rel, "../") && dir == "." {
			return
		}
		seen[rel] = true
		d.file(from, rel, n, col)
		if dir != "." && !strings.HasPrefix(rel, "../") {
			d.file(from, "/"+rel, n, col)
		}
	}
	if strings.Contains(l, "source") || strings.Contains(l, ". ") {
		for _, m := range shellSource().FindAllStringSubmatchIndex(l, -1) {
			add(l[m[2]:m[3]], m[2]+1)
		}
	}
	for _, m := range scriptPaths(l, 8) {
		add(m.p, m.at+1)
	}
}
