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
	var rest []string
	for cur := p; ; {
		if l, ok := getLong(cur); ok {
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

func getLong(p string) (string, bool) {
	u, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", false
	}
	buf := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetLongPathName(u, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return "", false
		}
		if int(n) < len(buf) {
			return windows.UTF16ToString(buf[:n]), true
		}
		buf = make([]uint16, n)
	}
}
