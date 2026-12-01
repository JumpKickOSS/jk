package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/cli/args"
)

// The format before JumpKick 0.70 (the jk releases up to 0.60) kept a language's settings at the
// top level of jk.toml (`group`, `java = 25`, [dependencies], [javac], the JVM half of [test]) and
// wrote its own jk-lock.toml (`version = 1`, `generated-by = "jk 0.53.0"`, [[artifact]] rows).
// This jk reads neither. A project in that format is recognised by its shape, never half-read, and
// every verb that would act on it stops with one message naming `jk migrate`, which rewrites it.

// MigrateHint is the command the messages name.
const MigrateHint = "run `jk migrate` to rewrite the workspace for this jk (`jk migrate --dry-run` shows the plan first; the rewrite is one-way: jk 0.60 and earlier cannot build it afterwards)"

// LegacyManifestError is a jk.toml in the format before JumpKick 0.70. Found names what gave it
// away, in file order, as the file spells it (`group`, `java = 25`, [dependencies]).
type LegacyManifestError struct {
	Err   *Error
	Found []string
}

func (e *LegacyManifestError) Error() string { return e.Err.Error() }
func (e *LegacyManifestError) Unwrap() error { return e.Err }

// legacyFound is what in doc, which failed to parse as this jk's format, is the format before
// JumpKick 0.70: a top-level name that is a key of an installed pack's table, a pack's id written
// as a scalar or as { workspace = true }, [workspace] modules or a pack key under [workspace] or a
// profile, and a language's key in a split core table ([test] jvm-args). Empty when nothing is: the
// parse error stands as it is. It runs only after a parse failed, so a current manifest pays
// nothing.
func legacyFound(doc *document, claims *Claims) ([]string, Pos) {
	var found []string
	var first Pos
	add := func(s string, at Pos) {
		if len(found) == 0 {
			first = at
		}
		if !slices.Contains(found, s) {
			found = append(found, s)
		}
	}
	isTable := func(v any) bool { _, ok := v.(map[string]any); return ok }
	spell := func(path []string, v any) string {
		if isTable(v) || isTableArray(v) {
			return "[" + strings.Join(path, ".") + "]"
		}
		return "`" + strings.Join(path, ".") + "`"
	}
	root := doc.root
	if _, ok := root["workspaces"]; ok {
		return nil, Pos{} // a group root: no such thing before 0.70
	}
	if writesPackTable(root, claims) {
		// A file that already writes a pack's table is this jk's format with a slip in it: the
		// parse error's did-you-mean is the help, not a migration.
		return nil, Pos{}
	}
	for _, key := range doc.orderedKeys(nil, root) {
		v := root[key]
		switch {
		case claims.IsPack(key):
			if t, ok := v.(map[string]any); ok {
				if w, ok := t["workspace"].(bool); ok && w && len(t) == 1 {
					add("`"+key+" = { workspace = true }`", doc.at(key))
				}
				continue
			}
			switch x := v.(type) {
			case string:
				add(fmt.Sprintf("`%s = %q`", key, x), doc.at(key))
			case int64, float64:
				add("`"+key+" = "+doc.rawScalar([]string{key}, v)+"`", doc.at(key))
			}
		case key == "workspace":
			t, _ := v.(map[string]any)
			for _, k := range doc.orderedKeys([]string{key}, t) {
				if k == "modules" || (!claims.IsPack(k) && len(claims.hint(k)) > 0) {
					add(spell([]string{key, k}, t[k]), doc.at(key, k))
				}
			}
		case key == "profiles":
			t, _ := v.(map[string]any)
			for _, name := range doc.orderedKeys([]string{key}, t) {
				pt, _ := t[name].(map[string]any)
				for _, k := range doc.orderedKeys([]string{key, name}, pt) {
					if !claims.IsPack(k) && len(claims.hint(k)) > 0 {
						add(spell([]string{key, name, k}, pt[k]), doc.at(key, name, k))
					}
				}
			}
		case slices.Contains(coreKeys, key):
		case claims.isLane(key):
			keys, split := laneKeys[key]
			t, _ := v.(map[string]any)
			if !split || t == nil {
				continue
			}
			for _, k := range doc.orderedKeys([]string{key}, t) {
				if _, typo := args.Closest(k, keys); !slices.Contains(keys, k) && !claims.IsPack(k) && !typo {
					add(spell([]string{key, k}, t[k]), doc.at(key, k))
				}
			}
			suites, _ := t["suites"].(map[string]any)
			for _, s := range doc.orderedKeys([]string{key, "suites"}, suites) {
				st, _ := suites[s].(map[string]any)
				for _, k := range doc.orderedKeys([]string{key, "suites", s}, st) {
					if _, typo := args.Closest(k, suiteKeys); !slices.Contains(suiteKeys, k) && !typo {
						add(spell([]string{key, "suites", s, k}, st[k]), doc.at(key, "suites", s, k))
					}
				}
			}
		case len(claims.hint(key)) > 0:
			add(spell([]string{key}, v), doc.at(key))
		}
	}
	return found, first
}

// writesPackTable reports whether root writes a pack's table: [<pack>] (other than the old
// `<pack> = { workspace = true }`), [workspace.<pack>] or [profiles.<name>.<pack>].
func writesPackTable(root map[string]any, claims *Claims) bool {
	for key, v := range root {
		t, ok := v.(map[string]any)
		if !ok {
			continue
		}
		switch {
		case claims.IsPack(key):
			if w, ok := t["workspace"].(bool); !(ok && w && len(t) == 1) {
				return true
			}
		case key == "workspace":
			for k, sub := range t {
				if _, ok := sub.(map[string]any); ok && claims.IsPack(k) {
					return true
				}
			}
		case key == "profiles":
			for _, p := range t {
				pt, _ := p.(map[string]any)
				for k, sub := range pt {
					if _, ok := sub.(map[string]any); ok && claims.IsPack(k) {
						return true
					}
				}
			}
		}
	}
	return false
}

// legacyError is the one message for a manifest in the format before JumpKick 0.70.
func legacyError(file string, found []string, at Pos) *LegacyManifestError {
	shown := found
	more := ""
	if len(shown) > 6 {
		shown, more = shown[:6], fmt.Sprintf(" and %d more", len(found)-6)
	}
	if at.File == "" {
		at.File = file
	}
	msg := "this jk.toml is in the format of jk 0.60 and earlier, which kept a language's settings at the top level (" +
		strings.Join(shown, ", ") + more + "): " + MigrateHint
	return &LegacyManifestError{Err: errorf(at, "%s", msg), Found: found}
}

// LegacyLockError is a jk-lock.toml written by jk 0.60 or earlier, in that jk's own lock format.
type LegacyLockError struct {
	File string
	// GeneratedBy is the writer it names ("jk 0.53.0").
	GeneratedBy string
	// Data is the file as read.
	Data []byte
}

func (e *LegacyLockError) Error() string {
	return fmt.Sprintf("%s was written by %s in the lock format of jk 0.60 and earlier, which this jk does not read: %s", e.File, e.GeneratedBy, MigrateHint)
}

var legacyLockWriter = regexp.MustCompile(`(?m)^generated-by\s*=\s*"(jk [^"]*)"\s*$`)

// legacyLock recognises data, a lock file that failed to parse, as a lock of jk 0.60 or earlier: a
// top-level `generated-by = "jk …"` before any table. Nil when it is not.
func legacyLock(file string, data []byte) *LegacyLockError {
	head := append([]byte("\n"), data...)
	if i := bytes.Index(head, []byte("\n[")); i >= 0 {
		head = head[:i]
	}
	m := legacyLockWriter.FindSubmatch(head)
	if m == nil {
		return nil
	}
	return &LegacyLockError{File: file, GeneratedBy: string(m[1]), Data: data}
}

// LegacyLock reads the lock at file and reports it when it is a lock of jk 0.60 or earlier; nil
// when it is absent, this jk's, or anything else.
func LegacyLock(file string) *LegacyLockError {
	_, err := ReadLock(file)
	var le *LegacyLockError
	if errors.As(err, &le) {
		return le
	}
	return nil
}

// MigrationRoot is the root jk migrate works on for dir, read loosely (a manifest in the old format
// does not parse as this jk's): the outermost directory at or above dir whose jk.toml's [workspace]
// lists (members or the old modules, literal or glob) the directory below it on the way, else the
// nearest directory at or above dir with a jk.toml. group is true when that root is a group root
// ([workspaces]), whose listed workspaces are migrated one by one. "" when no jk.toml is found.
func MigrationRoot(dir string) (root string, group bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for d := abs; ; {
		if _, err := os.Stat(filepath.Join(d, ManifestName)); err == nil {
			root = d
			break
		}
		up := filepath.Dir(d)
		if up == d {
			return "", false
		}
		d = up
	}
	for {
		doc := looseManifest(root)
		if _, ok := doc["workspaces"]; ok {
			return root, true
		}
		up := filepath.Dir(root)
		if up == root {
			return root, false
		}
		parent := looseManifest(up)
		rel, _ := filepath.Rel(up, root)
		if parent == nil || !listsMember(parent, filepath.ToSlash(rel)) {
			return root, false
		}
		root = up
	}
}

// looseManifest is dir's jk.toml as a plain TOML tree, nil when absent or unparseable.
func looseManifest(dir string) map[string]any {
	data, err := os.ReadFile(filepath.Join(dir, ManifestName))
	if err != nil {
		return nil
	}
	doc, err := parseDocument(filepath.Join(dir, ManifestName), data)
	if err != nil {
		return nil
	}
	return doc.root
}

// listsMember reports whether a manifest's [workspace] members or modules names rel.
func listsMember(doc map[string]any, rel string) bool {
	ws, _ := doc["workspace"].(map[string]any)
	for _, key := range []string{"members", "modules"} {
		arr, _ := ws[key].([]any)
		for _, e := range arr {
			s, _ := e.(string)
			s = strings.Trim(path.Clean(strings.ReplaceAll(strings.TrimSpace(s), `\`, "/")), "/")
			if s == rel || (isGlob(s) && globMatches(s, rel, DefaultPrune)) {
				return true
			}
		}
	}
	return false
}
