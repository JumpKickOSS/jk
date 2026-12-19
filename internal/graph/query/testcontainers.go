package query

import (
	"path"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// TestContainers are the containers a test selection takes for the test source at file (relative
// to the workspace root), whose declarations are decls (their symbol ids), in the member at
// memberDir (relative to the root, "." for the root's own): its top-level types, qualified by
// their namespaces ("org.acme.FooTest"), when every declaration in the file is inside one; else
// the file's directory relative to the member ("./calc", "./." for the member's own), as a runner
// whose tests are top-level functions selects a package or a directory of test files. A helper
// type beside top-level test functions does not name the file: its runner selects by directory.
// Every answer that names tests (a refactoring's check, the affected tests) names them so, and a
// test run takes each verbatim.
func TestContainers(decls []string, memberDir, file string) []string {
	var types []string
	topLevel := false
	for _, id := range decls {
		s, err := graph.ParseSymbol(id)
		if err != nil || s.Local != "" {
			continue
		}
		var parts []string
		for _, d := range s.Descriptors {
			if d.Kind == graph.Namespace {
				parts = append(parts, d.Name)
				continue
			}
			if d.Kind == graph.Type {
				if t := strings.Join(append(parts, d.Name), "."); !slices.Contains(types, t) {
					types = append(types, t)
				}
			} else {
				topLevel = true
			}
			break
		}
	}
	if len(types) > 0 && !topLevel {
		slices.Sort(types)
		return types
	}
	dir := path.Dir(file)
	if dir == memberDir {
		dir = "."
	} else if memberDir != "." {
		dir = strings.TrimPrefix(dir, memberDir+"/")
	}
	return []string{"./" + dir}
}
