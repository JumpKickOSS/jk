// Command jk-lock-pins prints what a jk-lock.toml pins for the Java pack, for prove-bootstrap.sh to
// compare the lock the released jk wrote with the one the pack under proof writes:
//
//	jk-lock-pins <jk-lock.toml>
//
// One line a pin and member, sorted, tab-separated: the member, the kind (artifact, plugin, tool,
// unpublished, guards, member), the name, the version, and the row's other facts as JSON: its digests, scopes,
// source, closure and so on, less what only explains a version (edges, exclusions, licences).
//
// It reads the section in either layout the two write: a text of rows per member, or rows that name
// their members. A key it does not know is printed with the row, or refused, never dropped unseen.
// The platforms a lock is made for are left out: they pin nothing, and the released jk names none.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: jk-lock-pins <jk-lock.toml>")
		os.Exit(2)
	}
	data, err := os.ReadFile(os.Args[1])
	if err == nil {
		var lines []string
		if lines, err = pins(data); err == nil && len(lines) == 0 {
			err = fmt.Errorf("%s pins nothing", os.Args[1])
		}
		if err == nil {
			fmt.Println(strings.Join(lines, "\n"))
			return
		}
	}
	fmt.Fprintln(os.Stderr, "jk-lock-pins:", err)
	os.Exit(1)
}

type table = map[string]any

// kinds are the kinds of rows; explains are an artifact's keys that say why it is there, not what
// it is.
var (
	kinds    = []string{"artifact", "plugin", "tool", "unpublished"}
	explains = []string{"deps", "excluded-by", "added-by", "pinned-by", "licenses", "sources"}
	// header are a member text's keys that say who wrote it.
	header = []string{"version", "generated-by", "generated-by-build", "generated-by-build-time", "resolution-algorithm", "jk-min",
		"manifests-sha256", "project-id"}
)

// pins is every pin of the lock in data, as main prints them.
func pins(data []byte) ([]string, error) {
	var doc struct {
		Pack struct{ Java table }
	}
	if err := toml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	java := doc.Pack.Java
	p := printer{}
	members, err := asTable(java["members"], "members")
	if err != nil {
		return nil, err
	}
	for id, held := range members {
		facts, perMember := held.(table)
		if text, ok := held.(string); ok {
			if err := toml.Unmarshal([]byte(text), &facts); err != nil {
				return nil, fmt.Errorf("the text of member %s: %w", id, err)
			}
			for _, k := range header {
				delete(facts, k)
			}
		} else if !perMember {
			return nil, fmt.Errorf("member %s is neither a table nor a text", id)
		}
		delete(facts, "digest") // over the member's own pins, which are printed; the texts have none
		for _, kind := range kinds {
			rows, err := asRows(facts[kind], kind)
			if err != nil {
				return nil, fmt.Errorf("member %s: %w", id, err)
			}
			delete(facts, kind)
			for _, row := range rows {
				p.add(id, kind, row)
			}
		}
		p.add(id, "member", facts)
	}
	for _, kind := range kinds {
		rows, err := asRows(java[kind], kind)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			holders := row["members"]
			delete(row, "members")
			none := fmt.Errorf("the %s row %v names no members", kind, row["name"])
			switch h := holders.(type) {
			case table: // an artifact's: member to scopes
				if len(h) == 0 {
					return nil, none
				}
				for id, scopes := range h {
					of := clone(row)
					of["scopes"] = scopes
					p.add(id, kind, of)
				}
			case []any:
				if len(h) == 0 {
					return nil, none
				}
				for _, id := range h {
					p.add(fmt.Sprint(id), kind, row)
				}
			default:
				return nil, none
			}
		}
	}
	guards, err := asRows(java["guards"], "guards")
	if err != nil {
		return nil, err
	}
	for _, row := range guards {
		p.add(".", "guards", row)
	}
	for k := range java {
		if k != "members" && k != "guards" && k != "platforms" && !slices.Contains(kinds, k) {
			return nil, fmt.Errorf("[pack.java] has the unknown key %s", k)
		}
	}
	if len(members) > 0 && !slices.ContainsFunc(p.lines, func(l string) bool { return strings.Split(l, "\t")[1] == "artifact" }) {
		return nil, fmt.Errorf("[pack.java] locks %d members and no artifact", len(members))
	}
	slices.Sort(p.lines)
	return slices.Compact(p.lines), nil
}

type printer struct{ lines []string }

// add prints row, which it does not change, as a pin of member.
func (p *printer) add(member, kind string, row table) {
	facts := clone(row)
	// The two layouts' own words for one fact.
	rename(facts, "coordinate", "name")
	if kind == "tool" {
		rename(facts, "files", "closure")
	}
	if kind == "artifact" {
		for _, k := range explains {
			delete(facts, k)
		}
	}
	for _, k := range []string{"scopes", "platforms"} {
		if l, ok := facts[k].([]any); ok {
			sorted := make([]string, len(l))
			for i, v := range l {
				sorted[i] = fmt.Sprint(v)
			}
			slices.Sort(sorted)
			facts[k] = sorted
		}
	}
	name, version := take(facts, "name"), take(facts, "version")
	if name == "" { // a tool that is a URL or a plugin's closure
		name = "-"
	}
	text, err := json.Marshal(facts) // its keys sorted
	if err != nil {
		text = fmt.Appendf(nil, "%v", facts)
	}
	p.lines = append(p.lines, strings.Join([]string{member, kind, name, version, string(text)}, "\t"))
}

func clone(t table) table {
	out := make(table, len(t))
	for k, v := range t {
		out[k] = v
	}
	return out
}

func rename(t table, from, to string) {
	if v, ok := t[from]; ok {
		t[to] = v
		delete(t, from)
	}
}

func take(t table, key string) string {
	v, ok := t[key]
	delete(t, key)
	if !ok {
		return ""
	}
	return fmt.Sprint(v)
}

func asTable(v any, what string) (table, error) {
	if t, ok := v.(table); ok || v == nil {
		return t, nil
	}
	return nil, fmt.Errorf("%s is no table", what)
}

func asRows(v any, what string) ([]table, error) {
	list, ok := v.([]any)
	if !ok && v != nil {
		return nil, fmt.Errorf("%s is no list of rows", what)
	}
	out := make([]table, len(list))
	for i, r := range list {
		if out[i], ok = r.(table); !ok {
			return nil, fmt.Errorf("%s holds what is no row", what)
		}
	}
	return out, nil
}
