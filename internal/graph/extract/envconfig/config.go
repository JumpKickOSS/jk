package envconfig

import (
	"path"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// MaxKeys is how many keys one file may define before the rest are dropped.
const MaxKeys = 1000

var (
	// boundConfigRE names the files whose keys a framework binds into the
	// program by name (application*.yml, bootstrap-prod.properties, the
	// convention relaxed binding uses): their keys are config anchors.
	boundConfigRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?:^|/)(?:application|bootstrap)(?:-[\w.-]+)?\.(?:ya?ml|properties)$`)
	})
	placeholderRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{([A-Za-z0-9_.\-\[\]]+)(?::[^}]*)?\}`) })
	yamlKeyRE     = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^(\s*)(?:-\s+)?([^#\s'"][^:#]*?|'[^']*'|"[^"]*")\s*:(?:\s+(.*))?$`)
	})
	listItemRE     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*-\s+\S`) })
	envEntryRE     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*-\s+[A-Z_][A-Z0-9_]*\s*(?:=|$)`) })
	openAPIRE      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?m)^(?:openapi|swagger)\s*:`) })
	httpMethods    = map[string]bool{"GET": true, "POST": true, "PUT": true, "DELETE": true, "PATCH": true, "HEAD": true, "OPTIONS": true, "TRACE": true}
	leadingSpaceRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*`) })
)

// IsBoundConfig reports whether the file at p is one whose keys the program
// binds by name: application*.{yml,yaml,properties} or bootstrap*.
func IsBoundConfig(p string) bool { return boundConfigRE().MatchString(p) }

// yaml reads a YAML file. In a bound config file every leaf key is a config
// anchor the file defines (by its dotted path), and a ${VAR} placeholder is a
// declared read of that variable. In any other file keys are not anchors (a
// data file's keys would bury the code they configure): env:/environment:
// keys and Kubernetes env names set variables, $VAR reads one (inferred), and
// a ${key} placeholder is a config key mention. An OpenAPI document's
// paths → /route → method defines that route. Placeholders in every file
// mention config keys.
func yaml(b *graph.Builder, lines []string) {
	bound := IsBoundConfig(b.Path())
	openAPI := false
	for _, l := range lines {
		if openAPIRE().MatchString(l) {
			openAPI = true
			break
		}
	}
	var indents []int
	var path []string
	ctx := contextPaths(b.Path())
	defer ctx.emit(b)
	pop := func(indent int) {
		for len(indents) > 0 && indents[len(indents)-1] >= indent {
			indents = indents[:len(indents)-1]
			path = path[:len(path)-1]
		}
	}
	keys := 0
	for i, line := range lines {
		n := i + 1
		if strings.HasPrefix(line, "---") {
			indents, path = indents[:0], path[:0]
			if i > 0 {
				ctx.done() // a later document is a profile's
			}
			continue
		}
		if envEntryRE().MatchString(line) {
			// A compose environment list entry, - VAR=value: a variable set, never a key.
			pop(strings.IndexByte(line, '-') + 2)
			if !bound {
				yamlListEntry(b, path, line, n)
			}
			values(b, line, n, 0, bound)
			continue
		}
		m := yamlKeyRE().FindStringSubmatchIndex(line)
		if m == nil && listItemRE().MatchString(line) {
			// A scalar list entry belongs to the key above it.
			pop(strings.IndexByte(line, '-') + 2)
		}
		if m != nil {
			indent := m[3] - m[2]
			if strings.HasPrefix(strings.TrimLeft(line, " \t"), "- ") {
				indent += 2
			}
			pop(indent)
			rawKey := line[m[4]:m[5]]
			keyStart := m[4]
			key := strings.TrimSpace(rawKey)
			keySpan := span(n, keyStart, keyStart+len(key))
			indents = append(indents, indent)
			path = append(path, unquote(key))
			value, valueSpan := "", graph.LineSpan(n)
			if m[6] >= 0 {
				value = strings.TrimSpace(line[m[6]:m[7]])
				vs := m[6] + len(line[m[6]:m[7]]) - len(strings.TrimLeft(line[m[6]:m[7]], " \t"))
				valueSpan = span(n, vs, vs+len(value))
			}
			leaf := value != "" && !strings.HasPrefix(value, "#") && value != "|" && value != ">"
			if bound && leaf {
				ctx.note(strings.Join(path, "."), unquote(value), keySpan)
				if keys < MaxKeys {
					b.Anchor("", graph.AnchorConfig, strings.Join(path, "."), graph.RelDefines, graph.Declared, keySpan)
				}
				keys++
			}
			if openAPI {
				openAPIOperation(b, path, keySpan)
			}
			if !bound {
				yamlKey(b, path, value, keySpan, valueSpan)
			}
		}
		values(b, line, n, 0, bound)
	}
}

// properties reads a properties file: in a bound config file each key is a
// config anchor it defines; every value's ${key} placeholders mention config
// keys (in a bound file one named as a variable is a declared read of it).
func properties(b *graph.Builder, lines []string) {
	bound := IsBoundConfig(b.Path())
	ctx := contextPaths(b.Path())
	defer ctx.emit(b)
	keys := 0
	for i := 0; i < len(lines); i++ {
		start := i
		lead := len(leadingSpaceRE().FindString(lines[i]))
		logical := lines[i][lead:]
		for endsWithContinuation(logical) && i+1 < len(lines) {
			i++
			logical = logical[:len(logical)-1] + strings.TrimLeft(lines[i], " \t\f")
		}
		if logical == "" || logical[0] == '#' || logical[0] == '!' {
			continue
		}
		n := start + 1
		sep := separator(logical)
		rawKey := logical
		if sep >= 0 {
			rawKey = logical[:sep]
		}
		key := strings.ReplaceAll(strings.TrimSpace(rawKey), `\ `, " ")
		if bound && key != "" {
			if sep >= 0 {
				ctx.note(key, strings.TrimSpace(logical[sep+1:]), span(n, lead, lead+len(strings.TrimSpace(rawKey))))
			}
			if keys < MaxKeys {
				b.Anchor("", graph.AnchorConfig, key, graph.RelDefines, graph.Declared, span(n, lead, lead+len(strings.TrimSpace(rawKey))))
			}
			keys++
		}
		if sep >= 0 {
			col0 := lead + sep + 1
			if i != start {
				col0 = -1 // the value spans lines: spans fall back to the line
			}
			values(b, logical[sep+1:], n, col0, bound)
		}
	}
}

// values reads one value (or line) starting at byte col0 of line n (-1: the
// value is not on one physical line).
func values(b *graph.Builder, value string, n, col0 int, bound bool) {
	if value == "" {
		return
	}
	where := onLine(n, col0)
	if col0 < 0 {
		where = func(int, int) graph.Span { return graph.LineSpan(n) }
	}
	for _, p := range placeholderRE().FindAllStringSubmatchIndex(value, -1) {
		name := value[p[2]:p[3]]
		if bound && IsEnvName(name) {
			b.Anchor("", graph.AnchorEnv, name, graph.RelUses, graph.Declared, where(p[2], p[3]))
		} else {
			b.Mention(graph.Mention{Kind: graph.MentionAnchor, AnchorKind: graph.AnchorConfig, Text: name, Span: where(p[2], p[3])})
		}
	}
	if !bound {
		shellLine(b, value, where)
	}
}

// openAPIOperation records an OpenAPI operation, paths → /orders/{id} → get,
// as a declared definition of its route at the method key.
func openAPIOperation(b *graph.Builder, path []string, sp graph.Span) {
	if len(path) != 3 || path[0] != "paths" || !strings.HasPrefix(path[1], "/") {
		return
	}
	method := strings.ToUpper(path[2])
	if !httpMethods[method] {
		return
	}
	b.Anchor("", graph.AnchorRoute, method+" "+path[1], graph.RelDefines, graph.Declared, sp)
}

func endsWithContinuation(s string) bool {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

// separator is the offset of the first unescaped '=', ':' or space ending a
// properties key, or -1.
func separator(entry string) int {
	for i := 0; i < len(entry); i++ {
		switch entry[i] {
		case '\\':
			i++
		case '=', ':', ' ', '\t':
			return i
		}
	}
	return -1
}

// The context paths a module's application configuration (application.properties,
// application.yml; not a profile's) puts before every route the module's code declares, as mounts
// keyed as the extractor of its code keys its routers ("spring:shop" for the module whose root,
// the directory above src/main, is shop): the servlet context path ("servlet:shop"), under which
// Spring MVC's servlet path and WebFlux's base path ("spring:shop") and Jersey's application path
// ("jaxrs:shop") are; and Micronaut's context path ("micronaut:shop"). A router with no path of
// its own here is under the context path only while nothing else mounts it (JAX-RS's
// @ApplicationPath does). A value with a placeholder is a mount whose prefix is unknown.

// contextKeys are the keys read.
var contextKeys = setOf("server.servlet.context-path", "spring.mvc.servlet.path", "spring.webflux.base-path",
	"spring.jersey.application-path", "micronaut.server.context-path")

func setOf(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// contextConfig collects one file's context paths.
type contextConfig struct {
	root   string
	vals   map[string]string
	spans  map[string]graph.Span
	closed bool
}

// contextPaths is the collector of the file at p, nil when it is not a module's application
// configuration.
func contextPaths(p string) *contextConfig {
	base := path.Base(p)
	if base != "application.properties" && base != "application.yml" && base != "application.yaml" {
		return nil
	}
	i := strings.Index("/"+p, "/src/main/resources/")
	if i < 0 {
		return nil
	}
	root := ""
	if i > 0 {
		root = p[:i-1]
	}
	return &contextConfig{root: root, vals: map[string]string{}, spans: map[string]graph.Span{}}
}

// note records key's value (a later one replaces it, as a properties file's does).
func (c *contextConfig) note(key, value string, sp graph.Span) {
	if c == nil || c.closed || !contextKeys[key] {
		return
	}
	if i := strings.Index(value, " #"); i >= 0 {
		value = value[:i]
	}
	c.vals[key], c.spans[key] = unquote(strings.TrimSpace(value)), sp
}

// done ends the keys read (what follows is another profile's).
func (c *contextConfig) done() {
	if c != nil {
		c.closed = true
	}
}

// emit records the mounts.
func (c *contextConfig) emit(b *graph.Builder) {
	if c == nil || len(c.vals) == 0 {
		return
	}
	servlet := "servlet:" + c.root
	_, ctx := c.vals["server.servlet.context-path"]
	mount := func(scope, under string, keys ...string) {
		for _, k := range keys {
			if v, ok := c.vals[k]; ok {
				m := graph.MountFact{Scope: scope, Under: under, Span: c.spans[k]}
				if strings.Contains(v, "${") {
					m.Unknown = true
				} else {
					m.Prefix = "/" + strings.Trim(v, "/")
				}
				b.Mount(m)
				return
			}
		}
		if ctx && under == servlet {
			b.Mount(graph.MountFact{Scope: scope, Under: servlet, Fallback: true})
		}
	}
	mount(servlet, "", "server.servlet.context-path")
	mount("spring:"+c.root, servlet, "spring.mvc.servlet.path", "spring.webflux.base-path")
	mount("jaxrs:"+c.root, servlet, "spring.jersey.application-path")
	mount("micronaut:"+c.root, "", "micronaut.server.context-path")
}
