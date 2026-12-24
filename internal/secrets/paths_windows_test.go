package secrets

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// On Windows a directory of the job is also spelled by its short names, in any letter case, with
// either separator and under \\?\.
func TestOutsidePathsInWindowsSpellings(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "a workspace with a long name")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	real := osfile.RealPath(ws)
	paths := []string{ws, real, strings.ToUpper(real), filepath.ToSlash(ws), ws + `\`, filepath.ToSlash(real) + "/", `\\?\` + real, `\\?\` + ws, `//?/` + filepath.ToSlash(real), `\??\` + real}
	if u, err := windows.UTF16PtrFromString(real); err == nil {
		buf := make([]uint16, 1024)
		if n, err := windows.GetShortPathName(u, &buf[0], uint32(len(buf))); err == nil && n > 0 {
			paths = append(paths, windows.UTF16ToString(buf[:n]))
		}
	}
	t.Logf("spellings: %q", paths)
	for _, dir := range paths {
		if got := OutsidePaths(append(slices.Clone(paths), real+`\key.pem`), dir); !slices.Equal(got, []string{real + `\key.pem`}) {
			t.Errorf("under %s: %q", dir, got)
		}
	}
}

// A share's path is compared as text alone: its server, which is not there, is not asked.
func TestOutsidePathsAsksNoServer(t *testing.T) {
	start := time.Now()
	values := []string{`\\192.0.2.1\share\ws`, `//192.0.2.1/share`, `\\?\UNC\192.0.2.1\share\x`, `\\.\pipe\jk-none`}
	if got := OutsidePaths(values, `C:\ws`); !slices.Equal(got, values) {
		t.Errorf("kept %q", got)
	}
	if got := OutsidePaths([]string{`//192.0.2.1/SHARE`}, `\\192.0.2.1\share\ws`); len(got) != 0 {
		t.Errorf("a home on a share: %q", got)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("took %v: a server was asked", d)
	}
}
