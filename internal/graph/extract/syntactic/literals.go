package syntactic

import (
	"bytes"
	"fmt"
	"go/scanner"
	"go/token"

	ts "github.com/odvcencio/gotreesitter"
)

// Where a file writes string literals, for a rename that lists the old name written in one: the
// text of each literal, by the language's own reading of the file, so that a comment, an
// identifier or a character literal is never taken for a string. Go reads with go/scanner,
// Java, TypeScript, TSX and JavaScript with tree-sitter (the same grammars the tier parses with),
// read at the time of the rename from the few files that may spell the name.

// stringNodes are the tree-sitter node kinds that are string literals, in the grammars this reads:
// Java's string literal and text block, TypeScript's and JavaScript's string and template string.
var stringNodes = setOf("string_literal", "text_block", "string", "template_string")

// maxStringParse is the largest file of a tree-sitter language whose strings StringRanges reads: a
// parse holds about a thousand times its source while it runs.
const maxStringParse = 256 << 10

// substitutionNodes are the parts of a template string that are code, not text.
var substitutionNodes = setOf("template_substitution")

// StringLanguage reports whether the file at p is in a language whose string literals
// StringRanges reads.
func StringLanguage(p string) bool { return sigLang(p) != 0 }

// StringRanges is the text of every string literal the file p holding src writes, as byte ranges
// in file order: a literal's delimiters included, a template string's substitutions (code) left
// out, and each string written inside a substitution a range of its own. known is false for a
// language this does not read; err is a parse a limit stopped, which says nothing of the file. A
// file with a syntax error is read as far as its tree, or its scanner, goes.
func StringRanges(p string, src []byte) (rs []Range, known bool, err error) {
	l := sigLang(p)
	switch l {
	case 0:
		return nil, false, nil
	case langGo:
		return goStrings(src), true, nil
	}
	if len(src) > maxStringParse {
		return nil, true, fmt.Errorf("%d bytes, past the %d a rename parses for its strings", len(src), maxStringParse)
	}
	tree, lang, release, err := parseFor(l, src)
	if err != nil {
		return nil, true, err
	}
	defer release()
	var walk func(n *ts.Node)
	walk = func(n *ts.Node) {
		if n == nil {
			return
		}
		if stringNodes[n.Type(lang)] {
			at := int(n.StartByte())
			for i := 0; i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if !substitutionNodes[c.Type(lang)] {
					continue
				}
				if s := int(c.StartByte()); s > at {
					rs = append(rs, Range{at, s})
				}
				walk(c)
				at = int(c.EndByte())
			}
			if e := int(n.EndByte()); e > at {
				rs = append(rs, Range{at, e})
			}
			return
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i))
		}
	}
	walk(tree.RootNode())
	return rs, true, nil
}

// goStrings is every string literal of a Go file, interpreted and raw, by go/scanner: comments and
// rune literals are no strings, and the scanner reads on past an error as it recovers.
func goStrings(src []byte) []Range {
	fs := token.NewFileSet()
	f := fs.AddFile("", -1, len(src))
	var s scanner.Scanner
	s.Init(f, src, nil, 0)
	var rs []Range
	for {
		pos, tok, lit := s.Scan()
		switch tok {
		case token.EOF:
			return rs
		case token.STRING:
			at := f.Offset(pos)
			end := at + len(lit)
			if lit[0] == '`' {
				// A raw string's lit has its carriage returns removed: its end is the source's.
				if k := bytes.IndexByte(src[at+1:], '`'); k >= 0 {
					end = at + k + 2
				} else {
					end = len(src)
				}
			}
			rs = append(rs, Range{at, end})
		}
	}
}
