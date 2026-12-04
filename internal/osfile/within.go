package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Within reports whether p is root or lies under it, once both are resolved through symbolic
// links ([RealPath]): a link inside root that points out of it does not count as inside. On
// Windows and macOS, whose usual file systems fold case, the comparison does too. On Windows a p
// on a share, a device or a \\?\ path ([RemoteVolume]) other than root's own volume is outside
// without being opened: resolving it would connect to that host.
func Within(root, p string) bool {
	root = RealPath(root)
	if !SameRemoteVolume(p, root) {
		return false // not opened ([RemoteVolume])
	}
	p = RealPath(p)
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		root, p = strings.ToLower(root), strings.ToLower(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// LongPath is clean absolute p with Windows' 8.3 short names (C:\Users\RUNNER~1) spelled out
// where they exist, and nothing else changed: links stay as written. The client's working
// directory goes through it, since a process started in a short spelling keeps that spelling,
// while the daemon names a workspace by its real path; a file joined onto the short spelling
// matched nothing in the graph. Elsewhere it is p.
func LongPath(p string) string { return longPath(filepath.Clean(p)) }

// RealPath is p cleaned, with the links (and Windows junctions) in its longest prefix that exists
// resolved; the rest (what a caller may be about to create) is joined on as written.
func RealPath(p string) string {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; {
		r, err := evalLinks(cur)
		if err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		var pe *os.PathError
		if !errors.Is(err, os.ErrNotExist) && !(errors.As(err, &pe) && strings.Contains(strings.ToLower(pe.Err.Error()), "not a directory")) {
			return p
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}
