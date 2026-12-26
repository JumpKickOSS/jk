package daemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// The client-contract transcripts in protocol/conformance, replayed against a live daemon: this
// test plays the client, writes the client's lines as recorded, and compares what jkd writes with
// the recorded jkd lines, ignoring each line's vary pointers. Job ids are the daemon's, so a
// recorded id is mapped to the live one at first sight. A run of consecutive jkd lines is compared
// as a set (two streams on one connection may interleave), and every job's events must still
// arrive in seq order.
//
// build-stream is not replayed: its first event is job-queued, which needs the memory admission
// queue this daemon does not have yet.

type tline struct {
	From protocol.Party  `json:"from"`
	Msg  json.RawMessage `json:"msg"`
	Vary []string        `json:"vary"`
}

func readTranscript(t *testing.T, name string) []tline {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "protocol", "conformance", name+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var out []tline
	for i, raw := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		if i == 0 {
			continue // header
		}
		var l tline
		if err := json.Unmarshal(raw, &l); err != nil {
			t.Fatalf("%s line %d: %v", name, i+1, err)
		}
		out = append(out, l)
	}
	return out
}

// scriptRunner emits recorded events; at a nil entry it waits: for its context to end (a cancel)
// or, when waitResume is set, for one suspend and resume.
type scriptRunner struct {
	events     []json.RawMessage
	waitResume bool
	outcome    protocol.JobOutcome
}

func (r scriptRunner) Run(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
	resumed := make(chan struct{}, 1)
	j.SetControl(func(suspend bool) error {
		if !suspend {
			resumed <- struct{}{}
		}
		return nil
	})
	for _, raw := range r.events {
		if raw == nil {
			if r.waitResume {
				select {
				case <-resumed: // its answer and the events after it are matched in any order
				case <-ctx.Done():
				}
			} else {
				<-ctx.Done()
			}
			continue
		}
		e, err := protocol.DecodeJobEvent(raw)
		if err != nil {
			return protocol.JobOutcome{}, err
		}
		emit(e)
	}
	return r.outcome, nil
}

// jobScript builds the runner for the transcript's job: the events jkd wrote that the daemon does
// not write itself, with a wait wherever the client cancelled.
func jobScript(lines []tline) scriptRunner {
	var r scriptRunner
	for _, l := range lines {
		var m struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(l.Msg, &m)
		switch {
		case l.From == protocol.PartyClient && m.Method == "$/cancel":
			r.events = append(r.events, nil)
		case l.From == protocol.PartyJkd && m.Method == protocol.MethodJobEvent:
			var h protocol.EventHeader
			_ = json.Unmarshal(m.Params, &h)
			switch h.Type {
			case protocol.EvJobStarted, protocol.EvJobSuspended, protocol.EvJobResumed:
			case protocol.EvJobFinished:
				var f protocol.JobFinished
				_ = json.Unmarshal(m.Params, &f)
				r.outcome = protocol.JobOutcome{Status: f.Outcome.Status}
			default:
				r.events = append(r.events, m.Params)
			}
		}
	}
	return r
}

type replayer struct {
	t     *testing.T
	conn  net.Conn
	rd    *bufio.Reader
	jobs  map[int64]int64 // recorded id → live id
	seqs  map[int64]int64 // live job → last seq seen
	hooks map[int]func()  // started when the run of jkd lines holding this line index begins
}

func newReplayer(t *testing.T, home string) *replayer {
	nc, err := transport.Connect(context.Background(), home, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	return &replayer{t: t, conn: nc, rd: bufio.NewReader(nc), jobs: map[int64]int64{}, seqs: map[int64]int64{}, hooks: map[int]func(){}}
}

func (r *replayer) run(lines []tline) {
	t := r.t
	for i := 0; i < len(lines); {
		if lines[i].From == protocol.PartyClient {
			msg := r.rewriteJobs(lines[i].Msg)
			if _, err := r.conn.Write(append(msg, '\n')); err != nil {
				t.Fatalf("line %d: write: %v", i, err)
			}
			i++
			continue
		}
		k := i
		for k < len(lines) && lines[k].From == protocol.PartyJkd {
			k++
		}
		for x := i; x < k; x++ {
			if h := r.hooks[x]; h != nil {
				go h()
			}
		}
		got := make([][]byte, 0, k-i)
		for range k - i {
			_ = r.conn.SetReadDeadline(time.Now().Add(hungAfter))
			b, err := r.rd.ReadBytes('\n')
			if err != nil {
				t.Fatalf("lines %d..%d: reading jkd's line %d: %v (have %s)", i, k-1, len(got), err, got)
			}
			got = append(got, bytes.TrimSpace(b))
			r.checkSeq(got[len(got)-1])
		}
		used := make([]bool, len(got))
	expected:
		for _, want := range lines[i:k] {
			for gi, g := range got {
				if !used[gi] && r.matches(want, g) {
					used[gi] = true
					continue expected
				}
			}
			t.Fatalf("no jkd line matches %s (vary %v)\ngot:\n%s", want.Msg, want.Vary, bytes.Join(got, []byte("\n")))
		}
		i = k
	}
}

// checkSeq: each live job's events arrive in seq order without gaps.
func (r *replayer) checkSeq(line []byte) {
	var m struct {
		Method string               `json:"method"`
		Params protocol.EventHeader `json:"params"`
	}
	if json.Unmarshal(line, &m) != nil || m.Method != protocol.MethodJobEvent {
		return
	}
	if last, ok := r.seqs[m.Params.Job]; ok && m.Params.Seq != last+1 {
		r.t.Fatalf("job %d: seq %d after %d", m.Params.Job, m.Params.Seq, last)
	}
	r.seqs[m.Params.Job] = m.Params.Seq
}

func (r *replayer) matches(want tline, got []byte) bool {
	var w, g any
	if json.Unmarshal(want.Msg, &w) != nil || json.Unmarshal(got, &g) != nil {
		return false
	}
	for _, p := range want.Vary {
		w, g = dropPointer(w, p), dropPointer(g, p)
	}
	realJobDir(w)
	trial := map[int64]int64{}
	for k, v := range r.jobs {
		trial[k] = v
	}
	if !equalJobs(w, g, "", trial) {
		return false
	}
	r.jobs = trial
	return true
}

// equalJobs compares JSON values; a "job" member compares through the id map, extending it.
func equalJobs(w, g any, key string, ids map[int64]int64) bool {
	switch wv := w.(type) {
	case map[string]any:
		gv, ok := g.(map[string]any)
		if !ok || len(gv) != len(wv) {
			return false
		}
		for k, x := range wv {
			y, ok := gv[k]
			if !ok || !equalJobs(x, y, k, ids) {
				return false
			}
		}
		return true
	case []any:
		gv, ok := g.([]any)
		if !ok || len(gv) != len(wv) {
			return false
		}
		for i := range wv {
			if !equalJobs(wv[i], gv[i], key, ids) {
				return false
			}
		}
		return true
	case float64:
		if key == "job" || key == "jobs" {
			gf, ok := g.(float64)
			if !ok {
				return false
			}
			rec, live := int64(wv), int64(gf)
			if m, ok := ids[rec]; ok {
				return m == live
			}
			for _, v := range ids {
				if v == live {
					return false
				}
			}
			ids[rec] = live
			return true
		}
	}
	return reflect.DeepEqual(w, g)
}

// realJobDir: a recorded job-started's dir as this host's jkd names it, by its real path
// (osfile.RealPath). The transcripts' directories are Unix paths that do not exist, which keep
// their spelling on Unix; on Windows the same rooted path is on the current drive (C:\contract\app).
func realJobDir(msg any) {
	m, _ := msg.(map[string]any)
	p, _ := m["params"].(map[string]any)
	if dir, ok := p["dir"].(string); ok && p["type"] == protocol.EvJobStarted {
		p["dir"] = osfile.RealPath(dir)
	}
}

// dropPointer removes the member a JSON Pointer names.
func dropPointer(v any, ptr string) any {
	parts := strings.Split(strings.TrimPrefix(ptr, "/"), "/")
	cur := v
	for i, p := range parts {
		p = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
		switch c := cur.(type) {
		case map[string]any:
			if i == len(parts)-1 {
				delete(c, p)
				return v
			}
			cur = c[p]
		case []any:
			n, err := strconv.Atoi(p)
			if err != nil || n >= len(c) {
				return v
			}
			if i == len(parts)-1 {
				c[n] = nil
				return v
			}
			cur = c[n]
		default:
			return v
		}
	}
	return v
}

// rewriteJobs maps recorded job ids in a client line to live ones (unmapped ids stay, as an
// unknown job should).
func (r *replayer) rewriteJobs(msg json.RawMessage) []byte {
	var m map[string]any
	if json.Unmarshal(msg, &m) != nil {
		return msg
	}
	if p, ok := m["params"].(map[string]any); ok {
		if j, ok := p["job"].(float64); ok {
			if live, ok := r.jobs[int64(j)]; ok {
				p["job"] = live
			}
		}
	}
	b, _ := json.Marshal(m)
	return b
}

func TestConformanceReplay(t *testing.T) {
	t.Run("handshake", func(t *testing.T) {
		h := startDaemon(t, func(c *Config) { c.Version = "9.9.9"; c.BuildID = "x"; c.Packs = []string{"go"} })
		newReplayer(t, h.home).run(readTranscript(t, "handshake"))
	})
	t.Run("ping", func(t *testing.T) {
		h := startDaemon(t, nil)
		lines := readTranscript(t, "ping")
		r := newReplayer(t, h.home)
		for i, l := range lines {
			if l.From == protocol.PartyJkd && bytes.Contains(l.Msg, []byte(`"method":"ping"`)) {
				r.hooks[i] = func() {
					ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
					defer cancel()
					h.d.pingSessions(ctx)
				}
			}
		}
		r.run(lines)
	})
	t.Run("status", func(t *testing.T) {
		h := startDaemon(t, nil)
		newReplayer(t, h.home).run(readTranscript(t, "status"))
	})
	t.Run("cancel", func(t *testing.T) {
		lines := readTranscript(t, "cancel")
		h := startDaemon(t, func(c *Config) { c.Runner = jobScript(lines) })
		newReplayer(t, h.home).run(lines)
	})
	t.Run("suspend", func(t *testing.T) {
		lines := readTranscript(t, "suspend")
		script := jobScript(lines)
		// The recorded job was at seq 4 when the transcript begins: three earlier events, then
		// the step-started at seq 5 that the attach (fromSeq 5) shows; then it runs until resumed.
		filler := json.RawMessage(`{"type":"note","text":"earlier"}`)
		script.events = append([]json.RawMessage{filler, filler, filler, script.events[0], nil}, script.events[1:]...)
		script.waitResume = true
		h := startDaemon(t, func(c *Config) { c.Runner = script })
		setup := h.dial()
		job := call[protocol.JobOutcome](t, setup, "job/submit", protocol.SubmitParams{Origin: "s", Verb: "test", Dir: "/contract/app", Detach: true}).Job
		r := newReplayer(t, h.home)
		r.jobs[7] = job
		r.run(lines)
	})
}

func TestReplayerRejectsMismatch(t *testing.T) {
	// The comparison itself: a changed value fails, a varied one does not, ids map one to one.
	ids := map[int64]int64{}
	w := map[string]any{"job": float64(7), "seq": float64(1), "t": float64(5)}
	g := map[string]any{"job": float64(1), "seq": float64(1), "t": float64(9)}
	if equalJobs(w, g, "", ids) {
		t.Fatal("t differs, yet equal")
	}
	if !equalJobs(dropPointer(w, "/t"), dropPointer(g, "/t"), "", ids) || ids[7] != 1 {
		t.Fatalf("vary not applied, ids %v", ids)
	}
	if equalJobs(map[string]any{"job": float64(8)}, map[string]any{"job": float64(1)}, "", ids) {
		t.Fatal("two recorded ids mapped to one live id")
	}
}

// pingSessions pings every client that said hello: the request a client answers.
func (d *Daemon) pingSessions(ctx context.Context) {
	d.mu.Lock()
	ss := make([]*session, 0, len(d.sessions))
	for s := range d.sessions {
		ss = append(ss, s)
	}
	d.mu.Unlock()
	for _, s := range ss {
		if s.helloed() {
			_ = s.conn.Call(ctx, "ping", protocol.PingParams{}, nil)
		}
	}
}
