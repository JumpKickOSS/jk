// Package gin is a stand-in for the router's API the fixture uses.
package gin

// Context is a request's.
type Context struct{}

// HandlerFunc handles a request.
type HandlerFunc func(*Context)

// RouterGroup is a group of routes under a prefix.
type RouterGroup struct{ prefix string }

// Engine is the root group.
type Engine struct{ RouterGroup }

// New is an engine.
func New() *Engine { return &Engine{} }

// Group is a group under p.
func (g *RouterGroup) Group(p string, h ...HandlerFunc) *RouterGroup {
	return &RouterGroup{prefix: g.prefix + p}
}

// GET declares a route.
func (g *RouterGroup) GET(p string, h ...HandlerFunc) {}

// POST declares a route.
func (g *RouterGroup) POST(p string, h ...HandlerFunc) {}

// DELETE declares a route.
func (g *RouterGroup) DELETE(p string, h ...HandlerFunc) {}
