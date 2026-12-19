package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// An agent's settings file is the user's: jk changes only its own keys and keeps the others, in
// their order. encoding/json's maps would reorder them, so the files are read into these.

// object is a JSON object that keeps its keys' order.
type object struct {
	keys []string
	vals map[string]any // string, json.Number, bool, nil, *object, []any
	// spell, on a file's root object, is each string the file holds (key or value) as the file
	// spells it, by its decoded text: a member jk does not change is written back byte for byte,
	// escapes and all (\u003c, a lone surrogate's \ud83d), not as encoding/json would spell it.
	spell map[string]string
}

func newObject() *object { return &object{vals: map[string]any{}} }

func (o *object) get(k string) (any, bool) {
	v, ok := o.vals[k]
	return v, ok
}

// set puts v under k, at the end when k is new.
func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

// setFirst puts v under a new k at the front.
func (o *object) setFirst(k string, v any) {
	if _, ok := o.vals[k]; ok {
		o.vals[k] = v
		return
	}
	o.keys = append([]string{k}, o.keys...)
	o.vals[k] = v
}

func (o *object) del(k string) bool {
	if _, ok := o.vals[k]; !ok {
		return false
	}
	delete(o.vals, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
	return true
}

func (o *object) empty() bool { return len(o.keys) == 0 }

// child is the object under k, created when absent; an error when k holds something else.
func (o *object) child(k string) (*object, error) {
	v, ok := o.vals[k]
	if !ok || v == nil {
		c := newObject()
		o.set(k, c)
		return c, nil
	}
	c, ok := v.(*object)
	if !ok {
		return nil, fmt.Errorf("%q is not an object", k)
	}
	return c, nil
}

// list is the array under k ([] when absent); an error when k holds something else.
func (o *object) list(k string) ([]any, error) {
	v, ok := o.vals[k]
	if !ok || v == nil {
		return nil, nil
	}
	l, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%q is not an array", k)
	}
	return l, nil
}

// parseObject reads strict JSON whose root is an object; empty input is an empty object.
func parseObject(data []byte) (*object, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return newObject(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	spell := map[string]string{}
	v, err := readValue(dec, data, spell)
	if err != nil {
		return nil, fmt.Errorf("not strict JSON (%v)", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("not strict JSON (text after the value)")
	}
	o, ok := v.(*object)
	if !ok {
		return nil, errors.New("not a JSON object")
	}
	o.spell = spell
	return o, nil
}

// token is dec's next token; a string's spelling in data is noted in spell.
func token(dec *json.Decoder, data []byte, spell map[string]string) (json.Token, error) {
	from := dec.InputOffset()
	t, err := dec.Token()
	if s, ok := t.(string); ok && err == nil {
		raw := data[from:dec.InputOffset()]
		if i := bytes.IndexByte(raw, '"'); i >= 0 {
			if _, seen := spell[s]; !seen {
				spell[s] = string(raw[i:])
			}
		}
	}
	return t, err
}

func readValue(dec *json.Decoder, data []byte, spell map[string]string) (any, error) {
	t, err := token(dec, data, spell)
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		switch d {
		case '{':
			o := newObject()
			for dec.More() {
				kt, err := token(dec, data, spell)
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errors.New("an object key is not a string")
				}
				v, err := readValue(dec, data, spell)
				if err != nil {
					return nil, err
				}
				if _, dup := o.vals[k]; dup {
					return nil, fmt.Errorf("key %q twice", k)
				}
				o.set(k, v)
			}
			_, err := dec.Token()
			return o, err
		case '[':
			l := []any{}
			for dec.More() {
				v, err := readValue(dec, data, spell)
				if err != nil {
					return nil, err
				}
				l = append(l, v)
			}
			_, err := dec.Token()
			return l, err
		}
		return nil, fmt.Errorf("unexpected %v", d)
	default:
		return d, nil
	}
}

// compact is v as one line, for comparing what a merge changed.
func compact(v any) []byte {
	var b bytes.Buffer
	writeValue(&b, v, nil)
	return b.Bytes()
}

// layout is a JSON file's own formatting, which jk keeps when it writes the file back: its indent
// unit (the first indented line's leading white space: tabs or spaces, however many), its line
// ending, and whether it ends in one. A new or empty file is two spaces, LF, a final newline. What
// is not kept: a file that puts more than one value on a line (an array inline, a one-line file)
// comes back one value per line, as an editor's formatter writes it.
type layout struct {
	indent, nl string
	final      bool
}

func layoutOf(data []byte) layout {
	l := layout{indent: "  ", nl: "\n", final: true}
	if len(bytes.TrimSpace(data)) == 0 {
		return l
	}
	text := string(data)
	if strings.Contains(text, "\r\n") {
		l.nl = "\r\n"
	}
	lines := strings.Split(strings.TrimRight(text, "\r\n"), "\n")
	// One line comes back as many (a value per line): it ends in a newline as a new file does.
	l.final = strings.HasSuffix(text, "\n") || len(lines) == 1
	for _, line := range lines[1:] {
		line = strings.TrimRight(line, "\r")
		body := strings.TrimLeft(line, " \t")
		if ws := line[:len(line)-len(body)]; ws != "" && body != "" {
			l.indent = ws
			break
		}
	}
	return l
}

// pretty is o as the file is written, in l.
func pretty(o *object, l layout) []byte {
	var out bytes.Buffer
	var flat bytes.Buffer
	writeValue(&flat, o, o.spell)
	if err := json.Indent(&out, flat.Bytes(), "", l.indent); err != nil {
		panic(err) // writeValue writes valid JSON
	}
	b := out.Bytes()
	if l.nl != "\n" {
		b = bytes.ReplaceAll(b, []byte("\n"), []byte(l.nl))
	}
	if l.final {
		b = append(b, l.nl...)
	}
	return b
}

// writeValue writes v as one line; a string spell holds is written as the file spelled it.
func writeValue(b *bytes.Buffer, v any, spell map[string]string) {
	switch t := v.(type) {
	case *object:
		b.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeString(b, k, spell)
			b.WriteByte(':')
			writeValue(b, t.vals[k], spell)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, x := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			writeValue(b, x, spell)
		}
		b.WriteByte(']')
	case []string:
		l := make([]any, len(t))
		for i, s := range t {
			l[i] = s
		}
		writeValue(b, l, spell)
	case string:
		writeString(b, t, spell)
	case json.Number:
		b.WriteString(t.String())
	case bool:
		if t {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case nil:
		b.WriteString("null")
	default:
		panic(fmt.Sprintf("agents: no JSON for %T", v))
	}
}

func writeString(b *bytes.Buffer, s string, spell map[string]string) {
	if raw, ok := spell[s]; ok {
		b.WriteString(raw)
		return
	}
	var enc bytes.Buffer
	e := json.NewEncoder(&enc)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	b.WriteString(strings.TrimSuffix(enc.String(), "\n"))
}

// obj builds an object from key, value pairs.
func obj(kv ...any) *object {
	o := newObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.set(kv[i].(string), kv[i+1])
	}
	return o
}

func strs(ss ...string) []any {
	l := make([]any, len(ss))
	for i, s := range ss {
		l[i] = s
	}
	return l
}
