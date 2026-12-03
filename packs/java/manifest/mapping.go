// Package manifest rewrites jk.toml files written in the Java implementation's flat format, where
// every JVM setting sits at the top level (group, java = 25, [dependencies], [javac], [test]
// jvm-args), into jkd's format, where the top level holds only what every language has and the JVM
// pack's settings sit under its table, [java]. It is one-shot migration tooling: it carries the
// Java vocabulary, so it lives with the Java pack and never in the core.
//
// The rewrite edits lines, not a re-encoded tree: comments, blank lines, key order, quoting and
// value formatting stay as written; a statement that moves takes the comment lines above it. Every
// result is checked against the same mapping applied to the parsed document (Map), so a rewrite
// that would change what the file means is refused, never written. Rewriting a file already in the
// new format changes nothing.
package manifest

import (
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Pack is the JVM pack's id, and so the name of its table.
const Pack = "java"

// coreTop are the top-level names that stay where they are: what every language has.
var coreTop = []string{
	"name", "version", "description", "pack",
	"workspace", "workspaces", "uses", "env", "config", "profiles",
	"format", "guards", "release", "test", "publish",
	"graph", "run", "dev", "audit",
}

// coreTest, corePublish and coreFormat are the keys the split core tables keep; every other key of
// [test], [publish] and [format] belongs to [java.test], [java.publish] and [java.format].
var (
	coreTest    = []string{"suites", "guard-suites", "fast-method-budget", "cache", "idle-timeout", "network", "quarantine", "failures", "env", "workers", "serial-tags", "tools", "locale", "timezone", "coverage"}
	coreSuite   = []string{"tags", "exclude-tags", "env", "timeout", "explicit"}
	corePublish = []string{"sign", "key-file", "sbom", "provenance", "skip"}
	coreFormat  = []string{"style", "enforce", "ratchet-from", "exclude"}
	coreProfile = []string{"inherits", "env", "workspaces"}
	coreWorkspc = []string{"members", "exclude"}
)

// Map is where a value written at the dotted path p in the old format lives in the new one. It is
// the identity on paths already in the new format, so a rewrite is idempotent.
func Map(p []string) []string {
	if len(p) == 0 {
		return p
	}
	in := func(prefix ...string) []string { return append(prefix, p...) }
	switch p[0] {
	case Pack:
		// java = 25 is the toolchain request; java = { workspace = true } inherits it. Anything
		// deeper is already the pack's table.
		if len(p) == 1 || (len(p) == 2 && p[1] == "workspace") {
			return append([]string{Pack, "version"}, p[1:]...)
		}
		return p
	case "workspace":
		if len(p) < 2 {
			return p
		}
		switch {
		case p[1] == "modules":
			return append([]string{"workspace", "members"}, p[2:]...)
		case p[1] == Pack || slices.Contains(coreWorkspc, p[1]):
			return p
		default: // dependencies: the workspace's version catalog
			return append([]string{"workspace", Pack}, p[1:]...)
		}
	case "profiles":
		if len(p) < 3 || p[2] == Pack || slices.Contains(coreProfile, p[2]) {
			return p
		}
		return append([]string{"profiles", p[1], Pack}, p[2:]...)
	case "test":
		if len(p) < 2 {
			return p
		}
		if p[1] != "suites" {
			if slices.Contains(coreTest, p[1]) {
				return p
			}
			return in(Pack)
		}
		if len(p) < 4 || slices.Contains(coreSuite, p[3]) {
			return p
		}
		return in(Pack)
	case "publish":
		if len(p) < 2 || slices.Contains(corePublish, p[1]) {
			return p
		}
		return in(Pack)
	case "format":
		if len(p) < 2 || slices.Contains(coreFormat, p[1]) {
			return p
		}
		return in(Pack)
	}
	if slices.Contains(coreTop, p[0]) {
		return p
	}
	return in(Pack)
}

// Dropped is why the value written at the dotted path p in the old format has no place in the new
// one, or "" when it has one. The rewrite leaves such a statement out (Notes says so). One key is:
// [env] strict, the Java jk's switch for keeping test JVMs to an allow-list of variables, which went
// with the allow-list (tests get the caller's environment, and a result is keyed on the variables
// it read); jkd refuses the key.
func Dropped(p []string) string {
	if len(p) == 2 && p[0] == "env" && p[1] == "strict" {
		return "tests get the caller's environment here, and a result is keyed on the variables it read; there is no allow-list to keep them to"
	}
	return ""
}

// Notes are what the rewrite of src leaves out, one line each ("[env] strict: dropped: <why>"),
// in the order of the paths; none for a file that is not TOML or drops nothing.
func Notes(src []byte) []string {
	var doc map[string]any
	if toml.Unmarshal(src, &doc) != nil {
		return nil
	}
	var out []string
	var walk func(path []string, v any)
	walk = func(path []string, v any) {
		if why := Dropped(path); why != "" {
			out = append(out, "["+strings.Join(path[:len(path)-1], ".")+"] "+path[len(path)-1]+": dropped: "+why)
			return
		}
		if m, ok := v.(map[string]any); ok {
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				walk(append(slices.Clone(path), k), m[k])
			}
		}
	}
	walk(nil, doc)
	return out
}

// mapTable is where a table header written at p goes; unlike Map, [java] itself stays [java]
// (and, for a front end, [node] stays [node]).
func (d *document) mapTable(p []string) []string {
	if len(p) == 1 && (p[0] == Pack || p[0] == FrontEndPack && d.frontEnd) {
		return p
	}
	return d.mapper(p)
}

// FrontEndPack is the pack that builds a Node front end, and its table.
const FrontEndPack = "node"

// MapFrontEnd is Map for a front-end module: node = 24 is the node pack's toolchain request
// ([node] version) and [node] its table; everything else maps as Map does.
func MapFrontEnd(p []string) []string {
	if len(p) > 0 && p[0] == FrontEndPack {
		if len(p) == 1 || (len(p) == 2 && p[1] == "workspace") {
			return append([]string{FrontEndPack, "version"}, p[1:]...)
		}
		return p
	}
	return Map(p)
}

// splitDepth is how deep a path must be before Map treats everything below it alike: a table
// written at a shallower path holds keys that go to different places, and is split.
func splitDepth(p []string) int {
	if len(p) == 0 {
		return 1
	}
	switch p[0] {
	case "workspace", "test", "publish", "format":
		if p[0] == "test" && len(p) >= 2 && p[1] == "suites" {
			return 4
		}
		return 2
	case "profiles":
		return 3
	}
	return 1
}

// uniform reports whether every path below p maps as p does (Map(p+x) = Map(p)+x).
func uniform(p []string) bool { return len(p) >= splitDepth(p) }
