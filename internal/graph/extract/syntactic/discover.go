package syntactic

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

// Discover derives the Options a workspace's own files imply: a [GoModule]
// for every go.mod among paths (workspace-relative, slash-separated), named
// by its module directive. read returns a file's bytes; a file it cannot
// read, or one without a module directive, is skipped. Java and TypeScript
// roots are not discovered (their package fields come from build metadata a
// pack reads). Deadline and memory fields are left zero (the defaults).
func Discover(paths []string, read func(path string) ([]byte, error)) Options {
	var o Options
	for _, p := range paths {
		if path.Base(p) != "go.mod" {
			continue
		}
		src, err := read(p)
		if err != nil {
			continue
		}
		mod := ModulePath(src)
		if mod == "" {
			continue
		}
		root := path.Dir(p)
		if root == "." {
			root = ""
		}
		o.GoModules = append(o.GoModules, GoModule{Root: root, Path: mod})
	}
	slices.SortFunc(o.GoModules, func(a, b GoModule) int { return strings.Compare(a.Root, b.Root) })
	return o
}

// ModulePath is the module path a go.mod's module directive names, "" when
// it has none.
func ModulePath(gomod []byte) string {
	for line := range strings.Lines(string(gomod)) {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		rest, ok := strings.CutPrefix(line, "module")
		if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t' && rest[0] != '"') {
			continue
		}
		rest = strings.TrimSpace(rest)
		if strings.HasPrefix(rest, `"`) || strings.HasPrefix(rest, "`") {
			if s, err := strconv.Unquote(rest); err == nil {
				return s
			}
			return ""
		}
		return rest
	}
	return ""
}
