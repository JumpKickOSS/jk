package outline

import (
	"regexp"
	"strings"
	"sync"
)

// The requests a document or a script writes as text (graph.Builder.RouteText): a curl command
// (its method from -X or --request, -I or --head, or POST when it sends data; GET otherwise; its
// URL the first argument that is one, with or without a scheme) and a method written before a
// path or URL ("GET /api/orders", in prose, a code span or a fenced block). Each links, inferred,
// only to a route some file defines: a README's examples and a smoke test's calls are places a
// route's rename has to change.

var (
	routeWord = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\b(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\s+((?:https?://[^\s/'"` + "`" + `]+)?/[^\s'"` + "`" + `<>)\]]*)`)
	})
	curlWord = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?:^|[\s;&|(` + "`" + `$])curl\s`) })
)

// curlValued are curl's options that take a value as the next argument.
var curlValued = map[string]bool{"-X": true, "--request": true, "-H": true, "--header": true, "-d": true, "--data": true,
	"--data-raw": true, "--data-binary": true, "--data-urlencode": true, "--json": true, "-F": true, "--form": true,
	"-o": true, "--output": true, "-u": true, "--user": true, "-A": true, "--user-agent": true, "-b": true, "--cookie": true,
	"-c": true, "--cookie-jar": true, "-e": true, "--referer": true, "-m": true, "--max-time": true, "--connect-timeout": true,
	"-w": true, "--write-out": true, "--retry": true, "-x": true, "--proxy": true, "--cacert": true, "--cert": true, "-E": true,
	"--key": true, "-T": true, "--upload-file": true, "--resolve": true}

// curlData are the options that send a body: a request with one is a POST unless -X says.
var curlData = map[string]bool{"-d": true, "--data": true, "--data-raw": true, "--data-binary": true,
	"--data-urlencode": true, "--json": true, "-F": true, "--form": true}

// routeWords records the requests line n writes as text, from sym ("" for the file).
func (d *doc) routeWords(sym, line string, n int) {
	if !strings.Contains(line, "/") {
		return
	}
	if strings.Contains(line, "curl") {
		for _, m := range curlWord().FindAllStringIndex(line, -1) {
			d.curl(sym, line, n, m[1])
		}
	}
	for _, m := range routeWord().FindAllStringSubmatchIndex(line, -1) {
		u := strings.TrimRight(line[m[4]:m[5]], ".,:;")
		if p := textPath(u); p != "" {
			d.b.RouteText(d.from(sym), line[m[2]:m[3]]+" "+p, d.span(n, m[2]+1, m[4]+len(u)-m[2]))
		}
	}
}

// curl records the request of the curl command whose arguments start at byte from of line n.
func (d *doc) curl(sym, line string, n, from int) {
	method, data := "", false
	url, at, width := "", 0, 0
	rest := line[from:]
	off := from
	for {
		trimmed := strings.TrimLeft(rest, " \t")
		off += len(rest) - len(trimmed)
		rest = trimmed
		if rest == "" || strings.ContainsRune("|;&><)", rune(rest[0])) {
			break
		}
		end := shellWordEnd(rest)
		raw := rest[:end]
		w := strings.Trim(raw, `'"`)
		start := off + len(raw) - len(strings.TrimLeft(raw, `'"`))
		rest, off = rest[end:], off+end
		switch {
		case w == "-I" || w == "--head":
			method = "HEAD"
		case strings.HasPrefix(w, "-X") && len(w) > 2:
			method = strings.ToUpper(w[2:])
		case curlValued[w]:
			next := strings.TrimLeft(rest, " \t")
			off += len(rest) - len(next)
			rest = next
			vend := shellWordEnd(rest)
			if w == "-X" || w == "--request" {
				method = strings.ToUpper(strings.Trim(rest[:vend], `'"`))
			}
			data = data || curlData[w]
			rest, off = rest[vend:], off+vend
		case strings.HasPrefix(w, "-"):
			data = data || strings.HasPrefix(w, "--data") || strings.HasPrefix(w, "--json")
		case url == "":
			url, at, width = w, start, len(w)
		}
	}
	if url == "" {
		return
	}
	if method == "" {
		method = "GET"
		if data {
			method = "POST"
		}
	}
	if strings.Contains(url, "://") || !strings.HasPrefix(url, "/") {
		// host[:port]/path, as curl takes it with no scheme
		if _, after, ok := strings.Cut(url, "://"); ok {
			url = after
		}
		i := strings.IndexByte(url, '/')
		if i <= 0 || strings.ContainsAny(url[:i], "$") {
			return
		}
		url = url[i:]
	}
	if p := textPath(url); p != "" {
		d.b.RouteText(d.from(sym), method+" "+p, d.span(n, at+1, width))
	}
}

// shellWordEnd is the end of the shell word at the start of s: a quoted run is one word.
func shellWordEnd(s string) int {
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == ' ' || c == '\t':
			return i
		}
	}
	return len(s)
}

// textPath is the path a URL or path written in text names: its scheme and host dropped, and its
// query and fragment; "" when it has no literal segment or a shell expansion is in it.
func textPath(u string) string {
	if _, after, ok := strings.Cut(u, "://"); ok {
		i := strings.IndexByte(after, '/')
		if i < 0 {
			return ""
		}
		u = after[i:]
	}
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if !strings.HasPrefix(u, "/") || strings.ContainsAny(u, "$*") {
		return ""
	}
	for _, s := range strings.Split(u, "/") {
		if s != "" && !strings.HasPrefix(s, "{") && !strings.HasPrefix(s, ":") {
			return u
		}
	}
	return ""
}
