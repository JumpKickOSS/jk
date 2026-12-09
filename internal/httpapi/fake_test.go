package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

const testToken = "test-token-0123456789"

// fakeJob is one job's event log.
type fakeJob struct {
	events  []Event
	settled bool
}

// fakeBackend implements every backend interface over in-memory state and records calls.
type fakeBackend struct {
	mu       sync.Mutex
	changed  chan struct{} // closed and replaced on every append
	jobs     map[int64]*fakeJob
	calls    []string
	params   map[string]json.RawMessage
	failNext error
	reports  []string
}

func newFake() *fakeBackend {
	return &fakeBackend{changed: make(chan struct{}), jobs: map[int64]*fakeJob{}, params: map[string]json.RawMessage{}}
}

func (f *fakeBackend) record(call string, params json.RawMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	if params != nil {
		f.params[call] = params
	}
	err := f.failNext
	f.failNext = nil
	return err
}

func (f *fakeBackend) param(call string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m map[string]any
	_ = json.Unmarshal(f.params[call], &m)
	return m
}

// emit appends an event to job id (creating it), seq assigned.
func (f *fakeBackend) emit(id int64, typ string, fields map[string]any) {
	f.mu.Lock()
	j := f.jobs[id]
	if j == nil {
		j = &fakeJob{}
		f.jobs[id] = j
	}
	seq := int64(len(j.events) + 1)
	m := map[string]any{"job": id, "seq": seq, "type": typ}
	for k, v := range fields {
		m[k] = v
	}
	data, _ := json.Marshal(m)
	j.events = append(j.events, Event{Seq: seq, Type: typ, Data: data})
	if typ == "job-finished" {
		j.settled = true
	}
	close(f.changed)
	f.changed = make(chan struct{})
	f.mu.Unlock()
}

func (f *fakeBackend) Status(ctx context.Context) (json.RawMessage, error) {
	if err := f.record("status", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"version":"1.2.3","pid":42,"startedAt":1000,"identity":{"id":"abc"},"draining":false,"activeRequests":0,"memory":{"rssBytes":1,"budgetBytes":2,"leasedBytes":0},"host":{"cores":8,"totalMemoryBytes":16,"availableMemoryBytes":8}}`), nil
}

func (f *fakeBackend) Submit(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	if err := f.record("submit", params); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"job":7,"status":"detached"}`), nil
}

func (f *fakeBackend) Job(ctx context.Context, id int64) (JobInfo, error) {
	if err := f.record("job", nil); err != nil {
		return JobInfo{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	j := f.jobs[id]
	if j == nil {
		return JobInfo{}, &Error{Code: CodeUnknownJob, Message: fmt.Sprintf("no job %d", id)}
	}
	return JobInfo{
		Summary: json.RawMessage(fmt.Sprintf(`{"job":%d,"state":"running"}`, id)),
		LastSeq: int64(len(j.events)),
		Settled: j.settled,
	}, nil
}

func (f *fakeBackend) JobEvents(ctx context.Context, id, after int64, max int) ([]Event, bool, error) {
	for {
		f.mu.Lock()
		j := f.jobs[id]
		if j == nil {
			f.mu.Unlock()
			return nil, false, &Error{Code: CodeUnknownJob, Message: "no such job"}
		}
		var out []Event
		for _, e := range j.events {
			if e.Seq > after && len(out) < max {
				out = append(out, e)
			}
		}
		done := j.settled && (len(j.events) == 0 || (len(out) > 0 && out[len(out)-1].Seq == int64(len(j.events))) || after >= int64(len(j.events)))
		ch := f.changed
		f.mu.Unlock()
		if len(out) > 0 || done {
			return out, done, nil
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-ch:
		}
	}
}

func (f *fakeBackend) Cancel(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	if err := f.record("cancel", params); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"cancelled":true,"jobs":[7]}`), nil
}

func (f *fakeBackend) Suspend(ctx context.Context, id int64) (json.RawMessage, error) {
	if err := f.record("suspend", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(fmt.Sprintf(`{"job":%d,"applied":true}`, id)), nil
}

func (f *fakeBackend) Resume(ctx context.Context, id int64) (json.RawMessage, error) {
	if err := f.record("resume", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(fmt.Sprintf(`{"job":%d,"applied":true}`, id)), nil
}

func (f *fakeBackend) ProjectInfo(ctx context.Context, params json.RawMessage) (json.RawMessage, error) {
	if err := f.record("project", params); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"dir":"/w","workspaceRoot":"/w","name":"demo"}`), nil
}

func (f *fakeBackend) History(ctx context.Context, q HistoryQuery) (json.RawMessage, error) {
	b, _ := json.Marshal(q)
	if err := f.record("history", b); err != nil {
		return nil, err
	}
	return json.RawMessage(`[{"id":"r1"}]`), nil
}

func (f *fakeBackend) Record(ctx context.Context, id string) (json.RawMessage, error) {
	if err := f.record("record:"+id, nil); err != nil {
		return nil, err
	}
	if strings.HasPrefix(id, "9@") {
		return nil, &Error{Code: CodeUnknownJob, Message: "no record"}
	}
	// Encoded, never concatenated: a Windows id ("1@C:\\w\\ws") carries backslashes.
	return json.Marshal(map[string]string{"id": id})
}

func (f *fakeBackend) Details(ctx context.Context, id string) (string, []byte, error) {
	if err := f.record("details:"+id, nil); err != nil {
		return "", nil, err
	}
	return "application/x-ndjson", []byte("{\"line\":1}\n"), nil
}

func (f *fakeBackend) Config(ctx context.Context) (json.RawMessage, error) {
	if err := f.record("config", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"path":"/h/config.toml","rows":[]}`), nil
}

func (f *fakeBackend) Toolchains(ctx context.Context) (json.RawMessage, error) {
	if err := f.record("toolchains", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"toolchains":[{"token":"toolchain:go:1.27.3"}]}`), nil
}

func (f *fakeBackend) Decisions(ctx context.Context) (json.RawMessage, error) {
	if err := f.record("decisions", nil); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"decisions":[]}`), nil
}

func (f *fakeBackend) Decision(ctx context.Context, id string) (json.RawMessage, error) {
	if err := f.record("decision:"+id, nil); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"id":"` + id + `","state":"open"}`), nil
}

func (f *fakeBackend) Answer(ctx context.Context, id string, answer json.RawMessage) (json.RawMessage, error) {
	if err := f.record("answer:"+id, answer); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"id":"` + id + `","state":"accepted"}`), nil
}

func (f *fakeBackend) StreamOpened(stream string) { f.note("open:" + stream) }
func (f *fakeBackend) StreamReport(stream string, report json.RawMessage) {
	f.note("report:" + stream + ":" + string(report))
}
func (f *fakeBackend) StreamClosed(stream string) { f.note("close:" + stream) }

func (f *fakeBackend) note(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reports = append(f.reports, s)
}

func (f *fakeBackend) notes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reports...)
}

// webFS is a small dashboard tree.
var webFS = fstest.MapFS{
	"index.html":           {Data: []byte("<!doctype html><title>jk</title>")},
	"app.js":               {Data: []byte("export const x = 1;\n")},
	"style.css":            {Data: []byte("body{}")},
	"sw.js":                {Data: []byte("self.x=1")},
	"vendor/lib.mjs":       {Data: []byte("export default 1")},
	"icon.png":             {Data: []byte("\x89PNG")},
	"manifest.webmanifest": {Data: []byte("{}")},
}

// testServer starts a Server over a fake backend behind httptest.
func testServer(t *testing.T, mod func(*Options)) (*Server, *httptest.Server, *fakeBackend) {
	t.Helper()
	f := newFake()
	opt := Options{
		Token:     testToken,
		Version:   "1.2.3",
		StartedAt: time.UnixMilli(1_700_000_000_000),
		Identity:  map[string]string{"id": "abc", "label": "test"},
		Status:    f, Jobs: f, Projects: f, History: f, Config: f, Toolchains: f, Decisions: f, Presence: f,
		Web:           webFS,
		Heartbeat:     time.Hour,
		PresenceEvery: time.Hour,
	}
	if mod != nil {
		mod(&opt)
	}
	s, err := New(opt)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(s)
	t.Cleanup(func() {
		_ = s.Close()
		ts.Close()
	})
	return s, ts, f
}

// serve hands s one request with the token and no socket. A body over the cap goes this way: over
// a real connection the server waits net/http's half a second for the client to stop sending the
// body it never read before it closes.
func serve(s *Server, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+testToken)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

// req builds a request to ts with the token unless noAuth.
func req(t *testing.T, ts *httptest.Server, method, path, body string, hdr map[string]string) *http.Response {
	t.Helper()
	var rd *strings.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	var r *http.Request
	var err error
	if rd != nil {
		r, err = http.NewRequest(method, ts.URL+path, rd)
	} else {
		r, err = http.NewRequest(method, ts.URL+path, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+testToken)
	for k, v := range hdr {
		if v == "" {
			r.Header.Del(k)
			continue
		}
		if k == "Host" {
			r.Host = v
			continue
		}
		r.Header.Set(k, v)
	}
	resp, err := ts.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
