package gradlepack

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/protocol"
)

// codeUnreported is the diagnostic of test classes a green Gradle build left no result of.
const codeUnreported = "gradle:tests-unreported"

var (
	declaresTest = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?m)^\s*@(Test|ParameterizedTest|RepeatedTest|TestFactory|TestTemplate)\b`)
	})
	declaresPackage = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?m)^\s*package\s+([\w.]+)`) })
	// notRun are the classes that hold tests and run none of their own.
	notRun = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?m)^(@Disabled|@Ignore)\b|\b(abstract\s+class|interface)\s`)
	})
)

// unreported names the test classes of the projects whose report directories are dirs, of which a
// build that passed holds no result. Gradle calls a test process that exits with status 0 in the
// middle of a class passed, and leaves out that class and those it had yet to run; it leaves out a
// class whose every test the build filters away, too, so this is no failure.
func unreported(m *member, dirs []string) ([]protocol.Diagnostic, error) {
	const named = 5
	var missing []string
	for _, dir := range dirs {
		// Gradle's own record beside the reports: the test task has run.
		if _, err := os.Stat(filepath.Join(dir, "binary")); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			return nil, err
		}
		root := filepath.Join(m.build.Dir, filepath.FromSlash(path.Join(projectOfReports(m, dir).Dir, "src/test/java")))
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || d.IsDir() || filepath.Ext(p) != ".java" {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if !declaresTest().Match(b) || notRun().Match(b) {
				return nil
			}
			class := strings.TrimSuffix(filepath.Base(p), ".java")
			if g := declaresPackage().FindSubmatch(b); g != nil {
				class = string(g[1]) + "." + class
			}
			// A class whose tests are all in nested ones has their reports.
			for _, of := range []string{class + ".xml", class + "$*.xml"} {
				if found, _ := filepath.Glob(filepath.Join(dir, "TEST-"+of)); len(found) > 0 {
					return nil
				}
			}
			missing = append(missing, class)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	names := strings.Join(missing[:min(len(missing), named)], ", ")
	if more := len(missing) - named; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return []protocol.Diagnostic{{Severity: protocol.SeverityNotice, Code: codeUnreported,
		Message: m.label + ": Gradle's build passed with no result of " + names +
			": the build filters their tests out, or a test ended the process with status 0"}}, nil
}
