// Package bsp is jk's Build Server Protocol server (BSP 2.1, JSON-RPC 2.0 over stdio with
// Content-Length framing), as IntelliJ's BSP plugin and Metals start it from .bsp/jk.json.
//
// It knows no language. What a target is, its sources, its libraries and the language-specific
// answers (a compiler's options, a runtime's environment) come from the packs' IDE models
// (protocol.IdeModel.Bsp: per request method, per target, the item the pack made). The server
// relays those, answers buildTarget/inverseSources from the targets' source roots, and turns
// buildTarget/compile and buildTarget/test into jkd jobs whose diagnostics it publishes as
// build/publishDiagnostics. A request it cannot serve is an error naming it, never an empty answer.
package bsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Version is the BSP version served.
const Version = "2.1.0"

// Answers are the packs' BSP answers about a workspace (protocol.IdeModel.Bsp, merged).
type Answers struct {
	Initialize   json.RawMessage                       `json:"initialize"`
	BuildTargets json.RawMessage                       `json:"buildTargets"`
	Languages    []string                              `json:"languages"`
	Items        map[string]map[string]json.RawMessage `json:"items"`
	Modules      map[string]string                     `json:"modules"`
	SourceRoots  map[string][]string                   `json:"sourceRoots"`
}

// Merge adds another pack's answers: its targets, items, modules and roots.
func (a *Answers) Merge(b Answers) error {
	if len(a.Initialize) == 0 {
		a.Initialize = b.Initialize
	}
	var ta, tb struct {
		Targets []json.RawMessage `json:"targets"`
	}
	if len(a.BuildTargets) > 0 {
		if err := json.Unmarshal(a.BuildTargets, &ta); err != nil {
			return err
		}
	}
	if len(b.BuildTargets) > 0 {
		if err := json.Unmarshal(b.BuildTargets, &tb); err != nil {
			return err
		}
	}
	ta.Targets = append(ta.Targets, tb.Targets...)
	if ta.Targets == nil {
		ta.Targets = []json.RawMessage{}
	}
	raw, _ := json.Marshal(ta)
	a.BuildTargets = raw
	for _, l := range b.Languages {
		if !slices.Contains(a.Languages, l) {
			a.Languages = append(a.Languages, l)
		}
	}
	if a.Items == nil {
		a.Items = map[string]map[string]json.RawMessage{}
	}
	for m, byT := range b.Items {
		if a.Items[m] == nil {
			a.Items[m] = map[string]json.RawMessage{}
		}
		for t, it := range byT {
			a.Items[m][t] = it
		}
	}
	if a.Modules == nil {
		a.Modules = map[string]string{}
	}
	for t, d := range b.Modules {
		a.Modules[t] = d
	}
	if a.SourceRoots == nil {
		a.SourceRoots = map[string][]string{}
	}
	for t, r := range b.SourceRoots {
		a.SourceRoots[t] = r
	}
	return nil
}

// Job is a compile or test the server asks for: the members' directories, and for a test the
// suites to run in every one of them (none: each member's default tests).
type Job struct {
	Verb   string // "build" (compile, tests skipped) or "test"
	Dirs   []string
	Suites []string
}

// Backend is what the server needs of jkd.
type Backend interface {
	// Answers asks the packs for their BSP answers (again, on workspace/reload).
	Answers(ctx context.Context) (Answers, error)
	// Run runs a job, handing every diagnostic it reports to on, and says how it ended: its
	// exit code (0 ok) or an error when it could not run.
	Run(ctx context.Context, job Job, on func(protocol.DiagnosticEvent)) (int, error)
}

// Server serves one client.
type Server struct {
	b   Backend
	in  *bufio.Reader
	out io.Writer
	// Log, when set, hears a line per request (stderr: stdout is the client's).
	Log func(string)

	wmu     sync.Mutex
	amu     sync.Mutex
	answers *Answers
	cmu     sync.Mutex
	cancels map[string]context.CancelFunc
	// reported are the files each target last had diagnostics in, cleared when they are gone.
	rmu      sync.Mutex
	reported map[string][]string
	wg       sync.WaitGroup
	shutdown bool
}

// New is a server reading requests from in and writing answers to out.
func New(b Backend, in io.Reader, out io.Writer) *Server {
	return &Server{b: b, in: bufio.NewReader(in), out: out, cancels: map[string]context.CancelFunc{}, reported: map[string][]string{}}
}

type message struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method,omitempty"`
	Params  json.RawMessage  `json:"params,omitempty"`
	Result  any              `json:"result,omitempty"`
	Error   *rpcError        `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

// Errors of JSON-RPC and LSP.
const (
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeNotInitialized = -32002
	codeCancelled      = -32800
)

// errNull marks a request answered with a null result.
var errNull = errors.New("null")

// Serve reads and answers until build/exit or the end of input; it returns the exit status BSP
// gives build/exit (0 after build/shutdown, 1 without).
func (s *Server) Serve(ctx context.Context) int {
	ctx, cancel := context.WithCancel(ctx)
	// The client is gone or done: its builds end with it, and their answers are not waited for by
	// anyone.
	defer func() { cancel(); s.wg.Wait() }()
	for {
		body, err := readFrame(s.in)
		if err != nil {
			if s.shutdown {
				return 0
			}
			return 1
		}
		var m message
		if err := json.Unmarshal(body, &m); err != nil {
			s.write(message{JSONRPC: "2.0", ID: rawNull(), Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
			continue
		}
		if s.Log != nil {
			s.Log(m.Method)
		}
		switch m.Method {
		case "build/exit":
			if s.shutdown {
				return 0
			}
			return 1
		case "build/initialized":
			continue
		case "$/cancelRequest":
			var p struct {
				ID json.RawMessage `json:"id"`
			}
			_ = json.Unmarshal(m.Params, &p)
			s.cmu.Lock()
			if c := s.cancels[string(p.ID)]; c != nil {
				c()
			}
			s.cmu.Unlock()
			continue
		}
		if m.ID == nil {
			continue // a notification this server does not take
		}
		switch m.Method {
		case "buildTarget/compile", "buildTarget/test":
			// Long: answered when the job ends, while other requests go on.
			rctx, rcancel := context.WithCancel(ctx)
			s.cmu.Lock()
			s.cancels[string(*m.ID)] = rcancel
			s.cmu.Unlock()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				defer rcancel()
				res, err := s.handle(rctx, m)
				s.cmu.Lock()
				delete(s.cancels, string(*m.ID))
				s.cmu.Unlock()
				s.answer(m, res, err)
			}()
		default:
			res, err := s.handle(ctx, m)
			s.answer(m, res, err)
		}
	}
}

func (s *Server) answer(m message, res any, err error) {
	out := message{JSONRPC: "2.0", ID: m.ID}
	var re *rpcError
	switch {
	case errors.Is(err, errNull):
		out.Result = json.RawMessage("null")
	case errors.As(err, &re):
		out.Error = re
	case err != nil:
		out.Error = &rpcError{Code: codeInternal, Message: err.Error()}
	default:
		out.Result = res
	}
	s.write(out)
}

func rawNull() *json.RawMessage { r := json.RawMessage("null"); return &r }

func (s *Server) write(m any) {
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	fmt.Fprintf(s.out, "Content-Length: %d\r\n\r\n", len(b))
	_, _ = s.out.Write(b)
	if f, ok := s.out.(interface{ Flush() error }); ok {
		_ = f.Flush()
	}
}

func (s *Server) notify(method string, params any) {
	s.write(struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  any    `json:"params"`
	}{"2.0", method, params})
}

// readFrame reads one Content-Length framed body.
func readFrame(r *bufio.Reader) ([]byte, error) {
	n := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if n < 0 {
				continue
			}
			break
		}
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
			n, err = strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return nil, fmt.Errorf("bad Content-Length %q", v)
			}
		}
	}
	body := make([]byte, n)
	_, err := io.ReadFull(r, body)
	return body, err
}

func (s *Server) current(ctx context.Context, reload bool) (*Answers, error) {
	s.amu.Lock()
	defer s.amu.Unlock()
	if s.answers != nil && !reload {
		return s.answers, nil
	}
	a, err := s.b.Answers(ctx)
	if err != nil {
		return nil, err
	}
	s.answers = &a
	return s.answers, nil
}

type targetsParams struct {
	Targets []struct {
		URI string `json:"uri"`
	} `json:"targets"`
	OriginID  string   `json:"originId,omitempty"`
	Arguments []string `json:"arguments,omitempty"`
	// DataKind is the kind of a test request's data: a choice of test classes in a framework's words.
	DataKind string `json:"dataKind,omitempty"`
}

func (p targetsParams) uris() []string {
	var out []string
	for _, t := range p.Targets {
		out = append(out, t.URI)
	}
	return out
}

func (s *Server) handle(ctx context.Context, m message) (any, error) {
	if m.Method == "build/initialize" {
		a, err := s.current(ctx, false)
		if err != nil {
			return nil, &rpcError{Code: codeInternal, Message: "the workspace has no IDE model: " + err.Error()}
		}
		return initializeResult(a.Initialize)
	}
	if m.Method == "build/shutdown" {
		s.shutdown = true
		return nil, errNull
	}
	a, err := s.current(ctx, m.Method == "workspace/reload")
	if err != nil {
		return nil, &rpcError{Code: codeInternal, Message: err.Error()}
	}
	switch m.Method {
	case "workspace/reload":
		return nil, errNull
	case "workspace/buildTargets":
		return a.BuildTargets, nil
	case "buildTarget/inverseSources":
		return inverseSources(a, m.Params)
	case "buildTarget/compile", "buildTarget/test":
		var p targetsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
		}
		return s.run(ctx, a, m.Method, p)
	case "buildTarget/run", "buildTarget/cleanCache", "debugSession/start":
		return nil, &rpcError{Code: codeMethodNotFound, Message: "jk bsp does not serve " + m.Method + " (use jk run, jk clean or jk test -U)"}
	}
	byTarget, ok := a.Items[m.Method]
	if !ok {
		return nil, &rpcError{Code: codeMethodNotFound, Message: "jk bsp does not serve " + m.Method}
	}
	var p targetsParams
	if err := json.Unmarshal(m.Params, &p); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	items := []json.RawMessage{}
	asked := p.uris()
	if len(asked) == 0 {
		for t := range byTarget {
			asked = append(asked, t)
		}
		slices.Sort(asked)
	}
	for _, t := range asked {
		if it, ok := byTarget[t]; ok {
			items = append(items, it)
		}
	}
	return map[string]any{"items": items}, nil
}

// initializeResult is the pack's, without the run provider this server does not serve.
func initializeResult(raw json.RawMessage) (any, error) {
	var r map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &r) != nil {
		return nil, &rpcError{Code: codeInternal, Message: "no pack answered build/initialize"}
	}
	r["displayName"], r["bspVersion"] = "jk", Version
	if caps, ok := r["capabilities"].(map[string]any); ok {
		delete(caps, "runProvider")
	}
	return r, nil
}

func inverseSources(a *Answers, params json.RawMessage) (any, error) {
	var p struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: err.Error()}
	}
	// The editor and jkd may name one file by different paths where a symbolic link is on the
	// way (macOS's /var/tmp is /private/var/tmp): each side is tried as given and resolved.
	files := withResolved(uriPath(p.TextDocument.URI))
	targets := []map[string]string{}
	var ids []string
	for t := range a.SourceRoots {
		ids = append(ids, t)
	}
	slices.Sort(ids)
	for _, t := range ids {
		if slices.ContainsFunc(a.SourceRoots[t], func(root string) bool {
			for _, r := range withResolved(root) {
				for _, f := range files {
					if rel, err := filepath.Rel(r, f); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						return true
					}
				}
			}
			return false
		}) {
			targets = append(targets, map[string]string{"uri": t})
		}
	}
	return map[string]any{"targets": targets}, nil
}

// withResolved is path, and path with its symbolic links resolved when that differs.
func withResolved(path string) []string {
	if r, err := osfile.EvalLinks(path); err == nil && r != path {
		return []string{path, r}
	}
	return []string{path}
}

// uriPath is a file: URI's path, or the text itself when it is a path.
func uriPath(u string) string {
	if p, err := url.Parse(u); err == nil && p.Scheme == "file" {
		path := p.Path
		if len(path) > 2 && path[0] == '/' && path[2] == ':' { // file:///C:/...
			path = path[1:]
		}
		return filepath.Clean(filepath.FromSlash(path))
	}
	return filepath.Clean(u)
}

// fileURI is the file: URI of an absolute path.
func fileURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// suiteSep separates a module's target id from one of its suites (<module id>::<suite>).
const suiteSep = "::"

func (s *Server) run(ctx context.Context, a *Answers, method string, p targetsParams) (any, error) {
	verb := "build"
	if method == "buildTarget/test" {
		verb = "test"
		// A choice of tests this server cannot make is refused: every test run in its place would
		// answer another question.
		if len(p.Arguments) > 0 || p.DataKind != "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "jk bsp runs a test target whole: it takes no test arguments and no choice of classes. Ask for a suite's target, or run jk test --select <tests>"}
		}
	} else if len(p.Arguments) > 0 {
		s.notify("build/logMessage", map[string]any{"type": 2, "originId": p.OriginID,
			"message": "jk bsp compiles with the options of jk.toml; the arguments " + strings.Join(p.Arguments, " ") + " were not used"})
	}
	var targets []string
	var plain []string              // the directories asked for whole, in the order asked
	var suiteDirs []string          // those asked for by suite
	suites := map[string][]string{} // a directory's suites
	add := func(to []string, s string) []string {
		if slices.Contains(to, s) {
			return to
		}
		return append(to, s)
	}
	for _, t := range p.uris() {
		dir, ok := a.Modules[t]
		if !ok {
			return nil, &rpcError{Code: codeInvalidParams, Message: "no target " + t}
		}
		if i := strings.LastIndex(t, suiteSep); i > 0 && strings.Contains(t[:i], "#") {
			if verb != "test" {
				return nil, &rpcError{Code: codeInvalidParams, Message: "a suite's target only tests: " + t}
			}
			suiteDirs = add(suiteDirs, dir)
			suites[dir] = add(suites[dir], t[i+len(suiteSep):])
		} else {
			plain = add(plain, dir)
		}
		targets = append(targets, t)
	}
	// A job runs the same suites in all its members: one for each different choice of them.
	var jobs []Job
	if len(plain) > 0 || len(suiteDirs) == 0 {
		jobs = append(jobs, Job{Verb: verb, Dirs: plain})
	}
	bySuites := map[string]int{}
	for _, dir := range suiteDirs {
		slices.Sort(suites[dir])
		key := strings.Join(suites[dir], "\x00")
		if i, ok := bySuites[key]; ok {
			jobs[i].Dirs = append(jobs[i].Dirs, dir)
			continue
		}
		bySuites[key] = len(jobs)
		jobs = append(jobs, Job{Verb: verb, Dirs: []string{dir}, Suites: suites[dir]})
	}
	byDir := map[string]string{}
	for t, d := range a.Modules {
		if !strings.Contains(t[strings.Index(t, "#")+1:], suiteSep) {
			byDir[d] = t
		}
	}
	type key struct{ target, file string }
	found := map[key][]map[string]any{}
	var order []key
	var mu sync.Mutex
	on := func(ev protocol.DiagnosticEvent) {
		d := ev.Diagnostic
		if d.Location == nil || d.Location.File == "" {
			return
		}
		t := targetOf(byDir, d.Location.File, a.Modules)
		mu.Lock()
		defer mu.Unlock()
		k := key{t, d.Location.File}
		if _, ok := found[k]; !ok {
			order = append(order, k)
		}
		found[k] = append(found[k], lspDiagnostic(d))
	}
	status := 1 // the worst of the jobs'
	for _, job := range jobs {
		code, err := s.b.Run(ctx, job, on)
		if ctx.Err() != nil {
			status = 3
			break
		}
		if err != nil {
			return nil, &rpcError{Code: codeInternal, Message: err.Error()}
		}
		if code != 0 {
			status = 2
		}
	}
	// Publish what this run found, and clear what the last one reported and this one did not.
	now := map[string][]string{}
	for _, k := range order {
		s.notify("build/publishDiagnostics", map[string]any{
			"textDocument": map[string]string{"uri": fileURI(k.file)}, "buildTarget": map[string]string{"uri": k.target},
			"originId": p.OriginID, "diagnostics": found[k], "reset": true,
		})
		now[k.target] = append(now[k.target], k.file)
	}
	s.rmu.Lock()
	for _, t := range targets {
		for _, f := range s.reported[t] {
			if !slices.Contains(now[t], f) {
				s.notify("build/publishDiagnostics", map[string]any{
					"textDocument": map[string]string{"uri": fileURI(f)}, "buildTarget": map[string]string{"uri": t},
					"originId": p.OriginID, "diagnostics": []any{}, "reset": true,
				})
			}
		}
		s.reported[t] = now[t]
	}
	s.rmu.Unlock()
	res := map[string]any{"statusCode": status}
	if p.OriginID != "" {
		res["originId"] = p.OriginID
	}
	return res, nil
}

// targetOf is the target whose module holds file: the longest module directory above it.
func targetOf(byDir map[string]string, file string, modules map[string]string) string {
	best, bestLen := "", -1
	for d, t := range byDir {
		if rel, err := filepath.Rel(d, file); err == nil && !strings.HasPrefix(rel, "..") && len(d) > bestLen {
			best, bestLen = t, len(d)
		}
	}
	return best
}

// lspDiagnostic is a diagnostic as BSP carries it (LSP's: zero-based lines and characters).
func lspDiagnostic(d protocol.Diagnostic) map[string]any {
	l := d.Location
	line, col := max(l.Line-1, 0), max(l.Col-1, 0)
	endLine, endCol := line, col
	if l.EndLine > 0 {
		endLine = l.EndLine - 1
	}
	if l.EndCol > 0 {
		endCol = l.EndCol - 1
	}
	sev := 2
	switch d.Severity {
	case protocol.SeverityError:
		sev = 1
	case protocol.SeverityNotice, protocol.SeverityInfo:
		sev = 3
	}
	out := map[string]any{
		"range": map[string]any{
			"start": map[string]int{"line": line, "character": col},
			"end":   map[string]int{"line": endLine, "character": endCol},
		},
		"severity": sev, "message": d.Message, "source": "jk",
	}
	if d.Code != "" {
		out["code"] = d.Code
	}
	return out
}
