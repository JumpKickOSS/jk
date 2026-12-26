package conformance_test

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

type header struct {
	Contract protocol.Contract `json:"contract"`
	Scenario string            `json:"scenario"`
	Note     string            `json:"note"`
}

type line struct {
	From protocol.Party  `json:"from"`
	Msg  json.RawMessage `json:"msg"`
	Vary []string        `json:"vary"`
	Note string          `json:"note"`
}

type envelope struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type pending struct {
	method protocol.Method
	params json.RawMessage
	line   int
}

// The scenarios the plan requires; each must exist.
var required = []string{
	"handshake", "ping", "status", "cancel", "suspend", "build-stream", "pack-describe-plan", "pack-image", "worker-execute",
}

func TestTranscripts(t *testing.T) {
	files, err := filepath.Glob("*.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, f := range files {
		t.Run(strings.TrimSuffix(f, ".jsonl"), func(t *testing.T) {
			sc, errs := replay(v, f)
			found[sc] = true
			for _, err := range errs {
				t.Error(err)
			}
		})
	}
	for _, r := range required {
		if !found[r] {
			t.Errorf("scenario %s has no transcript", r)
		}
	}
}

// replay checks one transcript and returns its scenario name and every violation found.
func replay(v *validate.Validator, file string) (string, []error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	data, err := os.ReadFile(file)
	if err != nil {
		return "", []error{err}
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	if !sc.Scan() {
		return "", []error{fmt.Errorf("empty transcript")}
	}
	var h header
	if err := strictUnmarshal(sc.Bytes(), &h); err != nil || h.Scenario == "" || h.Note == "" {
		return "", []error{fmt.Errorf("header: %v %+v", err, h)}
	}
	if h.Scenario+".jsonl" != filepath.Base(file) {
		fail("scenario %q is not the file name", h.Scenario)
	}
	parties := map[protocol.Party]bool{protocol.PartyJkd: true, h.Contract.Peer(protocol.PartyJkd): true}

	st := &state{
		pending:  map[protocol.Party]map[string]pending{},
		seq:      map[int64]int64{},
		closed:   map[int64]bool{},
		origins:  map[string]bool{},
		jobsSeen: map[int64]bool{},
		execs:    map[string]bool{},
	}
	n := 1
	for sc.Scan() {
		n++
		var l line
		if err := strictUnmarshal(sc.Bytes(), &l); err != nil {
			fail("line %d: %v", n, err)
			continue
		}
		if !parties[l.From] {
			fail("line %d: %q is not a party of the %s contract", n, l.From, h.Contract)
			continue
		}
		if err := v.ValidateJSON("envelope.schema.json", l.Msg); err != nil {
			fail("line %d: not a JSON-RPC message: %v", n, err)
			continue
		}
		for _, p := range l.Vary {
			if !pointerExists(l.Msg, p) {
				fail("line %d: vary pointer %s is not in the message", n, p)
			}
		}
		if err := st.step(v, h.Contract, l, n); err != nil {
			fail("line %d: %v", n, err)
		}
	}
	if err := sc.Err(); err != nil {
		fail("%v", err)
	}
	for party, m := range st.pending {
		for id, p := range m {
			fail("request %s (%s from %s, line %d) never answered", id, p.method.Name, party, p.line)
		}
	}
	return h.Scenario, errs
}

type state struct {
	pending  map[protocol.Party]map[string]pending // by sender, by id
	seq      map[int64]int64                       // last seq per job
	closed   map[int64]bool                        // jobs whose submit/attach was answered
	origins  map[string]bool                       // submit origins in flight
	jobsSeen map[int64]bool
	execs    map[string]bool // worker executions in flight
}

func (s *state) step(v *validate.Validator, c protocol.Contract, l line, n int) error {
	var e envelope
	if err := json.Unmarshal(l.Msg, &e); err != nil {
		return err
	}
	switch {
	case e.Method != "":
		m, ok := protocol.Lookup(c, e.Method)
		if !ok {
			return fmt.Errorf("%s is not a %s method", e.Method, c)
		}
		if !m.SentBy(l.From) {
			return fmt.Errorf("%s may not be sent by %s", e.Method, l.From)
		}
		isRequest := len(e.ID) > 0
		if isRequest == m.Notification {
			return fmt.Errorf("%s: request/notification mismatch", e.Method)
		}
		params := e.Params
		if len(params) == 0 {
			params = json.RawMessage(`{}`)
		}
		if err := v.ValidateJSON(m.Params, params); err != nil {
			return fmt.Errorf("%s params: %w", e.Method, err)
		}
		if isRequest {
			if s.pending[l.From] == nil {
				s.pending[l.From] = map[string]pending{}
			}
			id := string(e.ID)
			if _, dup := s.pending[l.From][id]; dup {
				return fmt.Errorf("id %s reused while in flight", id)
			}
			s.pending[l.From][id] = pending{method: m, params: params, line: n}
			return s.onRequest(m, params)
		}
		return s.onNotification(c, l.From, m, params)
	default:
		other := c.Peer(l.From)
		id := string(e.ID)
		p, ok := s.pending[other][id]
		if !ok {
			return fmt.Errorf("response %s answers no outstanding request from %s", id, other)
		}
		delete(s.pending[other], id)
		if len(e.Error) > 0 {
			if err := v.ValidateJSON("envelope.schema.json#/$defs/Error", e.Error); err != nil {
				return err
			}
		} else if err := v.ValidateJSON(p.method.Result, e.Result); err != nil {
			return fmt.Errorf("%s result: %w", p.method.Name, err)
		}
		return s.onResponse(p, e)
	}
}

func (s *state) onRequest(m protocol.Method, params json.RawMessage) error {
	switch m.Name {
	case "job/submit":
		var p protocol.SubmitParams
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if s.origins[p.Origin] {
			return fmt.Errorf("origin %s reused while in flight", p.Origin)
		}
		s.origins[p.Origin] = true
	case "job/attach":
		var p protocol.AttachParams
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if p.FromSeq > 0 {
			s.seq[p.Job] = p.FromSeq - 1
		}
		s.jobsSeen[p.Job] = true
	case "worker/execute":
		var p protocol.ExecuteParams
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if s.execs[p.Exec] {
			return fmt.Errorf("exec token %s reused", p.Exec)
		}
		s.execs[p.Exec] = true
	}
	return nil
}

func (s *state) onNotification(c protocol.Contract, from protocol.Party, m protocol.Method, params json.RawMessage) error {
	switch m.Name {
	case "$/cancel":
		var p struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if _, ok := s.pending[from][string(p.ID)]; !ok {
			return fmt.Errorf("$/cancel names %s, not an outstanding request of %s", p.ID, from)
		}
	case protocol.MethodJobEvent:
		ev, err := protocol.DecodeJobEvent(params)
		if err != nil {
			return err
		}
		h := ev.Header()
		if s.closed[h.Job] {
			return fmt.Errorf("job %d event after its submit was answered", h.Job)
		}
		if last, ok := s.seq[h.Job]; ok && h.Seq != last+1 {
			return fmt.Errorf("job %d seq %d after %d", h.Job, h.Seq, last)
		}
		s.seq[h.Job] = h.Seq
		if !s.jobsSeen[h.Job] {
			s.jobsSeen[h.Job] = true
			origin := ""
			switch x := ev.(type) {
			case *protocol.JobQueued:
				origin = x.Origin
			case *protocol.JobStarted:
				origin = x.Origin
			default:
				return fmt.Errorf("job %d's first event is %s, not job-queued or job-started", h.Job, h.Type)
			}
			if !s.origins[origin] {
				return fmt.Errorf("job %d's first event names origin %q, no submit in flight has it", h.Job, origin)
			}
		}
	case protocol.MethodWorkerEvent:
		var p protocol.WorkerEvent
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if !s.execs[p.Exec] {
			return fmt.Errorf("worker event for exec %s, not in flight", p.Exec)
		}
	case "pack/event":
		var p protocol.PackEventParams
		if err := json.Unmarshal(params, &p); err != nil {
			return err
		}
		if !s.tokenInFlight(protocol.PartyJkd, p.Token) {
			return fmt.Errorf("pack/event token %s names no request in flight", p.Token)
		}
	}
	return nil
}

func (s *state) tokenInFlight(sender protocol.Party, token string) bool {
	for _, p := range s.pending[sender] {
		var x struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(p.params, &x) == nil && x.Token == token {
			return true
		}
	}
	return false
}

func (s *state) onResponse(p pending, e envelope) error {
	switch p.method.Name {
	case "job/submit", "job/attach":
		var out struct {
			Job int64 `json:"job"`
		}
		if len(e.Result) > 0 {
			if err := json.Unmarshal(e.Result, &out); err != nil {
				return err
			}
			s.closed[out.Job] = true
		}
		if p.method.Name == "job/submit" {
			var sp protocol.SubmitParams
			_ = json.Unmarshal(p.params, &sp)
			delete(s.origins, sp.Origin)
			if len(e.Error) > 0 { // a cancelled or refused submit: close every job it started
				for job := range s.jobsSeen {
					if !s.closed[job] {
						s.closed[job] = true
					}
				}
			}
		}
	case "worker/execute":
		var sp protocol.ExecuteParams
		_ = json.Unmarshal(p.params, &sp)
		delete(s.execs, sp.Exec)
	}
	return nil
}

func strictUnmarshal(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

func pointerExists(doc json.RawMessage, ptr string) bool {
	var node any
	if json.Unmarshal(doc, &node) != nil {
		return false
	}
	if ptr == "" {
		return true
	}
	if !strings.HasPrefix(ptr, "/") {
		return false
	}
	for _, tok := range strings.Split(ptr[1:], "/") {
		tok = strings.ReplaceAll(strings.ReplaceAll(tok, "~1", "/"), "~0", "~")
		switch n := node.(type) {
		case map[string]any:
			var ok bool
			if node, ok = n[tok]; !ok {
				return false
			}
		case []any:
			i, err := strconv.Atoi(tok)
			if err != nil || i < 0 || i >= len(n) {
				return false
			}
			node = n[i]
		default:
			return false
		}
	}
	return true
}

// A transcript that breaks the rules is caught: the replay is not vacuous.
func TestReplayCatchesViolations(t *testing.T) {
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	head := `{"contract":"client","scenario":"bad","note":"n"}` + "\n"
	hello := `{"from":"client","msg":{"jsonrpc":"2.0","id":1,"method":"job/submit","params":{"origin":"o","verb":"build","dir":"/d"}}}` + "\n"
	tests := []struct {
		name, body string
	}{
		{"wrong sender", `{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"method":"hello","params":{"version":"1","purpose":"connect"}}}` + "\n" +
			`{"from":"client","msg":{"jsonrpc":"2.0","id":1,"result":{}}}`},
		{"unanswered", `{"from":"client","msg":{"jsonrpc":"2.0","id":1,"method":"ping"}}`},
		{"bad params", `{"from":"client","msg":{"jsonrpc":"2.0","id":1,"method":"job/cancel","params":{}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"result":{"cancelled":false}}}`},
		{"seq gap", hello +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","method":"job/event","params":{"job":1,"seq":1,"type":"job-started","origin":"o","verb":"build","dir":"/d"}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","method":"job/event","params":{"job":1,"seq":3,"type":"note","text":"x"}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"result":{"job":1,"status":"succeeded"}}}`},
		{"event after response", hello +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","method":"job/event","params":{"job":1,"seq":1,"type":"job-started","origin":"o","verb":"build","dir":"/d"}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"result":{"job":1,"status":"succeeded"}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","method":"job/event","params":{"job":1,"seq":2,"type":"note","text":"late"}}}`},
		{"first event without origin", hello +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","method":"job/event","params":{"job":1,"seq":1,"type":"note","text":"x"}}}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"result":{"job":1,"status":"succeeded"}}}`},
		{"bad vary", `{"from":"client","msg":{"jsonrpc":"2.0","id":1,"method":"ping"},"vary":["/params/nope"]}` + "\n" +
			`{"from":"jkd","msg":{"jsonrpc":"2.0","id":1,"result":{}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			f := filepath.Join(dir, "bad.jsonl")
			if err := os.WriteFile(f, []byte(head+tt.body+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, errs := replay(v, f); len(errs) == 0 {
				t.Errorf("violation not caught")
			}
		})
	}
}
