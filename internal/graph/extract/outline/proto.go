package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// protoFormat reads a protocol buffers file (*.proto): its package, its messages (nested), enums
// with their values, fields with their numbers, oneofs, and services with their RPCs, each with
// its extent; and the files it imports by path from the root. No anchor: a message or service is
// named by generated code a compiler checks.
var protoFormat = format{
	name:  "proto",
	kind:  kind("schema"),
	rules: []graph.Rule{{Glob: "*.proto", Fold: true}},
	read:  proto,
}

var (
	protoBlock = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*(message|enum|service|oneof|extend)\s+([\w.]+)\s*\{?`)
	})
	protoRPC = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*rpc\s+(\w+)\s*\(\s*(stream\s+)?([\w.]+)\s*\)\s*returns\s*\(\s*(stream\s+)?([\w.]+)\s*\)`)
	})
	protoField = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*(?:(repeated|optional|required)\s+)?(map\s*<[^>]+>|[\w.]+)\s+(\w+)\s*=\s*(\d+)`)
	})
	protoValue   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*([A-Za-z_]\w*)\s*=\s*(-?\w+)`) })
	protoPackage = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*package\s+([\w.]+)\s*;`) })
	protoImport  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*import\s+(?:public\s+|weak\s+)?"([^"]+)"`) })
)

func proto(d *doc) {
	clean := cStyleLines(d, false)
	type open struct {
		sym, kind string
		depth     int
	}
	var stack []open
	depth := 0
	for i, l := range clean {
		n := i + 1
		for len(stack) > 0 && depth <= stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
		parent, in := "", ""
		if len(stack) > 0 {
			parent, in = stack[len(stack)-1].sym, stack[len(stack)-1].kind
		}
		t := strings.TrimSpace(l)
		if t == "" || t == "}" {
			depth += strings.Count(l, "{") - strings.Count(l, "}")
			continue
		}
		// The first word picks the one expression that can match: most of a file is fields.
		word := t
		if i := strings.IndexAny(t, " \t({<=;"); i > 0 {
			word = t[:i]
		}
		block := word == "message" || word == "enum" || word == "service" || word == "oneof" || word == "extend"
		hasEq := strings.IndexByte(t, '=') > 0
		switch {
		case word == "package" && protoPackage().MatchString(l):
			m := protoPackage().FindStringSubmatchIndex(l)
			d.add(decl{name: l[m[2]:m[3]], kind: graph.KindModule, sub: "package", line: n, col: m[2] + 1, sig: "package " + l[m[2]:m[3]]})
		case word == "import" && protoImport().MatchString(l):
			m := protoImport().FindStringSubmatchIndex(l)
			d.file("", "/"+l[m[2]:m[3]], n, m[2]+1)
		case block && protoBlock().MatchString(l):
			m := protoBlock().FindStringSubmatchIndex(l)
			kw, name := l[m[2]:m[3]], l[m[4]:m[5]]
			k := map[string]graph.DeclKind{"message": graph.KindType, "enum": graph.KindEnum, "service": graph.KindInterface, "oneof": graph.KindType, "extend": graph.KindType}[kw]
			sym := d.add(decl{parent: parent, name: name, kind: k, sub: kw, line: n, col: m[4] + 1, end: blockEnd(clean, i), sig: kw + " " + name})
			stack = append(stack, open{sym, kw, depth})
		case word == "rpc" && in == "service" && protoRPC().MatchString(l):
			m := protoRPC().FindStringSubmatchIndex(l)
			name := l[m[2]:m[3]]
			d.add(decl{parent: parent, name: name, kind: graph.KindMethod, sub: "rpc", line: n, col: m[2] + 1, end: blockEnd(clean, i),
				sig: strings.Join(strings.Fields(l[m[0]:m[1]]), " ")})
		case hasEq && word != "option" && (in == "message" || in == "oneof" || in == "extend") && protoField().MatchString(l):
			m := protoField().FindStringSubmatchIndex(l)
			name := l[m[6]:m[7]]
			start := m[2]
			if start < 0 {
				start = m[4]
			}
			sig := strings.Join(strings.Fields(l[start:m[1]]), " ")
			d.add(decl{parent: parent, name: name, kind: graph.KindField, sub: "field", line: n, col: m[6] + 1, sig: sig})
		case hasEq && word != "option" && in == "enum" && protoValue().MatchString(l):
			m := protoValue().FindStringSubmatchIndex(l)
			d.add(decl{parent: parent, name: l[m[2]:m[3]], kind: graph.KindConstant, sub: "value", line: n, col: m[2] + 1, sig: strings.TrimSpace(l[m[0]:m[1]])})
		}
		depth += strings.Count(l, "{") - strings.Count(l, "}")
	}
}

// cStyleLines is d's lines with // and /* */ comments (and with hash, # ones) and the braces in
// strings blanked (lengths kept, so columns hold).
func cStyleLines(d *doc, hash bool) []string {
	out := make([]string, len(d.lines))
	inBlock := false
	for i, l := range d.lines {
		b := []byte(l)
		quote := byte(0)
		for j := 0; j < len(b); j++ {
			switch {
			case inBlock:
				if b[j] == '*' && j+1 < len(b) && b[j+1] == '/' {
					b[j], b[j+1] = ' ', ' '
					j++
					inBlock = false
				} else {
					b[j] = ' '
				}
			case quote != 0:
				if b[j] == '\\' && j+1 < len(b) {
					b[j+1] = ' '
					j++
				} else if b[j] == quote {
					quote = 0
				} else if b[j] == '{' || b[j] == '}' || b[j] == ';' {
					b[j] = ' '
				}
			case b[j] == '"' || b[j] == '\'':
				quote = b[j]
			case b[j] == '/' && j+1 < len(b) && b[j+1] == '/':
				for k := j; k < len(b); k++ {
					b[k] = ' '
				}
				j = len(b)
			case b[j] == '/' && j+1 < len(b) && b[j+1] == '*':
				b[j], b[j+1] = ' ', ' '
				j++
				inBlock = true
			case hash && b[j] == '#':
				for k := j; k < len(b); k++ {
					b[k] = ' '
				}
				j = len(b)
			}
		}
		out[i] = string(b)
	}
	return out
}

// blockEnd is the 1-based line closing the brace block opened on line i (0-based) of clean
// lines; i+1 when none opens there or it never closes.
func blockEnd(clean []string, i int) int {
	depth, opened := 0, false
	for j := i; j < len(clean); j++ {
		for _, c := range clean[j] {
			switch c {
			case '{':
				depth++
				opened = true
			case '}':
				depth--
			case ';':
				if !opened && j == i {
					return i + 1
				}
			}
			if opened && depth == 0 {
				return j + 1
			}
		}
		if !opened && j > i {
			return i + 1
		}
	}
	return i + 1
}
