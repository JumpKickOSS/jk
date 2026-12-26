package graph

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// The binary form of a fragment: what the content-addressed cache stores and
// the linker reads back. It carries exactly the JSON form's facts, is written
// from the canonical fragment (so equal facts are equal bytes), and has no
// version: a reader accepts exactly this layout or fails, and the caller
// extracts again (formats are not versioned before 1.0).
//
//	"JKGU"
//	strings:  n:uvarint (len:uvarint bytes)×n     string i+1; 0 is ""
//	header:   unit:str tier:byte extractor:str version:str
//	files:    n (path:str digest:str kind:str partial:byte stopped:byte order:str gaps:n (line:uvarint text why:str)×n)×n
//	decls:    n (sym parent kind sub name vis:str file:uvarint span extent sig doc:str tags:strs partial:byte)×n
//	refs:     n (from to rel:str file span grade:byte ctx:str)×n
//	mentions: n (from:str kind:byte anchor text rel:str file span ctx scheme:str kinds:strs dis:str suffixes:strs flags:byte)×n
//	anchors:  n (from kind name rel:str grade:byte file span scope:str)×n
//	mounts:   n (scope prefix under:str flags:byte method:str file span)×n
//	requests: n (from text scope:str file span)×n
//
// str is a uvarint index into the strings; strs is n:uvarint str×n. A span
// is four varints: its start line as the difference from the previous span's
// start line in the same list, its start column, its end line as the
// difference from its start line, and its end column. Strings are numbered
// in the order the fragment first uses them.

// binaryMagic changes with the layout: a blob an earlier layout wrote fails to decode, and its
// file is extracted again.
const binaryMagic = "JKGU"

var mentionKinds = []MentionKind{MentionName, MentionQualified, MentionMember, MentionFile, MentionModule, MentionAnchor}

// MarshalBinary writes the binary form of a canonical copy of f.
func (f *Fragment) MarshalBinary() ([]byte, error) {
	c := f.Clone()
	c.Canonicalize()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	e := binEncoder{index: map[string]uint64{"": 0}}
	// Body first (numbering strings), then the string table in front.
	e.str(c.Unit)
	e.byte(byte(c.Tier))
	e.str(c.Extractor)
	e.str(c.Version)
	e.uv(uint64(len(c.Files)))
	for _, file := range c.Files {
		e.str(file.Path)
		e.str(file.Digest)
		e.str(file.Kind)
		e.bool(file.Partial)
		e.bool(file.Stopped)
		e.str(file.Order)
		e.uv(uint64(len(file.Gaps)))
		for _, g := range file.Gaps {
			e.uv(uint64(g.Line))
			e.str(g.Text)
			e.str(g.Why)
		}
	}
	e.uv(uint64(len(c.Decls)))
	e.prev = 0
	for _, d := range c.Decls {
		e.str(d.Symbol)
		e.str(d.Parent)
		e.str(string(d.Kind))
		e.str(d.Subkind)
		e.str(d.Name)
		e.str(d.Visibility)
		e.uv(uint64(d.File))
		e.span(d.Span)
		e.spanAbs(d.Extent)
		e.str(d.Signature)
		e.str(d.Doc)
		e.strs(d.Tags)
		e.bool(d.Partial)
	}
	e.uv(uint64(len(c.Refs)))
	e.prev = 0
	for _, r := range c.Refs {
		e.str(r.From)
		e.str(r.To)
		e.str(r.Rel)
		e.uv(uint64(r.File))
		e.span(r.Span)
		e.byte(byte(r.Grade))
		e.str(r.Context)
	}
	e.uv(uint64(len(c.Mentions)))
	e.prev = 0
	for _, m := range c.Mentions {
		e.str(m.From)
		k := 0
		for i, mk := range mentionKinds {
			if mk == m.Kind {
				k = i
			}
		}
		e.byte(byte(k))
		e.str(m.AnchorKind)
		e.str(m.Text)
		e.str(m.Rel)
		e.uv(uint64(m.File))
		e.span(m.Span)
		e.str(m.Context)
		e.str(m.Scheme)
		kinds := make([]string, len(m.DeclKinds))
		for i, dk := range m.DeclKinds {
			kinds[i] = string(dk)
		}
		e.strs(kinds)
		e.str(m.Disambiguator)
		e.strs(m.Suffixes)
		flags := byte(0)
		if m.Unique {
			flags |= 1
		}
		if m.Literal {
			flags |= 2
		}
		if m.Hidden {
			flags |= 4
		}
		e.byte(flags)
	}
	e.uv(uint64(len(c.Anchors)))
	e.prev = 0
	for _, a := range c.Anchors {
		e.str(a.From)
		e.str(a.Kind)
		e.str(a.Name)
		e.str(a.Rel)
		e.byte(byte(a.Grade))
		e.uv(uint64(a.File))
		e.span(a.Span)
		e.str(a.Scope)
	}
	e.uv(uint64(len(c.Mounts)))
	e.prev = 0
	for _, m := range c.Mounts {
		e.str(m.Scope)
		e.str(m.Prefix)
		e.str(m.Under)
		var flags byte
		if m.Unknown {
			flags |= 1
		}
		if m.Fallback {
			flags |= 2
		}
		if m.Client {
			flags |= 4
		}
		e.byte(flags)
		e.str(m.Method)
		e.uv(uint64(m.File))
		e.span(m.Span)
	}
	e.uv(uint64(len(c.Requests)))
	e.prev = 0
	for _, r := range c.Requests {
		e.str(r.From)
		e.str(r.Text)
		e.str(r.Scope)
		e.uv(uint64(r.File))
		e.span(r.Span)
	}
	n := len(binaryMagic) + binary.MaxVarintLen64
	for _, s := range e.order {
		n += binary.MaxVarintLen64 + len(s)
	}
	out := make([]byte, 0, n+len(e.body))
	out = append(out, binaryMagic...)
	out = binary.AppendUvarint(out, uint64(len(e.order)))
	for _, s := range e.order {
		out = binary.AppendUvarint(out, uint64(len(s)))
		out = append(out, s...)
	}
	return append(out, e.body...), nil
}

type binEncoder struct {
	body  []byte
	index map[string]uint64
	order []string
	prev  int
}

func (e *binEncoder) uv(v uint64) { e.body = binary.AppendUvarint(e.body, v) }
func (e *binEncoder) v(v int64)   { e.body = binary.AppendVarint(e.body, v) }
func (e *binEncoder) byte(b byte) { e.body = append(e.body, b) }
func (e *binEncoder) bool(b bool) {
	if b {
		e.byte(1)
	} else {
		e.byte(0)
	}
}

func (e *binEncoder) str(s string) {
	i, ok := e.index[s]
	if !ok {
		e.order = append(e.order, s)
		i = uint64(len(e.order))
		e.index[s] = i
	}
	e.uv(i)
}

func (e *binEncoder) strs(ss []string) {
	e.uv(uint64(len(ss)))
	for _, s := range ss {
		e.str(s)
	}
}

func (e *binEncoder) span(s Span) {
	e.v(int64(s.Start.Line - e.prev))
	e.prev = s.Start.Line
	e.rest(s)
}

// spanAbs writes a span relative to the previous span without moving it (a
// declaration's extent starts near its name, so the difference is small).
func (e *binEncoder) spanAbs(s Span) {
	e.v(int64(s.Start.Line - e.prev))
	e.rest(s)
}

func (e *binEncoder) rest(s Span) {
	e.v(int64(s.Start.Col))
	e.v(int64(s.End.Line - s.Start.Line))
	e.v(int64(s.End.Col))
}

// ErrFragmentBinary is wrapped by every error for bytes that are not a
// fragment's binary form.
var ErrFragmentBinary = errors.New("not a binary graph fragment")

// UnmarshalBinary reads the binary form and validates it.
func (f *Fragment) UnmarshalBinary(data []byte) error {
	if len(data) < len(binaryMagic) || string(data[:len(binaryMagic)]) != binaryMagic {
		return fmt.Errorf("%w: bad magic", ErrFragmentBinary)
	}
	d := binDecoder{b: data, off: len(binaryMagic)}
	n := d.count(1)
	// One allocation for every string: the table's bytes as a string, sliced.
	start := d.off
	type loc struct{ a, b int }
	locs := make([]loc, n)
	for i := range locs {
		l := d.count(1)
		if !d.need(l) {
			break
		}
		locs[i] = loc{d.off - start, d.off - start + l}
		d.off += l
	}
	if d.err != nil {
		return d.err
	}
	table := string(data[start:d.off])
	d.strs = make([]string, n+1)
	for i, l := range locs {
		d.strs[i+1] = table[l.a:l.b]
	}
	out := Fragment{Unit: d.str(), Tier: Tier(d.byte()), Extractor: d.str(), Version: d.str()}
	out.Files = make([]File, d.count(4))
	for i := range out.Files {
		out.Files[i] = File{Path: d.str(), Digest: d.str(), Kind: d.str(), Partial: d.flag(), Stopped: d.flag(), Order: d.str()}
		if ng := d.count(3); ng > 0 {
			out.Files[i].Gaps = make([]Gap, ng)
			for j := range out.Files[i].Gaps {
				out.Files[i].Gaps[j] = Gap{Line: int(d.uv()), Text: d.str(), Why: d.str()}
			}
		}
	}
	if nd := d.count(11); nd > 0 {
		out.Decls = make([]Decl, nd)
		d.prev = 0
		for i := range out.Decls {
			out.Decls[i] = Decl{Symbol: d.str(), Parent: d.str(), Kind: DeclKind(d.str()), Subkind: d.str(), Name: d.str(),
				Visibility: d.str(), File: d.int(), Span: d.span(), Extent: d.spanAbs(), Signature: d.str(), Doc: d.str(),
				Tags: d.strList(), Partial: d.flag()}
		}
	}
	if nr := d.count(9); nr > 0 {
		out.Refs = make([]Ref, nr)
		d.prev = 0
		for i := range out.Refs {
			out.Refs[i] = Ref{From: d.str(), To: d.str(), Rel: d.str(), File: d.int(), Span: d.span(), Grade: Grade(d.byte()), Context: d.str()}
		}
	}
	if nm := d.count(16); nm > 0 {
		out.Mentions = make([]Mention, nm)
		d.prev = 0
		for i := range out.Mentions {
			m := Mention{From: d.str()}
			k := int(d.byte())
			if k >= len(mentionKinds) {
				d.fail("mention kind %d", k)
				break
			}
			m.Kind = mentionKinds[k]
			m.AnchorKind, m.Text, m.Rel = d.str(), d.str(), d.str()
			m.File, m.Span = d.int(), d.span()
			m.Context, m.Scheme = d.str(), d.str()
			for _, k := range d.strList() {
				m.DeclKinds = append(m.DeclKinds, DeclKind(k))
			}
			m.Disambiguator, m.Suffixes = d.str(), d.strList()
			flags := d.byte()
			if flags&^7 != 0 {
				d.fail("mention flags %d", flags)
			}
			m.Unique, m.Literal, m.Hidden = flags&1 != 0, flags&2 != 0, flags&4 != 0
			out.Mentions[i] = m
		}
	}
	if na := d.count(10); na > 0 {
		out.Anchors = make([]AnchorFact, na)
		d.prev = 0
		for i := range out.Anchors {
			out.Anchors[i] = AnchorFact{From: d.str(), Kind: d.str(), Name: d.str(), Rel: d.str(), Grade: Grade(d.byte()),
				File: d.int(), Span: d.span(), Scope: d.str()}
		}
	}
	if nm := d.count(10); nm > 0 {
		out.Mounts = make([]MountFact, nm)
		d.prev = 0
		for i := range out.Mounts {
			m := MountFact{Scope: d.str(), Prefix: d.str(), Under: d.str()}
			flags := d.byte()
			if flags&^7 != 0 {
				d.fail("mount flags %d", flags)
			}
			m.Unknown, m.Fallback, m.Client = flags&1 != 0, flags&2 != 0, flags&4 != 0
			m.Method = d.str()
			m.File, m.Span = d.int(), d.span()
			out.Mounts[i] = m
		}
	}
	if nr := d.count(8); nr > 0 {
		out.Requests = make([]RequestFact, nr)
		d.prev = 0
		for i := range out.Requests {
			out.Requests[i] = RequestFact{From: d.str(), Text: d.str(), Scope: d.str(), File: d.int(), Span: d.span()}
		}
	}
	if d.err != nil {
		return d.err
	}
	if d.off != len(data) {
		return fmt.Errorf("%w: %d trailing bytes", ErrFragmentBinary, len(data)-d.off)
	}
	if err := out.Validate(); err != nil {
		return err
	}
	*f = out
	return nil
}

type binDecoder struct {
	b    []byte
	off  int
	err  error
	strs []string
	prev int
}

func (d *binDecoder) fail(format string, args ...any) {
	if d.err == nil {
		d.err = fmt.Errorf("%w: "+format, append([]any{ErrFragmentBinary}, args...)...)
	}
}

func (d *binDecoder) need(n int) bool {
	if d.err != nil {
		return false
	}
	if n < 0 || d.off+n > len(d.b) {
		d.fail("cut short")
		return false
	}
	return true
}

func (d *binDecoder) uv() uint64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Uvarint(d.b[d.off:])
	if n <= 0 {
		d.fail("bad number at %d", d.off)
		return 0
	}
	d.off += n
	return v
}

func (d *binDecoder) v() int64 {
	if d.err != nil {
		return 0
	}
	v, n := binary.Varint(d.b[d.off:])
	if n <= 0 {
		d.fail("bad number at %d", d.off)
		return 0
	}
	d.off += n
	return v
}

// count reads a length whose items take at least min bytes each, so a
// damaged length cannot make the reader allocate past the input.
func (d *binDecoder) count(min int) int {
	v := d.uv()
	if v > uint64(len(d.b)-d.off)/uint64(min) {
		d.fail("count %d past the end", v)
		return 0
	}
	return int(v)
}

func (d *binDecoder) int() int {
	v := d.uv()
	if v > 1<<31 {
		d.fail("index %d", v)
		return 0
	}
	return int(v)
}

func (d *binDecoder) byte() byte {
	if !d.need(1) {
		return 0
	}
	b := d.b[d.off]
	d.off++
	return b
}

func (d *binDecoder) flag() bool {
	b := d.byte()
	if b > 1 {
		d.fail("flag %d", b)
	}
	return b == 1
}

func (d *binDecoder) str() string {
	i := d.uv()
	if i >= uint64(len(d.strs)) {
		d.fail("string %d of %d", i, len(d.strs))
		return ""
	}
	return d.strs[i]
}

func (d *binDecoder) strList() []string {
	n := d.count(1)
	if n == 0 {
		return nil
	}
	out := make([]string, n)
	for i := range out {
		out[i] = d.str()
	}
	return out
}

func (d *binDecoder) span() Span {
	line := d.prev + int(d.v())
	d.prev = line
	return d.rest(line)
}

func (d *binDecoder) spanAbs() Span { return d.rest(d.prev + int(d.v())) }

func (d *binDecoder) rest(line int) Span {
	col := int(d.v())
	endLine := line + int(d.v())
	endCol := int(d.v())
	s := Span{Start: Pos{line, col}, End: Pos{endLine, endCol}}
	if s.Validate() != nil {
		d.fail("span %v", s)
	}
	return s
}
