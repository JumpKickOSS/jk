package outline

import (
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// kube reads one Kubernetes object (a document with apiVersion and kind): the object as Kind/name;
// for a workload, each container with its image, ports, environment names, environment sources
// and command; for a Service, its name (a service anchor it defines) and ports; for a ConfigMap or
// Secret, its keys (never their values), those named as environment variables defining them;
// for an Ingress, the services it routes to; for any other kind, the keys of its spec. The
// environment names a container sets are the envconfig extractor's anchors.
func kube(d *doc, r *node) {
	k := r.str("kind")
	meta := r.get("metadata")
	name := meta.str("name")
	label := k
	if name != "" {
		label += "/" + name
	}
	first, last := spanOf(r.kids)
	kn := r.get("kind")
	sig := k + " " + name
	if ns := meta.str("namespace"); ns != "" {
		sig += " (namespace " + ns + ")"
	}
	obj := d.add(decl{name: label, kind: graph.KindModule, sub: strings.ToLower(k), line: first, col: valCol(d, kn), end: last, sig: sig})
	if n := meta.get("name"); n != nil && k == "Service" && imageRef(name) {
		d.anchor(obj, graph.AnchorService, name, graph.RelDefines, n.line, valCol(d, n))
	}
	spec := r.get("spec")
	switch k {
	case "Service":
		for _, p := range spec.get("ports").items() {
			pn := p.get("port")
			if pn == nil {
				continue
			}
			sig := "port " + pn.val
			if t := p.get("targetPort"); t != nil {
				sig += " → " + t.val
				if numeric(t.val) {
					d.anchor(obj, graph.AnchorPort, t.val, graph.RelUses, t.line, valCol(d, t))
				}
			}
			if pr := p.str("protocol"); pr != "" {
				sig += "/" + pr
			}
			d.port(obj, pn.val, sig, pn, valCol(d, pn))
		}
		return
	case "ConfigMap", "Secret":
		for _, sec := range []string{"data", "stringData"} {
			for _, c := range r.get(sec).children() {
				sym := d.add(decl{parent: obj, name: c.key, kind: graph.KindProperty, sub: "key", line: c.line, col: c.col, end: c.end, sig: sec + " " + c.key})
				if envconfig.IsEnvName(c.key) {
					d.anchor(sym, graph.AnchorEnv, c.key, graph.RelDefines, c.line, c.col)
				}
			}
		}
		return
	case "Ingress":
		for _, rule := range spec.get("rules").items() {
			for _, p := range rule.at("http", "paths").items() {
				svc := p.at("backend", "service", "name")
				if svc == nil {
					svc = p.at("backend", "serviceName")
				}
				if svc == nil || svc.val == "" {
					continue
				}
				route := p.str("path")
				sym := d.add(decl{parent: obj, name: route, kind: graph.KindProperty, sub: "path", line: p.line, col: valCol(d, p.get("path")), end: p.end,
					sig: "path " + route + " → service " + svc.val})
				d.anchor(sym, graph.AnchorService, svc.val, graph.RelUses, svc.line, valCol(d, svc))
			}
		}
		return
	}
	pod := podSpec(k, spec)
	if pod == nil {
		generic(d, obj, spec, 0)
		return
	}
	for _, list := range []string{"initContainers", "containers"} {
		for _, c := range pod.get(list).items() {
			container(d, obj, c, list == "initContainers")
		}
	}
}

// podSpec is a workload's pod template spec (spec for a Pod).
func podSpec(kind string, spec *node) *node {
	switch kind {
	case "Pod":
		return spec
	case "CronJob":
		return spec.at("jobTemplate", "spec", "template", "spec")
	}
	if t := spec.at("template", "spec"); t != nil && (t.get("containers") != nil || t.get("initContainers") != nil) {
		return t
	}
	return nil
}

// container records one container of a pod spec and what it is made of.
func container(d *doc, parent string, c *node, init bool) {
	name := c.str("name")
	sub := "container"
	if init {
		sub = "init container"
	}
	sig := sub + " " + name
	if img := c.str("image"); img != "" {
		sig += "  image " + img
	}
	sym := d.add(decl{parent: parent, name: name, kind: graph.KindType, sub: sub, line: c.line, col: valCol(d, c.get("name")), end: c.end, sig: sig})
	d.image(sym, c.get("image"))
	for _, k := range []string{"command", "args"} {
		if n := c.get(k); n != nil {
			var parts []string
			for _, s := range n.scalars() {
				parts = append(parts, s.val)
			}
			if len(parts) > 0 {
				d.add(decl{parent: sym, name: strings.Join(parts, " "), kind: graph.KindProperty, sub: k, line: n.line, col: n.col, end: n.end, sig: k + " " + strings.Join(parts, " ")})
			}
		}
	}
	for _, p := range c.get("ports").items() {
		cp := p.get("containerPort")
		if cp == nil {
			continue
		}
		sig := "port " + cp.val
		if pr := p.str("protocol"); pr != "" {
			sig += "/" + pr
		}
		if pn := p.str("name"); pn != "" {
			sig += " (" + pn + ")"
		}
		d.port(sym, cp.val, sig, cp, valCol(d, cp))
	}
	for _, e := range c.get("env").items() {
		n := e.get("name")
		if n == nil || n.val == "" {
			continue
		}
		sig := "env " + n.val
		if ref := e.at("valueFrom", "configMapKeyRef"); ref != nil {
			sig += " from config map " + ref.str("name") + " key " + ref.str("key")
		} else if ref := e.at("valueFrom", "secretKeyRef"); ref != nil {
			sig += " from secret " + ref.str("name") + " key " + ref.str("key")
		}
		d.add(decl{parent: sym, name: n.val, kind: graph.KindVariable, sub: "env", line: n.line, col: valCol(d, n), end: e.end, sig: sig})
	}
	for _, e := range c.get("envFrom").items() {
		for _, k := range []string{"configMapRef", "secretRef"} {
			if ref := e.get(k); ref != nil {
				n := ref.get("name")
				if n == nil {
					continue
				}
				d.add(decl{parent: sym, name: n.val, kind: graph.KindVariable, sub: "env from", line: n.line, col: valCol(d, n), end: e.end,
					sig: "env from " + strings.TrimSuffix(k, "Ref") + " " + n.val})
			}
		}
	}
}

func numeric(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}
