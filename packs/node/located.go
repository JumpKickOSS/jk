package nodepack

import (
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// stackFrame matches the place a stack line ends with: "at f (file:///w/a.test.js:5:10)" as Node
// prints an ES module's, "at f (/w/a.test.js:5:10)" a CommonJS one's, " ❯ f src/a.test.ts:5:10"
// Vitest's, relative to the directory it ran in.
var stackFrame = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^\s*(?:at|❯)\s+(?:.*\(|.*\s)?([^()]+?):(\d+):(\d+)\)?(?:\s*\{)?\s*$`)
})

// locateFailure is where a test failed: the innermost frame of its stack in a file of the
// workspace at root that is no dependency's, relative to the member's directory dir; without one,
// file (the test's, as its runner named it) alone, nil when that is no file of the workspace.
func locateFailure(root, dir, file, stack string) *protocol.Location {
	for _, l := range strings.Split(stack, "\n") {
		m := stackFrame().FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if f := workspaceFile(root, dir, m[1]); f != "" {
			line, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			return &protocol.Location{File: f, Line: line, Col: col}
		}
	}
	if f := workspaceFile(root, dir, file); f != "" {
		return &protocol.Location{File: f}
	}
	return nil
}

// workspaceFile is name, a file:// URL or a path (a relative one against dir), relative to dir
// with forward slashes; "" when it is no file below root, or a dependency's (node_modules).
func workspaceFile(root, dir, name string) string {
	if name == "" || dir == "" {
		return ""
	}
	if strings.HasPrefix(name, "file:") {
		u, err := url.Parse(name)
		if err != nil || u.Path == "" {
			return ""
		}
		name = u.Path
		if runtime.GOOS == "windows" {
			name = strings.TrimPrefix(name, "/") // file:///C:/w/a.js
		}
	}
	abs := filepath.FromSlash(name)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(dir, abs)
	}
	if st, err := os.Stat(abs); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	if rel, ok := below(root, dir, abs); ok {
		return rel
	}
	// Node names a module by its real path, the workspace may be asked for by a link.
	root, err1 := osfile.EvalLinks(root)
	dir, err2 := osfile.EvalLinks(dir)
	real, err3 := osfile.EvalLinks(abs)
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	rel, _ := below(root, dir, real)
	return rel
}

func below(root, dir, abs string) (string, bool) {
	r, err := filepath.Rel(root, abs)
	if err != nil || !filepath.IsLocal(r) || slices.Contains(strings.Split(filepath.ToSlash(r), "/"), "node_modules") {
		return "", false
	}
	r, err = filepath.Rel(dir, abs)
	return filepath.ToSlash(r), err == nil
}
