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
// without being opened: resolving it would connect to that host. A root or a p that cannot be
// resolved (a link that leads nowhere or round in a circle, a directory that may not be read) is
// outside: where it leads is not known.
func Within(root, p string) bool {
	root, ok := realPath(root)
	if !ok || !SameRemoteVolume(p, root) {
		return false // not opened ([RemoteVolume])
	}
	if p, ok = realPath(p); !ok {
		return false
	}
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

// ShortPath is clean absolute p with Windows' 8.3 short names where its existing part has them, and
// nothing else changed. Elsewhere it is p.
func ShortPath(p string) string { return shortPath(filepath.Clean(p)) }

// RealPath is p cleaned, with the links (and Windows junctions) in its longest prefix that exists
// resolved; the rest (what a caller may be about to create) is joined on as written.
// One that cannot be resolved is returned as written: a caller that decides what may be written or
// read by it uses [Within].
func RealPath(p string) string {
	r, _ := realPath(p)
	return r
}

// realPath is RealPath, and whether p was resolved: false when a part of it that exists was not.
func realPath(p string) (real string, ok bool) {
	p = filepath.Clean(p)
	ok = true
	var rest []string
	for cur := p; ; {
		r, err := EvalLinks(cur)
		if err == nil {
			return filepath.Join(append([]string{r}, rest...)...), ok
		}
		var pe *os.PathError
		if !errors.Is(err, os.ErrNotExist) && !(errors.As(err, &pe) && strings.Contains(strings.ToLower(pe.Err.Error()), "not a directory")) {
			return p, false
		}
		if fi, err := os.Lstat(cur); err == nil && isLink(fi) {
			ok = false // what it leads to is missing: a file made through it is made there
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p, ok
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// isLink reports whether fi (an Lstat's) is a symbolic link or a Windows junction, which Go gives
// as an irregular file.
func isLink(fi os.FileInfo) bool { return fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 }
