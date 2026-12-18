package refactor

import (
	"path"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphsvc"
)

// A refactoring's tests (check, or uses the compile does not prove) are the tests the change can
// reach, not every test of the members it edited: a rename changes the declarations it renames
// and the bodies that name them, and nothing else. So the tests that run are those of the test
// sources the code graph links to the change within testHops: a test that uses a renamed (or
// re-parameterised) declaration, or uses a declaration whose body the change edited; and every
// test source the change itself edited. Each is named as a test selection takes a container
// (testContainers). Compile checking stays whole (the proof builds every member it reaches).
//
// When the graph links no test source to the change, it cannot say which tests reach it: the
// edited members' tests run whole, and the answer says why. Never nothing.

// testHops is how far a selected test may be from a changed declaration: 1, a test uses it; 2, a
// test uses a declaration that uses it (whose body the rename edited).
const testHops = 2

// testSel is the tests a refactoring runs.
type testSel struct {
	// members are the members whose tests run.
	members []string
	// containers are the test containers that reach the change, as a test selection takes them;
	// nil runs the members' tests whole.
	containers []string
	// whole says why the members' tests run whole when the graph was asked (seeds) and chose
	// none ("" when it was not asked, or chose some).
	whole string
}

// selectTests chooses the tests that reach seeds (the declarations the change renames or
// re-parameterises) or the files it edited (touched), from g, the graph before the change. With
// no seeds or no graph it runs the touched members' tests whole.
func selectTests(g *graph.Graph, ms []graphsvc.Member, seeds, touched []string) testSel {
	all := members(ms, touched)
	if g == nil || len(seeds) == 0 {
		return testSel{members: all}
	}
	files := map[string]bool{}
	add := func(f string) {
		if f != "" && query.TestPath(f) && !g.NoBuild(f) {
			files[f] = true
		}
	}
	for _, p := range touched {
		add(p)
	}
	r := query.Impact(g, testHops, seeds...)
	for _, s := range r.Seeds {
		add(s.File)
	}
	for _, d := range r.Dependents {
		add(d.Node.File)
	}
	if len(files) == 0 {
		why := "the code graph links no test to it"
		if len(r.Seeds) == 0 {
			why = "the code graph does not hold it"
		}
		return testSel{members: all, whole: why}
	}
	var sel testSel
	for f := range files {
		m := memberDir(ms, f)
		if m == "" {
			continue
		}
		if !slices.Contains(sel.members, m) {
			sel.members = append(sel.members, m)
		}
		for _, c := range testContainers(g, m, f) {
			if !slices.Contains(sel.containers, c) {
				sel.containers = append(sel.containers, c)
			}
		}
	}
	if len(sel.containers) == 0 {
		return testSel{members: all, whole: "the code graph links no test to it"}
	}
	slices.Sort(sel.members)
	slices.Sort(sel.containers)
	return sel
}

// testContainers are the containers a test selection takes for the test source at file, in the
// member at memberDir: its top-level types, qualified by their namespaces ("org.acme.FooTest"),
// when every declaration in the file is inside one; else the file's directory relative to the
// member ("./calc", "./." for the member's own), as a runner whose tests are top-level functions
// selects a package or a directory of test files.
func testContainers(g *graph.Graph, memberDir, file string) []string {
	var types []string
	topLevel := false
	for _, n := range g.FileDecls(file) {
		s, err := graph.ParseSymbol(n.ID)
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
	if memberDir != "." {
		dir = strings.TrimPrefix(strings.TrimPrefix(dir, memberDir), "/")
		if dir == "" {
			dir = "."
		}
	}
	return []string{"./" + dir}
}
