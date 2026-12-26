package osfile

import (
	"path/filepath"
	"runtime"
	"testing"
)

// The cases the checks Below replaced disagreed on: the root itself, a root at the top of the file
// system, an uncleaned spelling, a name that starts with two dots, a sibling that shares a prefix,
// and a relative path against an absolute one.
func TestBelow(t *testing.T) {
	type tc struct {
		root, p, rel string
		ok           bool
	}
	cases := []tc{
		{"/w", "/w", ".", true},
		{"/w", "/w/a/b", "a/b", true},
		{"/w/", "/w/x/../a/", "a", true},
		{"/w", "/w/..wat", "..wat", true},
		{"/w", "/w/..wat/a", "..wat/a", true},
		{"/w", "/ws", "", false},
		{"/w", "/w/../x", "", false},
		{"/w", "/", "", false},
		{"/", "/w", "w", true},
		{"/w", "a", "", false},
		{"", "/w", "", false},
		{"w", "w/a", "a", true},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			tc{`C:\w`, `C:/w/a`, "a", true},
			tc{`C:/w`, `c:\W\a`, "a", true},
			tc{`C:\w`, `D:\w\a`, "", false},
			tc{`C:\w`, `C:\w\NUL`, "", false},
			tc{`C:\`, `C:\w`, "w", true})
	}
	for _, c := range cases {
		rel, ok := Below(c.root, c.p)
		if filepath.ToSlash(rel) != c.rel || ok != c.ok {
			t.Errorf("Below(%q, %q) = %q, %v, want %q, %v", c.root, c.p, rel, ok, c.rel, c.ok)
		}
		if Holds(c.root, c.p) != c.ok {
			t.Errorf("Holds(%q, %q) = %v", c.root, c.p, !c.ok)
		}
	}
}
