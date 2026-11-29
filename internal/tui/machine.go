package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// machineRenderer writes -O jsonl: every job event as one line under the output envelope
// (schema, ts, type first, then the event's own fields in the protocol's order), and exactly one
// terminal job-finished line on every outcome, a submit that failed before the job started
// included.
type machineRenderer struct {
	mu       sync.Mutex
	o        Options
	finished bool
	job      int64
	lastSeq  int64
	done     bool
	names    map[string]string
	slowest  Slowest
}

func newMachine(o Options) *machineRenderer { return &machineRenderer{o: o} }

// Event implements Renderer.
func (m *machineRenderer) Event(e protocol.JobEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done || m.finished {
		return
	}
	h := e.Header()
	m.job, m.lastSeq = h.Job, h.Seq
	switch ev := e.(type) {
	case *protocol.Plan:
		m.names = map[string]string{}
		for _, pm := range ev.Members {
			if pm.Name != "" {
				m.names[pm.Member] = pm.Name
			}
		}
	case *protocol.TestContainer:
		name := m.names[ev.Member]
		if name == "" {
			name = ev.Member
		}
		m.slowest.Add(name, ev.Result)
	case *protocol.JobFinished:
		m.finished = true
		m.emitSlowest()
	}
	raw, err := marshal(e)
	if err != nil {
		return
	}
	body, err := withoutKey(raw, "type")
	if err != nil {
		return
	}
	_ = m.o.Printer.EmitObject(h.Type, json.RawMessage(body))
}

// emitSlowest writes the run's slowest-tests line, just before the terminal job-finished line,
// when anything ranked.
func (m *machineRenderer) emitSlowest() {
	if m.slowest.Empty() {
		return
	}
	_ = m.o.Printer.EmitObject("slowest-tests", m.slowest)
	m.slowest = Slowest{}
}

// Finish implements Renderer.
func (m *machineRenderer) Finish(outcome *protocol.JobOutcome, err error) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done {
		return ExitSoftware
	}
	m.done = true
	if !m.finished {
		m.emitSlowest()
		// The stream ended without its terminal line: say how it ended, so a reader never takes a
		// cut stream for a running job.
		synth := protocol.JobOutcome{Job: m.job, Status: protocol.JobFailed, ExitCode: ExitSoftware}
		if outcome != nil {
			synth = *outcome
		} else if err != nil {
			synth.Error = errorObject(err)
			synth.ExitCode = errorExit(err)
			if errors.Is(err, context.Canceled) {
				synth.Status = protocol.JobCancelled
			}
		}
		ev := &protocol.JobFinished{Outcome: synth}
		protocol.Stamp(ev, m.job, m.lastSeq+1)
		raw, _ := marshal(ev)
		body, _ := withoutKey(raw, "type")
		_ = m.o.Printer.EmitObject(protocol.EvJobFinished, json.RawMessage(body))
	}
	if outcome == nil {
		if err == nil {
			return ExitSoftware
		}
		return errorExit(err)
	}
	if outcome.ExitCode != 0 {
		return outcome.ExitCode
	}
	switch outcome.Status {
	case protocol.JobSucceeded, protocol.JobDetached:
		return ExitOK
	case protocol.JobCancelled:
		return ExitFailure
	}
	if outcome.Error != nil {
		return codeExit(rpc.Code(outcome.Error.Code))
	}
	return ExitFailure
}

// errorObject is err as the protocol's error object.
func errorObject(err error) *protocol.ErrorObject {
	var re *rpc.Error
	if errors.As(err, &re) {
		return &protocol.ErrorObject{Code: int64(re.Code), Message: re.Message, Data: re.Data}
	}
	code := rpc.CodeInternalError
	if errors.Is(err, context.Canceled) {
		code = rpc.CodeRequestCancelled
	}
	return &protocol.ErrorObject{Code: int64(code), Message: err.Error()}
}

// withoutKey re-encodes a JSON object without its top-level key, keeping the order of the rest.
func withoutKey(raw []byte, key string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("tui: not a JSON object")
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		if k == key {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		kb, _ := json.Marshal(k)
		b.Write(kb)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshal encodes v without HTML escaping, so "<" and "&" stay readable.
func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
