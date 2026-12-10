package outline

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// dockerfileFormat reads a container build file (Dockerfile, Containerfile, *.dockerfile): each
// stage from its FROM to the next, by its name or image (the image an anchor it uses, unless it is
// an earlier stage), and in it the ports it exposes (port anchors it defines), its ENV and ARG
// names, RUN commands, ENTRYPOINT, CMD and HEALTHCHECK, and the files COPY and ADD take from the
// context by path (taken as the file's own directory). The variables it sets and reads are the envconfig extractor's anchors.
var dockerfileFormat = format{
	name:  "dockerfile",
	kind:  kind("container"),
	rules: []graph.Rule{{Match: base(envconfig.IsDockerfile)}},
	read:  dockerfile,
}

// logical is one instruction: its first line, its text with continuations joined, and its last
// line.
type logical struct {
	line, end int
	text      string
}

// logicalLines joins lines ending in a backslash with the next, leaving out comment lines.
func logicalLines(d *doc, comment string) []logical {
	var out []logical
	for i := 0; i < len(d.lines); i++ {
		t := strings.TrimSpace(d.lines[i])
		if t == "" || strings.HasPrefix(t, comment) {
			continue
		}
		l := logical{line: i + 1, end: i + 1}
		for strings.HasSuffix(t, "\\") && i+1 < len(d.lines) {
			i++
			next := strings.TrimSpace(d.lines[i])
			if strings.HasPrefix(next, comment) {
				continue
			}
			t = strings.TrimSpace(strings.TrimSuffix(t, "\\")) + " " + next
			l.end = i + 1
		}
		l.text = t
		out = append(out, l)
	}
	return out
}

func dockerfile(d *doc) {
	ls := logicalLines(d, "#")
	stages := map[string]bool{}
	var stage string
	// Each stage ends where the next begins: find the starts first.
	var starts []int
	for i, l := range ls {
		if ins, _, _ := strings.Cut(l.text, " "); strings.EqualFold(ins, "FROM") {
			starts = append(starts, i)
		}
	}
	endOf := func(i int) int {
		for _, s := range starts {
			if s > i {
				return ls[s].line - 1
			}
		}
		return len(d.lines)
	}
	for i, l := range ls {
		ins, rest, _ := strings.Cut(l.text, " ")
		rest = strings.TrimSpace(rest)
		ins = strings.ToUpper(ins)
		switch ins {
		case "FROM":
			fields := strings.Fields(rest)
			var img, as string
			for j := 0; j < len(fields); j++ {
				switch f := fields[j]; {
				case strings.HasPrefix(f, "--"):
				case strings.EqualFold(f, "AS") && j+1 < len(fields):
					as = fields[j+1]
					j++
				case img == "":
					img = f
				}
			}
			name := as
			if name == "" {
				name = img
			}
			sig := "stage FROM " + img
			if as != "" {
				sig = "stage " + as + " FROM " + img
			}
			stage = d.add(decl{name: name, kind: graph.KindModule, sub: "stage", line: l.line, col: d.col(l.line, name, len("FROM")), end: endOf(i), sig: sig})
			if img != "" && !stages[strings.ToLower(img)] && imageRef(img) && !strings.EqualFold(img, "scratch") {
				d.anchor(stage, graph.AnchorImage, img, graph.RelUses, l.line, d.col(l.line, img, len("FROM")))
			}
			if as != "" {
				stages[strings.ToLower(as)] = true
			}
		case "EXPOSE":
			for _, p := range strings.Fields(rest) {
				num, _, _ := strings.Cut(p, "/")
				if numeric(num) {
					col := d.col(l.line, p, len("EXPOSE"))
					sym := d.add(decl{parent: stage, name: num, kind: graph.KindProperty, sub: "port", line: l.line, col: col, sig: "EXPOSE " + p})
					d.anchor(sym, graph.AnchorPort, num, graph.RelDefines, l.line, col)
				}
			}
		case "ENV", "ARG":
			for _, name := range instructionNames(rest) {
				d.add(decl{parent: stage, name: name, kind: graph.KindVariable, sub: strings.ToLower(ins), line: l.line, col: d.col(l.line, name, len(ins)), sig: ins + " " + name})
			}
		case "RUN", "ENTRYPOINT", "CMD", "HEALTHCHECK":
			sym := d.add(decl{parent: stage, name: rest, kind: graph.KindFunction, sub: strings.ToLower(ins), line: l.line, col: d.col(l.line, strings.TrimSpace(rest), len(ins)), end: l.end, sig: ins + " " + rest})
			d.scriptFiles(sym, execForm(rest), l.line)
		case "COPY", "ADD":
			args := strings.Fields(rest)
			var srcs []string
			from := ""
			for _, a := range args {
				if v, ok := strings.CutPrefix(a, "--from="); ok {
					from = v
					continue
				}
				if !strings.HasPrefix(a, "--") {
					srcs = append(srcs, a)
				}
			}
			if from != "" && !stages[strings.ToLower(from)] && !numeric(from) && imageRef(from) {
				d.anchor(stage, graph.AnchorImage, from, graph.RelUses, l.line, d.col(l.line, from, 0))
			}
			if from == "" && len(srcs) > 1 && !strings.HasPrefix(srcs[0], "[") {
				for _, s := range srcs[:len(srcs)-1] {
					if !strings.Contains(s, "://") {
						// The build context is most often the file's own directory.
						d.file(stage, strings.TrimPrefix(strings.TrimSuffix(s, "/"), "./"), l.line, d.col(l.line, s, len(ins)))
					}
				}
			}
		}
	}
}

// instructionNames are the names an ENV or ARG instruction sets: "A=1 B=2", "A 1", "A".
func instructionNames(rest string) []string {
	var out []string
	if !strings.Contains(rest, "=") {
		if f := strings.Fields(rest); len(f) > 0 {
			out = append(out, f[0])
		}
		return out
	}
	for _, f := range strings.Fields(rest) {
		if name, _, ok := strings.Cut(f, "="); ok && name != "" && !strings.ContainsAny(name, "\"'") {
			out = append(out, name)
		}
	}
	return out
}

// execForm is the command of an exec form (["sh", "run.sh"]) as one line, else rest.
func execForm(rest string) string {
	if !strings.HasPrefix(rest, "[") {
		return rest
	}
	var parts []string
	for _, e := range flowList(rest) {
		parts = append(parts, unquote(e))
	}
	return strings.Join(parts, " ")
}
