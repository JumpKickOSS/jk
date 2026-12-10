package outline

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// compose reads a compose file: each service (a service anchor it defines) with its image, build,
// ports (port anchors it defines, published and target), command and the services it depends on
// (service anchors it uses); then the top-level volumes, networks, configs and secrets. Its
// environment is the envconfig extractor's.
func compose(d *doc, r *node) {
	svcs := r.get("services")
	top := d.add(decl{name: "services", kind: graph.KindModule, sub: "key", line: svcs.line, col: svcs.col, end: svcs.end, sig: "services"})
	for _, s := range svcs.kids {
		if s.key == "" {
			continue
		}
		sig := "service " + s.key
		if img := s.str("image"); img != "" {
			sig += "  image " + img
		}
		sym := d.add(decl{parent: top, name: s.key, kind: graph.KindModule, sub: "service", line: s.line, col: s.col, end: s.end, sig: sig})
		d.anchor(sym, graph.AnchorService, s.key, graph.RelDefines, s.line, s.col)
		d.image(sym, s.get("image"))
		if b := s.get("build"); b != nil {
			ctx, file := b.val, ""
			if ctx == "" {
				ctx, file = b.str("context"), b.str("dockerfile")
			}
			sig := "build " + ctx
			if file != "" {
				sig += " (" + file + ")"
			}
			d.add(decl{parent: sym, name: "build", kind: graph.KindProperty, sub: "build", line: b.line, col: b.col, end: b.end, sig: sig})
			if file != "" {
				d.file(sym, strings.TrimSuffix(strings.TrimPrefix(ctx, "./"), "/")+"/"+file, b.line, 0)
			}
		}
		for _, p := range s.get("ports").items() {
			if t := p.get("target"); t != nil {
				sig := "port " + t.val
				if pub := p.get("published"); pub != nil {
					sig = "port " + pub.val + ":" + t.val
					d.anchor(sym, graph.AnchorPort, pub.val, graph.RelDefines, pub.line, valCol(d, pub))
				}
				d.port(sym, t.val, sig, t, valCol(d, t))
				continue
			}
			// "8080:80", "127.0.0.1:8080:80/tcp", "80": the last part is the container's port.
			spec := p.val
			parts := strings.Split(strings.Split(spec, "/")[0], ":")
			target := parts[len(parts)-1]
			if target == "" {
				continue
			}
			col := valCol(d, p)
			d.port(sym, target, "port "+spec, p, col+strings.LastIndex(spec, target))
			if len(parts) > 1 && parts[len(parts)-2] != "" && numeric(parts[len(parts)-2]) {
				pub := parts[len(parts)-2]
				d.anchor(sym, graph.AnchorPort, pub, graph.RelDefines, p.line, col+strings.Index(spec, pub))
			}
		}
		if c := s.get("command"); c != nil {
			var parts []string
			for _, x := range c.scalars() {
				parts = append(parts, x.val)
			}
			if t := c.text(); len(parts) == 0 && t != "" {
				parts = []string{t}
			}
			if len(parts) > 0 {
				cmd := strings.Join(parts, " ")
				csym := d.add(decl{parent: sym, name: cmd, kind: graph.KindFunction, sub: "command", line: c.line, col: c.col, end: c.end, sig: "command " + cmd})
				d.scriptFiles(csym, cmd, c.line)
			}
		}
		deps := s.get("depends_on")
		for _, x := range deps.scalars() {
			d.anchor(sym, graph.AnchorService, x.val, graph.RelUses, x.line, valCol(d, x))
		}
		if deps != nil && deps.val == "" && len(deps.items()) == 0 {
			for _, x := range deps.kids { // the long form: a map of service names
				d.anchor(sym, graph.AnchorService, x.key, graph.RelUses, x.line, x.col)
			}
		}
	}
	for _, k := range []string{"volumes", "networks", "configs", "secrets"} {
		if n := r.get(k); n != nil {
			sym := d.add(decl{name: k, kind: graph.KindModule, sub: "key", line: n.line, col: n.col, end: n.end, sig: k})
			for _, c := range n.children() {
				if c.key != "" {
					d.add(decl{parent: sym, name: c.key, kind: graph.KindProperty, sub: strings.TrimSuffix(k, "s"), line: c.line, col: c.col, end: c.end, sig: strings.TrimSuffix(k, "s") + " " + c.key})
				}
			}
		}
	}
}
