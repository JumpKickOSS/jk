package bsp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

type fakeBackend struct {
	mu      sync.Mutex
	asked   int
	jobs    []Job
	diags   map[string][]protocol.Diagnostic // verb → what the job reports
	code    int
	block   chan struct{} // when set, Run waits on it or the context
	answers Answers
}

func (f *fakeBackend) Answers(context.Context) (Answers, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	return f.answers, nil
}

func (f *fakeBackend) Run(ctx context.Context, job Job, on func(protocol.DiagnosticEvent)) (int, error) {
	f.mu.Lock()
	f.jobs = append(f.jobs, job)
	ds := f.diags[job.Verb]
	code, block := f.code, f.block
	f.mu.Unlock()
	for _, d := range ds {
		on(protocol.DiagnosticEvent{Diagnostic: d})
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return 130, nil
		}
	}
	return code, nil
}

const root = "/w"

func answers() Answers {
	lib, svc := "file:///w#lib", "file:///w#svc"
	return Answers{
		Initialize:   json.RawMessage(`{"displayName":"x","capabilities":{"compileProvider":{"languageIds":["java"]},"runProvider":{"languageIds":["java"]}}}`),
		BuildTargets: json.RawMessage(`{"targets":[{"id":{"uri":"file:///w#lib"}},{"id":{"uri":"file:///w#svc"}}]}`),
		Languages:    []string{"java"},
		Items: map[string]map[string]json.RawMessage{
			"buildTarget/sources": {lib: json.RawMessage(`{"target":{"uri":"file:///w#lib"},"sources":[]}`), svc: json.RawMessage(`{"target":{"uri":"file:///w#svc"},"sources":[]}`)},
		},
		Modules:     map[string]string{lib: filepath.FromSlash(root + "/lib"), svc: filepath.FromSlash(root + "/svc"), svc + "::slow": filepath.FromSlash(root + "/svc")},
		SourceRoots: map[string][]string{lib: {filepath.FromSlash(root + "/lib/src/main/java")}, svc: {filepath.FromSlash(root + "/svc/src/main/java")}},
	}
}

// session runs a server over pipes and hands the test a client.
type session struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Reader
	id   int
	done chan int
	msgs chan map[string]any
}

func start(t *testing.T, b Backend) *session {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{t: t, in: inW, out: bufio.NewReader(outR), done: make(chan int, 1), msgs: make(chan map[string]any, 64)}
	go func() {
		s.done <- New(b, inR, outW).Serve(context.Background())
		_ = outW.Close()
	}()
	go func() {
		for {
			body, err := readFrame(s.out)
			if err != nil {
				close(s.msgs)
				return
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				t.Errorf("server wrote %s: %v", body, err)
			}
			s.msgs <- m
		}
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return s
}

func (s *session) send(v any) {
	b, _ := json.Marshal(v)
	if _, err := fmt.Fprintf(s.in, "Content-Length: %d\r\n\r\n%s", len(b), b); err != nil {
		s.t.Fatal(err)
	}
}

func (s *session) request(method string, params any) int {
	s.id++
	s.send(map[string]any{"jsonrpc": "2.0", "id": s.id, "method": method, "params": params})
	return s.id
}

// await reads to the answer of id, returning it and the notifications before it.
func (s *session) await(id int) (map[string]any, []map[string]any) {
	var notes []map[string]any
	timeout := time.After(hungAfter)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				s.t.Fatalf("the server closed before answering %d", id)
			}
			if _, isNote := m["method"]; isNote {
				notes = append(notes, m)
				continue
			}
			if got, _ := m["id"].(float64); int(got) == id {
				return m, notes
			}
		case <-timeout:
			s.t.Fatal(hung(fmt.Sprintf("answer to %d", id)))
		}
	}
}

func (s *session) call(method string, params any) (map[string]any, []map[string]any) {
	return s.await(s.request(method, params))
}

func targets(uris ...string) map[string]any {
	var ts []map[string]string
	for _, u := range uris {
		ts = append(ts, map[string]string{"uri": u})
	}
	return map[string]any{"targets": ts}
}

func TestServerRelaysThePacksAnswers(t *testing.T) {
	f := &fakeBackend{answers: answers()}
	s := start(t, f)
	m, _ := s.call("build/initialize", map[string]any{"displayName": "t", "rootUri": "file:///w"})
	res := m["result"].(map[string]any)
	caps := res["capabilities"].(map[string]any)
	if res["displayName"] != "jk" || res["bspVersion"] != Version || caps["runProvider"] != nil || caps["compileProvider"] == nil {
		t.Errorf("initialize: %v", res)
	}
	cases := []struct {
		name, method string
		params       any
		want         string // in the answer
		wantErr      bool
	}{
		{"targets", "workspace/buildTargets", map[string]any{}, `file:///w#svc`, false},
		{"one target's sources", "buildTarget/sources", targets("file:///w#svc"), `"items":[{"sources":[],"target":{"uri":"file:///w#svc"}}]`, false},
		{"every target's sources", "buildTarget/sources", targets(), `file:///w#lib`, false},
		{"an unknown target is no item", "buildTarget/sources", targets("file:///w#nope"), `"items":[]`, false},
		{"inverse sources", "buildTarget/inverseSources", map[string]any{"textDocument": map[string]string{"uri": "file:///w/svc/src/main/java/a/B.java"}}, `"targets":[{"uri":"file:///w#svc"}]`, false},
		{"a file in no target", "buildTarget/inverseSources", map[string]any{"textDocument": map[string]string{"uri": "file:///w/other/B.java"}}, `"targets":[]`, false},
		{"a method no pack answers", "buildTarget/scalacOptions", targets(), "does not serve", true},
		{"run is refused", "buildTarget/run", map[string]any{"target": map[string]string{"uri": "file:///w#svc"}}, "does not serve buildTarget/run", true},
		{"reload", "workspace/reload", nil, `"result":null`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, _ := s.call(c.method, c.params)
			b, _ := json.Marshal(m)
			if (m["error"] != nil) != c.wantErr || !strings.Contains(string(b), c.want) {
				t.Errorf("%s: %s, want %q (error %v)", c.method, b, c.want, c.wantErr)
			}
		})
	}
	if f.asked != 2 { // initialize, then reload
		t.Errorf("answers asked %d times, want 2", f.asked)
	}
	m, _ = s.call("build/shutdown", nil)
	if _, ok := m["result"]; !ok || m["result"] != nil {
		t.Errorf("shutdown: %v", m)
	}
	s.send(map[string]any{"jsonrpc": "2.0", "method": "build/exit"})
	if code := <-s.done; code != 0 {
		t.Errorf("exit after shutdown: %d", code)
	}
}

func TestCompilePublishesAndClearsDiagnostics(t *testing.T) {
	broken := filepath.FromSlash(root + "/svc/src/main/java/a/B.java")
	f := &fakeBackend{answers: answers(), code: 1, diags: map[string][]protocol.Diagnostic{"build": {
		{Severity: protocol.SeverityError, Message: "';' expected", Location: &protocol.Location{File: broken, Line: 3, Col: 7}},
		{Severity: protocol.SeverityWarning, Message: "no location"},
	}}}
	s := start(t, f)
	s.call("build/initialize", map[string]any{})
	m, notes := s.call("buildTarget/compile", map[string]any{"targets": []map[string]string{{"uri": "file:///w#svc"}}, "originId": "o1"})
	res := m["result"].(map[string]any)
	if res["statusCode"] != float64(2) || res["originId"] != "o1" {
		t.Errorf("a failed compile: %v", res)
	}
	if len(notes) != 1 {
		t.Fatalf("published %d notifications, want 1 (a diagnostic without a file is not published): %v", len(notes), notes)
	}
	p := notes[0]["params"].(map[string]any)
	d := p["diagnostics"].([]any)[0].(map[string]any)
	start := d["range"].(map[string]any)["start"].(map[string]any)
	if p["buildTarget"].(map[string]any)["uri"] != "file:///w#svc" || d["severity"] != float64(1) || start["line"] != float64(2) || start["character"] != float64(6) ||
		!strings.HasSuffix(p["textDocument"].(map[string]any)["uri"].(string), "/svc/src/main/java/a/B.java") {
		t.Errorf("diagnostic: %v", p)
	}
	if len(f.jobs) != 1 || f.jobs[0].Verb != "build" || len(f.jobs[0].Dirs) != 1 || f.jobs[0].Dirs[0] != filepath.FromSlash(root+"/svc") {
		t.Errorf("jobs: %+v", f.jobs)
	}
	f.mu.Lock()
	f.code, f.diags = 0, nil
	f.mu.Unlock()
	m, notes = s.call("buildTarget/compile", targets("file:///w#svc"))
	if m["result"].(map[string]any)["statusCode"] != float64(1) {
		t.Errorf("a green compile: %v", m)
	}
	if len(notes) != 1 || len(notes[0]["params"].(map[string]any)["diagnostics"].([]any)) != 0 {
		t.Errorf("the fixed file's diagnostics are not cleared: %v", notes)
	}
	// A suite's target tests its module's suite and does not compile.
	m, _ = s.call("buildTarget/test", targets("file:///w#svc::slow"))
	if last := f.jobs[len(f.jobs)-1]; m["error"] != nil || last.Verb != "test" || last.Suite != "slow" {
		t.Errorf("suite test: %v %+v", m, last)
	}
	if m, _ := s.call("buildTarget/compile", targets("file:///w#svc::slow")); m["error"] == nil {
		t.Errorf("compiling a suite's target: %v", m)
	}
	if m, _ := s.call("buildTarget/compile", targets("file:///w#nope")); m["error"] == nil {
		t.Errorf("compiling an unknown target: %v", m)
	}
}

func TestCancelEndsACompile(t *testing.T) {
	f := &fakeBackend{answers: answers(), block: make(chan struct{})}
	s := start(t, f)
	s.call("build/initialize", map[string]any{})
	id := s.request("buildTarget/compile", targets("file:///w#lib"))
	// Other requests are answered while the compile runs.
	if m, _ := s.call("workspace/buildTargets", map[string]any{}); m["result"] == nil {
		t.Errorf("buildTargets during a compile: %v", m)
	}
	s.send(map[string]any{"jsonrpc": "2.0", "method": "$/cancelRequest", "params": map[string]any{"id": id}})
	m, _ := s.await(id)
	if m["result"].(map[string]any)["statusCode"] != float64(3) {
		t.Errorf("a cancelled compile: %v", m)
	}
}

func TestReadFrame(t *testing.T) {
	cases := []struct {
		in, want string
		err      bool
	}{
		{"Content-Length: 2\r\n\r\n{}", "{}", false},
		{"content-length:2\r\nContent-Type: x\r\n\r\n[]", "[]", false},
		{"\r\nContent-Length: 1\r\n\r\n1", "1", false},
		{"Content-Length: x\r\n\r\n", "", true},
		{"Content-Length: 5\r\n\r\n12", "", true},
	}
	for _, c := range cases {
		got, err := readFrame(bufio.NewReader(strings.NewReader(c.in)))
		if (err != nil) != c.err || (!c.err && string(got) != c.want) {
			t.Errorf("readFrame(%q) = %q, %v", c.in, got, err)
		}
	}
}

func TestMergeAnswers(t *testing.T) {
	var a Answers
	b := answers()
	c := Answers{BuildTargets: json.RawMessage(`{"targets":[{"id":{"uri":"file:///w#go"}}]}`), Languages: []string{"go", "java"},
		Modules: map[string]string{"file:///w#go": "/w/go"}}
	if err := a.Merge(b); err != nil {
		t.Fatal(err)
	}
	if err := a.Merge(c); err != nil {
		t.Fatal(err)
	}
	var ts struct{ Targets []any }
	_ = json.Unmarshal(a.BuildTargets, &ts)
	if len(ts.Targets) != 3 || strings.Join(a.Languages, ",") != "java,go" || a.Modules["file:///w#go"] != "/w/go" || len(a.Initialize) == 0 {
		t.Errorf("merged: %d targets, %v, %v", len(ts.Targets), a.Languages, a.Modules)
	}
}

func TestURIs(t *testing.T) {
	for _, p := range []string{"/w/a b/C.java", "/w/x"} {
		if got := uriPath(fileURI(p)); got != filepath.Clean(p) {
			t.Errorf("uriPath(fileURI(%q)) = %q", p, got)
		}
	}
	if got := uriPath("file:///C:/w/x"); filepath.Separator == '\\' && got != `C:\w\x` {
		t.Errorf("a Windows URI: %q", got)
	}
}
