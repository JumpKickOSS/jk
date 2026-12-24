package osfile

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// longPath is p with every 8.3 short name in its longest existing prefix spelled out
// (GetLongPathName); the rest is joined on as written.
func longPath(p string) string {
	if !strings.Contains(p, "~") {
		return p
	}
	return respelled(p, windows.GetLongPathName)
}

// shortPath is p with every name of its longest existing prefix that has an 8.3 short name in that
// form (GetShortPathName).
func shortPath(p string) string { return respelled(p, windows.GetShortPathName) }

// respelled is p with its longest prefix that ask answers for as ask spells it; the rest is joined
// on as written.
func respelled(p string, ask func(path, buf *uint16, n uint32) (uint32, error)) string {
	var rest []string
	for cur := p; ; {
		if l, ok := spelledBy(ask, cur); ok {
			return filepath.Join(append([]string{l}, rest...)...)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return p
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

func spelledBy(ask func(path, buf *uint16, n uint32) (uint32, error), p string) (string, bool) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := ask(u, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return "", false
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), true
		}
		buf = make([]uint16, n)
	}
}
