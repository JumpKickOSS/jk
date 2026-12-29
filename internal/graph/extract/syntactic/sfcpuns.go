package syntactic

import (
	"bytes"
	"maps"
	"strings"
)

// A component's puns are its scripts' and its template's: the expressions of the template's bindings
// and texts are code of the scripts' language, and a binding with no value (:label) is itself a pun,
// the component's property label set to the value label.

// boundPun is a binding with no value, which :label="value" writes apart.
var boundPun = punKind{sep: `="`, end: `"`}

func readSFCPuns(src []byte) (Puns, error) {
	blocks := scanSFC(src)
	scripts, l, ok := sfcScripts(blocks)
	ps := Puns{at: map[int]Pun{}}
	if ok {
		var err error
		if ps, err = readPuns(l, sfcCode(src, scripts)); err != nil {
			return ps, err
		}
	} else {
		l = langTS
	}
	for _, b := range blocks {
		if b.tag != "template" || b.external || (b.lang != "" && b.lang != "html") {
			continue
		}
		code, bound := templateCode(src, b)
		if code != nil {
			more, err := readPuns(l, code)
			if err != nil {
				return more, err
			}
			maps.Copy(ps.at, more.at)
			ps.broken = append(ps.broken, more.broken...)
		}
		for _, at := range bound {
			ps.at[at] = Pun{kind: boundPun}
		}
	}
	return ps, nil
}

// templateCode is template b's expressions that hold an object or a pattern (no other holds a pun),
// as statements where they are written, every other byte a space or a line end: nil when there is
// none; bound are the offsets of the names of its bindings with no value.
func templateCode(src []byte, b sfcBlock) (code []byte, bound []int) {
	put := func(from, to int, open, end string) {
		if bytes.IndexByte(src[from:to], '{') < 0 {
			return
		}
		if code == nil {
			code = sfcCode(src, nil)
		}
		copy(code[from:to], src[from:to])
		copy(code[from-len(open):], open)
		copy(code[to:], end)
	}
	for k := b.start; k < b.end; {
		n := bytes.IndexAny(src[k:b.end], "<{")
		if n < 0 {
			break
		}
		k += n
		rest := src[k:b.end]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			k = skipPast(src, k+4, "-->")
			continue
		case bytes.HasPrefix(rest, []byte("{{")):
			e := bytes.Index(rest, []byte("}}"))
			if e < 0 {
				return code, bound
			}
			put(k+2, k+e, "(", ");")
			k += e + 2
			continue
		case rest[0] == '{':
			k++
			continue
		}
		_, attrs, _, next, ok := sfcOpenTag(src, k)
		if !ok {
			k++
			continue
		}
		for _, a := range attrs {
			if a.bare {
				if at := boundName(a.name); at > 0 {
					bound = append(bound, a.at+at)
				}
				continue
			}
			if a.valueAt == 0 {
				continue
			}
			from, to := a.valueAt, a.valueAt+len(a.value)
			switch {
			case a.name[0] == '@' || strings.HasPrefix(a.name, "v-on"): // statements
				put(from, to, ";", ";")
			case a.name == "v-for":
				put(from, to, "(", ");")
				if of := strings.Index(a.value, " of "); of >= 0 && code != nil {
					copy(code[from+of:], " in ") // item of items is no expression
				}
			case a.name[0] == ':' || a.name[0] == '#' || a.name[0] == '.' || strings.HasPrefix(a.name, "v-"):
				put(from, to, "(", ");")
			}
		}
		k = next
	}
	return code, bound
}

// boundName is where the name of what attribute name binds begins in it, 0 for no binding, or one
// whose name is an expression.
func boundName(name string) int {
	for _, pre := range []string{":", "v-bind:", "."} {
		if rest, ok := strings.CutPrefix(name, pre); ok && rest != "" && rest[0] != '[' {
			return len(pre)
		}
	}
	return 0
}
