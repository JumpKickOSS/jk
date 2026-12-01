package output

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

// Schema is the envelope's schema number, 1 until 1.0.
const Schema = 1

// Field is one key and value of a machine line, in the order given.
type Field struct {
	Key   string
	Value any
}

// F is a Field.
func F(key string, value any) Field { return Field{key, value} }

// Printer writes the machine stream: one JSON object per line, each opening with the envelope
// "schema", "ts" (epoch milliseconds) and "type", then the line's own fields in a stable order.
// Each line is one Write, so lines from concurrent callers never interleave. Safe for concurrent
// use.
type Printer struct {
	mu  sync.Mutex
	w   io.Writer
	now func() time.Time
}

// NewPrinter writes to w, stamping lines with the wall clock.
func NewPrinter(w io.Writer) *Printer { return &Printer{w: w, now: time.Now} }

// NewPrinterClock writes to w, stamping lines with now.
func NewPrinterClock(w io.Writer, now func() time.Time) *Printer { return &Printer{w: w, now: now} }

var errReserved = errors.New("output: schema, ts and type are the envelope's")

// Emit writes one line of type typ with fields in the order given.
func (p *Printer) Emit(typ string, fields ...Field) error {
	var b bytes.Buffer
	p.envelope(&b, typ)
	for _, f := range fields {
		if reserved(f.Key) {
			return errReserved
		}
		b.WriteByte(',')
		if err := encode(&b, f.Key); err != nil {
			return err
		}
		b.WriteByte(':')
		if err := encode(&b, f.Value); err != nil {
			return err
		}
	}
	return p.write(&b)
}

// EmitRaw writes one line of type typ whose fields are body's: a compact JSON object the caller
// encoded itself, without the envelope's keys (schema, ts, type) at its top level. Nothing is
// checked or encoded again: the -O jsonl stream of a replayed suite writes tens of thousands.
func (p *Printer) EmitRaw(typ string, body []byte) error {
	var b bytes.Buffer
	b.Grow(len(body) + 64)
	p.envelope(&b, typ)
	if len(body) > 2 {
		b.WriteByte(',')
		b.Write(body[1 : len(body)-1])
	}
	return p.write(&b)
}

// EmitObject writes one line of type typ whose fields are v's, which must encode as a JSON
// object: a struct's fields keep their declaration order.
func (p *Printer) EmitObject(typ string, v any) error {
	var body bytes.Buffer
	if err := encode(&body, v); err != nil {
		return err
	}
	raw := body.Bytes()
	if len(raw) < 2 || raw[0] != '{' {
		return fmt.Errorf("output: %T does not encode as a JSON object", v)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return err
	}
	for k := range keys {
		if reserved(k) {
			return errReserved
		}
	}
	var b bytes.Buffer
	p.envelope(&b, typ)
	if inner := raw[1 : len(raw)-1]; len(bytes.TrimSpace(inner)) > 0 {
		b.WriteByte(',')
		b.Write(inner)
	}
	return p.write(&b)
}

func reserved(k string) bool { return k == "schema" || k == "ts" || k == "type" }

func (p *Printer) envelope(b *bytes.Buffer, typ string) {
	fmt.Fprintf(b, `{"schema":%d,"ts":%d,"type":`, Schema, p.now().UnixMilli())
	_ = encode(b, typ)
}

func (p *Printer) write(b *bytes.Buffer) error {
	b.WriteString("}\n")
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.w.Write(b.Bytes()); err != nil {
		return err
	}
	if f, ok := p.w.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

// encode writes v as compact JSON without HTML escaping (so "<" and "&" stay readable).
func encode(b *bytes.Buffer, v any) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	b.Write(bytes.TrimRight(tmp.Bytes(), "\n"))
	return nil
}
