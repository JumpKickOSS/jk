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

// framePlace matches the place a stack line's candidate ends with.
var framePlace = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(.+?):(\d+):(\d+)$`) })

// frameFile is the place stack line l names in a file that in finds: "at f (file:///w/a.test.js:5:10)"
// as Node prints an ES module's, "at f (/w/a.test.js:5:10)" a CommonJS one's, either without a
// function and its parentheses, " ❯ f src/a.test.ts:5:10" Vitest's, relative to the directory it
// ran in. A function's name and a path may both hold spaces and parentheses, so every place the
// path may start at is tried, the longest path first, and the one that is a file is it.
func frameFile(l string, in func(name string) string) *protocol.Location {
	l = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(l), "{"))
	rest, ok := strings.CutPrefix(l, "at ")
	if !ok {
		if rest, ok = strings.CutPrefix(l, "❯ "); !ok {
			return nil
		}
	}
	sep := " "
	if inner, ok := strings.CutSuffix(rest, ")"); ok {
		sep, rest = "(", inner
	}
	try := func(place string) *protocol.Location {
		m := framePlace().FindStringSubmatch(place)
		if m == nil {
			return nil
		}
		f := in(m[1])
		if f == "" {
			return nil
		}
		line, _ := strconv.Atoi(m[2])
		col, _ := strconv.Atoi(m[3])
		return &protocol.Location{File: f, Line: line, Col: col}
	}
	if sep == " " {
		if at := try(rest); at != nil {
			return at
		}
	}
	for {
		_, after, ok := strings.Cut(rest, sep)
		if !ok {
			return nil
		}
		if at := try(after); at != nil {
			return at
		}
		rest = after
	}
}

// locateFailure is where a test failed: the innermost frame of its stack in a file of the
// workspace at root that is no dependency's, relative to the member's directory dir; without one,
// file (the test's, as its runner named it) alone, nil when that is no file of the workspace.
func locateFailure(root, dir, file, stack string) *protocol.Location {
	in := func(name string) string { return workspaceFile(root, dir, name) }
	for _, l := range strings.Split(stack, "\n") {
		if at := frameFile(l, in); at != nil {
			return at
		}
	}
	if f := in(file); f != "" {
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
	if rel, ok := relativeTo(root, dir, abs); ok {
		return rel
	}
	// Node names a module by its real path, the workspace may be asked for by a link.
	root, err1 := osfile.EvalLinks(root)
	dir, err2 := osfile.EvalLinks(dir)
	real, err3 := osfile.EvalLinks(abs)
	if err1 != nil || err2 != nil || err3 != nil {
		return ""
	}
	rel, _ := relativeTo(root, dir, real)
	return rel
}

// relativeTo is abs relative to dir when it is a file of the workspace at root and no dependency.
func relativeTo(root, dir, abs string) (string, bool) {
	r, ok := osfile.Below(root, abs)
	if !ok || slices.Contains(strings.Split(filepath.ToSlash(r), "/"), "node_modules") {
		return "", false
	}
	r, err := filepath.Rel(dir, abs)
	return filepath.ToSlash(r), err == nil
}
