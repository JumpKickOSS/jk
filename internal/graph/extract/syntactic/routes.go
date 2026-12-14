package syntactic

import "strings"

// Routes in code, for every walker: a server's route a router call or a file's place declares (an
// anchor it defines), and a client's request (a route mention the linker fits to the routes some
// file defines, graph.Linker's resolveRoute). Both are written "METHOD /path" with a variable
// segment as "{}" and a rest wildcard as "**", which graph.AnchorKey keys.

// routeMethods are the HTTP methods a route anchor names.
var routeMethods = setOf("GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "TRACE", "CONNECT")

// serverRoute is the route a server declares for method at path under prefix: "" when the path is
// not one (it does not start with '/' once joined, or holds a space). A segment ":id", ":id?" or
// ":id(\\d+)" is a variable ("{}"), and so is "{id}" or "{id:[0-9]+}"; "*", "*rest", "+",
// "{rest...}" match the rest ("**", which ends the path); "{$}" (an exact end) is dropped.
func serverRoute(method, prefix, path string) string {
	p := path
	if prefix != "" {
		p = strings.TrimSuffix(prefix, "/") + "/" + strings.TrimPrefix(path, "/")
	}
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, " \t\n") {
		return ""
	}
	var segs []string
	for _, s := range strings.Split(p, "/") {
		switch {
		case s == "" || s == "{$}":
			continue
		case strings.HasPrefix(s, ":"):
			s = "{}"
		case strings.HasPrefix(s, "*") || s == "+" || strings.HasPrefix(s, "{") && strings.HasSuffix(s, "...}"):
			segs = append(segs, "**")
			return method + " /" + strings.Join(segs, "/")
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}"):
			s = "{}"
		}
		segs = append(segs, s)
	}
	return method + " /" + strings.Join(segs, "/")
}

// mountPrefix is the path a router is mounted at, as a route's path is read ("/users/:id" is
// "/users/{}").
func mountPrefix(p string) string {
	return strings.TrimPrefix(serverRoute("M", "", "/"+strings.TrimPrefix(p, "/")), "M ")
}

// computedPort reports whether a URL's host with a computed part is a literal host and a computed
// port ("localhost:" and a hole): the path after it is still the literal one.
func computedPort(host string) bool {
	h, port, ok := strings.Cut(host, ":")
	return ok && h != "" && !strings.Contains(h, hole) && strings.Trim(port, "0123456789"+hole) == ""
}

// hole stands for a part of a URL the code computes, in the text clientPath reads.
const hole = "\x00"

// clientPath is the path a client's request names, from its URL written as literal parts and
// holes (computed parts): a leading hole before '/' is a base URL and dropped, so is a scheme and
// host ("https://api.example.com"), and the query and fragment, and a computed end glued to the
// last literal segment ("/api/fs" + query); any other segment with a hole in it is a variable
// ("{}"). It is "" when the path is not known to start with '/' (relative, or computed
// from its start) or names no literal segment (it would fit any route).
func clientPath(url string) string {
	u := url
	if strings.HasPrefix(u, hole) {
		u = strings.TrimLeft(u, hole)
		if !strings.HasPrefix(u, "/") || strings.HasPrefix(u, "//") {
			return ""
		}
	}
	for _, scheme := range []string{"https://", "http://", "//"} {
		if rest, ok := strings.CutPrefix(u, scheme); ok {
			i := strings.IndexByte(rest, '/')
			if i < 0 || strings.Contains(rest[:i], hole) && !strings.HasPrefix(rest, hole) && !computedPort(rest[:i]) {
				return ""
			}
			u = rest[i:]
			break
		}
	}
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if t := strings.TrimRight(u, hole); len(t) < len(u) && t != "" && !strings.HasSuffix(t, "/") {
		u = t // "/api/fs" + query: a computed end glued to a literal segment is a query or a suffix
	}
	if !strings.HasPrefix(u, "/") || strings.ContainsAny(u, " \t\n") {
		return ""
	}
	var segs []string
	literal := false
	for _, s := range strings.Split(u, "/") {
		switch {
		case s == "":
			continue
		case strings.Contains(s, hole):
			s = "{}"
		default:
			literal = true
		}
		segs = append(segs, s)
	}
	if !literal {
		return ""
	}
	return "/" + strings.Join(segs, "/")
}

// joinBase puts a client instance's base (its baseURL or prefixUrl, itself a URL or a path) before
// a request's URL, as axios and ky combine them; a URL with a scheme, or one computed from its
// start, keeps its own.
func joinBase(base, url string) string {
	if base == "" || strings.Contains(url, "://") || strings.HasPrefix(url, hole) {
		return url
	}
	return strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(url, "/")
}
