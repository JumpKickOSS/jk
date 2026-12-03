package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/internal/osfile"
)

// The paths a request names. Every route that takes a directory or a file from the request
// declares where (pathArg) when it is registered, and [Server.confined] checks each against
// Options.Confine before the route runs: one layer for every route, not a check per handler.
//
// A path must be absolute (a relative one would be read against the daemon's own working
// directory: 400). It is then asked about twice when the two differ: cleaned (`a/../b` is `b`),
// and as the kernel walks it (a link before a `..` is followed first, so `l/../x` with l a link out
// is beside l's target; osfile.KernelPath). Confine compares real paths (links resolved), never
// text. A refusal is Confine's error: 403 naming the reason, never a fallback to another directory.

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

// confined wraps a route in the path check. With no Options.Confine the paths are taken as given.
func (s *Server) confined(next http.HandlerFunc, args ...pathArg) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Confine == nil {
			next(w, r)
			return
		}
		var named []namedPath
		var body map[string]any
		for _, a := range args {
			if len(a.body) > 0 && body == nil {
				body = peekBody(r)
			}
			named = append(named, a.values(r, body)...)
		}
		for _, n := range named {
			if err := s.confinePath(n); err != nil {
				s.fail(w, err)
				return
			}
		}
		next(w, r)
	}
}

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
			if s, ok := v.(string); ok {
				out = append(out, namedPath{strings.Join(a.body, "."), s})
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

// confinePath is the one resolver: absolute, then Confine on the cleaned and the kernel's path.
func (s *Server) confinePath(n namedPath) error {
	p := strings.TrimSpace(n.value)
	if p == "" {
		return nil // the route says whether it needs one
	}
	if !filepath.IsAbs(p) {
		return &Error{Code: CodeInvalidParams, Message: "refused: " + n.name + " " + p + " is not an absolute path"}
	}
	clean := filepath.Clean(p)
	if err := s.opt.Confine(clean); err != nil {
		return err
	}
	if k := osfile.KernelPath(p); k != clean {
		return s.opt.Confine(k)
	}
	return nil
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
