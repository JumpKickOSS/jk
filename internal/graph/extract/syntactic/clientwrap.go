package syntactic

import (
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// Client wrappers: the function or method most code calls instead of the HTTP client, whose
// parameter is the path (or the URL) of the request it makes, under a prefix it adds (a base URL
// and "/api") and with a method it fixes or takes as another parameter:
//
//	func (c *Client) get(path string) error { return c.do(http.MethodGet, c.base+"/api"+path) }
//	get(path: string) { return this.request("GET", path) }
//
// A walker reads, inside a function, the URL a request is made with as text with the function's
// parameters marked (paramMark); a URL ending in a parameter makes the function a wrapper of it
// (a sink: the request itself, or a call of another wrapper with the parameter in place of its
// path). A call of a wrapper with a path is then a request of the path under the prefix, with the
// method; through the wrappers of its own file it is resolved here, and a wrapper another file
// defines is named by its key ("<function key>#<argument place>") on a request through it
// (graph.RequestFact) that the mount table resolves through the client mounts each file makes for
// its wrappers (graph.MountFact with Client). A call no wrapper resolves is no request.
//
// What is not read: a wrapper whose parameter is a whole request options object, a URL a wrapper
// builds with a parameter in its middle (only the last part is the caller's), a function value
// passed around, and a method of an interface or of a type the syntax gives no name.

const (
	markStart = "\x01"
	markEnd   = "\x02"
)

func itoa(i int) string { return strconv.Itoa(i) }

// paramMark stands for the function's parameter at place i in a URL's text.
func paramMark(i int) string { return markStart + strconv.Itoa(i) + markEnd }

// unmark is a URL's text with each parameter a computed part.
func unmark(s string) string {
	if !strings.Contains(s, markStart) {
		return s
	}
	var b strings.Builder
	for {
		i := strings.Index(s, markStart)
		if i < 0 {
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:i])
		b.WriteString(hole)
		j := strings.Index(s[i:], markEnd)
		if j < 0 {
			return b.String()
		}
		s = s[i+j+1:]
	}
}

// endParam is the parameter a URL's text ends in and the text before it (other parameters
// computed parts); false when it ends in none, or the parameter is in the query or fragment.
func endParam(s string) (prefix string, param int, ok bool) {
	if !strings.HasSuffix(s, markEnd) {
		return "", 0, false
	}
	i := strings.LastIndex(s, markStart)
	if i < 0 || strings.ContainsAny(s[:i], "?#") {
		return "", 0, false
	}
	n, err := strconv.Atoi(s[i+1 : len(s)-1])
	if err != nil {
		return "", 0, false
	}
	return unmark(s[:i]), n, true
}

// clientPrefix is the path prefix a wrapper's URL text before its parameter names, as a route's
// path is written ("" for none; "{}" for a computed segment): a computed base before '/', a scheme
// and host are dropped as clientPath drops them. False when it is not known to be a path (computed
// from its start, or relative).
func clientPrefix(s string) (string, bool) {
	if strings.Trim(s, hole) == "" {
		return "", true
	}
	const end = "\x7f"
	p := clientPath(s + "/" + end)
	if p == "" {
		return "", false
	}
	p = strings.TrimSuffix(strings.TrimSuffix(p, end), "/")
	return p, true
}

// joinRoute is a path under a prefix, both written as routes are.
func joinRoute(prefix, path string) string {
	p, rest := strings.Trim(prefix, "/"), strings.Trim(path, "/")
	switch {
	case p == "":
		return "/" + rest
	case rest == "":
		return "/" + p
	}
	return "/" + p + "/" + rest
}

// wrapSink is a request a function makes with its parameter at the end of the URL: through the
// client itself (callee "") or through the wrapper keyed callee.
type wrapSink struct {
	key         string // the wrapper this makes: "<function key>#<parameter place>"
	prefix      string // the URL's text before the parameter
	method      string // the method a request through the client makes; "*" computed
	methodParam int    // the parameter the method is, -1 none
	absent      string // the method when the caller passes none ("" not known)
	callee      string
	args        []wrapArg // the callee's arguments
	span        graph.Span
}

// wrapArg is what a wrapper call's argument says of the method: a method it names ("" none) and
// the calling function's parameter it is (-1 none).
type wrapArg struct {
	method string
	param  int
	none   bool // options that name no method
}

// methodAt is the method a call names by its argument at place i, or its caller's parameter that
// does (-1 none): absent when it passes none, "*" when it is computed.
func methodAt(args []wrapArg, i int, absent string) (method string, param int) {
	if absent == "" {
		absent = "*"
	}
	switch {
	case i >= len(args) || args[i].none:
		return absent, -1
	case args[i].method != "":
		return args[i].method, -1
	case args[i].param >= 0:
		return "", args[i].param
	}
	return "*", -1
}

// wrapCall is a call of a wrapper (keyed callee) with a request's path.
type wrapCall struct {
	callee string
	path   string // as clientPath writes it
	args   []wrapArg
	from   string
	span   graph.Span
}

// wrapped is one way a wrapper requests: under prefix (URL text), with method ("*" computed) or
// the caller's argument at methodParam, through the wrapper keyed under ("" the client itself).
type wrapped struct {
	prefix      string
	method      string
	methodParam int
	absent      string
	under       string
	span        graph.Span
}

// wrappers is a file's client wrappers and its calls of wrappers.
type wrappers struct {
	defined map[string]bool // the keys of the file's functions, without the argument place
	sinks   []wrapSink
	calls   []wrapCall
	// aliases are other keys the file's wrappers are reached by, key prefix to key prefix: a
	// default export's ("<module>#default" for "<module>#ApiClient").
	aliases [][2]string
}

func (w *wrappers) define(fn string) {
	if w.defined == nil {
		w.defined = map[string]bool{}
	}
	w.defined[fn] = true
}

// inFile reports whether the wrapper key k names a function of this file.
func (w *wrappers) inFile(k string) bool {
	i := strings.LastIndexByte(k, '#')
	return i > 0 && w.defined[k[:i]]
}

// passes reports whether a function passing its parameter, after prefix, to the function keyed
// callee may be a wrapper of it: always for a function of the file (it is one only if the callee
// is), and for another file's only when it puts a path before the parameter; a parameter passed
// on as it is to another file's function is any string handed on (a name, a key), not a path.
func (w *wrappers) passes(callee, prefix string) bool {
	return w.inFile(callee) || strings.Contains(prefix, "/")
}

// guess is the method a call's arguments name, "*" when none does.
func guess(args []wrapArg) string {
	for _, a := range args {
		if a.method != "" {
			return a.method
		}
	}
	return "*"
}

// maxWrapped bounds the ways one wrapper is resolved.
const maxWrapped = 8

// resolve is the file's wrappers by key, each chain through the file's own wrappers followed.
func (w *wrappers) resolve() map[string][]wrapped {
	out := map[string][]wrapped{}
	for range 6 {
		changed := false
		for _, s := range w.sinks {
			var ways []wrapped
			switch {
			case s.callee == "":
				ways = []wrapped{{prefix: s.prefix, method: s.method, methodParam: s.methodParam, absent: s.absent, span: s.span}}
			case w.inFile(s.callee):
				for _, c := range out[s.callee] {
					x := wrapped{prefix: c.prefix + s.prefix, method: c.method, methodParam: -1, under: c.under, span: s.span}
					if c.methodParam >= 0 {
						x.absent = c.absent
						x.method, x.methodParam = methodAt(s.args, c.methodParam, c.absent)
					}
					ways = append(ways, x)
				}
			default:
				m := guess(s.args)
				if m == "*" {
					m = ""
				}
				// The method is the callee's, or else the one the first caller's request names.
				ways = []wrapped{{prefix: s.prefix, method: m, methodParam: -1, under: s.callee, span: s.span}}
			}
			for _, x := range ways {
				have := out[s.key]
				if len(have) >= maxWrapped || slices.ContainsFunc(have, func(y wrapped) bool {
					return y.prefix == x.prefix && y.method == x.method && y.methodParam == x.methodParam && y.under == x.under
				}) {
					continue
				}
				out[s.key] = append(have, x)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return out
}

// emit adds the file's client mounts and the requests its calls of wrappers make.
func (w *wrappers) emit(b *graph.Builder) {
	if len(w.sinks) == 0 && len(w.calls) == 0 {
		return
	}
	res := w.resolve()
	keys := make([]string, 0, len(res))
	for k := range res {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		var span graph.Span
		for _, x := range res[k] {
			m := graph.MountFact{Scope: k, Under: x.under, Client: true, Span: x.span}
			if x.methodParam < 0 && x.method != "*" {
				m.Method = x.method
			}
			p, ok := clientPrefix(x.prefix)
			m.Prefix, m.Unknown = p, !ok
			b.Mount(m)
			span = x.span
		}
		for _, a := range w.aliases {
			if rest, ok := strings.CutPrefix(k, a[0]); ok && rest != "" && (rest[0] == '.' || rest[0] == '#') {
				b.Mount(graph.MountFact{Scope: a[1] + rest, Under: k, Client: true, Span: span})
			}
		}
	}
	for _, c := range w.calls {
		mention := func(method, path, scope string) {
			if scope != "" {
				b.Request(graph.RequestFact{From: c.from, Text: method + " " + path, Scope: scope, Span: c.span})
				return
			}
			b.Mention(graph.Mention{From: c.from, Kind: graph.MentionAnchor, AnchorKind: graph.AnchorRoute,
				Text: method + " " + path, Rel: graph.RelUses, Span: c.span})
		}
		if !w.inFile(c.callee) {
			mention(guess(c.args), c.path, c.callee)
			continue
		}
		for _, x := range res[c.callee] {
			p, ok := clientPrefix(x.prefix)
			if !ok {
				continue
			}
			method := x.method
			if method == "" {
				method = guess(c.args)
			}
			if x.methodParam >= 0 {
				if method, _ = methodAt(c.args, x.methodParam, x.absent); method == "" {
					method = "*"
				}
			}
			mention(method, joinRoute(p, c.path), x.under)
		}
	}
}
