package syntactic

import (
	"strings"

	ts "github.com/odvcencio/gotreesitter"

	"jumpkick.build/jk/internal/graph"
)

// Mounts of Java servers (graph.MountFact): the routes a module's Spring, Micronaut and JAX-RS
// annotations (and Spring's functional routes) declare are on the module's router, keyed by the
// framework and the module's root (the directory above src/main): "spring:shop", "jaxrs:shop",
// "micronaut:shop". What prefixes them is the module's configuration's (envconfig, which keys its
// mounts alike: the servlet context path, "servlet:shop", under which Spring MVC's servlet path,
// WebFlux's base path and Jersey's application path are) or, for JAX-RS, an @ApplicationPath on
// a class of the module (under the servlet context path). Helidon, Javalin and Vert.x routes are
// not keyed: their context path is set in code, which is not read.

// moduleRoot is the module root of the file at p: the directory above its src/main, ok false when
// it is under none.
func moduleRoot(p string) (string, bool) {
	i := strings.Index("/"+p, "/src/main/")
	if i < 0 {
		return "", false
	}
	if i == 0 {
		return "", true
	}
	return p[:i-1], true
}

// moduleScope is the key of framework w's router of the file's module, "" for one not keyed.
func (j *javaWalker) moduleScope(w jWeb) string {
	kind := ""
	switch {
	case w&(jSpring|jSpringFn) != 0:
		kind = "spring:"
	case w&jJaxRS != 0:
		kind = "jaxrs:"
	case w&jMicronaut != 0:
		kind = "micronaut:"
	default:
		return ""
	}
	root, ok := moduleRoot(j.b.Path())
	if !ok {
		return ""
	}
	return kind + root
}

// applicationPath records JAX-RS's @ApplicationPath("api") as the module's JAX-RS prefix.
func (j *javaWalker) applicationPath(a *ts.Node) {
	k := j.moduleScope(jJaxRS)
	if k == "" {
		return
	}
	root, _ := moduleRoot(j.b.Path())
	m := graph.MountFact{Scope: k, Under: "servlet:" + root, Span: span(a)}
	if s := j.annoStrings(a, "value"); len(s) == 1 && s[0].at != nil {
		m.Prefix = mountPrefix(s[0].s)
	} else {
		m.Unknown = true
	}
	j.b.Mount(m)
}
