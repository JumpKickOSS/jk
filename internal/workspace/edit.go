package workspace

import (
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// AddMember lists member (a path relative to the root, slash-separated) in the [workspace]
// members of a root manifest's text and returns the new text. The array keeps its shape (one line
// or several, a trailing comma, the comments around it); a root without a [workspace] table gets
// one at its end, so the first member made in a single project makes it a workspace root (as
// `cargo new` does). Adding a member already listed, literally or by a glob, returns content
// unchanged. The result is parsed back, and an edit that does not list exactly the new member is
// an error, never a written file.
func AddMember(content, member string) (string, error) {
	member = strings.ReplaceAll(member, "\\", "/")
	if strings.TrimSpace(member) == "" {
		return "", fmt.Errorf("add member: the path is empty")
	}
	before, err := listedMembers(content)
	if err != nil {
		return "", err
	}
	for _, m := range before {
		if m == member {
			return content, nil
		}
		if ok, _ := path.Match(m, member); ok && strings.ContainsAny(m, "*?[") {
			return content, nil
		}
	}
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	trailing := strings.HasSuffix(content, "\n")
	lines := strings.Split(strings.TrimSuffix(strings.ReplaceAll(content, "\r\n", "\n"), "\n"), "\n")
	if content == "" {
		lines = nil
	}
	quoted := strconv.Quote(member)
	header := -1
	for i, l := range lines {
		if tableHeader(l) == "workspace" {
			header = i
			break
		}
	}
	switch {
	case header < 0:
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, "[workspace]", "members = ["+quoted+"]")
		trailing = true
	default:
		end := len(lines)
		for i := header + 1; i < len(lines); i++ {
			if strings.HasPrefix(strings.TrimSpace(lines[i]), "[") && tableHeader(lines[i]) != "" {
				end = i
				break
			}
		}
		key := -1
		for i := header + 1; i < end; i++ {
			if k, _, ok := strings.Cut(codeOf(lines[i]), "="); ok && strings.TrimSpace(k) == "members" {
				key = i
				break
			}
		}
		if key < 0 {
			indent := lines[header][:len(lines[header])-len(strings.TrimLeft(lines[header], " \t"))]
			lines = append(lines[:header+1], append([]string{indent + "members = [" + quoted + "]"}, lines[header+1:]...)...)
			break
		}
		closing := -1
		for i := key; i < end; i++ {
			c := codeOf(lines[i])
			if i == key {
				_, c, _ = strings.Cut(c, "=")
			}
			if unquoted(c, ']') >= 0 {
				closing = i
				break
			}
		}
		if closing < 0 {
			return "", fmt.Errorf("add member: the [workspace] members array is not closed")
		}
		if closing == key {
			l := lines[key]
			c := codeOf(l)
			_, rest, _ := strings.Cut(c, "=")
			at := len(c) - len(rest) + unquoted(rest, ']')
			prev := strings.TrimRight(c[:at], " \t")
			ins := ", " + quoted
			switch {
			case strings.HasSuffix(prev, "["):
				ins = quoted
			case strings.HasSuffix(prev, ","):
				ins = " " + quoted
			}
			lines[key] = l[:at] + ins + l[at:]
			break
		}
		for i := closing - 1; i >= key; i-- {
			c := strings.TrimRight(codeOf(lines[i]), " \t")
			if strings.TrimSpace(c) == "" {
				continue
			}
			if !strings.HasSuffix(c, ",") && !strings.HasSuffix(c, "[") {
				lines[i] = c + "," + lines[i][len(c):]
			}
			break
		}
		indent := "    "
		if key+1 < closing {
			n := lines[key+1]
			indent = n[:len(n)-len(strings.TrimLeft(n, " \t"))]
		}
		lines = append(lines[:closing], append([]string{indent + quoted + ","}, lines[closing:]...)...)
	}
	out := strings.Join(lines, nl)
	if trailing {
		out += nl
	}
	after, err := listedMembers(out)
	if err != nil {
		return "", fmt.Errorf("add member: the edit would not parse: %w", err)
	}
	if len(after) != len(before)+1 || after[len(after)-1] != member {
		return "", fmt.Errorf("add member: the edit of [workspace] members did not list %s", member)
	}
	return out, nil
}

// listedMembers are the [workspace] members content lists, in order.
func listedMembers(content string) ([]string, error) {
	var doc struct {
		Workspace struct {
			Members []string `toml:"members"`
		} `toml:"workspace"`
	}
	if err := toml.Unmarshal([]byte(content), &doc); err != nil {
		return nil, err
	}
	return doc.Workspace.Members, nil
}

// tableHeader is the name of the table a line opens ("workspace" for `[workspace] # c`), or "".
func tableHeader(line string) string {
	c := strings.TrimSpace(codeOf(line))
	if !strings.HasPrefix(c, "[") || strings.HasPrefix(c, "[[") || !strings.HasSuffix(c, "]") {
		return ""
	}
	return strings.TrimSpace(c[1 : len(c)-1])
}

// unquoted is the index of the first ch in s outside a string, or -1.
func unquoted(s string, ch byte) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ch:
			return i
		}
	}
	return -1
}

// codeOf is a line without its comment: a # outside a string.
func codeOf(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		ch := line[i]
		switch {
		case quote != 0:
			if ch == '\\' && quote == '"' {
				i++
			} else if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '#':
			return line[:i]
		}
	}
	return line
}
