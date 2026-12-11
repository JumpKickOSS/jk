package syntactic

import (
	"path"
	"strconv"
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
)

// Mounts of TypeScript and JavaScript servers (graph.MountFact): a prefix one file puts on the
// routes of a router another file (or this one) declares. A router's key is its module's path
// ("src/routes/orders", the extension and a trailing /index dropped) and the name it is exported
// as, so the file that imports it and the file that declares it spell it alike; a router variable
// of the file is keyed by its name and mounted on its export's key.
//
// Read: Express and Koa's router use ("/api", router), and Koa's router.routes(); Hono's
// app.route("/api", books); Fastify's register(plugin, { prefix }) with the routes the plugin
// function declares on its instance (its first parameter, in a file that imports fastify); Nest's
// app.setGlobalPrefix("api"), a @Module's controllers and RouterModule.register([{ path, module,
// children }]). The router mounted is a router variable of the file, an import of a relative
// module (import, require, a dynamic import()) or a function written inline (Fastify). A
// computed prefix mounts with its prefix unknown. Not read: a router passed to a function that
// mounts it, path aliases ("@/routes" from tsconfig paths), re-exports (export { r } from "./x"),
// Nest's setGlobalPrefix exclusions and a module imported by another module.

// tsExts are the extensions a module path drops, as an import may leave them off.
var tsExts = setOf(".js", ".ts", ".mjs", ".cjs", ".jsx", ".tsx", ".mts", ".cts")

// tsModKey is the key prefix of the module at workspace path p.
func tsModKey(p string) string {
	if tsExts[path.Ext(p)] {
		p = strings.TrimSuffix(p, path.Ext(p))
	}
	if p == "index" {
		p = ""
	}
	return "ts:" + strings.TrimSuffix(p, "/index")
}

// modKey is this file's module key prefix.
func (g *tsWalker) modKey() string {
	if g.an.modKey == "" {
		g.an.modKey = tsModKey(g.file)
	}
	return g.an.modKey
}

// varScope is the key of a router variable (or plugin function) of the file named name.
func (g *tsWalker) varScope(name string) string { return g.modKey() + "#~" + name }

// nestRoot is the key of the routes of every Nest controller under this file's package root.
func (g *tsWalker) nestRoot() string {
	root, _ := g.opts.tsRoot(g.file)
	return "nest:" + root
}

// importedRel records that the file binds name to export of the relative module spec ("" export:
// the module itself, a namespace import).
func (g *tsWalker) importedRel(name, spec, export string) {
	target, ok := g.relativeTarget(spec)
	if !ok || name == "" {
		return
	}
	if g.an.rel == nil {
		g.an.rel = map[string]string{}
	}
	k := tsModKey(target)
	if export != "" {
		k += "#" + export
	}
	g.an.rel[name] = k
}

// relKey is the key an expression of the file names a router by, "" when it names none: a router
// variable, a plugin function of the file, an import of a relative module (ns.router for a
// namespace import), require("./x") or import("./x") (its default export), x.routes() (Koa) and an
// inline function (Fastify).
func (g *tsWalker) relKey(n *ts.Node) string {
	n = g.unwrap(n)
	switch g.typ(n) {
	case "identifier":
		name := string(g.raw(n))
		if r, ok := g.an.roles[name]; ok && r.server && r.scope != "" {
			return r.scope
		}
		if k := g.an.rel[name]; k != "" && strings.Contains(k, "#") {
			return k
		}
		if g.an.fastify && g.an.pkgs[name] == "" && g.an.rel[name] == "" {
			// A plugin function of the file, which may be declared below its register.
			return g.varScope(name)
		}
	case "member_expression":
		obj, prop := memberParts(n)
		if g.typ(obj) == "identifier" {
			// A namespace import's member, or one of a CommonJS module's exports (require).
			k := g.an.rel[string(g.raw(obj))]
			if base, ok := strings.CutSuffix(k, "#default"); ok {
				k = base
			}
			if k != "" && !strings.Contains(k, "#") {
				return k + "#" + g.text(prop)
			}
		}
	case "call_expression":
		fn := n.Child(0)
		a := g.named(g.field(n, "arguments"))
		if g.typ(fn) == "import" || g.textIs(fn, "require") {
			if len(a) == 1 {
				if s, _, ok := g.stringValue(a[0]); ok {
					if t, ok := g.relativeTarget(s); ok {
						return tsModKey(t) + "#default"
					}
				}
			}
			return ""
		}
		if g.typ(fn) == "member_expression" && len(a) == 0 {
			obj, prop := memberParts(fn)
			if g.textIs(prop, "routes") || g.textIs(prop, "middleware") {
				return g.relKey(obj)
			}
		}
	case "arrow_function", "function_expression", "function":
		if g.an.fastify {
			return g.inlineScope(n)
		}
	}
	return ""
}

// inlineScope is the key of what is written inline at n: a plugin passed to register, a
// RouterModule entry with no module.
func (g *tsWalker) inlineScope(n *ts.Node) string {
	p := n.StartPoint()
	return g.modKey() + "#~@" + strconv.Itoa(int(p.Row)+1) + ":" + strconv.Itoa(int(p.Column)+1)
}

// mountCall records recv.name(args…) when it mounts a router: use and route (Express, Koa, Hono)
// with an optional path first, register (Fastify) with its prefix option. under is the key of the
// router mounted on ("" for one served as it is); it reports whether the call was one.
func (g *tsWalker) mountCall(name string, args []*ts.Node, prefix, under string) bool {
	switch name {
	case "use", "route":
		at := args
		var p *ts.Node
		if len(args) > 1 && g.pathShaped(args[0]) {
			p, at = args[0], args[1:]
		}
		made := false
		for _, a := range at {
			if k := g.relKey(a); k != "" {
				g.mountAt(k, prefix, p, under, a)
				made = true
			}
		}
		return made
	case "register":
		k := g.relKey(args[0])
		if k == "" {
			return false
		}
		var p *ts.Node
		if len(args) > 1 {
			if g.typ(args[1]) != "object" {
				g.b.Mount(graph.MountFact{Scope: k, Under: under, Unknown: true, Span: span(args[0])})
				return true
			}
			p = g.option(args[1], "prefix")
		}
		g.mountAt(k, prefix, p, under, args[0])
		return true
	}
	return false
}

// pathShaped reports whether use's first argument reads as the path a router is mounted at
// rather than a middleware: a string, a template, a concatenation, a const of the file holding a
// string, or a member (config.prefix, computed).
func (g *tsWalker) pathShaped(n *ts.Node) bool {
	n = g.unwrap(n)
	switch g.typ(n) {
	case "string", "template_string", "binary_expression", "member_expression":
		return g.relKey(n) == ""
	case "identifier":
		return g.an.consts[string(g.raw(n))] != ""
	}
	return false
}

// mountAt records the router keyed k mounted at the path p (nil for none) after the mounting
// router's own prefix, on under.
func (g *tsWalker) mountAt(k, prefix string, p *ts.Node, under string, at *ts.Node) {
	if k == under {
		return
	}
	m := graph.MountFact{Scope: k, Under: under, Span: span(at)}
	if p != nil {
		s := g.url(p)
		if strings.Contains(s, hole) {
			m.Unknown = true
			g.b.Mount(m)
			return
		}
		prefix = strings.TrimSuffix(prefix, "/") + "/" + strings.TrimPrefix(s, "/")
	}
	m.Prefix = mountPrefix(prefix)
	g.b.Mount(m)
}

// pluginParam gives a Fastify plugin function's first parameter, in a file that imports fastify,
// the role of the router it is: a function of the module (declared, a variable's value or the
// default export) or one written inline as register's argument. Its routes are inferred. The
// returned func restores the role the name had.
func (g *tsWalker) pluginParam(n *ts.Node) func() {
	if !g.an.fastify {
		return nil
	}
	ps := g.named(g.field(n, "parameters"))
	if len(ps) == 0 {
		return nil
	}
	id := ps[0]
	if t := g.typ(id); t == "required_parameter" || t == "optional_parameter" {
		id = g.field(id, "pattern")
	}
	if g.typ(id) != "identifier" {
		return nil
	}
	scope := ""
	parent := n.Parent()
	switch {
	case g.typ(n) == "function_declaration" && topLevel(parent):
		name := g.text(g.name(n))
		g.plugin(name)
		scope = g.varScope(name)
	case g.typ(parent) == "variable_declarator" && parent.Parent() != nil && topLevel(parent.Parent().Parent()):
		if v := g.name(parent); g.typ(v) == "identifier" {
			g.plugin(g.text(v))
			scope = g.varScope(g.text(v))
		}
	case g.typ(parent) == "export_statement":
		if nm := g.name(n); nm != nil {
			g.plugin(g.text(nm))
			scope = g.varScope(g.text(nm))
		} else {
			scope = g.modKey() + "#default"
		}
	case g.typ(parent) == "arguments":
		if c := parent.Parent(); g.typ(c) == "call_expression" && g.typ(c.Child(0)) == "member_expression" {
			if _, prop := memberParts(c.Child(0)); g.textIs(prop, "register") {
				scope = g.inlineScope(n)
			}
		}
	}
	if scope == "" {
		return nil
	}
	name := g.text(id)
	old, had := g.an.roles[name]
	if g.an.roles == nil {
		g.an.roles = map[string]tsRole{}
	}
	g.an.roles[name] = tsRole{server: true, param: true, scope: scope}
	return func() {
		if had {
			g.an.roles[name] = old
		} else {
			delete(g.an.roles, name)
		}
	}
}

// topLevel reports whether a declaration whose parent is p is the module's.
func topLevel(p *ts.Node) bool {
	if p != nil && p.Type(nil) == "export_statement" {
		p = p.Parent()
	}
	return p != nil && p.Parent() == nil
}

func (g *tsWalker) plugin(name string) {
	if g.an.plugins == nil {
		g.an.plugins = map[string]bool{}
	}
	g.an.plugins[name] = true
}

// exportMounts mounts each router variable and plugin function the module exports on its
// export's key: export const r, export default r, export { r as x }, module.exports = r and
// exports.x = r.
func (g *tsWalker) exportMounts(stmts []*ts.Node) {
	if len(g.an.roles) == 0 && len(g.an.plugins) == 0 {
		return
	}
	mount := func(local *ts.Node, export string) {
		if g.typ(local) != "identifier" {
			return
		}
		name := g.text(local)
		k := ""
		if r, ok := g.an.roles[name]; ok && r.server && r.scope != "" {
			k = r.scope
		} else if g.an.plugins[name] {
			k = g.varScope(name)
		}
		if k != "" {
			g.b.Mount(graph.MountFact{Scope: k, Under: g.modKey() + "#" + export, Span: span(local)})
		}
	}
	for _, s := range stmts {
		switch g.typ(s) {
		case "export_statement":
			if g.field(s, "source") != nil {
				continue
			}
			if d := g.field(s, "declaration"); d != nil {
				if g.hasToken(s, "default") {
					mount(g.name(d), "default")
					continue
				}
				switch g.typ(d) {
				case "lexical_declaration", "variable_declaration":
					for _, vd := range g.named(d) {
						if id := g.name(vd); g.typ(id) == "identifier" {
							mount(id, g.text(id))
						}
					}
				case "function_declaration":
					if id := g.name(d); id != nil {
						mount(id, g.text(id))
					}
				}
				continue
			}
			if ec := g.firstOf(s, "export_clause"); ec != nil {
				for _, sp := range g.named(ec) {
					id, as := g.name(sp), g.field(sp, "alias")
					if as == nil {
						as = id
					}
					if id != nil {
						mount(id, strings.Trim(g.text(as), `'"`))
					}
				}
				continue
			}
			if v := g.unwrap(g.field(s, "value")); v != nil {
				if g.typ(v) != "identifier" {
					v = g.name(v)
				}
				mount(v, "default")
			} else if d := g.firstOf(s, "function_declaration"); d != nil {
				mount(g.name(d), "default")
			}
		case "expression_statement":
			c := g.named(s)
			if len(c) != 1 || g.typ(c[0]) != "assignment_expression" {
				continue
			}
			left, right := g.unwrap(g.field(c[0], "left")), g.unwrap(g.field(c[0], "right"))
			switch {
			case g.textIs(left, "module.exports"):
				mount(right, "default")
			case g.typ(left) == "member_expression":
				obj, prop := memberParts(left)
				if g.textIs(obj, "exports") || g.textIs(obj, "module.exports") {
					mount(right, g.text(prop))
				}
			}
		}
	}
}

// nestClass records what a Nest class says of mounts: a controller (scope its key) is served
// under the global prefix while no module mounts it; a @Module({ controllers }) mounts its
// controllers on itself, and itself under the global prefix while no RouterModule mounts it. It
// is the controller's key, "" for a class that is none.
func (g *tsWalker) nestClass(n *ts.Node, controller bool) string {
	name := "default"
	if id := g.nameOf(n); id != nil {
		name = g.text(id)
	}
	key := g.modKey() + "#" + name
	if controller {
		g.b.Mount(graph.MountFact{Scope: key, Under: g.nestRoot(), Fallback: true, Span: span(n)})
		return key
	}
	look := []*ts.Node{n}
	if p := n.Parent(); p != nil && g.typ(p) == "export_statement" {
		look = append(look, p)
	}
	for _, x := range look {
		for i := 0; i < x.ChildCount(); i++ {
			d := x.Child(i)
			if g.typ(d) != "decorator" {
				continue
			}
			call := g.firstOf(d, "call_expression")
			if !g.textIs(g.field(call, "function"), "Module") {
				continue
			}
			a := g.named(g.field(call, "arguments"))
			if len(a) == 0 {
				return ""
			}
			// The decorator of an exported class is the export's, which the walk passes over.
			if imps := g.option(a[0], "imports"); g.typ(imps) == "array" {
				for _, c := range g.named(imps) {
					if fn := g.field(c, "function"); g.typ(c) == "call_expression" && g.textIs(fn, "RouterModule.register") {
						if ra := g.named(g.field(c, "arguments")); len(ra) > 0 {
							g.nestTree(ra[0], g.nestRoot())
						}
					}
				}
			}
			ctls := g.option(a[0], "controllers")
			if g.typ(ctls) != "array" {
				return ""
			}
			g.b.Mount(graph.MountFact{Scope: key, Under: g.nestRoot(), Fallback: true, Span: span(n)})
			for _, c := range g.named(ctls) {
				if k := g.nestKey(c); k != "" {
					g.b.Mount(graph.MountFact{Scope: k, Under: key, Span: span(c)})
				}
			}
			return ""
		}
	}
	return ""
}

// nestKey is the key of a Nest class an expression names: an import of a relative module, or a
// class of this file.
func (g *tsWalker) nestKey(n *ts.Node) string {
	if g.typ(n) != "identifier" {
		return ""
	}
	if k := g.an.rel[g.text(n)]; k != "" {
		return k
	}
	return g.modKey() + "#" + g.text(n)
}

// nestCall records Nest's mounts made by calls: app.setGlobalPrefix("api") and
// RouterModule.register([{ path, module, children }]). It reports whether the call was one.
func (g *tsWalker) nestCall(obj *ts.Node, name string, args []*ts.Node) bool {
	switch {
	case name == "setGlobalPrefix":
		m := graph.MountFact{Scope: g.nestRoot(), Span: span(args[0])}
		if s, _, ok := g.stringValue(args[0]); ok {
			m.Prefix = mountPrefix(s)
		} else {
			m.Unknown = true
		}
		g.b.Mount(m)
		return true
	case name == "register" && g.textIs(obj, "RouterModule"):
		g.nestTree(args[0], g.nestRoot())
		return true
	}
	return false
}

// nestTree mounts each { path, module, children } of a RouterModule's routes on under.
func (g *tsWalker) nestTree(list *ts.Node, under string) {
	if g.typ(list) != "array" {
		return
	}
	for _, r := range g.named(list) {
		if g.typ(r) == "identifier" {
			g.b.Mount(graph.MountFact{Scope: g.nestKey(r), Under: under, Span: span(r)})
			continue
		}
		if g.typ(r) != "object" {
			continue
		}
		p := g.option(r, "path")
		key := g.nestKey(g.option(r, "module"))
		if key == "" {
			key = g.inlineScope(r) // an entry with no module: its children are under its path
		}
		m := graph.MountFact{Scope: key, Under: under, Span: span(r)}
		if p != nil {
			if s, _, ok := g.stringValue(p); ok {
				m.Prefix = mountPrefix(s)
			} else {
				m.Unknown = true
			}
		}
		g.b.Mount(m)
		g.nestTree(g.option(r, "children"), key)
	}
}
