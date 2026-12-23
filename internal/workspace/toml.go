package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

// Pos is a place in a file. Line and Col are 1-based; Col counts bytes. A zero Line means the
// file as a whole.
type Pos struct {
	File string
	Line int
	Col  int
}

// String is file:line:col, file:line, or file.
func (p Pos) String() string {
	switch {
	case p.Line == 0:
		return p.File
	case p.Col == 0:
		return p.File + ":" + strconv.Itoa(p.Line)
	default:
		return p.File + ":" + strconv.Itoa(p.Line) + ":" + strconv.Itoa(p.Col)
	}
}

// Error is a refusal of a manifest, lock or configuration file at a position. Its text leads with
// the position, as file:line:col: message.
type Error struct {
	Pos Pos
	Msg string
}

func (e *Error) Error() string {
	if e.Pos.File == "" {
		return e.Msg
	}
	return e.Pos.String() + ": " + e.Msg
}

func errorf(at Pos, format string, args ...any) *Error {
	return &Error{Pos: at, Msg: fmt.Sprintf(format, args...)}
}

// document is a parsed TOML file: its values as JSON-able Go values and the position of every
// key, array element and table header. Values are map[string]any, []any, string, int64, float64
// and bool; dates and times become their RFC 3339 / TOML text.
type document struct {
	file string
	root map[string]any
	pos  map[string]Pos      // by path key (see pathKey)
	keys map[string][]string // each table's keys in first-written order, by path key
	raw  map[string]string   // the source text of numbers, by path key
}

// pathKey joins a key path. Array elements are their decimal index.
func pathKey(path []string) string { return strings.Join(path, "\x00") }

// lineEndings is a text with each CRLF as LF, and any other data (one with a NUL) as it is. What a
// lock is produced from is compared and digested so: git's autocrlf (Git for Windows' default)
// gives one commit's files either ending, and they are one state of the project.
func lineEndings(data []byte) []byte {
	if !bytes.Contains(data, []byte("\r\n")) || bytes.IndexByte(data, 0) >= 0 {
		return data
	}
	return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
}

// parseDocument parses data as TOML. A syntax or semantic error (a key defined twice, a table
// redefined) is an *Error at the offending position.
//
// It is read with LF line ends (lineEndings): TOML keeps a multi-line string's own, and one file is
// one document however git checked it out.
func parseDocument(file string, data []byte) (*document, error) {
	data = lineEndings(data)
	d, err := decodeDocument(file, data)
	if err != nil {
		return nil, err
	}
	d.pos, d.keys, d.raw = map[string]Pos{}, map[string][]string{}, map[string]string{}
	if err := d.index(data); err != nil {
		return nil, err
	}
	return d, nil
}

// decodeDocument is parseDocument's values alone, without the index: every position is the file,
// and keys come sorted. For a caller that needs a position only to refuse the document, which then
// parses it again (ParseLock): the index costs several times what the values do.
func decodeDocument(file string, data []byte) (*document, error) {
	var root map[string]any
	if err := toml.Unmarshal(data, &root); err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			line, col := de.Position()
			return nil, errorf(Pos{File: file, Line: line, Col: col}, "%s", strings.TrimPrefix(de.Error(), "toml: "))
		}
		return nil, errorf(Pos{File: file}, "%s", strings.TrimPrefix(err.Error(), "toml: "))
	}
	if root == nil {
		root = map[string]any{}
	}
	normalize(root)
	return &document{file: file, root: root}, nil
}

// normalize turns go-toml's date and time types into strings, in place, so every value is
// JSON-able as the protocol carries it.
func normalize(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = normalize(e)
		}
		return t
	case []any:
		for i, e := range t {
			t[i] = normalize(e)
		}
		return t
	case time.Time:
		return t.Format(time.RFC3339Nano)
	case toml.LocalDate:
		return t.String()
	case toml.LocalTime:
		return t.String()
	case toml.LocalDateTime:
		return t.String()
	case float64:
		if math.IsInf(t, 0) || math.IsNaN(t) {
			return strconv.FormatFloat(t, 'g', -1, 64)
		}
		return t
	default:
		return v
	}
}

// index walks the document's expressions and records where each key path is written.
func (d *document) index(data []byte) error {
	var p unstable.Parser
	p.Reset(data)
	// Positions come from an index of line starts: the parser's own Shape scans the document from
	// its first byte for every node, which made a lock of 4,600 lines cost 100 ms to read.
	lines := lineStarts(data)
	at := func(n *unstable.Node) Pos {
		if n == nil {
			return Pos{File: d.file}
		}
		line, col := lineCol(lines, int(n.Raw.Offset))
		return Pos{File: d.file, Line: line, Col: col}
	}
	arrays := map[string]int{} // array-of-tables path key → elements so far
	var current []string
	for p.NextExpression() {
		expr := p.Expression()
		switch expr.Kind {
		case unstable.Table, unstable.ArrayTable:
			parts, nodes := keyParts(expr)
			var full []string
			for i, part := range parts {
				full = append(full, part)
				d.note(full, at(nodes[i]))
				// A header names a path through an array of tables by its last element.
				if n, ok := arrays[pathKey(full)]; ok && i < len(parts)-1 {
					full = append(full, strconv.Itoa(n-1))
				}
			}
			if expr.Kind == unstable.ArrayTable {
				k := pathKey(full)
				idx := arrays[k]
				arrays[k] = idx + 1
				full = append(full, strconv.Itoa(idx))
				d.note(full, at(nodes[len(nodes)-1]))
			}
			current = full
		case unstable.KeyValue:
			d.keyValue(current, expr, at)
		}
	}
	if err := p.Error(); err != nil {
		// toml.Unmarshal accepted the document, so this should not happen; report it anyway.
		var pe *unstable.ParserError
		if errors.As(err, &pe) && len(pe.Highlight) > 0 {
			s := p.Shape(p.Range(pe.Highlight))
			return errorf(Pos{File: d.file, Line: s.Start.Line, Col: s.Start.Column}, "%s", pe.Message)
		}
		return errorf(Pos{File: d.file}, "%s", err.Error())
	}
	return nil
}

// lineStarts are the offsets at which data's lines begin, the first at 0.
func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineCol is the 1-based line and byte column of offset, given the document's line starts.
func lineCol(starts []int, offset int) (int, int) {
	i := sort.Search(len(starts), func(i int) bool { return starts[i] > offset }) - 1
	return i + 1, offset - starts[i] + 1
}

// keyValue records a key = value expression under table path base.
func (d *document) keyValue(base []string, kv *unstable.Node, at func(*unstable.Node) Pos) {
	parts, nodes := keyParts(kv)
	path := append(append([]string(nil), base...), parts...)
	for i := len(base) + 1; i <= len(path); i++ {
		d.note(path[:i], at(nodes[i-len(base)-1]))
	}
	d.value(path, kv.Value(), at)
}

// value records the positions inside an array or inline table value written at path.
func (d *document) value(path []string, v *unstable.Node, at func(*unstable.Node) Pos) {
	switch v.Kind {
	case unstable.Integer, unstable.Float:
		d.raw[pathKey(path)] = strings.ReplaceAll(string(v.Data), "_", "")
	case unstable.InlineTable:
		it := v.Children()
		for it.Next() {
			if n := it.Node(); n.Kind == unstable.KeyValue {
				d.keyValue(path, n, at)
			}
		}
	case unstable.Array:
		it := v.Children()
		i := 0
		for it.Next() {
			n := it.Node()
			if n.Kind == unstable.Comment {
				continue
			}
			el := append(append([]string(nil), path...), strconv.Itoa(i))
			d.note(el, at(firstRaw(n)))
			d.value(el, n, at)
			i++
		}
	}
}

// firstRaw is n, or for an array (which carries no range) its first element that does.
func firstRaw(n *unstable.Node) *unstable.Node {
	for n != nil && n.Kind == unstable.Array {
		c := n.Child()
		for c != nil && c.Kind == unstable.Comment {
			c = c.Next()
		}
		if c == nil {
			return nil
		}
		n = c
	}
	return n
}

func keyParts(n *unstable.Node) ([]string, []*unstable.Node) {
	var parts []string
	var nodes []*unstable.Node
	it := n.Key()
	for it.Next() {
		parts = append(parts, string(it.Node().Data))
		nodes = append(nodes, it.Node())
	}
	return parts, nodes
}

// note records the first position seen for path and its place in its parent's key order.
func (d *document) note(path []string, p Pos) {
	k := pathKey(path)
	if _, ok := d.pos[k]; ok {
		return
	}
	d.pos[k] = p
	parent := pathKey(path[:len(path)-1])
	d.keys[parent] = append(d.keys[parent], path[len(path)-1])
}

// at is the position of path, or of its nearest written ancestor, or the file.
func (d *document) at(path ...string) Pos {
	for i := len(path); i > 0; i-- {
		if p, ok := d.pos[pathKey(path[:i])]; ok {
			return p
		}
	}
	return Pos{File: d.file}
}

// orderedKeys is the keys of the table at path in the order the file writes them first; keys the
// index missed (none should be) follow, sorted.
func (d *document) orderedKeys(path []string, table map[string]any) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range d.keys[pathKey(path)] {
		if _, ok := table[k]; ok && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	var rest []string
	for k := range table {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// positionsUnder copies the positions recorded below path, keyed by the dotted path relative to
// it (array elements as [i]).
func (d *document) positionsUnder(path []string) map[string]Pos {
	prefix := pathKey(path)
	out := map[string]Pos{}
	for k, p := range d.pos {
		if k == prefix {
			out[""] = p
			continue
		}
		if !strings.HasPrefix(k, prefix+"\x00") {
			continue
		}
		out[relPath(strings.Split(k[len(prefix)+1:], "\x00"))] = p
	}
	return out
}

// relPath spells a key path as a.b[2].c.
func relPath(parts []string) string {
	var b strings.Builder
	for i, part := range parts {
		if _, err := strconv.Atoi(part); err == nil && i > 0 {
			b.WriteString("[" + part + "]")
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(part)
	}
	return b.String()
}

// typeName is how messages name a value's TOML type.
func typeName(v any) string {
	switch v.(type) {
	case string:
		return "a string"
	case int64:
		return "an integer"
	case float64:
		return "a float"
	case bool:
		return "a boolean"
	case []any:
		return "an array"
	case map[string]any:
		return "a table"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// rawScalar is a number as the file writes it (1.20 stays 1.20), else formatted.
func (d *document) rawScalar(path []string, v any) string {
	if s, ok := d.raw[pathKey(path)]; ok {
		return s
	}
	switch t := v.(type) {
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
