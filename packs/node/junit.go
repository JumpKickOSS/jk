package nodepack

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

// collectJUnit reads JUnit reports into the neutral model: one container per suite (the test
// file, as Vitest names it, or as node --test names its cases' file: relative to the member's
// directory), below the member's label; one case per testcase. A failed case carries the selector
// sel gives it (nil: none), from its test file (node --test's file attribute, else the suite: the
// file Vitest names) and its name, and the location its stack says (locateFailure, root the
// workspace's).
func collectJUnit(label, root, dir string, files []string, sel selectFunc) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	testFile := func(c junit.Case, container []string) string {
		if c.File == "" && len(container) == 2 {
			return container[1]
		}
		return c.File
	}
	o := junit.Options{Locate: func(c junit.Case, container []string, stack string) *protocol.Location {
		return locateFailure(root, dir, testFile(c, container), stack)
	}}
	if sel != nil {
		o.Select = func(c junit.Case, container []string, id string) *protocol.TestSelector {
			file := testFile(c, container)
			if file == "" {
				return &protocol.TestSelector{}
			}
			if id == c.File {
				id = "" // node --test's case for a file that failed to load: the file whole
			}
			return sel(file, id)
		}
	}
	for _, f := range files {
		suites, err := junit.ReadFile(f)
		if err != nil {
			if os.IsNotExist(err) {
				continue // the runner failed before it wrote one; the action's output says why
			}
			return out, err
		}
		for _, s := range suites {
			s.Cases = slices.DeleteFunc(s.Cases, func(c junit.Case) bool {
				none := fileRun(c, dir)
				if none && holdsTests(c.File) {
					out.Diagnostics = append(out.Diagnostics, protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: codeNoTestRan,
						Message: label + ": node passed " + shown(dir, c.File) + ", which uses node:test, but no test of it ran: it defines none, or ends its process first (process.exit)"})
				}
				return none
			})
			if len(s.Cases)+len(s.Suites) == 0 {
				continue
			}
			if filepath.IsAbs(s.Name) && dir != "" {
				if rel, ok := osfile.Below(dir, s.Name); ok {
					s.Name = filepath.ToSlash(rel)
				}
			}
			junit.Add(&out, []string{label}, s, o)
		}
	}
	return out, nil
}

// fileRun reports whether c is node --test's stand-in for a test file in which no test ran,
// passing: named for the file itself, relative to the directory the runner ran in (the member's,
// dir), as a run whose name pattern matched none of its tests, or a file that defines none, has
// it. It is no test case, so it is left out: a selection that ran nothing must not read as one
// that passed. A file that failed to load stays, failed.
func fileRun(c junit.Case, dir string) bool {
	if c.Failure != nil || c.Error != nil || c.Skipped != nil || c.File == "" {
		return false
	}
	if c.Name == c.File {
		return true
	}
	if dir == "" || filepath.IsAbs(c.Name) {
		return false
	}
	file := filepath.Clean(c.File)
	if filepath.Join(dir, filepath.FromSlash(c.Name)) == file {
		return true
	}
	real, err := osfile.EvalLinks(dir) // the runner's working directory is the real one
	return err == nil && filepath.Join(real, filepath.FromSlash(c.Name)) == file
}

// holdsTests reports whether file, a script a runner ran, uses node:test.
func holdsTests(file string) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		return !errors.Is(err, fs.ErrNotExist)
	}
	return bytes.Contains(b, []byte("node:test"))
}

// shown is file as the member's own path, when it is under dir.
func shown(dir, file string) string {
	if rel, ok := osfile.Below(dir, file); dir != "" && ok {
		return filepath.ToSlash(rel)
	}
	return file
}
