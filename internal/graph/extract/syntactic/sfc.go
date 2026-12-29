package syntactic

import (
	"bytes"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/ids"
)

// Single-file components (*.vue): a file of top-level blocks, `<template>`, `<script>`,
// `<script setup>`, `<style>` and custom ones, the way Vue's SFC compiler reads it. The code is
// the script blocks; this tier parses them as one TypeScript or JavaScript file the length of
// the component, every byte outside a script block's content a space (line ends kept), so the
// tree's lines and byte columns are the component's own and every span lands where the name is
// written. The template's expressions are not read here (a type checker reading the component's
// generated code does: the node pack's host with the project's Vue tooling).

// sfcBlock is one top-level block of a component.
type sfcBlock struct {
	tag string
	// lang is the lang attribute ("" when absent); setup says the block has a setup attribute;
	// external that it names its code in another file (src).
	lang     string
	setup    bool
	external bool
	// open is the offset of the block's '<'; start and end are its content, [start, end) in the
	// file.
	open, start, end int
}

// scanSFC is the top-level blocks of a component, in file order. A block left open runs to the
// end of the file; a stray closing tag, a comment, a doctype and text between blocks are skipped.
func scanSFC(src []byte) []sfcBlock {
	var out []sfcBlock
	i := 0
	for i < len(src) {
		lt := bytes.IndexByte(src[i:], '<')
		if lt < 0 {
			break
		}
		i += lt
		rest := src[i:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			i = skipPast(src, i+4, "-->")
			continue
		case len(rest) > 1 && (rest[1] == '/' || rest[1] == '!' || rest[1] == '?'):
			i = skipPast(src, i+1, ">")
			continue
		}
		name, attrs, selfClosed, next, ok := sfcOpenTag(src, i)
		if !ok {
			i++
			continue
		}
		b := sfcBlock{tag: name, open: i, start: next, end: next}
		for _, a := range attrs {
			switch a.name {
			case "lang":
				b.lang = a.value
			case "setup":
				b.setup = true
			case "src":
				b.external = true
			}
		}
		if selfClosed {
			out = append(out, b)
			i = next
			continue
		}
		if name == "template" && (b.lang == "" || b.lang == "html") {
			b.end, i = closeNested(src, next, name)
		} else {
			b.end, i = closeRaw(src, next, name)
		}
		out = append(out, b)
	}
	return out
}

// skipPast is the offset after the first end at or after from, or the file's end.
func skipPast(src []byte, from int, end string) int {
	if k := bytes.Index(src[from:], []byte(end)); k >= 0 {
		return from + k + len(end)
	}
	return len(src)
}

// sfcAttr is an attribute of a start tag: its name and where that is, its value and where that is
// between its quotes (valueAt 0 when it has none, or one without quotes).
type sfcAttr struct {
	name, value string
	at, valueAt int
	bare        bool // it has no value at all
}

// sfcOpenTag reads the start tag at src[i] ('<'): its name, its attributes, whether it closes itself, and the offset after its '>'. ok is false
// when no tag name follows the '<'.
func sfcOpenTag(src []byte, i int) (name string, attrs []sfcAttr, selfClosed bool, next int, ok bool) {
	j := i + 1
	for j < len(src) && isTagByte(src[j], j == i+1) {
		j++
	}
	if j == i+1 {
		return "", nil, false, 0, false
	}
	name = string(src[i+1 : j])
	for j < len(src) {
		c := src[j]
		switch {
		case c == '>':
			return name, attrs, j > 0 && src[j-1] == '/', j + 1, true
		case isSpace(c) || c == '/':
			j++
		default:
			k := j
			for k < len(src) && !isSpace(src[k]) && src[k] != '=' && src[k] != '>' && !(src[k] == '/' && k+1 < len(src) && src[k+1] == '>') {
				k++
			}
			a := sfcAttr{name: string(src[j:k]), at: j, bare: true}
			j = k
			for j < len(src) && isSpace(src[j]) {
				j++
			}
			if j < len(src) && src[j] == '=' {
				a.bare = false
				j++
				for j < len(src) && isSpace(src[j]) {
					j++
				}
				if j < len(src) && (src[j] == '"' || src[j] == '\'') {
					q := src[j]
					e := bytes.IndexByte(src[j+1:], q)
					if e < 0 {
						return name, attrs, false, len(src), true
					}
					a.value, a.valueAt = string(src[j+1:j+1+e]), j+1
					j += e + 2
				} else {
					k := j
					for k < len(src) && !isSpace(src[k]) && src[k] != '>' {
						k++
					}
					a.value = string(src[j:k])
					j = k
				}
			}
			if a.name == "" {
				j++
				continue
			}
			attrs = append(attrs, a)
		}
	}
	return name, attrs, false, len(src), true
}

func isTagByte(c byte, first bool) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
		return true
	}
	return !first && (c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':' || c == '.')
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// closeRaw is the end of a raw-text block's content (its `</name` closing tag, compared without
// case) and the offset after that tag; the file's end for both when it has none.
func closeRaw(src []byte, from int, name string) (end, next int) {
	for k := from; k < len(src); {
		lt := bytes.Index(src[k:], []byte("</"))
		if lt < 0 {
			break
		}
		at := k + lt
		if closesTag(src, at, name) {
			return at, skipPast(src, at, ">")
		}
		k = at + 2
	}
	return len(src), len(src)
}

// closeNested is closeRaw for a template, whose markup may hold templates of its own: opening and
// closing tags of the name are counted, comments skipped.
func closeNested(src []byte, from int, name string) (end, next int) {
	depth := 0
	for k := from; k < len(src); {
		lt := bytes.IndexByte(src[k:], '<')
		if lt < 0 {
			break
		}
		at := k + lt
		switch {
		case bytes.HasPrefix(src[at:], []byte("<!--")):
			k = skipPast(src, at+4, "-->")
			continue
		case closesTag(src, at, name):
			if depth == 0 {
				return at, skipPast(src, at, ">")
			}
			depth--
			k = skipPast(src, at, ">")
			continue
		}
		if n, _, self, after, ok := sfcOpenTag(src, at); ok && n == name {
			if !self {
				depth++
			}
			k = after
			continue
		}
		k = at + 1
	}
	return len(src), len(src)
}

// closesTag reports whether src[at:] is `</name` followed by a space, '/' or '>' (name compared
// without case, as HTML does).
func closesTag(src []byte, at int, name string) bool {
	e := at + 2 + len(name)
	if e > len(src) || src[at] != '<' || src[at+1] != '/' || !bytes.EqualFold(src[at+2:e], []byte(name)) {
		return false
	}
	return e == len(src) || isSpace(src[e]) || src[e] == '>' || src[e] == '/'
}

// sfcScriptLangs are the languages a component's scripts are read in (sfcScripts).
var sfcScriptLangs = []language{langJS, langTS, langTSX}

// sfcScripts are a component's script blocks with code in the file (not src=), and the language
// they are written in: TSX when one says tsx, TypeScript when one says ts, else JavaScript (JSX
// included). ok is false when it has none, or one in another language (coffee, say).
func sfcScripts(blocks []sfcBlock) (scripts []sfcBlock, l language, ok bool) {
	l = langJS
	for _, b := range blocks {
		if b.tag != "script" || b.external {
			continue
		}
		switch b.lang {
		case "", "js", "jsx":
		case "ts":
			if l != langTSX {
				l = langTS
			}
		case "tsx":
			l = langTSX
		default:
			return nil, 0, false
		}
		scripts = append(scripts, b)
	}
	return scripts, l, len(scripts) > 0
}

// sfcCode is src with every byte outside the scripts' contents a space but line ends (\n, \r):
// the same length and lines, so a position in it is the same position in src.
func sfcCode(src []byte, scripts []sfcBlock) []byte {
	out := make([]byte, len(src))
	at := 0
	blank := func(to int) {
		for ; at < to; at++ {
			if c := src[at]; c == '\n' || c == '\r' {
				out[at] = c
			} else {
				out[at] = ' '
			}
		}
	}
	for _, s := range scripts {
		blank(s.start)
		at = max(at, s.start)
		copy(out[at:s.end], src[at:s.end])
		at = max(at, s.end)
	}
	blank(len(src))
	return out
}

// extractSFC is the component extractor's Extract: the scripts parsed as one file of their
// language (sfcCode), the fragment's file the component with its own digest. A component with a
// block declares itself, its module's default export, at its first block's tag name, as the
// exact tier does (what a default import of it names).
func (x *extractor) extractSFC(p string, src []byte) (*graph.Fragment, error) {
	b := graph.NewBuilder(x, p, src, "code")
	blocks := scanSFC(src)
	if len(blocks) > 0 {
		root, pkg := x.opts.tsRoot(p)
		rel, _ := under(root, p)
		at := blocks[0].open + 1
		b.Decl(graph.Decl{Symbol: ids.TS(pkg, ids.TSModule(rel), ids.Term("default")).String(), Kind: graph.KindConstant,
			Subkind: "component", Name: "default", Visibility: graph.VisPublic,
			Span:   graph.Span{Start: posAt(src, at), End: posAt(src, at+len(blocks[0].tag))},
			Extent: graph.Span{Start: graph.Pos{Line: 1, Col: 1}, End: posAt(src, len(src))}})
	}
	var partial, stopped bool
	if scripts, l, ok := sfcScripts(blocks); ok {
		partial, stopped = x.code[l].parse(b, p, sfcCode(src, scripts))
	}
	f := b.Build()
	f.Files[0].Partial = partial || stopped
	f.Files[0].Stopped = stopped
	return f, nil
}

// posAt is the position (1-based line and byte column) of byte offset off of src.
func posAt(src []byte, off int) graph.Pos {
	line := 1 + bytes.Count(src[:off], []byte("\n"))
	return graph.Pos{Line: line, Col: off - (bytes.LastIndexByte(src[:off], '\n') + 1) + 1}
}
