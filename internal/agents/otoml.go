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
		command := heldTOMLCommand(servers[Server])
		if defined && sameTOMLServer(servers[Server], command) {
			return Unchanged, nil
		}
		if defined {
			// An earlier jk's table (other arguments): taken out, then this jk's added.
			// One defined inline (jk = { … } in [mcp_servers]) is not a table jk can cut by its
			// lines: it stays.
			cut, err := cutJKTables(lines, nl)
			if err != nil {
				return Unchanged, nil
			}
			text = cut
		}
		block := strings.Join(tomlServerBlock(command), nl) + nl
		switch {
		case strings.TrimSpace(text) == "" && defined:
			return Updated, w.write(p, block)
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

// heldTOMLCommand is the command of a parsed [mcp_servers.jk] table when it names one other than
// jk's ("" otherwise): a person's path to a jk, which regeneration keeps (keepCommand).
func heldTOMLCommand(v any) string {
	t, _ := v.(map[string]any)
	if c, ok := t["command"].(string); ok && c != "jk" {
		return c
	}
	return ""
}

// tomlServerBlock is the [mcp_servers.jk] table this jk writes, with command in place of jk's
// when it is not "".
func tomlServerBlock(command string) []string {
	lines := slices.Clone(tomlServerLines)
	if command != "" {
		b, err := toml.Marshal(map[string]string{"command": command})
		if err != nil {
			panic(err)
		}
		lines[1] = strings.TrimSpace(string(b))
	}
	return lines
}

// sameTOMLServer reports whether a parsed [mcp_servers.jk] table is the one this jk writes, with
// command (tomlServerBlock).
func sameTOMLServer(v any, command string) bool {
	var want map[string]any
	if err := toml.Unmarshal([]byte(strings.Join(tomlServerBlock(command), "\n")), &want); err != nil {
		panic(err)
	}
	wantJK := want["mcp_servers"].(map[string]any)[Server]
	return fmt.Sprint(v) == fmt.Sprint(wantJK)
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
