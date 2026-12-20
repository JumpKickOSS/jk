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
	// read is how the file spelled each member it held, by key: an untouched token is written
	// back as the bytes it was read from, escapes and all (\u003c, a lone surrogate's \ud83d),
	// each by its own place in the file, never by what another token decoded to.
	read map[string]spelling
}

// spelling is one value's tokens as a file wrote them: a string's token, an array's elements' in
// order, and the member's key token. Each holds while the value is still the one read (val); a
// number keeps its text in json.Number, and an object its own spellings.
type spelling struct {
	key   string     // the member's key token ("" for an array element)
	val   any        // the value as read: a string, or an array's compact text
	raw   string     // a string's token
	elems []spelling // an array's elements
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

// bom is the UTF-8 byte-order mark some editors begin a file with (Visual Studio, Notepad): no
// part of its JSON, and kept as part of its layout.
var bom = []byte{0xEF, 0xBB, 0xBF}

// parseObject reads strict JSON whose root is an object, after a byte-order mark at its start;
// empty input is an empty object.
func parseObject(data []byte) (*object, error) {
	data = bytes.TrimPrefix(data, bom)
	if len(bytes.TrimSpace(data)) == 0 {
		return newObject(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, _, err := readValue(dec, data)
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
	return o, nil
}

// token is dec's next token, and its bytes in data (from its opening quote, for a string).
func token(dec *json.Decoder, data []byte) (json.Token, string, error) {
	from := dec.InputOffset()
	t, err := dec.Token()
	if err != nil {
		return t, "", err
	}
	raw := data[from:dec.InputOffset()]
	if _, ok := t.(string); ok {
		raw = raw[bytes.IndexByte(raw, '"'):]
	}
	return t, string(raw), nil
}

// readValue is dec's next value and its spelling in data.
func readValue(dec *json.Decoder, data []byte) (any, spelling, error) {
	t, raw, err := token(dec, data)
	if err != nil {
		return nil, spelling{}, err
	}
	switch d := t.(type) {
	case json.Delim:
		switch d {
		case '{':
			o := newObject()
			o.read = map[string]spelling{}
			for dec.More() {
				kt, kraw, err := token(dec, data)
				if err != nil {
					return nil, spelling{}, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, spelling{}, errors.New("an object key is not a string")
				}
				v, sp, err := readValue(dec, data)
				if err != nil {
					return nil, spelling{}, err
				}
				if _, dup := o.vals[k]; dup {
					return nil, spelling{}, fmt.Errorf("key %q twice", k)
				}
				sp.key = kraw
				o.read[k] = sp
				o.set(k, v)
			}
			_, err := dec.Token()
			return o, spelling{}, err
		case '[':
			l := []any{}
			var elems []spelling
			for dec.More() {
				v, sp, err := readValue(dec, data)
				if err != nil {
					return nil, spelling{}, err
				}
				l = append(l, v)
				elems = append(elems, sp)
			}
			_, err := dec.Token()
			return l, spelling{val: string(canon(l)), elems: elems}, err
		}
		return nil, spelling{}, fmt.Errorf("unexpected %v", d)
	case string:
		return d, spelling{val: d, raw: raw}, nil
	default:
		return d, spelling{}, nil
	}
}

// compact is v as one line, as it would be written, for comparing what a merge changed.
func compact(v any) []byte {
	var b bytes.Buffer
	writeValue(&b, v, nil, true)
	return b.Bytes()
}

// canon is v as one line with every string as encoding/json spells it: what a document holds,
// whatever the spelling of its file.
func canon(v any) []byte {
	var b bytes.Buffer
	writeValue(&b, v, nil, false)
	return b.Bytes()
}

// layout is a JSON file's own formatting, which jk keeps when it writes the file back: its indent
// unit (the first indented line's leading white space: tabs or spaces, however many), its line
// ending, whether it ends in one, and whether it begins with a byte-order mark. A new or empty file is two spaces, LF, a final newline. What
// is not kept: a file that puts more than one value on a line (an array inline, a one-line file)
// comes back one value per line, as an editor's formatter writes it.
type layout struct {
	indent, nl string
	final, bom bool
}

func layoutOf(data []byte) layout {
	l := layout{indent: "  ", nl: "\n", final: true, bom: bytes.HasPrefix(data, bom)}
	data = bytes.TrimPrefix(data, bom)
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
	if l.bom {
		out.Write(bom)
	}
	var flat bytes.Buffer
	writeValue(&flat, o, nil, true)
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

// writeValue writes v as one line; with keep, each token v holds as it was read (sp, and each
// object's own spellings) is written as its file spelled it.
func writeValue(b *bytes.Buffer, v any, sp *spelling, keep bool) {
	if !keep {
		sp = nil
	}
	switch t := v.(type) {
	case *object:
		b.WriteByte('{')
		for i, k := range t.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			r, ok := t.read[k]
			if ok && keep {
				b.WriteString(r.key)
			} else {
				writeString(b, k, nil)
			}
			b.WriteByte(':')
			var vs *spelling
			if ok {
				vs = &r
			}
			writeValue(b, t.vals[k], vs, keep)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		var used []bool
		if sp != nil {
			used = make([]bool, len(sp.elems))
		}
		for i, x := range t {
			if i > 0 {
				b.WriteByte(',')
			}
			// An element keeps the spelling of the first element read with its value not yet
			// written: the person's tokens in their order, whatever jk added or took out.
			var es *spelling
			if sp != nil {
				for j := range sp.elems {
					if !used[j] && sp.elems[j].holds(x) {
						used[j], es = true, &sp.elems[j]
						break
					}
				}
			}
			writeValue(b, x, es, keep)
		}
		b.WriteByte(']')
	case []string:
		l := make([]any, len(t))
		for i, s := range t {
			l[i] = s
		}
		writeValue(b, l, nil, keep)
	case string:
		writeString(b, t, sp)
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

// holds reports whether sp was read with the value v (a string, or an array); other values carry
// their spelling themselves.
func (sp spelling) holds(v any) bool {
	switch t := v.(type) {
	case string:
		return sp.raw != "" && sp.val == t
	case []any:
		return sp.elems != nil && sp.val == string(canon(t))
	}
	return false
}

// writeString writes s: as sp spells it when sp was read with s, else as encoding/json does
// without HTML escapes.
func writeString(b *bytes.Buffer, s string, sp *spelling) {
	if sp != nil && sp.holds(s) {
		b.WriteString(sp.raw)
		return
	}
	var enc bytes.Buffer
	e := json.NewEncoder(&enc)
	e.SetEscapeHTML(false)
	_ = e.Encode(s)
	b.WriteString(strings.TrimSuffix(enc.String(), "\n"))
}

// verifyJSON is the net under the layout-keeping writer: out, the text jk would write, must read
// back as strict JSON and, with everything of jk's taken out of both (strip), hold the document
// data held. A file whose edit does not is one jk cannot edit, and is left.
func verifyJSON(data, out []byte, strip func(*object) error) error {
	before, err := parseObject(data)
	if err != nil {
		return fmt.Errorf("%v; edit it by hand", err)
	}
	after, err := parseObject(out)
	if err != nil {
		return fmt.Errorf("jk's edit of it would not read back (%v); edit it by hand", err)
	}
	if err := strip(before); err != nil {
		return fmt.Errorf("%v; edit it by hand", err)
	}
	if err := strip(after); err != nil {
		return fmt.Errorf("jk's edit of it would not read back as jk wrote it (%v); edit it by hand", err)
	}
	if !bytes.Equal(canon(before), canon(after)) {
		return errors.New("jk's edit of it would change more than jk's own entries; edit it by hand")
	}
	return nil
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
