package nodepack

import (
	"os"
	"path/filepath"
	"strings"

	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

// ReportJUnit is the test report format of the pack's test actions: JUnit XML, as Vitest's junit
// reporter and node --test's write it.
const ReportJUnit = "junit"

// collectJUnit reads JUnit reports into the neutral model: one container per suite (the test
// file, as Vitest names it, or as node --test names its cases' file: relative to the member's
// directory), below the member's label; one case per testcase.
func collectJUnit(label, dir string, files []string) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, f := range files {
		suites, err := junit.ReadFile(f)
		if err != nil {
			if os.IsNotExist(err) {
				continue // the runner failed before it wrote one; the action's output says why
			}
			return out, err
		}
		for _, s := range suites {
			if filepath.IsAbs(s.Name) && dir != "" {
				if rel, err := filepath.Rel(dir, s.Name); err == nil && !strings.HasPrefix(rel, "..") {
					s.Name = filepath.ToSlash(rel)
				}
			}
			junit.Add(&out, []string{label}, s, junit.Options{})
		}
	}
	return out, nil
}
