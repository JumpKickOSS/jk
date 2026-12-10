package nodepack

import (
	"os"

	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

// ReportJUnit is the test report format of the pack's test actions: JUnit XML, as Vitest's junit
// reporter and node --test's write it.
const ReportJUnit = "junit"

// collectJUnit reads JUnit reports into the neutral model: one container per suite (the test
// file, as Vitest names it), below the member's label; one case per testcase.
func collectJUnit(label string, files []string) (protocol.CollectResult, error) {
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
			junit.Add(&out, []string{label}, s, junit.Options{})
		}
	}
	return out, nil
}
