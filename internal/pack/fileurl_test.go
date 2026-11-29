package pack

import (
	"path/filepath"
	"runtime"
	"testing"
)

// The URLs a pack reports its package copies by: escaped, and with a drive on Windows (the plan
// cache stamped none of them there, so no resolve answer was ever kept).
func TestFileURLPath(t *testing.T) {
	tests := []struct {
		url, want string
		ok        bool
	}{
		{"file:///home/u/.m2/a/b.jar", "/home/u/.m2/a/b.jar", true},
		{"file:///home/u/my%20repo/b.jar", "/home/u/my repo/b.jar", true},
		{"https://repo/b.jar", "", false},
		{"jar:file:///x.jar!/", "", false},
	}
	if runtime.GOOS == "windows" {
		tests = append(tests, struct {
			url, want string
			ok        bool
		}{"file:///C:/Users/u/.m2/a%20b/c.jar", `C:\Users\u\.m2\a b\c.jar`, true})
	}
	for _, tc := range tests {
		got, ok := fileURLPath(tc.url)
		if ok != tc.ok || (ok && got != filepath.FromSlash(tc.want)) {
			t.Errorf("fileURLPath(%q) = %q %v, want %q %v", tc.url, got, ok, tc.want, tc.ok)
		}
	}
}
