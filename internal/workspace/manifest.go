package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
)

// ManifestName is the file name of a manifest.
const ManifestName = "jk.toml"

// Table is one subtree of a manifest the core does not interpret: a pack's table, or a lane's
// configuration. Value is JSON-able (map[string]any, []any, string, int64, float64, bool).
type Table struct {
	// Name is the dotted name the subtree sits at: java, workspace.java, profiles.strict.java,
	// test.
	Name string
	// Pack is the owning pack, or "" for a lane.
	Pack  string
	Value any
	// Pos is where the name is first written.
	Pos       Pos
	positions map[string]Pos
}

// At is the position of a key inside the table, spelled relative to it as a.b[2].c; the nearest
// written ancestor's when that key has no position of its own. "" is the table itself.
func (t Table) At(rel string) Pos {
	for {
		if p, ok := t.positions[rel]; ok {
			return p
		}
		if rel == "" {
			return t.Pos
		}
		i := strings.LastIndexAny(rel, ".[")
		if i < 0 {
			rel = ""
		} else {
			rel = rel[:i]
		}
	}
}

// Entry is a string the manifest writes, with where.
type Entry struct {
	Value string
	Pos   Pos
}

// WorkspaceDecl is a [workspace] table: the members and what to leave out.
type WorkspaceDecl struct {
	// Members are paths and globs (*, ?, [...] within a segment; ** for any depth) relative to
	// the workspace root.
	Members []Entry
	// Exclude are .gitignore-style patterns over member paths.
	Exclude []Entry
	Pos     Pos
}

// GroupDecl is the [workspaces] table of a group root: a jk.toml that lists self-contained
// workspaces and nothing else.
type GroupDecl struct {
	Members  []Entry
	Exclude  []GroupExclude
	Profiles []GroupProfile
	// After are the members that run only once others have ended: [workspaces.after], a member
	// (path or glob) to the members it waits for. The others run at once.
	After []GroupAfter
	Pos   Pos
}

// GroupAfter is one [workspaces.after] entry: the members Member names wait for those After names.
type GroupAfter struct {
	Member string
	After  []Entry
	Pos    Pos
}

// GroupExclude is a member the root's verbs skip by default, and why.
type GroupExclude struct {
	Path   string
	Reason string
	Pos    Pos
}

// GroupProfile is a root profile: the excluded members it adds back.
type GroupProfile struct {
	Name    string
	Include []Entry
	Pos     Pos
}

// Env is the [env] table: what a member's processes may take from the caller's environment.
type Env struct {
	// Inherit is nil when unwritten. true hands the caller's whole environment to every process;
	// false is strict (the allow-list and the declared names only).
	Inherit *bool
	// Require are names that must be set in the caller's environment.
	Require []Entry
	// Optional are names taken when set.
	Optional []Entry
	// Vars are literal values.
	Vars []EnvVar
	// Scope are name patterns (a name, or a prefix ending in *) a test process may see.
	Scope []Entry
	Pos   Pos
}

// EnvVar is a variable set to a literal value.
type EnvVar struct {
	Name  string
	Value string
	Pos   Pos
}

// ConfigEntry is one key of a [config] table.
type ConfigEntry struct {
	Key   string
	Value any
	Pos   Pos
}

// Profile is a [profiles.<name>] table: how to build, never which members. Besides inherits and
// env it holds only packs' subtrees ([profiles.<name>.java]).
type Profile struct {
	Name     string
	Inherits string
	Env      []EnvVar
	Pos      Pos
}

// Use is a [uses] entry: this member consumes another member's output as a typed artifact.
type Use struct {
	// Target is the other member as written: its path relative to the workspace root, or its
	// name.
	Target string
	// Output is the output kind it consumes (assets, openapi, wasm, …), an open string.
	Output string
	Pos    Pos
}

// ToolchainReq is a toolchain request a manifest writes as [<pack>] version.
type ToolchainReq struct {
	// Key is the pack's table the request is written in.
	Key     string
	Kind    string
	Pack    string
	Request string
	Pos     Pos
}

// Manifest is a parsed jk.toml: the tables the core understands, and every other subtree as an
// opaque Table for its owner.
type Manifest struct {
	File string
	Dir  string

	Name        string
	Version     string
	Description string
	// Pack names the member's primary pack when several could claim it.
	Pack string

	Workspace  *WorkspaceDecl
	Group      *GroupDecl
	Env        *Env
	Config     []ConfigEntry
	Profiles   []Profile
	Uses       []Use
	Toolchains []ToolchainReq
	// Lanes are the opaque core tables (format, guards, …) in file order.
	Lanes []Table
	// Tables are the packs' tables and subtrees in file order.
	Tables []Table

	doc *document
}

// ReadManifest reads and parses the manifest at file.
func ReadManifest(file string, claims *Claims) (*Manifest, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return ParseManifest(file, data, claims)
}

// ParseManifest parses data as the manifest at file. The first problem found is an *Error at
// its position.
func ParseManifest(file string, data []byte, claims *Claims) (*Manifest, error) {
	doc, err := parseDocument(file, data)
	if err != nil {
		return nil, err
	}
	m := &Manifest{File: file, Dir: filepath.Dir(file), doc: doc}
	r := reader{doc: doc, claims: claims, m: m}
	if _, ok := doc.root["workspaces"]; ok {
		return m, r.group()
	}
	return m, r.project()
}

// At is the position of a dotted key path in the manifest (the nearest written ancestor's).
func (m *Manifest) At(path ...string) Pos { return m.doc.at(path...) }

// IsGroup reports whether the manifest is a group root.
func (m *Manifest) IsGroup() bool { return m.Group != nil }

// Claimed is the packs whose table the manifest writes ([java], or a subtree such as
// [profiles.ci.java]), sorted.
// SettingsOnly reports whether the manifest holds only cross-language settings: no [workspace],
// no group, no pack = "…" and no pack's table. Beside a native workspace file (go.work) it leaves
// the members to that file.
func (m *Manifest) SettingsOnly() bool {
	return m.Workspace == nil && !m.IsGroup() && m.Pack == "" && len(m.Tables) == 0
}

func (m *Manifest) Claimed() []string {
	var out []string
	for _, t := range m.Tables {
		if !slices.Contains(out, t.Pack) {
			out = append(out, t.Pack)
		}
	}
	slices.Sort(out)
	return out
}

// PackTables is what member/read carries for pack, keyed by dotted name: the pack's own table and
// subtrees (java, workspace.java, profiles.ci.java), and the shared lanes every pack of a member
// reads (test, publish, format: the neutral halves of what the packs run). Nil when there is none
// of either.
func (m *Manifest) PackTables(pack string) map[string]any {
	var out map[string]any
	put := func(name string, v any) {
		if out == nil {
			out = map[string]any{}
		}
		out[name] = v
	}
	for _, t := range m.Tables {
		if t.Pack == pack {
			put(t.Name, t.Value)
		}
	}
	for _, t := range m.Lanes {
		if slices.Contains(sharedLanes, t.Name) {
			put(t.Name, t.Value)
		}
	}
	return out
}

// Table is the pack table or lane at the dotted name.
func (m *Manifest) Table(name string) (Table, bool) {
	for _, t := range m.Tables {
		if t.Name == name {
			return t, true
		}
	}
	for _, t := range m.Lanes {
		if t.Name == name {
			return t, true
		}
	}
	return Table{}, false
}

// Profile is the named profile with its inherits chain applied: parent first, then the child,
// whose env entries replace the parent's of the same name. An unknown name or a cycle is an error.
func (m *Manifest) Profile(name string) (Profile, error) {
	byName := map[string]Profile{}
	for _, p := range m.Profiles {
		byName[p.Name] = p
	}
	var chain []Profile
	seen := map[string]bool{}
	for n := name; n != ""; {
		p, ok := byName[n]
		if !ok {
			if n == name {
				return Profile{}, fmt.Errorf("%s declares no profile `%s`", m.File, name)
			}
			last := chain[len(chain)-1]
			return Profile{}, errorf(m.At("profiles", last.Name, "inherits"), "[profiles.%s] inherits `%s`, which is not declared", last.Name, n)
		}
		if seen[n] {
			var names []string
			for _, c := range chain {
				names = append(names, c.Name)
			}
			return Profile{}, errorf(m.At("profiles", name, "inherits"), "profile inherits cycle: %s → %s", strings.Join(names, " → "), n)
		}
		seen[n] = true
		chain = append(chain, p)
		n = p.Inherits
	}
	out := Profile{Name: name, Inherits: chain[0].Inherits, Pos: chain[0].Pos}
	for i := len(chain) - 1; i >= 0; i-- {
		for _, v := range chain[i].Env {
			if j := slices.IndexFunc(out.Env, func(e EnvVar) bool { return e.Name == v.Name }); j >= 0 {
				out.Env[j] = v
			} else {
				out.Env = append(out.Env, v)
			}
		}
	}
	return out, nil
}

// reader carries one parse.
type reader struct {
	doc    *document
	claims *Claims
	m      *Manifest
}

func (r *reader) at(path ...string) Pos { return r.doc.at(path...) }

// group reads a group root: [workspaces] and root profiles, nothing else.
func (r *reader) group() error {
	root := r.doc.root
	for _, key := range r.doc.orderedKeys(nil, root) {
		if key != "workspaces" && key != "profiles" {
			return errorf(r.at(key), "a group root lists workspaces and nothing else: `%s` belongs in a member's jk.toml, since the root contributes nothing a member inherits", key)
		}
	}
	t, ok := root["workspaces"].(map[string]any)
	if !ok {
		return errorf(r.at("workspaces"), "`workspaces` must be a table")
	}
	g := &GroupDecl{Pos: r.at("workspaces")}
	if err := r.known(t, []string{"workspaces"}, "[workspaces]", []string{"members", "exclude", "after"}); err != nil {
		return err
	}
	members, err := r.stringList(t, []string{"workspaces", "members"}, "[workspaces] members", true)
	if err != nil {
		return err
	}
	if len(members) == 0 {
		return errorf(r.at("workspaces", "members"), "[workspaces] members must list at least one workspace")
	}
	g.Members = members
	if raw, ok := t["exclude"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return errorf(r.at("workspaces", "exclude"), "[workspaces] exclude must be an array of { path, reason } tables")
		}
		for i, e := range arr {
			ep := []string{"workspaces", "exclude", strconv.Itoa(i)}
			et, ok := e.(map[string]any)
			if !ok {
				return errorf(r.at(ep...), "[workspaces] exclude must be an array of { path, reason } tables")
			}
			if err := r.known(et, ep, "[workspaces] exclude", []string{"path", "reason"}); err != nil {
				return err
			}
			path, _ := et["path"].(string)
			reason, _ := et["reason"].(string)
			if strings.TrimSpace(path) == "" {
				return errorf(r.at(ep...), "[workspaces] exclude: every entry needs a path")
			}
			if strings.TrimSpace(reason) == "" {
				return errorf(r.at(ep...), "[workspaces] exclude `%s` needs a reason: jk prints it whenever it skips the member", path)
			}
			g.Exclude = append(g.Exclude, GroupExclude{Path: strings.TrimSpace(path), Reason: strings.TrimSpace(reason), Pos: r.at(ep...)})
		}
	}
	if raw, ok := t["after"]; ok {
		at, ok := raw.(map[string]any)
		if !ok {
			return errorf(r.at("workspaces", "after"), "[workspaces.after] must be a table: a member to the members it runs after")
		}
		for _, member := range r.doc.orderedKeys([]string{"workspaces", "after"}, at) {
			ap := []string{"workspaces", "after", member}
			after, err := r.stringList(at, ap, "[workspaces.after] `"+member+"`", true)
			if err != nil {
				return err
			}
			g.After = append(g.After, GroupAfter{Member: strings.TrimSpace(member), After: after, Pos: r.at(ap...)})
		}
	}
	if raw, ok := root["profiles"]; ok {
		profiles, ok := raw.(map[string]any)
		if !ok {
			return errorf(r.at("profiles"), "`profiles` must be a table")
		}
		for _, name := range r.doc.orderedKeys([]string{"profiles"}, profiles) {
			where := "[profiles." + name + "]"
			pt, ok := profiles[name].(map[string]any)
			if !ok {
				return errorf(r.at("profiles", name), "%s must be a table", where)
			}
			for _, key := range r.doc.orderedKeys([]string{"profiles", name}, pt) {
				if key != "workspaces" {
					return errorf(r.at("profiles", name, key), "%s `%s`: a group root's profile only adds members back, under [profiles.%s.workspaces] include; `%s` belongs in a member's jk.toml", where, key, name, key)
				}
			}
			ws, ok := pt["workspaces"].(map[string]any)
			if !ok {
				return errorf(r.at("profiles", name, "workspaces"), "%s workspaces must be a table", where)
			}
			wsWhere := "[profiles." + name + ".workspaces]"
			if err := r.known(ws, []string{"profiles", name, "workspaces"}, wsWhere, []string{"include"}); err != nil {
				return err
			}
			include, err := r.stringList(ws, []string{"profiles", name, "workspaces", "include"}, wsWhere+" include", true)
			if err != nil {
				return err
			}
			g.Profiles = append(g.Profiles, GroupProfile{Name: name, Include: include, Pos: r.at("profiles", name)})
		}
	}
	r.m.Group = g
	return nil
}

// project reads a project or workspace manifest.
func (r *reader) project() error {
	root := r.doc.root
	for _, key := range r.doc.orderedKeys(nil, root) {
		v := root[key]
		var err error
		switch key {
		case "name":
			r.m.Name, err = r.str(v, key)
		case "version":
			r.m.Version, err = r.str(v, key)
		case "description":
			r.m.Description, err = r.str(v, key)
		case "pack":
			r.m.Pack, err = r.str(v, key)
		case "workspace":
			err = r.workspace(v)
		case "env":
			err = r.env(v)
		case "config":
			err = r.config(v)
		case "profiles":
			err = r.profiles(v)
		case "uses":
			err = r.uses(v)
		default:
			err = r.other(key, v)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *reader) str(v any, key string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", errorf(r.at(key), "`%s` must be a string, not %s", key, typeName(v))
	}
	return s, nil
}

// other reads a top-level name the core does not own: a lane, a pack's table, or an error.
func (r *reader) other(key string, v any) error {
	if r.claims.isLane(key) {
		t, ok := v.(map[string]any)
		if !ok {
			return errorf(r.at(key), "`%s` must be a table; use [%s]", key, key)
		}
		if err := r.lane(key, t); err != nil {
			return err
		}
		r.m.Lanes = append(r.m.Lanes, r.table(key, "", []string{key}))
		return nil
	}
	if !r.claims.IsPack(key) {
		return r.unknown(nil, key, v, "")
	}
	pc := r.claims.pack(key)
	t, ok := v.(map[string]any)
	if !ok {
		if pc.Toolchain != "" {
			var lit string
			switch x := v.(type) {
			case string:
				lit = strconv.Quote(x)
			case int64, float64:
				lit = r.doc.rawScalar([]string{key}, x)
			}
			if lit != "" {
				return errorf(r.at(key), "`%s = %s`: the %s pack's settings are its table; write [%s] with version = %s", key, lit, key, key, lit)
			}
		}
		return errorf(r.at(key), "`%s` is the %s pack's table; write [%s]", key, key, key)
	}
	if pc.Toolchain != "" {
		if ver, ok := t["version"]; ok {
			req := ToolchainReq{Key: key, Kind: pc.Toolchain, Pack: key, Pos: r.at(key, "version")}
			switch vv := ver.(type) {
			case string:
				req.Request = vv
			case int64, float64:
				req.Request = r.doc.rawScalar([]string{key, "version"}, vv)
			case map[string]any:
				// { workspace = true }: the root's request, which a member inherits anyway.
				if w, ok := vv["workspace"].(bool); ok && w && len(vv) == 1 {
					break
				}
				return errorf(r.at(key, "version"), "[%s] version must be a version (a string or a number) or { workspace = true }", key)
			default:
				return errorf(r.at(key, "version"), "[%s] version must be a version (a string or a number) or { workspace = true }, not %s", key, typeName(ver))
			}
			if req.Request != "" {
				r.m.Toolchains = append(r.m.Toolchains, req)
			}
		}
	}
	r.m.Tables = append(r.m.Tables, r.table(key, key, []string{key}))
	return nil
}

// lane checks the keys of a split core table ([test], [publish], [format]): a key outside the
// neutral vocabulary belongs to a pack's half. Other lanes are opaque.
func (r *reader) lane(name string, t map[string]any) error {
	keys, ok := laneKeys[name]
	if !ok {
		return nil
	}
	path := []string{name}
	for _, key := range r.doc.orderedKeys(path, t) {
		if !slices.Contains(keys, key) {
			return r.laneKey(path, "["+name+"]", key, keys, name)
		}
	}
	if name != "test" {
		return nil
	}
	suites, ok := t["suites"].(map[string]any)
	if !ok {
		return nil
	}
	for _, s := range r.doc.orderedKeys([]string{"test", "suites"}, suites) {
		st, ok := suites[s].(map[string]any)
		if !ok {
			continue
		}
		sp := []string{"test", "suites", s}
		for _, key := range r.doc.orderedKeys(sp, st) {
			if !slices.Contains(suiteKeys, key) {
				return r.laneKey(sp, "[test.suites."+s+"]", key, suiteKeys, "test.suites."+s)
			}
		}
	}
	return nil
}

// laneKey refuses key in a split core table at path: a near spelling of a core key, else the
// pack's half it belongs in.
func (r *reader) laneKey(path []string, where, key string, keys []string, rel string) error {
	at := r.at(append(slices.Clone(path), key)...)
	if best, ok := args.Closest(key, keys); ok {
		return errorf(at, "%s unknown key `%s`; did you mean `%s`?", where, key, best)
	}
	ids := r.claims.packIDs()
	if len(ids) == 0 {
		return errorf(at, "%s unknown key `%s` — expected one of: %s", where, key, strings.Join(keys, ", "))
	}
	var halves []string
	for _, id := range ids {
		halves = append(halves, "["+id+"."+rel+"]")
	}
	return errorf(at, "%s holds what every language has (%s); `%s` is a language's setting: write it under %s", where, strings.Join(keys, ", "), key, strings.Join(halves, " or "))
}

// unknown refuses a name written at prefix (nil for the top level) that is neither the core's nor
// a pack's. spell is how the enclosing table is written in the message ("[workspace]"), or "" at
// the top level.
func (r *reader) unknown(prefix []string, key string, v any, where string) error {
	_, isTable := v.(map[string]any)
	if arr, ok := v.([]any); ok && len(arr) > 0 {
		if _, ok := arr[0].(map[string]any); ok {
			isTable = true
		}
	}
	full := append(slices.Clone(prefix), key)
	// in spells name as written under pack p: [java.dependencies], [workspace.java.dependencies],
	// or a key: `group` under [java].
	in := func(p, name string) string {
		table := strings.Join(append(slices.Clone(prefix), p), ".")
		if isTable {
			return "[" + table + "." + name + "]"
		}
		return "`" + name + "` under [" + table + "]"
	}
	spell := "`" + key + "`"
	what := "key"
	if isTable {
		spell = "[" + strings.Join(full, ".") + "]"
		what = "table"
	}
	msg := spell + ": not a jk.toml " + what
	if where != "" {
		msg = where + " unknown key `" + key + "`"
	}
	var names []string
	if prefix == nil {
		names = r.claims.topNames()
	}
	if ps := r.claims.hint(key); len(ps) > 0 {
		var alts []string
		for _, p := range ps {
			alts = append(alts, in(p, key))
		}
		msg += "; a language's settings live under its pack's table: did you mean " + strings.Join(alts, " or ") + "?"
	} else if best, ok := args.Closest(key, names); ok {
		if isTable {
			msg += "; did you mean [" + best + "]?"
		} else {
			msg += "; did you mean `" + best + "`?"
		}
	} else if p, name, ok := r.claims.closestHint(key); ok {
		msg += "; did you mean " + in(p, name) + "?"
	} else if ids := r.claims.packIDs(); len(ids) > 0 {
		var tables []string
		for _, id := range ids {
			tables = append(tables, "["+id+"]")
		}
		msg += " (a language's settings live under its pack's table: " + strings.Join(tables, ", ") + ")"
	} else {
		msg += " (no pack is installed)"
	}
	return errorf(r.at(full...), "%s", msg)
}

// table makes the opaque Table at path.
func (r *reader) table(name, pack string, path []string) Table {
	return Table{
		Name:      name,
		Pack:      pack,
		Value:     getPath(r.doc.root, path),
		Pos:       r.at(path...),
		positions: r.doc.positionsUnder(path),
	}
}

func getPath(root map[string]any, path []string) any {
	var cur any = root
	for _, p := range path {
		switch t := cur.(type) {
		case map[string]any:
			cur = t[p]
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(t) {
				return nil
			}
			cur = t[i]
		default:
			return nil
		}
	}
	return cur
}

// known refuses a key of t (at path) that is neither in keys nor a pack id; a pack id's subtree
// becomes that pack's table (workspace.java, profiles.ci.java). where spells the table in messages.
func (r *reader) known(t map[string]any, path []string, where string, keys []string) error {
	for _, key := range r.doc.orderedKeys(path, t) {
		if slices.Contains(keys, key) {
			continue
		}
		full := append(slices.Clone(path), key)
		if r.claims.IsPack(key) {
			if _, ok := t[key].(map[string]any); !ok {
				return errorf(r.at(full...), "%s `%s` is the %s pack's table; write [%s]", where, key, key, strings.Join(full, "."))
			}
			r.m.Tables = append(r.m.Tables, r.table(strings.Join(full, "."), key, full))
			continue
		}
		if ps := r.claims.hint(key); len(ps) > 0 {
			return r.unknown(path, key, t[key], where)
		}
		all := append(slices.Clone(keys), r.claims.packIDs()...)
		msg := fmt.Sprintf("%s unknown key `%s` — expected one of: %s", where, key, strings.Join(all, ", "))
		if best, ok := args.Closest(key, all); ok {
			msg = fmt.Sprintf("%s unknown key `%s`; did you mean `%s`?", where, key, best)
		}
		return errorf(r.at(full...), "%s", msg)
	}
	return nil
}

// stringList reads an array of non-blank strings at path in t.
func (r *reader) stringList(t map[string]any, path []string, where string, required bool) ([]Entry, error) {
	key := path[len(path)-1]
	raw, ok := t[key]
	if !ok {
		if required {
			return nil, errorf(r.at(path...), "%s is required: a list of directories", where)
		}
		return nil, nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil, errorf(r.at(path...), "%s must be an array of strings", where)
	}
	out := make([]Entry, 0, len(arr))
	for i, e := range arr {
		ep := append(slices.Clone(path), strconv.Itoa(i))
		s, ok := e.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, errorf(r.at(ep...), "%s must be an array of strings", where)
		}
		out = append(out, Entry{Value: strings.TrimSpace(s), Pos: r.at(ep...)})
	}
	return out, nil
}

func (r *reader) workspace(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return errorf(r.at("workspace"), "`workspace` must be a table; use [workspace] members = [\"…\"]")
	}
	if _, ok := t["modules"]; ok {
		return errorf(r.at("workspace", "modules"), "[workspace] lists its members as members: write members = [\"…\"] in place of modules")
	}
	if err := r.known(t, []string{"workspace"}, "[workspace]", []string{"members", "exclude"}); err != nil {
		return err
	}
	w := &WorkspaceDecl{Pos: r.at("workspace")}
	var err error
	if w.Members, err = r.stringList(t, []string{"workspace", "members"}, "[workspace] members", false); err != nil {
		return err
	}
	if w.Exclude, err = r.stringList(t, []string{"workspace", "exclude"}, "[workspace] exclude", false); err != nil {
		return err
	}
	for _, e := range w.Members {
		if err := checkMemberPath(e, "[workspace] members"); err != nil {
			return err
		}
	}
	r.m.Workspace = w
	return nil
}

// checkMemberPath refuses an entry that leaves the root.
func checkMemberPath(e Entry, list string) error {
	p := strings.ReplaceAll(e.Value, `\`, "/")
	if strings.HasPrefix(p, "/") || filepath.IsAbs(e.Value) || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || strings.HasSuffix(p, "/..") {
		return errorf(e.Pos, "%s entry `%s`: a member is a directory below the root", list, e.Value)
	}
	return nil
}

var envKeys = []string{"require", "optional", "vars", "inherit", "scope"}

func (r *reader) env(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return errorf(r.at("env"), "[env] must be a table: [env] require = [\"MY_TOKEN\"]")
	}
	e := &Env{Pos: r.at("env")}
	for _, key := range r.doc.orderedKeys([]string{"env"}, t) {
		if !slices.Contains(envKeys, key) {
			return errorf(r.at("env", key), "[env] unknown key `%s`; to set a variable use vars = [{ %s = \"…\" }]", key, key)
		}
	}
	if raw, ok := t["inherit"]; ok {
		b, ok := raw.(bool)
		if !ok {
			return errorf(r.at("env", "inherit"), "[env] inherit must be true or false")
		}
		e.Inherit = &b
	}
	declared := map[string]bool{}
	for _, key := range []string{"require", "optional"} {
		raw, ok := t[key]
		if !ok {
			continue
		}
		arr, ok := raw.([]any)
		if !ok {
			return errorf(r.at("env", key), "[env] %s must be an array of names, e.g. %s = [\"MY_TOKEN\"]", key, key)
		}
		for i, el := range arr {
			at := r.at("env", key, strconv.Itoa(i))
			where := fmt.Sprintf("[env].%s[%d]", key, i)
			s, ok := el.(string)
			if !ok {
				return errorf(at, "%s must be a variable name", where)
			}
			name, err := forwardName(s, where, at)
			if err != nil {
				return err
			}
			if declared[name] {
				return errorf(at, "[env] %s is declared twice; keep one declaration", name)
			}
			declared[name] = true
			if key == "require" {
				e.Require = append(e.Require, Entry{Value: name, Pos: at})
			} else {
				e.Optional = append(e.Optional, Entry{Value: name, Pos: at})
			}
		}
	}
	if raw, ok := t["vars"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return errorf(r.at("env", "vars"), "[env] vars must be an array, e.g. vars = [{ TZ = \"UTC\" }]")
		}
		for i, el := range arr {
			ep := []string{"env", "vars", strconv.Itoa(i)}
			where := fmt.Sprintf("[env].vars[%d]", i)
			switch x := el.(type) {
			case string:
				name := strings.TrimSpace(x)
				return errorf(r.at(ep...), "[env] vars: %q is a name, not a value; declare it with optional = [%q] (or require)", name, name)
			case map[string]any:
				for _, name := range r.doc.orderedKeys(ep, x) {
					val, err := r.scalar(x[name], where+"."+name, append(slices.Clone(ep), name))
					if err != nil {
						return err
					}
					at := r.at(append(slices.Clone(ep), name)...)
					if declared[name] {
						return errorf(at, "[env] %s is declared and also set in vars; keep the declaration or the value", name)
					}
					e.Vars = append(e.Vars, EnvVar{Name: name, Value: val, Pos: at})
				}
			default:
				return errorf(r.at(ep...), "%s must be a variable name or a table of values", where)
			}
		}
	}
	if raw, ok := t["scope"]; ok {
		arr, ok := raw.([]any)
		if !ok {
			return errorf(r.at("env", "scope"), "[env] scope must be an array of name patterns, e.g. scope = [\"SPRING_*\"]")
		}
		for i, el := range arr {
			at := r.at("env", "scope", strconv.Itoa(i))
			where := fmt.Sprintf("[env].scope[%d]", i)
			s, ok := el.(string)
			if !ok || strings.TrimSpace(s) == "" {
				return errorf(at, "%s must be a variable name or a prefix ending in *", where)
			}
			p := strings.TrimSpace(s)
			star := strings.IndexByte(p, '*')
			if (star >= 0 && star != len(p)-1) || strings.ContainsAny(p, "=$") {
				return errorf(at, "%s: %q is not a name pattern; write a name or a prefix ending in *, e.g. \"SPRING_*\"", where, s)
			}
			e.Scope = append(e.Scope, Entry{Value: p, Pos: at})
		}
	}
	r.m.Env = e
	return nil
}

// forwardName checks a variable name: no value half, no reference.
func forwardName(raw, where string, at Pos) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errorf(at, "%s is an empty environment variable name", where)
	}
	if i := strings.IndexByte(name, '='); i >= 0 {
		return "", errorf(at, "%s: %q is not a name; to set a value write { %s = %q }", where, raw, name[:i], name[i+1:])
	}
	if strings.IndexByte(name, '$') >= 0 {
		return "", errorf(at, "%s: %q is not a name; ${…} works only in a table", where, raw)
	}
	return name, nil
}

// scalar is a string, number or boolean as its text.
func (r *reader) scalar(v any, where string, path []string) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case int64, float64:
		return r.doc.rawScalar(path, t), nil
	case bool:
		return strconv.FormatBool(t), nil
	default:
		return "", errorf(r.at(path...), "%s must be a string, number or boolean, not %s", where, typeName(v))
	}
}

func (r *reader) config(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return errorf(r.at("config"), "`config` must be a table; use [config]")
	}
	for _, key := range r.doc.orderedKeys([]string{"config"}, t) {
		val := t[key]
		switch val.(type) {
		case string, bool, int64, float64:
		default:
			return errorf(r.at("config", key), "[config] %s must be a string, number or boolean, not %s", key, typeName(val))
		}
		r.m.Config = append(r.m.Config, ConfigEntry{Key: key, Value: val, Pos: r.at("config", key)})
	}
	return nil
}

func (r *reader) profiles(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return errorf(r.at("profiles"), "`profiles` must be a table")
	}
	for _, name := range r.doc.orderedKeys([]string{"profiles"}, t) {
		where := "[profiles." + name + "]"
		pt, ok := t[name].(map[string]any)
		if !ok {
			return errorf(r.at("profiles", name), "%s must be a table", where)
		}
		p := Profile{Name: name, Pos: r.at("profiles", name)}
		if err := r.known(pt, []string{"profiles", name}, where, []string{"inherits", "env"}); err != nil {
			return err
		}
		if raw, ok := pt["inherits"]; ok {
			s, ok := raw.(string)
			if !ok || s == "" {
				return errorf(r.at("profiles", name, "inherits"), "%s inherits must be a profile name", where)
			}
			if s == name {
				return errorf(r.at("profiles", name, "inherits"), "%s inherits itself", where)
			}
			p.Inherits = s
		}
		if raw, ok := pt["env"]; ok {
			et, ok := raw.(map[string]any)
			if !ok {
				return errorf(r.at("profiles", name, "env"), "%s env must be a table of values, e.g. env = { PROBE = \"1\" }", where)
			}
			for _, k := range r.doc.orderedKeys([]string{"profiles", name, "env"}, et) {
				path := []string{"profiles", name, "env", k}
				val, err := r.scalar(et[k], where+" env."+k, path)
				if err != nil {
					return err
				}
				p.Env = append(p.Env, EnvVar{Name: k, Value: val, Pos: r.at(path...)})
			}
		}
		r.m.Profiles = append(r.m.Profiles, p)
	}
	return nil
}

func (r *reader) uses(v any) error {
	t, ok := v.(map[string]any)
	if !ok {
		return errorf(r.at("uses"), "`uses` must be a table of member = \"<output kind>\"")
	}
	for _, target := range r.doc.orderedKeys([]string{"uses"}, t) {
		at := r.at("uses", target)
		u := Use{Target: target, Pos: at}
		switch x := t[target].(type) {
		case string:
			u.Output = x
		case map[string]any:
			if err := r.known(x, []string{"uses", target}, "[uses] "+target, []string{"output"}); err != nil {
				return err
			}
			s, _ := x["output"].(string)
			u.Output = s
		}
		if strings.TrimSpace(u.Output) == "" {
			return errorf(at, "[uses] %s must name an output kind: %s = \"assets\" or %s = { output = \"assets\" }", target, target, target)
		}
		r.m.Uses = append(r.m.Uses, u)
	}
	return nil
}
