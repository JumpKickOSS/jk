package gradlepack

import (
	"cmp"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

// ReportJUnit is the report format of the pack's test runs: a project's
// build/test-results/test directory of TEST-*.xml files, as Gradle's test task writes them.
const ReportJUnit = "junit"

// methodCase is a JUnit Platform method's case name as Gradle writes it, "greets()": the case is
// the method's name, as a selection names it (jk test -S Class#greets).
var methodCase = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^([\p{L}_$][\p{L}\p{N}_$]*)\(\)$`) })

func caseName(n string) string {
	if m := methodCase().FindStringSubmatch(n); m != nil {
		return m[1]
	}
	return n
}

// collectResults reads the reports of the projects whose report directories are dirs (each
// <project>/build/test-results/test): one container per test class, below the project's name
// (the build's own name for its root project); one case per testcase. A failure's location is the
// test class's own frame in the stack, as a file under the project's test sources when it is
// there.
func collectResults(m *member, dirs []string) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, dir := range dirs {
		pr := projectOfReports(m, dir)
		name := pr.Path[strings.LastIndex(pr.Path, ":")+1:]
		switch {
		case pr.Path == "":
			name = path.Base(pr.Dir)
		case name == "" || pr.Dir == ".":
			name = m.label
		}
		var roots []string
		for _, r := range testRoots {
			roots = append(roots, path.Join(pr.Dir, r))
		}
		files, _ := filepath.Glob(filepath.Join(dir, "TEST-*.xml"))
		sort.Strings(files)
		for _, f := range files {
			suites, err := junit.ReadFile(f)
			if err != nil {
				return out, err
			}
			for _, s := range suites {
				junit.Add(&out, []string{name}, s, junit.Options{CaseName: caseName, Locate: func(c junit.Case, _ []string, stack string) *protocol.Location {
					return jvmtool.FrameLocation(m.build.Dir, roots, cmp.Or(c.Classname, s.Name), stack)
				}})
			}
		}
	}
	junit.Number(&out)
	return out, nil
}

// projectOfReports is the project whose build/test-results/test dir is.
func projectOfReports(m *member, dir string) Project {
	projDir := filepath.Dir(filepath.Dir(filepath.Dir(filepath.Clean(dir))))
	for _, pr := range m.build.Projects {
		if filepath.Join(m.build.Dir, filepath.FromSlash(pr.Dir)) == projDir {
			return pr
		}
	}
	rel, _ := filepath.Rel(m.build.Dir, projDir)
	return Project{Dir: filepath.ToSlash(rel)}
}
