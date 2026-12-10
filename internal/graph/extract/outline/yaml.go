package outline

import (
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// yamlFormat reads YAML: its documents as trees of keys and list items (tree.go), read as the
// kind of file they are (a workflow, a Kubernetes manifest, a compose file, an OpenAPI document,
// a Helm chart or values file) or else outlined by their keys. Anchors, aliases, tags and flow
// collections are not followed: a flow value is kept as its text. Lines of Helm template
// directives ({{ … }}) are skipped.
var yamlFormat = format{
	name:  "yaml",
	kind:  treeKind,
	rules: []graph.Rule{{Glob: "*.yml", Fold: true}, {Glob: "*.yaml", Fold: true}},
	read: func(d *doc) {
		readTree(d, parseYAML(d), true)
	},
}

// node is one key or list item of a YAML or JSON document.
type node struct {
	key  string // "" for a list item
	val  string // a scalar's text, unquoted; "" for a container
	item bool
	line int // 1-based
	col  int // 1-based byte column of the key, or of an item's value
	// vcol is the 1-based byte column of a scalar value where the parse knew it (0: search the
	// line for it; a JSON file of one long line must not be searched once per value).
	vcol int
	end  int // the last line of the node and everything under it
	kids []*node
	// block is a block scalar's lines (| or >), each with its line number.
	block []blockLine
	// indent is the column the node's key or "-" starts at (for the parse only).
	indent int
}

type blockLine struct {
	n    int
	col  int
	text string
}

// get is the kid with key k, or nil.
func (n *node) get(k string) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.kids {
		if c.key == k {
			return c
		}
	}
	return nil
}

// children is n's kids (none for no node).
func (n *node) children() []*node {
	if n == nil {
		return nil
	}
	return n.kids
}

// str is the scalar value of the kid with key k ("" when none).
func (n *node) str(k string) string {
	if c := n.get(k); c != nil {
		return c.val
	}
	return ""
}

// at walks keys from n: nil when one is missing.
func (n *node) at(keys ...string) *node {
	for _, k := range keys {
		n = n.get(k)
	}
	return n
}

// items is n's list items, or for a flow list value ("[a, b]") one item per element.
func (n *node) items() []*node {
	if n == nil {
		return nil
	}
	if n.val != "" && strings.HasPrefix(n.val, "[") {
		var out []*node
		for _, e := range flowList(n.val) {
			out = append(out, &node{item: true, val: unquote(e), line: n.line, end: n.line})
		}
		return out
	}
	var out []*node
	for _, c := range n.kids {
		if c.item {
			out = append(out, c)
		}
	}
	return out
}

// scalars is n's value as a list of strings: a scalar, a flow list, or a block list of scalars.
func (n *node) scalars() []*node {
	if n == nil {
		return nil
	}
	if n.val != "" && !strings.HasPrefix(n.val, "[") {
		return []*node{n}
	}
	var out []*node
	for _, it := range n.items() {
		if it.val != "" {
			out = append(out, it)
		}
	}
	return out
}

// text is a scalar's text: a block scalar's lines joined by newlines, else its value.
func (n *node) text() string {
	if n == nil {
		return ""
	}
	if len(n.block) > 0 {
		lines := make([]string, len(n.block))
		for i, b := range n.block {
			lines[i] = b.text
		}
		return strings.Join(lines, "\n")
	}
	return n.val
}

// flowList splits a flow list's text ("[a, 'b, c', {d: e}]") at its top-level commas.
func flowList(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	var out []string
	depth, quote, start := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			depth++
		case c == ']' || c == '}':
			depth--
		case c == ',' && depth == 0:
			if e := strings.TrimSpace(s[start:i]); e != "" {
				out = append(out, e)
			}
			start = i + 1
		}
	}
	if e := strings.TrimSpace(s[start:]); e != "" {
		out = append(out, e)
	}
	return out
}

// parseYAML reads d's lines as YAML documents, one root per document (its kids the top keys).
func parseYAML(d *doc) []*node {
	var roots []*node
	root := &node{indent: -1}
	stack := []*node{root}
	var blk *node // the node whose block scalar is being read
	newDoc := func() {
		if len(root.kids) > 0 {
			roots = append(roots, root)
		}
		root = &node{indent: -1}
		stack = []*node{root}
		blk = nil
	}
	touch := func(n int) {
		for _, s := range stack {
			s.end = n
		}
	}
	for i, raw := range d.lines {
		n := i + 1
		content := strings.TrimSpace(raw)
		indent := indentOf(raw)
		if blk != nil {
			if content == "" || indent > blk.indent {
				if content != "" {
					blk.block = append(blk.block, blockLine{n: n, col: indent + 1, text: content})
					touch(n)
				}
				continue
			}
			blk = nil
		}
		switch {
		case content == "" || content[0] == '#' || content[0] == '%' || strings.HasPrefix(content, "{{"):
			continue
		case indent == 0 && (content == "---" || strings.HasPrefix(content, "--- ") || content == "..."):
			newDoc()
			continue
		}
		col := indent
		var item *node
		for strings.HasPrefix(content, "- ") || content == "-" {
			// A list item: it belongs to the nearest node left of it, or to a key at its own
			// column (YAML lets a key's items start at the key's column).
			for len(stack) > 1 {
				top := stack[len(stack)-1]
				if top.indent < col || top.indent == col && !top.item && top.val == "" && item == nil {
					break
				}
				stack = stack[:len(stack)-1]
			}
			parent := stack[len(stack)-1]
			if item != nil {
				parent = item
			}
			it := &node{item: true, line: n, col: col + 1, end: n, indent: col}
			parent.kids = append(parent.kids, it)
			stack = append(stack, it)
			item = it
			rest := strings.TrimLeft(strings.TrimPrefix(content, "-"), " ")
			col += len(content) - len(rest)
			content = rest
		}
		if content == "" {
			touch(n)
			continue
		}
		k, v, ok := yamlKey(content)
		if !ok {
			if item != nil {
				item.val = unquote(stripComment(content))
				item.col = col + 1
				if isBlockIndicator(item.val) {
					item.val, blk = "", item
				}
			}
			touch(n)
			continue
		}
		if item == nil {
			for len(stack) > 1 && stack[len(stack)-1].indent >= col {
				stack = stack[:len(stack)-1]
			}
		}
		parent := stack[len(stack)-1]
		kn := &node{key: k, line: n, col: col + 1, end: n, indent: col}
		v = stripComment(v)
		if isBlockIndicator(v) {
			blk = kn
		} else {
			kn.val = unquote(v)
		}
		parent.kids = append(parent.kids, kn)
		stack = append(stack, kn)
		touch(n)
	}
	if len(root.kids) > 0 {
		roots = append(roots, root)
	}
	return roots
}

// yamlKey splits "key: value" (or "key:") at the colon ending a plain or quoted key; ok is false
// for a line that is no key (a scalar, a flow collection).
func yamlKey(s string) (key, val string, ok bool) {
	if s == "" || s[0] == '[' || s[0] == '{' || s[0] == '&' || s[0] == '*' || s[0] == '!' || s[0] == '|' || s[0] == '>' {
		return "", "", false
	}
	if s[0] == '"' || s[0] == '\'' {
		q := s[0]
		end := strings.IndexByte(s[1:], q)
		if end < 0 {
			return "", "", false
		}
		rest := s[end+2:]
		if !strings.HasPrefix(rest, ":") || len(rest) > 1 && rest[1] != ' ' && rest[1] != '\t' {
			return "", "", false
		}
		return s[1 : end+1], strings.TrimSpace(rest[1:]), true
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ':':
			if i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t' {
				if i == 0 {
					return "", "", false
				}
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		case '#':
			if i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
				return "", "", false
			}
		}
	}
	return "", "", false
}

func isBlockIndicator(v string) bool {
	return v != "" && (v[0] == '|' || v[0] == '>') && len(v) <= 3 && strings.Trim(v[1:], "+-0123456789") == ""
}

// stripComment drops a trailing " # comment" outside quotes.
func stripComment(v string) string {
	quote := byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case (c == '"' || c == '\'') && (i == 0 || v[i-1] == ' ' || v[i-1] == '[' || v[i-1] == ','):
			quote = c
		case c == '#' && i > 0 && (v[i-1] == ' ' || v[i-1] == '\t'):
			return strings.TrimSpace(v[:i])
		}
	}
	return strings.TrimSpace(v)
}
