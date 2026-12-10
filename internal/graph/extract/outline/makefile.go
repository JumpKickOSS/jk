package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// makefileFormat reads a Makefile (Makefile, makefile, GNUmakefile, *.mk): its variables, its
// targets with their prerequisites and recipe lines (the files a recipe runs by path linked), the
// files it includes, and the variables it reads that it does not set, which make takes from the
// environment (linked only to a variable some file sets or reads).
var makefileFormat = format{
	name:  "makefile",
	kind:  kind("build"),
	rules: []graph.Rule{{Glob: "Makefile"}, {Glob: "makefile"}, {Glob: "GNUmakefile"}, {Glob: "*.mk", Fold: true}},
	read:  makefile,
}

var (
	makeVar = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(?:(?:export|override|private)\s+)*([A-Za-z_][\w.-]*)\s*(?:\?=|:=|::=|\+=|!=|=)`)
	})
	makeTarget  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([^\s:#=][^:#=]*?)\s*::?(?:[^=]|$)`) })
	makeInclude = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^-?(?:include|sinclude)\s+(.+)$`) })
	makeRef     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$[({]([A-Za-z_][A-Za-z0-9_]*)[)}]`) })
)

func makefile(d *doc) {
	ls := logicalLines(d, "#")
	set := map[string]bool{}
	for _, l := range ls {
		if !strings.HasPrefix(d.line(l.line), "\t") {
			if !strings.Contains(l.text, "=") {
				continue
			}
			if m := makeVar().FindStringSubmatch(l.text); m != nil {
				set[m[1]] = true
			}
		}
	}
	var target string
	targetEnd := 0
	for _, l := range ls {
		raw := d.line(l.line)
		recipe := strings.HasPrefix(raw, "\t")
		holder := ""
		if recipe && target != "" {
			holder = target
		}
		if strings.Contains(raw, "$(") || strings.Contains(raw, "${") {
			for _, m := range makeRef().FindAllStringSubmatchIndex(raw, -1) {
				if name := raw[m[2]:m[3]]; !set[name] && envconfig.IsEnvName(name) {
					d.envMention(holder, name, l.line, m[2]+1)
				}
			}
		}
		switch {
		case recipe:
			if target != "" && targetEnd >= l.line {
				cmd := strings.TrimLeft(strings.TrimSpace(l.text), "@-+")
				sym := d.add(decl{parent: target, name: cmd, kind: graph.KindFunction, sub: "command", line: l.line, col: d.col(l.line, cmd, 0), end: l.end, sig: "run " + cmd})
				d.shellFiles(sym, cmd, l.line)
			}
		case strings.Contains(l.text, "=") && makeVar().MatchString(l.text):
			m := makeVar().FindStringSubmatchIndex(l.text)
			name := l.text[m[2]:m[3]]
			d.add(decl{name: name, kind: graph.KindVariable, sub: "variable", line: l.line, col: d.col(l.line, name, 0), end: l.end, sig: cutText(l.text, 100)})
			target = ""
		case strings.Contains(l.text, "include") && makeInclude().MatchString(l.text):
			for _, f := range strings.Fields(makeInclude().FindStringSubmatch(l.text)[1]) {
				d.file("", f, l.line, d.col(l.line, f, 0))
			}
			target = ""
		default:
			var m []string
			if strings.IndexByte(l.text, ':') > 0 {
				m = makeTarget().FindStringSubmatch(l.text)
			}
			if m == nil {
				target = ""
				continue
			}
			names := strings.Fields(m[1])
			if len(names) == 0 || strings.HasPrefix(names[0], ".") && strings.ToUpper(names[0]) == names[0] {
				target = "" // .PHONY, .SUFFIXES: special targets
				continue
			}
			end := l.end
			for j := l.end; j < len(d.lines); j++ {
				next := d.lines[j]
				if strings.HasPrefix(next, "\t") {
					end = j + 1
					continue
				}
				if t := strings.TrimSpace(next); t == "" || t[0] == '#' {
					continue
				}
				break
			}
			target = ""
			for _, name := range names {
				sym := d.add(decl{name: name, kind: graph.KindFunction, sub: "target", line: l.line, col: d.col(l.line, name, 0), end: end, sig: cutText(l.text, 120)})
				if target == "" {
					target = sym
				}
			}
			targetEnd = end
		}
	}
}
