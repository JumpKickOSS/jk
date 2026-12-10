package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// hclFormat reads HCL (*.tf, *.tfvars, *.hcl): its blocks, nested, by their type and labels
// (resource "aws_s3_bucket" "logs" as aws_s3_bucket.logs, variable "region" as var.region), with
// their extents, and the attributes of the top blocks. A variable is set from the environment as
// TF_VAR_<name> (an environment anchor it uses); an image attribute names an image it uses; a
// module's local source names a directory.
var hclFormat = format{
	name:  "hcl",
	kind:  kind("infrastructure"),
	rules: []graph.Rule{{Glob: "*.tf", Fold: true}, {Glob: "*.tfvars", Fold: true}, {Glob: "*.hcl", Fold: true}},
	read:  hcl,
}

var (
	hclBlock = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^\s*([A-Za-z_][\w-]*)((?:\s+(?:"[^"]*"|[A-Za-z_][\w-]*))*)\s*\{`)
	})
	hclAttr  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*([A-Za-z_][\w-]*)\s*=\s*(.*)$`) })
	hclLabel = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`"([^"]*)"|([A-Za-z_][\w-]*)`) })
)

// attrOf is hclAttr's match of l, tried only on a line with "=".
func attrOf(l string) []int {
	if strings.IndexByte(l, '=') < 0 {
		return nil
	}
	return hclAttr().FindStringSubmatchIndex(l)
}

func hcl(d *doc) {
	clean := cStyleLines(d, true)
	type open struct {
		sym, typ string
		depth    int
	}
	var stack []open
	depth := 0
	heredoc := ""
	for i, l := range clean {
		n := i + 1
		if heredoc != "" {
			if strings.TrimSpace(l) == heredoc {
				heredoc = ""
			}
			continue
		}
		for len(stack) > 0 && depth <= stack[len(stack)-1].depth {
			stack = stack[:len(stack)-1]
		}
		parent, ptyp, direct := "", "", depth == 0
		if len(stack) > 0 {
			top := stack[len(stack)-1]
			parent, ptyp, direct = top.sym, top.typ, depth == top.depth+1
		}
		var m []int
		if strings.IndexByte(l, '{') > 0 {
			m = hclBlock().FindStringSubmatchIndex(l)
		}
		if m != nil {
			typ := l[m[2]:m[3]]
			var labels []string
			for _, lm := range hclLabel().FindAllStringSubmatch(l[m[4]:m[5]], -1) {
				labels = append(labels, lm[1]+lm[2])
			}
			name := typ
			switch {
			case len(labels) == 0:
			case typ == "resource" || typ == "data":
				name = strings.Join(labels, ".")
				if typ == "data" {
					name = "data." + name
				}
			case typ == "variable":
				name = "var." + labels[0]
			case typ == "module":
				name = "module." + labels[0]
			case typ == "output", typ == "provider":
				name = typ + "." + labels[0]
			default:
				name = typ + "." + strings.Join(labels, ".")
			}
			k := graph.KindModule
			if typ == "variable" || typ == "output" || typ == "locals" {
				k = graph.KindVariable
			}
			sig := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(d.line(n)), "{"))
			sym := d.add(decl{parent: parent, name: name, kind: k, sub: typ, line: n, col: m[2] + 1, end: blockEnd(clean, i), sig: sig})
			if typ == "variable" && len(labels) > 0 && parent == "" {
				d.anchor(sym, graph.AnchorEnv, "TF_VAR_"+labels[0], graph.RelUses, n, d.col(n, labels[0], 0))
			}
			stack = append(stack, open{sym, typ, depth})
		} else if m := attrOf(l); m != nil {
			key, val := l[m[2]:m[3]], strings.TrimSpace(d.line(n)[m[4]:])
			v := unquote(strings.TrimSuffix(val, ","))
			switch {
			case !direct: // inside a map value
			case len(stack) == 0:
				// A tfvars file: each assignment sets a variable.
				d.add(decl{name: key, kind: graph.KindVariable, sub: "attribute", line: n, col: m[2] + 1, sig: cutText(strings.TrimSpace(d.line(n)), 120)})
			case len(stack) == 1 || ptyp == "locals":
				d.add(decl{parent: parent, name: key, kind: graph.KindProperty, sub: "attribute", line: n, col: m[2] + 1, sig: cutText(strings.TrimSpace(d.line(n)), 120)})
			}
			if key == "image" && strings.HasPrefix(val, `"`) && imageRef(v) {
				d.anchor(parent, graph.AnchorImage, v, graph.RelUses, n, d.col(n, v, m[4]))
			}
			if key == "source" && ptyp == "module" && (strings.HasPrefix(v, "./") || strings.HasPrefix(v, "../")) {
				d.file(parent, v, n, d.col(n, v, m[4]))
			}
			if h := strings.Index(val, "<<"); h >= 0 {
				heredoc = strings.TrimSpace(strings.TrimPrefix(val[h+2:], "-"))
			}
		}
		depth += strings.Count(l, "{") - strings.Count(l, "}")
	}
}
