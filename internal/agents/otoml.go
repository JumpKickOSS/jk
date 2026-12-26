package agents

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	toml "github.com/pelletier/go-toml/v2"
)

// Codex's config.toml is the user's: jk edits it by its lines, adding or taking out only its own
// table ([mcp_servers.jk]) and keeping every other line, comment and blank as it was. The file
// is read as TOML first, so one jk cannot parse is left alone.

// tomlHeader is a table or array-of-tables header line, with an optional trailing comment.
var tomlHeader = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*\[\[?\s*([^\[\]#]+?)\s*\]\]?\s*(#.*)?$`) })

// tomlServer is jk's table.
const tomlServer = "mcp_servers." + Server

var tomlServerLines = []string{"[" + tomlServer + "]", `command = "jk"`, `args = ["mcp"]`}

// tableName is the dotted name a header line opens, its key parts unquoted ("" when the line is
// not a header).
func tableName(line string) string {
	m := tomlHeader().FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	parts := strings.Split(m[1], ".")
	for i, p := range parts {
		p = strings.TrimSpace(p)
		if len(p) >= 2 && (p[0] == '"' || p[0] == '\'') && p[len(p)-1] == p[0] {
			p = p[1 : len(p)-1]
		}
		parts[i] = p
	}
	return strings.Join(parts, ".")
}

// headers is the dotted name of the table each line opens, "" for a line that opens none: not a
// header, or a header's look-alike inside a multi-line string, basic or literal. inside says which lines
// start inside such a string: no key is set on them.
func headers(lines []string) (names []string, inside []bool) {
	names, inside = make([]string, len(lines)), make([]bool, len(lines))
	open := "" // the delimiter of the multi-line string a line starts inside, "" for none
	for i, l := range lines {
		inside[i] = open != ""
		if open == "" {
			names[i] = tableName(l)
		}
		for rest := l; ; {
			if open == "" {
				// A comment ends what the line says.
				if h := strings.IndexByte(rest, '#'); h >= 0 && h < firstDelim(rest) {
					break
				}
			}
			at := firstDelim(rest)
			if open != "" {
				at = strings.Index(rest, open)
			}
			if at < 0 || at >= len(rest) {
				break
			}
			if open == "" {
				open = rest[at : at+3]
			} else {
				open = ""
			}
			rest = rest[at+3:]
		}
	}
	return names, inside
}

// firstDelim is where the first multi-line string delimiter in s starts, len(s) for none.
func firstDelim(s string) int {
	at := len(s)
	for _, d := range []string{`"""`, `'''`} {
		if i := strings.Index(s, d); i >= 0 && i < at {
			at = i
		}
	}
	return at
}

// tomlHoldsJK reports whether a TOML file holds jk's server, as its parser reads it: a header
// commented out or inside a string is not jk's, [mcp_servers."jk"] and [ mcp_servers.jk ] are. One
// that does not parse holds it when a header of its opens jk's table: its regeneration then stops
// on it, as on any file jk cannot read.
func tomlHoldsJK(b []byte) bool {
	b = bytes.TrimPrefix(b, bom)
	var doc map[string]any
	if err := toml.Unmarshal(b, &doc); err != nil {
		names, _ := headers(strings.Split(string(b), "\n"))
		return slices.ContainsFunc(names, jkTable)
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	_, ok := servers[Server]
	return ok
}

func jkTable(name string) bool {
	return name == tomlServer || strings.HasPrefix(name, tomlServer+".")
}

// mergeTOMLServer adds jk's [mcp_servers.jk] table at the end of root/rel (creating the file)
// unless the file already defines a jk server, or with remove takes jk's table and its
// sub-tables out; a file left empty goes.
func mergeTOMLServer(w writer, root, rel string, remove bool) (Change, error) {
	p := filepath.Join(root, filepath.FromSlash(rel))
	data, err := os.ReadFile(p)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return "", err
	}
	// A byte-order mark is no part of the TOML, and stays where it was.
	mark := ""
	if bytes.HasPrefix(data, bom) {
		mark, data = string(bom), data[len(bom):]
	}
	write := func(text string) error { return w.write(p, mark+text) }
	text := string(data)
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("not TOML jk can read (%v); edit it by hand", err)
	}
	servers, _ := doc["mcp_servers"].(map[string]any)
	_, defined := servers[Server]
	nl := eol(text)
	lines := strings.Split(text, nl)
	if !remove {
		if defined {
			return editTOMLServer(write, text, lines, nl, servers[Server])
		}
		block := strings.Join(tomlServerLines, nl) + nl
		change := Updated
		switch {
		case strings.TrimSpace(text) == "":
			text, change = block, Created
		case strings.HasSuffix(text, nl):
			text += nl + block
		default:
			text += nl + nl + block
		}
		if err := verifyTOML(data, []byte(text), true); err != nil {
			return "", err
		}
		return change, write(text)
	}
	if !defined {
		return Unchanged, nil
	}
	out, err := cutJKTables(lines, nl)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		return dropFile(w, p, "")
	}
	if err := verifyTOML(data, []byte(out), true); err != nil {
		return "", err
	}
	return Removed, write(out)
}

// verifyTOML is the net under the line editor: out, the text jk would write, must read back as
// TOML and hold the document data held, apart from what jk's edit is: its whole table when whole
// (added or taken out), else only that table's args and command. A file whose edit does not is one
// jk cannot edit, and is left.
func verifyTOML(data, out []byte, whole bool) error {
	var before, after map[string]any
	if err := toml.Unmarshal(data, &before); err != nil {
		return fmt.Errorf("not TOML jk can read (%v); edit it by hand", err)
	}
	if err := toml.Unmarshal(out, &after); err != nil {
		return fmt.Errorf("jk's edit of it would not read back (%v); edit it by hand", err)
	}
	for _, doc := range []map[string]any{before, after} {
		if servers, ok := doc["mcp_servers"].(map[string]any); ok {
			if t, ok := servers[Server].(map[string]any); ok && !whole {
				delete(t, "args")
				delete(t, "command")
				continue
			}
			delete(servers, Server)
			if len(servers) == 0 {
				delete(doc, "mcp_servers")
			}
		}
	}
	if !reflect.DeepEqual(before, after) {
		return errors.New("jk's edit of it would change more than jk's own table; edit it by hand")
	}
	return nil
}

// tomlArgsLine is the args line jk writes; argsKey is a line setting a table's args, up to its
// value (the key bare, "args" or 'args'), and commandKey one setting its command.
var (
	tomlArgsLine = tomlServerLines[2]
	argsKey      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\s*(?:args|"args"|'args')\s*=\s*)`) })
	commandKey   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*(?:command|"command"|'command')\s*=`) })
)

// trailingComment is the comment ending a one-line key = value line, with the blanks before it;
// "" when it has none. A # inside a string is not one: the comment starts at the first # before
// which the line reads as TOML.
func trailingComment(line string) string {
	for i := strings.IndexByte(line, '#'); i >= 0; {
		var one map[string]any
		if toml.Unmarshal([]byte(line[:i]), &one) == nil {
			return line[len(strings.TrimRight(line[:i], " \t")):]
		}
		next := strings.IndexByte(line[i+1:], '#')
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return ""
}

// editTOMLServer brings a jk table already in the file (v, as parsed) to this jk's where it is
// jk's, by the smallest edit of its lines: the args line's value is replaced (or a line added
// after the command line), and a command line added only where the table names none. Everything
// else stays where and as it is written: the table's place, its comments (one ending the args line
// too), its sub-tables ([mcp_servers.jk.env]), a command naming a jk of the person's own, the
// spelling of every key and the quoting of every other value. A table already running jk with jk's
// arguments is not touched. One jk cannot edit by its lines (defined inline, or args written over
// several lines) is one jk cannot edit, as is any edit that would not read back (verifyTOML).
func editTOMLServer(write func(text string) error, text string, lines []string, nl string, v any) (Change, error) {
	t, _ := v.(map[string]any)
	cmd, hasCmd := t["command"].(string)
	hasCmd = hasCmd && cmd != ""
	if hasCmd && fmt.Sprint(t["args"]) == fmt.Sprint([]any{"mcp"}) {
		return Unchanged, nil
	}
	names, inside := headers(lines)
	hdr := slices.Index(names, tomlServer)
	if hdr < 0 {
		return "", errors.New(`it defines jk's MCP server where jk does not edit it by its lines (inline, or by dotted keys); args = ["mcp"] in it brings it to this jk's`)
	}
	end := hdr + 1
	for end < len(lines) && names[end] == "" {
		end++
	}
	out := slices.Clone(lines)
	argsAt, cmdAt := -1, -1
	for i := hdr + 1; i < end; i++ {
		switch {
		case inside[i]: // a line of a string's value, whatever it looks like
		case argsKey().MatchString(out[i]):
			argsAt = i
		case commandKey().MatchString(out[i]):
			cmdAt = i
		}
	}
	if argsAt >= 0 {
		var one map[string]any
		if toml.Unmarshal([]byte(strings.TrimRight(out[argsAt], "\r")), &one) != nil {
			return "", errors.New(`its jk table writes its args over several lines, which jk does not edit; args = ["mcp"] in it brings it to this jk's`)
		}
		line := out[argsAt]
		out[argsAt] = argsKey().FindStringSubmatch(line)[1] + `["mcp"]` + trailingComment(line)
	} else {
		at := hdr + 1
		if cmdAt >= 0 {
			at = cmdAt + 1
		}
		out = slices.Insert(out, at, tomlArgsLine)
	}
	if !hasCmd && cmdAt < 0 {
		out = slices.Insert(out, hdr+1, tomlServerLines[1])
	} else if !hasCmd {
		out[cmdAt] = tomlServerLines[1]
	}
	edited := strings.Join(out, nl)
	if err := verifyTOML([]byte(text), []byte(edited), false); err != nil {
		return "", err
	}
	return Updated, write(edited)
}

// cutJKTables is lines without jk's table and its sub-tables, joined by nl.
func cutJKTables(lines []string, nl string) (string, error) {
	lines = append([]string(nil), lines...)
	found := false
	for i := 0; i < len(lines); {
		names, _ := headers(lines)
		if !jkTable(names[i]) {
			i++
			continue
		}
		found = true
		// The table runs to the next header; comments and blanks just before that header are
		// the next table's.
		j := i + 1
		for j < len(lines) && (names[j] == "" || jkTable(names[j])) {
			j++
		}
		k := j
		for k > i+1 {
			t := strings.TrimSpace(lines[k-1])
			if t != "" && !strings.HasPrefix(t, "#") {
				break
			}
			k--
		}
		lines = append(lines[:i], lines[k:]...)
		if i > 0 && strings.TrimSpace(lines[i-1]) == "" && (i == len(lines) || strings.TrimSpace(lines[i]) == "") {
			lines = append(lines[:i-1], lines[i:]...)
			i--
		}
	}
	if !found {
		return "", fmt.Errorf("%s is not a table jk wrote; edit it by hand", tomlServer)
	}
	return strings.Join(lines, nl), nil
}
