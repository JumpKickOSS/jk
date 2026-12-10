package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

var httpMethods = map[string]bool{"get": true, "put": true, "post": true, "delete": true, "options": true, "head": true, "patch": true, "trace": true}

// openAPI reads an OpenAPI or Swagger document: the API by its title, each operation as
// "METHOD /path" with its operationId and summary, and each schema of its components (or
// definitions). With routes (a JSON document: the envconfig extractor reads YAML ones) each
// operation defines its route anchor.
func openAPI(d *doc, r *node, routes bool) {
	title := r.at("info", "title")
	name := "api"
	if title != nil && title.val != "" {
		name = title.val
	}
	first, last := spanOf(r.kids)
	ver := r.str("openapi")
	if ver == "" {
		ver = "swagger " + r.str("swagger")
	}
	api := d.add(decl{name: name, kind: graph.KindModule, sub: "api", line: first, col: valCol(d, title), end: last, sig: "api " + name + " (openapi " + ver + ")"})
	for _, p := range r.get("paths").children() {
		if !strings.HasPrefix(p.key, "/") {
			continue
		}
		for _, m := range p.kids {
			if !httpMethods[m.key] {
				continue
			}
			op := strings.ToUpper(m.key) + " " + p.key
			sig := "operation " + op
			if id := m.str("operationId"); id != "" {
				sig += "  " + id
			}
			if sum := m.str("summary"); sum != "" {
				sig += ": " + sum
			}
			sym := d.add(decl{parent: api, name: op, kind: graph.KindFunction, sub: "operation", line: m.line, col: m.col, end: m.end, sig: sig})
			if routes {
				d.anchor(sym, graph.AnchorRoute, op, graph.RelDefines, m.line, m.col)
			}
		}
	}
	schemas := r.at("components", "schemas")
	if schemas == nil {
		schemas = r.get("definitions")
	}
	for _, s := range schemas.children() {
		if s.key != "" {
			d.add(decl{parent: api, name: s.key, kind: graph.KindType, sub: "schema", line: s.line, col: s.col, end: s.end, sig: "schema " + s.key})
		}
	}
}

// helmChart reads a Helm chart's Chart.yaml: the chart, its version and app version, and its
// dependencies.
func helmChart(d *doc, r *node) {
	name := r.get("name")
	if name == nil {
		generic(d, "", r, 1)
		return
	}
	first, last := spanOf(r.kids)
	sig := "chart " + name.val
	if v := r.str("version"); v != "" {
		sig += " " + v
	}
	if v := r.str("appVersion"); v != "" {
		sig += " (app " + v + ")"
	}
	chart := d.add(decl{name: name.val, kind: graph.KindModule, sub: "chart", line: first, col: valCol(d, name), end: last, sig: sig})
	for _, dep := range r.get("dependencies").items() {
		n := dep.get("name")
		if n == nil {
			continue
		}
		sig := "dependency " + n.val
		if v := dep.str("version"); v != "" {
			sig += " " + v
		}
		if repo := dep.str("repository"); repo != "" {
			sig += " from " + repo
		}
		d.add(decl{parent: chart, name: n.val, kind: graph.KindModule, sub: "dependency", line: dep.line, col: valCol(d, n), end: dep.end, sig: sig})
	}
}

// maxValues bounds the configuration keys one values file defines.
const maxValues = 1000

// helmValues reads a Helm values file's keys as configuration keys it defines, by their dotted
// paths ("image.repository"): a chart's templates read them as .Values.image.repository.
func helmValues(d *doc, n *node, prefix []string) {
	for _, c := range n.children() {
		if c.key == "" {
			continue
		}
		p := append(prefix, c.key)
		if d.valuesKeys < maxValues {
			d.anchor("", graph.AnchorConfig, strings.Join(p, "."), graph.RelDefines, c.line, c.col)
			d.valuesKeys++
		}
		helmValues(d, c, p)
	}
}

var valuesRef = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\.Values\.([A-Za-z_][\w]*(?:\.[A-Za-z_][\w]*)*)`) })

// helmTemplate reads a chart template's .Values.x.y as uses of the configuration key x.y.
func helmTemplate(d *doc) {
	for i, l := range d.lines {
		if !strings.Contains(l, ".Values.") {
			continue
		}
		for _, m := range valuesRef().FindAllStringSubmatchIndex(l, -1) {
			d.anchor("", graph.AnchorConfig, l[m[2]:m[3]], graph.RelUses, i+1, m[2]+1)
		}
	}
}
