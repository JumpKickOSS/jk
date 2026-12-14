package graph

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

// Anchors: one node per surface that code and files name but no compiler
// checks (a configuration key, an environment variable, an HTTP route, a port,
// a SQL table or column, a JSON property of a route's body, a bean property a
// template reads). An anchor's id is "<kind>:<key>", the key the name folded so
// every spelling the surface treats as one is one id. The key depends on nothing
// but the name, so a file's fragment carries its anchors and is cached alone.
// Kinds are open: a kind not listed here keys its name trimmed. Nothing in an
// anchor id names a language. The format is the Java implementation's, kept
// because it was already neutral.

// The anchor kinds whose keys are defined here.
const (
	AnchorConfig = "config"
	AnchorEnv    = "env"
	AnchorRoute  = "route"
	AnchorTable  = "table"
	AnchorColumn = "column"
	AnchorPort   = "port"
	AnchorJSON   = "json" // json:<Type>.<property>
	AnchorBean   = "bean" // bean:<Type>.<property>
	// AnchorImage is a container image by its repository: image:ghcr.io/acme/shop names every
	// tag and digest of it, and docker.io/library/nginx is nginx.
	AnchorImage = "image"
	// AnchorService is a service by name: a compose service, a Kubernetes Service.
	AnchorService = "service"
	// AnchorJob is a CI job by its id: a GitHub Actions or GitLab CI job, used by needs.
	AnchorJob = "job"
	// AnchorGlobal is a page global by name: one a server writes into the script it renders for
	// the browser (window.APP_CONFIG = …) and the browser code reads, the server's configuration
	// handed to the UI.
	AnchorGlobal = "global"
)

// AnchorKinds are the kinds [ParseAnchor] accepts.
var AnchorKinds = map[string]bool{
	AnchorConfig: true, AnchorEnv: true, AnchorRoute: true, AnchorTable: true,
	AnchorColumn: true, AnchorPort: true, AnchorJSON: true, AnchorBean: true,
	AnchorImage: true, AnchorService: true, AnchorJob: true, AnchorGlobal: true,
}

var (
	anchorKindRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9.-]*$`) })
	routeMethod  = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?i)^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|TRACE|\*)\s+(.*)$`)
	})
	routeVar = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(?:\{[^}]*\}|:[A-Za-z_]\w*|<[^>]*>)$`) })
)

func validAnchorKind(k string) bool { return k != "file" && anchorKindRE().MatchString(k) }

// AnchorID is the id of anchor name of kind; it fails for a kind that is not
// [a-z][a-z0-9.-]* or is the reserved "file".
func AnchorID(kind, name string) (string, error) {
	if !validAnchorKind(kind) {
		return "", fmt.Errorf("not an anchor kind: %q", kind)
	}
	return kind + ":" + AnchorKey(kind, name), nil
}

// MustAnchorID is [AnchorID] for a kind known to be valid.
func MustAnchorID(kind, name string) string {
	id, err := AnchorID(kind, name)
	if err != nil {
		panic(err)
	}
	return id
}

// AnchorKey is what two spellings of name share when the surface treats them
// as one.
func AnchorKey(kind, name string) string {
	n := strings.TrimSpace(name)
	switch kind {
	case AnchorConfig:
		return relaxedKey(n)
	case AnchorRoute:
		return routeKey(n)
	case AnchorTable, AnchorColumn:
		return sqlName(n)
	case AnchorPort:
		return portKey(n)
	case AnchorImage:
		return imageKey(n)
	case AnchorService:
		return strings.ToLower(n)
	}
	return n
}

// AnchorDisplay is the name an answer shows: the key for every kind but config,
// whose key drops separators and so shows as kebab case.
func AnchorDisplay(kind, name string) string {
	if kind == AnchorConfig {
		return kebab(strings.TrimSpace(name))
	}
	return AnchorKey(kind, name)
}

// AnchorKindOf is the kind of an anchor id, and "" for any other id.
func AnchorKindOf(id string) string {
	k, _, ok := strings.Cut(id, ":")
	if !ok || !validAnchorKind(k) {
		return ""
	}
	return k
}

// ParseAnchor reads "<kind>:<name>" written with a kind in [AnchorKinds]
// ("route:GET /orders/{id}") as its anchor id; anything else (a "Type:member",
// a "path:line") is not an anchor and yields false.
func ParseAnchor(text string) (string, bool) {
	t := strings.TrimSpace(text)
	k, name, ok := strings.Cut(t, ":")
	if !ok || !AnchorKinds[k] || name == "" {
		return "", false
	}
	return k + ":" + AnchorKey(k, name), true
}

// preferredAnchorLabel picks, of two displays of one anchor, the one to keep:
// the longer (a config key's kebab spelling over its run-together one), else
// the lesser, so the result does not depend on fragment order.
func preferredAnchorLabel(a, b string) string {
	if len(a) != len(b) {
		if len(a) > len(b) {
			return a
		}
		return b
	}
	return min(a, b)
}

// relaxedKey compares config keys as relaxed binding does: case, '-' and '_'
// ignored.
func relaxedKey(key string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(key))
}

// kebab writes shop.maxItems and shop.max_items as shop.max-items.
func kebab(key string) string {
	var b strings.Builder
	var prev rune
	for i, r := range key {
		if i > 0 && unicode.IsUpper(r) && (unicode.IsLower(prev) || unicode.IsDigit(prev)) {
			b.WriteByte('-')
		}
		if r == '_' {
			r = '-'
		}
		b.WriteRune(unicode.ToLower(r))
		prev = r
	}
	return b.String()
}

// routeKey is "METHOD /path": the method upper-cased, "*" when none is written;
// the path with one leading '/', no query or fragment, no empty segment, no
// trailing '/', and every variable segment as "{}".
func routeKey(name string) string {
	method, path := "*", name
	if m := routeMethod().FindStringSubmatch(name); m != nil {
		method, path = strings.ToUpper(m[1]), strings.TrimSpace(m[2])
	}
	if cut := strings.IndexAny(path, "?#"); cut >= 0 {
		path = path[:cut]
	}
	var segs []string
	for _, s := range strings.Split(path, "/") {
		if s == "" {
			continue
		}
		if routeVar().MatchString(s) {
			s = "{}"
		}
		segs = append(segs, s)
	}
	return method + " /" + strings.Join(segs, "/")
}

// sqlName keys one SQL identifier path: unquoted parts lower-cased, quoted ones
// kept with their quotes dropped, and a default schema (public, dbo) dropped.
func sqlName(name string) string {
	parts := strings.Split(name, ".")
	for i, p := range parts {
		s := strings.TrimSpace(p)
		quoted := len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' ||
			s[0] == '`' && s[len(s)-1] == '`' || s[0] == '[' && s[len(s)-1] == ']')
		if quoted {
			parts[i] = s[1 : len(s)-1]
		} else {
			parts[i] = strings.ToLower(s)
		}
	}
	if len(parts) > 1 && (parts[0] == "public" || parts[0] == "dbo") {
		parts = parts[1:]
	}
	return strings.Join(parts, ".")
}

// imageKey is an image reference's repository: lower case, its tag and digest dropped, and the
// default registry's prefixes (docker.io/, index.docker.io/, library/) too.
func imageKey(ref string) string {
	r := strings.ToLower(ref)
	if i := strings.IndexByte(r, '@'); i >= 0 {
		r = r[:i]
	}
	if i := strings.LastIndexByte(r, ':'); i > strings.LastIndexByte(r, '/') {
		r = r[:i]
	}
	for _, p := range []string{"docker.io/", "index.docker.io/", "library/"} {
		r = strings.TrimPrefix(r, p)
	}
	return r
}

// portKey drops a port's protocol and leading zeros: 08080/tcp is 8080.
func portKey(name string) string {
	n, _, _ := strings.Cut(name, "/")
	n = strings.TrimSpace(n)
	i := 0
	for i < len(n)-1 && n[i] == '0' && n[i+1] >= '0' && n[i+1] <= '9' {
		i++
	}
	return n[i:]
}

// RouteFit reports whether a request written as a route is (a method and a path, "GET
// /orders/7"; a path alone for any method) reaches the route anchor id, as the linker links a
// request (resolveRoute), and how many literal segments the route has: a request links to the
// routes it fits with the most, and never to one with none.
func RouteFit(id, request string) (literals int, ok bool) {
	r := parseRoute(id)
	method, p, _ := strings.Cut(AnchorKey(AnchorRoute, request), " ")
	if r.literals == 0 || !r.fits(method, routeSegments(p)) {
		return 0, false
	}
	return r.literals, true
}

// route is a route anchor split for matching: its method, its path segments
// ("{}" a variable, "*" any one segment, "**" any rest), and how many are
// literal.
type route struct {
	id       string
	method   string
	segments []string
	literals int
	wild     bool
}

func parseRoute(id string) route {
	key := strings.TrimPrefix(id, AnchorRoute+":")
	method, path, _ := strings.Cut(key, " ")
	r := route{id: id, method: method, segments: routeSegments(path)}
	for _, s := range r.segments {
		if routeLiteral(s) {
			r.literals++
		}
		if s == "**" {
			r.wild = true
		}
	}
	return r
}

func routeSegments(path string) []string {
	if path == "/" || path == "" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(path, "/"), "/")
}

func routeLiteral(s string) bool { return s != "{}" && s != "*" && s != "**" }

// fits reports whether a request of method to path's segments reaches r.
func (r route) fits(method string, path []string) bool {
	if r.method != "*" && method != "*" && r.method != method {
		return false
	}
	i := 0
	for ; i < len(r.segments); i++ {
		s := r.segments[i]
		if s == "**" {
			return true
		}
		if i >= len(path) {
			return false
		}
		if s == "{}" || s == "*" {
			continue
		}
		// A variable in the request (a template's {id}) fills only a variable of the route.
		if s != path[i] {
			return false
		}
	}
	return i == len(path)
}
