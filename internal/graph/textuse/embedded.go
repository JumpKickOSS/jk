package textuse

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph/extract/syntactic"
)

// Code written in a file of another format: a page's scripts, a component's blocks and expressions, a
// document that imports what it shows. No extractor reads it, so no answer lists its uses; these
// say where it writes a name or a file's path, by the text alone. Prose is no code: a document's
// fenced samples and code spans, a page's text and its comments name nothing, and a string only
// what it spells whole.

// proseExts are the formats that only quote code, or keep records of it.
var proseExts = []string{".txt", ".rst", ".adoc", ".asciidoc", ".org", ".tex", ".log", ".patch", ".diff", ".lock", ".map", ".csv", ".jsonl", ".ndjson"}

// document reports whether p is a Markdown document, plain or with components in it.
func document(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

// embedWindow is how much of the text from the start of a line a pattern of code is looked for in.
const embedWindow = 1 << 10

// Embeds reports whether the file p holding b has code of a language outside prose: pattern, that
// language's, is found on from a line that holds one of words.
func Embeds(p string, b []byte, words []string, pattern *regexp.Regexp) bool {
	if slices.Contains(proseExts, strings.ToLower(path.Ext(p))) || !found(b, words, pattern) {
		return false
	}
	return !document(p) || found(proseMasked(p, b), words, pattern)
}

func found(b []byte, words []string, pattern *regexp.Regexp) bool {
	for _, w := range words {
		for at := 0; ; {
			i := bytes.Index(b[at:], []byte(w))
			if i < 0 {
				break
			}
			i += at
			s := bytes.LastIndexByte(b[:i], '\n') + 1
			s = max(s, i-embedWindow/2) // a page in one line
			e := min(len(b), s+embedWindow)
			if pattern.Match(b[s:e]) {
				return true
			}
			at = i + len(w)
			if n := bytes.IndexByte(b[at:], '\n'); n >= 0 && at+n < e {
				at += n // the rest of the line was in the window
			}
		}
	}
	return false
}

// EmbeddedNames are the lines, in order, on which the code in p holding b writes one of names.
func EmbeddedNames(p string, b []byte, names []string) []int {
	if !slices.ContainsFunc(names, func(n string) bool { return n != "" && bytes.Contains(b, []byte(n)) }) {
		return nil
	}
	var at []int
	hit := func(s, e int) {
		if slices.Contains(names, string(b[s:e])) {
			at = append(at, s)
		}
	}
	for _, r := range embedded(p, b) {
		scanCode(b, r.Start, r.End, hit, hit)
	}
	return linesOf(b, at)
}

// EmbeddedPaths are the lines, in order, on which the code in p holding b names one of files
// (workspace-relative, as p) by its path: a relative one that leads there, with or without the file's
// extension, or one from an alias's or the root's directory that ends as the file's does.
func EmbeddedPaths(p string, b []byte, files []string) []int {
	if len(files) == 0 {
		return nil
	}
	by := map[string]bool{}
	for _, f := range files {
		for _, s := range pathForms(f) {
			by[s] = true
		}
	}
	dir := path.Dir(p)
	names := func(s string) bool {
		s, _, _ = strings.Cut(s, "?")
		s = strings.TrimSuffix(s, "/")
		if s == "" || len(s) > 512 || strings.ContainsAny(s, " \t:*") {
			return false
		}
		if s == "." || s == ".." || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
			for _, f := range pathForms(path.Join(dir, s)) {
				if by[f] {
					return true
				}
			}
			return false
		}
		rest := strings.TrimPrefix(s, "/")
		if i := strings.IndexByte(rest, '/'); i > 0 && strings.IndexByte("@$~#", rest[0]) >= 0 {
			rest = rest[i+1:] // past an alias: @/x, $lib/x
		} else if !strings.Contains(rest, "/") && rest == s {
			return false // a package
		}
		for _, f := range pathForms(rest) {
			for have := range by {
				if have == f || strings.HasSuffix(have, "/"+f) {
					return true
				}
			}
		}
		return false
	}
	var at []int
	str := func(s, e int) {
		if names(string(b[s:e])) {
			at = append(at, s)
		}
	}
	for _, r := range embedded(p, b) {
		scanCode(b, r.Start, r.End, func(int, int) {}, str)
	}
	return linesOf(b, at)
}

// pathForms are a file's path as code may write it: whole, without its extension, and as its
// directory where the file is the directory's index.
func pathForms(p string) []string {
	out := []string{p}
	bare := p
	for _, x := range []string{path.Ext(p), ".d"} {
		if x != "" && x != p && !strings.HasSuffix(bare, "/"+x) {
			bare = strings.TrimSuffix(bare, x)
		}
	}
	if bare != p {
		out = append(out, bare)
	}
	if path.Base(bare) == "index" && path.Dir(bare) != "." {
		out = append(out, path.Dir(bare))
	}
	return out
}

// linesOf are the lines of the offsets at, each once, in order.
func linesOf(b []byte, at []int) []int {
	slices.Sort(at)
	var out []int
	line, from := 1, 0
	for _, o := range at {
		line += bytes.Count(b[from:o], []byte("\n"))
		from = o
		if len(out) == 0 || out[len(out)-1] != line {
			out = append(out, line)
		}
	}
	return out
}

// blank overwrites b[s:e] with spaces, its line ends kept.
func blank(b []byte, s, e int) {
	for i := s; i < e; i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
}

// proseMasked is b with what the document p only quotes as code blanked: its fenced blocks, its code
// spans, its front matter and, in one with no components, its indented blocks.
func proseMasked(p string, b []byte) []byte {
	out := slices.Clone(b)
	fence := ""
	front := bytes.HasPrefix(b, []byte("---\n")) || bytes.HasPrefix(b, []byte("---\r\n"))
	plain := !strings.EqualFold(path.Ext(p), ".mdx")
	script := false
	for s := 0; s < len(b); {
		e := s + len(b[s:])
		if i := bytes.IndexByte(b[s:], '\n'); i >= 0 {
			e = s + i
		}
		l := strings.TrimSpace(string(b[s:e]))
		switch {
		case front:
			blank(out, s, e)
			front = s == 0 || l != "---"
		case fence != "":
			blank(out, s, e)
			if strings.HasPrefix(l, fence) {
				fence = ""
			}
		case script:
			script = !strings.Contains(l, "</script")
		case strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~"):
			fence = l[:3]
			blank(out, s, e)
		case strings.HasPrefix(l, "<script") && !strings.Contains(l, "</script"):
			script = true
		case plain && (bytes.HasPrefix(b[s:e], []byte("    ")) || bytes.HasPrefix(b[s:e], []byte("\t"))):
			blank(out, s, e)
		default:
			for i := s; i < e; i++ {
				if out[i] != '`' {
					continue
				}
				j := bytes.IndexByte(out[i+1:e], '`')
				if j < 0 {
					break
				}
				blank(out, i, i+j+2)
				i += j + 1
			}
		}
		s = e + 1
	}
	return out
}

// embedded are the parts of the file p holding b that are code: the whole of a file that is no
// markup; of markup its scripts, a component's opening block between --- lines, its {…} expressions,
// the names and attributes of its components, and the values of the attributes that take code.
func embedded(p string, b []byte) []syntactic.Range {
	doc := document(p)
	text := b
	if doc {
		text = proseMasked(p, b)
	}
	head := bytes.TrimSpace(b[:min(len(b), 512)])
	if !doc && !bytes.HasPrefix(head, []byte("<")) && !bytes.HasPrefix(head, []byte("---")) && !bytes.Contains(b, []byte("</")) {
		return []syntactic.Range{{Start: 0, End: len(b)}}
	}
	var out []syntactic.Range
	add := func(s, e int) {
		if e > s {
			out = append(out, syntactic.Range{Start: s, End: e})
		}
	}
	i := 0
	if !doc {
		if s := bytes.Index(text, []byte("---")); s >= 0 && len(bytes.TrimSpace(text[:s])) == 0 {
			if e := bytes.Index(text[s+3:], []byte("\n---")); e >= 0 {
				add(s+3, s+3+e)
				i = s + 3 + e + 4
			}
		}
	}
	for ; i < len(text); i++ {
		rest := text[i:]
		switch {
		case doc && (i == 0 || text[i-1] == '\n') && (bytes.HasPrefix(rest, []byte("import ")) || bytes.HasPrefix(rest, []byte("export "))):
			e := bytes.Index(rest, []byte("\n\n"))
			if e < 0 {
				e = len(rest)
			}
			add(i, i+e)
			i += e - 1
		case bytes.HasPrefix(rest, []byte("<!--")):
			e := bytes.Index(rest, []byte("-->"))
			if e < 0 {
				return out
			}
			i += e + 2
		case rest[0] == '<' && len(rest) > 1 && (isLetter(rest[1]) || rest[1] == '>'):
			i = tag(text, i, add) - 1
		case rest[0] == '{':
			e := braced(text, i)
			add(i+1, e)
			i = e
		}
	}
	return out
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// braced is where the brace opened at i closes, or the end of the text.
func braced(b []byte, i int) int {
	depth := 0
	end := len(b)
	scanBraces(b, i, len(b), func(at int, c byte) bool {
		if c == '{' {
			depth++
		} else if depth--; depth == 0 {
			end = at
			return false
		}
		return true
	})
	return end
}

// tag reads the tag opened at i, and for a script or a style what it holds, adding what is code; it
// returns where the text goes on.
func tag(b []byte, i int, add func(s, e int)) int {
	s := i + 1
	e := s
	for e < len(b) && (NameByte(b[e]) || strings.IndexByte(".-:$", b[e]) >= 0) {
		e++
	}
	name := string(b[s:e])
	component := name != "" && (name[0] >= 'A' && name[0] <= 'Z' || strings.Contains(name, "."))
	if component {
		add(s, e)
	}
	script, style := strings.EqualFold(name, "script"), strings.EqualFold(name, "style")
	data := false
	k := e
	for k < len(b) && b[k] != '>' {
		switch c := b[k]; {
		case c == '{':
			z := braced(b, k)
			add(k+1, z)
			k = z + 1
		case c == '<': // no tag after all
			return k
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '/' || c == '"' || c == '\'' || c == '=':
			k++
		default:
			as := k
			for k < len(b) && strings.IndexByte(" \t\r\n=>/{\"'", b[k]) < 0 {
				k++
			}
			if k == as {
				k++
				continue
			}
			attr := string(b[as:k])
			event := strings.HasPrefix(attr, "on:") || strings.HasPrefix(attr, "@") || strings.HasPrefix(attr, "class:") || strings.HasPrefix(attr, "style:")
			directive := strings.ContainsAny(attr, ":@") || strings.HasPrefix(attr, "x-") || strings.HasPrefix(attr, "v-") || strings.HasPrefix(attr, "on")
			if component || strings.Contains(attr, ":") && !event {
				add(as, k) // use:tooltip, and what a component is given
			}
			if k >= len(b) || b[k] != '=' {
				continue
			}
			k++
			if k >= len(b) || b[k] != '"' && b[k] != '\'' {
				continue // an expression's, or a bare word's
			}
			q := b[k]
			z := bytes.IndexByte(b[k+1:], q)
			if z < 0 {
				return len(b)
			}
			vs, ve := k+1, k+1+z
			value := strings.ToLower(string(b[vs:ve]))
			switch {
			case attr == "type" && (strings.Contains(value, "json") || strings.Contains(value, "template") || strings.Contains(value, "importmap")):
				data = true
			case directive:
				add(vs, ve)
			case attr == "src" || attr == "href":
				add(k, ve+1) // a path, as a string
			default:
				for j := vs; j < ve; j++ {
					if b[j] == '{' {
						y := min(braced(b, j), ve)
						add(j+1, y)
						j = y
					}
				}
			}
			k = ve + 1
		}
	}
	k = min(k+1, len(b))
	if (script || style) && k >= 2 && b[k-2] != '/' {
		end := bytes.Index(bytes.ToLower(b[k:]), []byte("</"+strings.ToLower(name)))
		if end < 0 {
			end = len(b) - k
		}
		if script && !data {
			add(k, k+end)
		}
		return k + end
	}
	return k
}

// scanBraces calls f with each brace of b[s:e] outside strings and comments, until f says to stop.
func scanBraces(b []byte, s, e int, f func(at int, c byte) bool) {
	for i := s; i < e; i++ {
		switch c := b[i]; c {
		case '{', '}':
			if !f(i, c) {
				return
			}
		default:
			if z := skipped(b, i, e); z > i {
				i = z - 1
			}
		}
	}
}

// skipped is where the comment or the string that starts at i ends; i when none does. A quote with no
// match on its line is none.
func skipped(b []byte, i, e int) int {
	switch b[i] {
	case '/':
		if i+1 < e && b[i+1] == '/' && (i == 0 || b[i-1] != ':') {
			if z := bytes.IndexByte(b[i:e], '\n'); z >= 0 {
				return i + z
			}
			return e
		}
		if i+1 < e && b[i+1] == '*' {
			if z := bytes.Index(b[i+2:e], []byte("*/")); z >= 0 {
				return i + 2 + z + 2
			}
			return e
		}
	case '"', '\'', '`':
		for k := i + 1; k < e; k++ {
			switch {
			case b[k] == '\\':
				k++
			case b[k] == b[i]:
				return k + 1
			case b[k] == '\n' && b[i] != '`':
				return i
			}
		}
	}
	return i
}

// scanCode calls word with each name the code in b[s:e] writes, and str with each string's text; a
// template string's substitutions are code.
func scanCode(b []byte, s, e int, word, str func(s, e int)) {
	for i := s; i < e; i++ {
		if NameByte(b[i]) || b[i] == '$' || b[i] >= 0x80 {
			k := i
			for k < e && (NameByte(b[k]) || b[k] == '$' || b[k] >= 0x80) {
				k++
			}
			word(i, k)
			if b[i] == '$' && k > i+1 {
				word(i+1, k) // a store's value, read through its name
			}
			i = k - 1
			continue
		}
		z := skipped(b, i, e)
		if z <= i {
			continue
		}
		if b[i] == '`' {
			for k := i + 1; k+1 < z; k++ {
				if b[k] == '$' && b[k+1] == '{' {
					y := min(braced(b, k+1), z)
					scanCode(b, k+2, y, word, str)
					k = y
				}
			}
		}
		if b[i] != '/' {
			str(i+1, z-1)
		}
		i = z - 1
	}
}
