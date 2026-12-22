package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
)

// The paths a request names. A route that takes a directory or a file from the request declares
// where (pathArg) when it is registered, and [Server.absolute] refuses a relative one (400): it
// would be read against the daemon's own working directory, not the caller's. Where an absolute
// path points is the caller's business: the bearer token is the operator's.

// pathArg is one place a route takes a path from.
type pathArg struct {
	query     string   // a query parameter (every value it is given)
	body      []string // a member of the JSON body, by its path from the top ("build", "audit", "vex")
	historyID string   // a query parameter or path value holding a history id, "<build>@<workspace>"
	segment   bool     // historyID names a path value ({id}), not a query parameter
}

func inQuery(name string) pathArg        { return pathArg{query: name} }
func inBody(path ...string) pathArg      { return pathArg{body: path} }
func historyQuery(name string) pathArg   { return pathArg{historyID: name} }
func historySegment(name string) pathArg { return pathArg{historyID: name, segment: true} }

// jobPaths are the members of a job/submit body that name a directory or a file: the job's
// directory, and the outputs a verb writes where the request says (the audit's VEX document, the
// image's archive, the output and cache directories).
var jobPaths = []pathArg{
	inBody("dir"),
	inBody("build", "targetDir"),
	inBody("build", "cacheDir"),
	inBody("build", "audit", "vex"),
	inBody("build", "image", "tarball"),
}

// absolute wraps a route in the check that every path it is given is absolute.
func (s *Server) absolute(next http.HandlerFunc, args ...pathArg) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		for _, a := range args {
			if len(a.body) > 0 && body == nil {
				body = peekBody(r)
			}
			for _, n := range a.values(r, body) {
				if p := strings.TrimSpace(n.value); p != "" && !filepath.IsAbs(p) {
					s.fail(w, &Error{Code: CodeInvalidParams, Message: n.name + " " + p + " is not an absolute path"})
					return
				}
			}
		}
		next(w, r)
	}
}

// namedPath is a path a request names: name says where (a query parameter, "build.targetDir"),
// value is the path as sent.
type namedPath struct{ name, value string }

func (a pathArg) values(r *http.Request, body map[string]any) []namedPath {
	var out []namedPath
	switch {
	case a.query != "":
		for _, v := range r.URL.Query()[a.query] {
			out = append(out, namedPath{a.query, v})
		}
	case a.historyID != "":
		ids := r.URL.Query()[a.historyID]
		if a.segment {
			ids = []string{r.PathValue(a.historyID)}
		}
		for _, id := range ids {
			if _, ws, ok := strings.Cut(id, "@"); ok {
				out = append(out, namedPath{"the workspace of " + a.historyID, ws})
			}
		}
	case len(a.body) > 0:
		for _, v := range member(body, a.body) {
			if str, ok := v.(string); ok {
				out = append(out, namedPath{strings.Join(a.body, "."), str})
			}
		}
	}
	return out
}

// member is every value at path in v. A key matches in any case, as encoding/json fills a struct
// field ({"DIR": …} is the job's dir), and every spelling present is taken, so no duplicate slips
// past the check to win in the backend's decode.
func member(v any, path []string) []any {
	if len(path) == 0 {
		return []any{v}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	var out []any
	for k, child := range m {
		if strings.EqualFold(k, path[0]) {
			out = append(out, member(child, path[1:])...)
		}
	}
	return out
}

// peekBody reads the request body for its paths and puts it back for the route, which reads it
// under its own deadline and reports its own errors: a body that cannot be read hands the route
// the same error, and one that is not a JSON object names no path (the route answers 400).
func peekBody(r *http.Request) map[string]any {
	if r.Body == nil {
		return map[string]any{}
	}
	raw, err := io.ReadAll(r.Body)
	rest := io.Reader(bytes.NewReader(raw))
	if err != nil {
		rest = io.MultiReader(rest, errReader{err})
	}
	r.Body = io.NopCloser(rest)
	var body map[string]any
	if err != nil || json.Unmarshal(bytes.TrimSpace(raw), &body) != nil || body == nil {
		return map[string]any{}
	}
	return body
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }
