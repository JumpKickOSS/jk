package agents

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
			return editTOMLServer(w, p, rel, text, lines, nl, servers[Server])
		}
		block := strings.Join(tomlServerLines, nl) + nl
		switch {
		case strings.TrimSpace(text) == "":
			return Created, w.write(p, block)
		case strings.HasSuffix(text, nl):
			text += nl + block
		default:
			text += nl + nl + block
		}
		return Updated, w.write(p, text)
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
	var check map[string]any
	if err := toml.Unmarshal([]byte(out), &check); err != nil {
		return "", fmt.Errorf("taking %s out would leave TOML that does not read (%v); edit it by hand", tomlServer, err)
	}
	return Removed, w.write(p, out)
}

// tomlArgsLine is the args line jk writes, and argsKey a line setting a table's args.
var (
	tomlArgsLine = tomlServerLines[2]
	argsKey      = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\s*)args\s*=`) })
	commandKey   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*command\s*=`) })
)

// editTOMLServer brings a jk table already in the file (v, as parsed) to this jk's where it is
// jk's, by the smallest edit of its lines: the args line is replaced (or added after the command
// line), and a command line added only where the table names none. Everything else stays where
// and as it is written: the table's place, its comments, its sub-tables ([mcp_servers.jk.env]),
// a command naming a jk of the person's own, the quoting of every other value. A table already
// running jk with jk's arguments is not touched. One jk cannot edit by its lines (defined inline,
// or args written over several lines) is left, with a fact.
func editTOMLServer(w writer, p, rel, text string, lines []string, nl string, v any) (Change, error) {
	t, _ := v.(map[string]any)
	cmd, hasCmd := t["command"].(string)
	hasCmd = hasCmd && cmd != ""
	if hasCmd && fmt.Sprint(t["args"]) == fmt.Sprint([]any{"mcp"}) {
		return Unchanged, nil
	}
	hdr := slices.IndexFunc(lines, func(l string) bool { return tableName(l) == tomlServer })
	if hdr < 0 {
		return Unchanged, &factError{rel + " defines jk's MCP server inline, which jk does not edit by its lines: jk leaves it as it is (args = [\"mcp\"] brings it to this jk's)"}
	}
	end := hdr + 1
	for end < len(lines) && tableName(lines[end]) == "" {
		end++
	}
	out := slices.Clone(lines)
	argsAt, cmdAt := -1, -1
	for i := hdr + 1; i < end; i++ {
		switch {
		case argsKey().MatchString(out[i]):
			argsAt = i
		case commandKey().MatchString(out[i]):
			cmdAt = i
		}
	}
	if argsAt >= 0 {
		var one map[string]any
		if toml.Unmarshal([]byte(strings.TrimRight(out[argsAt], "\r")), &one) != nil {
			return Unchanged, &factError{rel + "'s jk table writes its args over several lines, which jk does not edit: jk leaves it as it is (args = [\"mcp\"] brings it to this jk's)"}
		}
		out[argsAt] = argsKey().FindStringSubmatch(out[argsAt])[1] + tomlArgsLine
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
	return Updated, w.write(p, strings.Join(out, nl))
}

// cutJKTables is lines without jk's table and its sub-tables, joined by nl.
func cutJKTables(lines []string, nl string) (string, error) {
	lines = append([]string(nil), lines...)
	found := false
	for i := 0; i < len(lines); {
		if !jkTable(tableName(lines[i])) {
			i++
			continue
		}
		found = true
		// The table runs to the next header; comments and blanks just before that header are
		// the next table's.
		j := i + 1
		for j < len(lines) && (tableName(lines[j]) == "" || jkTable(tableName(lines[j]))) {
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
