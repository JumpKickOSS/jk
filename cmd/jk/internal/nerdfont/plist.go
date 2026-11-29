package nerdfont

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// itermFont is the Normal Font ("JetBrainsMonoNFM-Regular 12") of one profile in iTerm2's binary
// preferences: the profile named profile, else the one the Default Bookmark Guid names. "" when the
// data is not a binary plist of that shape.
func itermFont(data []byte, profile string) string {
	p, top, ok := parseBplist(data)
	if !ok {
		return ""
	}
	profiles, ok := p.dictGet(top, "New Bookmarks") // iTerm2 still calls profiles bookmarks
	if !ok {
		return ""
	}
	entries, ok := p.array(profiles)
	if !ok {
		return ""
	}
	matchKey, want := "Name", profile
	if want == "" {
		matchKey = "Guid"
		if ref, ok := p.dictGet(top, "Default Bookmark Guid"); ok {
			want, _ = p.str(ref)
			want = strings.TrimSpace(want)
		}
		if want == "" {
			return ""
		}
	}
	for _, e := range entries {
		ref, ok := p.dictGet(e, matchKey)
		if !ok {
			continue
		}
		if v, _ := p.str(ref); v != want {
			continue
		}
		if ref, ok := p.dictGet(e, "Normal Font"); ok {
			font, _ := p.str(ref)
			return strings.TrimSpace(font)
		}
		return ""
	}
	return ""
}

// bplist reads objects of a bplist00 document on demand: only the strings, arrays and
// dictionaries a lookup walks are decoded. Every read is bounds-checked; malformed data reads as
// absent.
type bplist struct {
	b                []byte
	offSize, refSize int
	n, table         uint64
}

const bplistTrailer = 32

func parseBplist(b []byte) (*bplist, uint64, bool) {
	if len(b) < 8+bplistTrailer || string(b[:8]) != "bplist00" {
		return nil, 0, false
	}
	t := b[len(b)-bplistTrailer:]
	p := &bplist{
		b:       b,
		offSize: int(t[6]),
		refSize: int(t[7]),
		n:       binary.BigEndian.Uint64(t[8:16]),
		table:   binary.BigEndian.Uint64(t[24:32]),
	}
	top := binary.BigEndian.Uint64(t[16:24])
	body := uint64(len(b) - bplistTrailer)
	if p.offSize < 1 || p.offSize > 8 || p.refSize < 1 || p.refSize > 8 || top >= p.n ||
		p.n > body || p.table > body || p.n*uint64(p.offSize) > body-p.table {
		return nil, 0, false
	}
	return p, top, true
}

// uint reads a big-endian unsigned integer of size bytes at off.
func (p *bplist) uint(off uint64, size int) (uint64, bool) {
	if off > uint64(len(p.b)) || uint64(size) > uint64(len(p.b))-off {
		return 0, false
	}
	var v uint64
	for _, c := range p.b[off : off+uint64(size)] {
		v = v<<8 | uint64(c)
	}
	return v, true
}

// object is the kind (high nibble of the marker), element count and content offset of ref.
func (p *bplist) object(ref uint64) (kind byte, count, start uint64, ok bool) {
	if ref >= p.n {
		return 0, 0, 0, false
	}
	off, ok := p.uint(p.table+ref*uint64(p.offSize), p.offSize)
	if !ok || off >= p.table {
		return 0, 0, 0, false
	}
	m := p.b[off]
	kind, count, start = m>>4, uint64(m&0x0f), off+1
	if count == 0x0f && kind != 0 {
		if start >= p.table || p.b[start]>>4 != 1 {
			return 0, 0, 0, false
		}
		size := 1 << (p.b[start] & 0x0f)
		if size > 8 {
			return 0, 0, 0, false
		}
		if count, ok = p.uint(start+1, size); !ok {
			return 0, 0, 0, false
		}
		start += 1 + uint64(size)
	}
	return kind, count, start, count <= p.table
}

func (p *bplist) str(ref uint64) (string, bool) {
	kind, n, start, ok := p.object(ref)
	if !ok {
		return "", false
	}
	switch kind {
	case 0x5: // ASCII
		if n > p.table-min(start, p.table) {
			return "", false
		}
		return string(p.b[start : start+n]), true
	case 0x6: // UTF-16BE, n code units
		if 2*n > p.table-min(start, p.table) {
			return "", false
		}
		u := make([]uint16, n)
		for i := range u {
			u[i] = binary.BigEndian.Uint16(p.b[start+2*uint64(i):])
		}
		return string(utf16.Decode(u)), true
	}
	return "", false
}

// refs reads n object references at start.
func (p *bplist) refs(start, n uint64) ([]uint64, bool) {
	if n > (p.table-min(start, p.table))/uint64(p.refSize) {
		return nil, false
	}
	out := make([]uint64, n)
	for i := range out {
		out[i], _ = p.uint(start+uint64(i)*uint64(p.refSize), p.refSize)
	}
	return out, true
}

func (p *bplist) array(ref uint64) ([]uint64, bool) {
	kind, n, start, ok := p.object(ref)
	if !ok || kind != 0xa {
		return nil, false
	}
	return p.refs(start, n)
}

// dictGet is the value of the string key in the dictionary ref.
func (p *bplist) dictGet(ref uint64, key string) (uint64, bool) {
	kind, n, start, ok := p.object(ref)
	if !ok || kind != 0xd {
		return 0, false
	}
	kv, ok := p.refs(start, 2*n)
	if !ok {
		return 0, false
	}
	for i := uint64(0); i < n; i++ {
		if k, _ := p.str(kv[i]); k == key {
			return kv[n+i], true
		}
	}
	return 0, false
}
